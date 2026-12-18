package prp

// conn.go — NDJSON framing for the prpd control protocol.
//
// The wire format is one JSON object per line:
//
//	client -> daemon: {"type":"req","id":"c1","method":"hello","params":{...}}
//	daemon -> client: {"type":"res","id":"c1","ok":true,"result":{...}}
//	                 {"type":"res","id":"c1","ok":false,"error":{"code":"...","message":"..."}}
//	daemon -> client: {"type":"req","id":"d1","method":"prompt","params":{...}}
//	client -> daemon: {"type":"res","id":"d1","ok":true,"result":{...}}
//	daemon -> client: {"type":"evt","event":"task.log","data":{...}}
//
// Conn owns only the framing/request map; SSH, heartbeats and typed
// request handling live in client.go / ssh.go.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// ProtocolVersion is the prpd protocol version spoken by this client.
const ProtocolVersion = 1

// ErrClosed is returned when the connection is not (or no longer) open.
var ErrClosed = errors.New("prp: connection closed")

// MaxFrameBytes bounds one NDJSON line.
const MaxFrameBytes = 8 << 20

// ProtocolError is the structured error returned by prpd.
type ProtocolError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *ProtocolError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code == "" {
		return e.Message
	}
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// Frame is one NDJSON protocol line.
type Frame struct {
	Type string `json:"type"`

	// req / res
	ID     string          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	OK     *bool           `json:"ok,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *ProtocolError  `json:"error,omitempty"`

	// evt
	Event string          `json:"event,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// IncomingRequest is a daemon->desktop request.
type IncomingRequest struct {
	ID     string
	Method string
	Params json.RawMessage
}

// RequestHandler produces the result for a daemon->desktop request. Returning
// a non-nil *ProtocolError sends ok:false; any other error is wrapped as
// code "error".
type RequestHandler func(ctx context.Context, req IncomingRequest) (any, *ProtocolError, error)

// Event is a daemon event frame.
type Event struct {
	Event string
	Data  json.RawMessage
}

// StoredEvent is an event kept in the desktop-side ring buffer for UI remounts.
type StoredEvent struct {
	Seq   int64           `json:"seq"`
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
	TS    int64           `json:"ts"`
}

// Conn is a framed NDJSON connection.
type Conn struct {
	rwc io.ReadWriteCloser

	writeMu sync.Mutex

	mu      sync.Mutex
	pending map[string]chan Frame
	closed  bool
	readErr error

	nextID   atomic.Uint64
	handlers map[string]RequestHandler
	onEvent  func(Event)
	onClosed func(error)

	closedCh  chan struct{}
	closeOnce sync.Once

	ctx    context.Context
	cancel context.CancelFunc

	onEventMu sync.Mutex
	eventSeq  int64
	ring      []StoredEvent
	ringMax   int
}

// NewConn wraps rwc. Start must be called to begin reading.
func NewConn(rwc io.ReadWriteCloser) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	return &Conn{
		rwc:      rwc,
		pending:  make(map[string]chan Frame),
		handlers: make(map[string]RequestHandler),
		closedCh: make(chan struct{}),
		ctx:      ctx,
		cancel:   cancel,
		ringMax:  2000,
	}
}

// SetHandler installs a handler for a daemon->desktop request method.
func (c *Conn) SetHandler(method string, h RequestHandler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if h == nil {
		delete(c.handlers, method)
		return
	}
	c.handlers[method] = h
}

// SetOnEvent registers the event callback. Events are also kept in a bounded
// ring buffer (RecentEvents) for UI remounts.
func (c *Conn) SetOnEvent(fn func(Event)) {
	c.mu.Lock()
	c.onEvent = fn
	c.mu.Unlock()
}

// SetOnClosed registers a callback invoked once when the read loop exits.
func (c *Conn) SetOnClosed(fn func(error)) {
	c.mu.Lock()
	c.onClosed = fn
	c.mu.Unlock()
}

// SetEventLogSize overrides the recent-events ring capacity.
func (c *Conn) SetEventLogSize(n int) {
	if n <= 0 {
		return
	}
	c.onEventMu.Lock()
	c.ringMax = n
	if len(c.ring) > n {
		c.ring = append([]StoredEvent(nil), c.ring[len(c.ring)-n:]...)
	}
	c.onEventMu.Unlock()
}

// RecentEvents returns up to limit recent events in chronological order
// (limit <= 0 returns all buffered events).
func (c *Conn) RecentEvents(limit int) []StoredEvent {
	c.onEventMu.Lock()
	defer c.onEventMu.Unlock()
	n := len(c.ring)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]StoredEvent, n)
	copy(out, c.ring[len(c.ring)-n:])
	return out
}

// Start begins the read loop. It is safe to call once.
func (c *Conn) Start() {
	go c.readLoop()
}

// Context is cancelled when the connection closes.
func (c *Conn) Context() context.Context { return c.ctx }

// Done is closed when the connection closes.
func (c *Conn) Done() <-chan struct{} { return c.closedCh }

// Err returns the read-loop error (nil until closed).
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readErr
}

func (c *Conn) readLoop() {
	defer c.finish()
	reader := bufio.NewReaderSize(c.rwc, 64*1024)
	for {
		line, err := readLine(reader, MaxFrameBytes)
		if len(line) > 0 {
			c.handleLine(bytes.TrimSpace(line))
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				c.setReadErr(fmt.Errorf("prp: read: %w", err))
			}
			return
		}
	}
}

func readLine(r *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if len(chunk) > 0 {
			if len(buf)+len(chunk) > limit {
				return buf, fmt.Errorf("frame exceeds %d bytes", limit)
			}
			buf = append(buf, chunk...)
		}
		if err != nil {
			return buf, err
		}
		if !isPrefix {
			return buf, nil
		}
	}
}

func (c *Conn) handleLine(line []byte) {
	if len(line) == 0 {
		return
	}
	var f Frame
	if err := json.Unmarshal(line, &f); err != nil {
		return
	}
	switch f.Type {
	case "res":
		c.mu.Lock()
		ch := c.pending[f.ID]
		delete(c.pending, f.ID)
		c.mu.Unlock()
		if ch != nil {
			select {
			case ch <- f:
			default:
			}
		}
	case "evt":
		ev := Event{Event: f.Event, Data: cloneRaw(f.Data)}
		c.recordEvent(ev)
		c.mu.Lock()
		cb := c.onEvent
		c.mu.Unlock()
		if cb != nil {
			cb(ev)
		}
	case "req":
		req := IncomingRequest{ID: f.ID, Method: f.Method, Params: cloneRaw(f.Params)}
		go c.dispatchRequest(req)
	}
}

func (c *Conn) dispatchRequest(req IncomingRequest) {
	c.mu.Lock()
	h := c.handlers[req.Method]
	c.mu.Unlock()
	if h == nil {
		_ = c.ReplyError(req.ID, "unsupported_method", "unknown method "+req.Method)
		return
	}
	result, perr, err := h(c.ctx, req)
	if perr == nil && err != nil {
		perr = &ProtocolError{Code: "error", Message: err.Error()}
	}
	if perr != nil {
		_ = c.ReplyError(req.ID, perr.Code, perr.Message)
		return
	}
	_ = c.Reply(req.ID, result)
}

func (c *Conn) recordEvent(ev Event) {
	c.onEventMu.Lock()
	c.eventSeq++
	c.ring = append(c.ring, StoredEvent{
		Seq:   c.eventSeq,
		Event: ev.Event,
		Data:  ev.Data,
		TS:    time.Now().Unix(),
	})
	if len(c.ring) > c.ringMax {
		c.ring = append([]StoredEvent(nil), c.ring[len(c.ring)-c.ringMax:]...)
	}
	c.onEventMu.Unlock()
}

// Call sends a request and waits for its response. The returned error is a
// *ProtocolError when the daemon answered ok:false.
func (c *Conn) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	id := "c" + strconv.FormatUint(c.nextID.Add(1), 10)
	ch := make(chan Frame, 1)

	c.mu.Lock()
	if c.closed {
		err := c.readErr
		c.mu.Unlock()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrClosed, err)
		}
		return nil, ErrClosed
	}
	c.pending[id] = ch
	c.mu.Unlock()

	cleanup := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}

	rawParams, err := marshalParams(params)
	if err != nil {
		cleanup()
		return nil, err
	}
	if err := c.writeFrame(Frame{Type: "req", ID: id, Method: method, Params: rawParams}); err != nil {
		cleanup()
		return nil, err
	}

	select {
	case f := <-ch:
		if f.OK != nil && !*f.OK {
			if f.Error != nil {
				return nil, f.Error
			}
			return nil, &ProtocolError{Code: "error", Message: "request failed"}
		}
		return cloneRaw(f.Result), nil
	case <-ctx.Done():
		cleanup()
		return nil, ctx.Err()
	case <-c.closedCh:
		c.mu.Lock()
		rerr := c.readErr
		c.mu.Unlock()
		if rerr != nil {
			return nil, fmt.Errorf("%w: %v", ErrClosed, rerr)
		}
		return nil, ErrClosed
	}
}

// Reply sends a successful response to a daemon request.
func (c *Conn) Reply(id string, result any) error {
	raw, err := marshalRaw(result)
	if err != nil {
		return err
	}
	ok := true
	return c.writeFrame(Frame{Type: "res", ID: id, OK: &ok, Result: raw})
}

// ReplyError sends an error response to a daemon request.
func (c *Conn) ReplyError(id, code, message string) error {
	if code == "" {
		code = "error"
	}
	ok := false
	return c.writeFrame(Frame{Type: "res", ID: id, OK: &ok, Error: &ProtocolError{Code: code, Message: message}})
}

func (c *Conn) writeFrame(f Frame) error {
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return ErrClosed
	}
	_, err = c.rwc.Write(data)
	if err != nil {
		return fmt.Errorf("prp: write: %w", err)
	}
	return nil
}

// Close closes the underlying stream and fails any pending calls. It is safe
// to call multiple times.
func (c *Conn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.cancel()
		err = c.rwc.Close()
		// finish() is also called by the read loop; make sure a Close on a
		// connection whose read loop never started still completes cleanup.
		c.finish()
	})
	return err
}

func (c *Conn) finish() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	pending := c.pending
	c.pending = make(map[string]chan Frame)
	rerr := c.readErr
	onClosed := c.onClosed
	c.mu.Unlock()

	c.cancel()
	close(c.closedCh)

	closedErr := ErrClosed
	if rerr != nil {
		closedErr = fmt.Errorf("%w: %v", ErrClosed, rerr)
	}
	for _, ch := range pending {
		select {
		case ch <- Frame{Type: "res", OK: boolPtr(false), Error: &ProtocolError{Code: "closed", Message: closedErr.Error()}}:
		default:
		}
	}
	if onClosed != nil {
		if rerr != nil {
			onClosed(rerr)
		} else {
			onClosed(ErrClosed)
		}
	}
}

func (c *Conn) setReadErr(err error) {
	c.mu.Lock()
	if c.readErr == nil {
		c.readErr = err
	}
	c.mu.Unlock()
}

func marshalParams(params any) (json.RawMessage, error) {
	if params == nil {
		return json.RawMessage(`{}`), nil
	}
	if raw, ok := params.(json.RawMessage); ok {
		if len(bytes.TrimSpace(raw)) == 0 {
			return json.RawMessage(`{}`), nil
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil {
			return nil, fmt.Errorf("prp: invalid params JSON: %w", err)
		}
		return json.RawMessage(compact.Bytes()), nil
	}
	if s, ok := params.(string); ok {
		trimmed := bytes.TrimSpace([]byte(s))
		if len(trimmed) == 0 {
			return json.RawMessage(`{}`), nil
		}
		if trimmed[0] == '{' || trimmed[0] == '[' {
			var compact bytes.Buffer
			if err := json.Compact(&compact, trimmed); err == nil {
				return json.RawMessage(compact.Bytes()), nil
			}
		}
	}
	b, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("prp: encode params: %w", err)
	}
	return json.RawMessage(b), nil
}

func marshalRaw(v any) (json.RawMessage, error) {
	if v == nil {
		return json.RawMessage(`null`), nil
	}
	if raw, ok := v.(json.RawMessage); ok {
		if len(bytes.TrimSpace(raw)) == 0 {
			return json.RawMessage(`null`), nil
		}
		return raw, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

func cloneRaw(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	out := make([]byte, len(raw))
	copy(out, raw)
	return out
}

func boolPtr(b bool) *bool { return &b }
