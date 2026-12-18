package prp

// client.go — high-level PRP client: SSH + prpd session + hello + heartbeat
// + desktop-side request handlers for prompts, clock and package forwarding.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

// ErrNotConnected is returned by Call before Connect or after Close.
var ErrNotConnected = errors.New("prp: not connected")

// ErrPromptCancelled can be returned from OnPrompt to reply "cancelled".
var ErrPromptCancelled = errors.New("prompt cancelled")

// ClientOptions configures a Client. Zero values pick sensible defaults.
type ClientOptions struct {
	// Dial creates the transport. When nil, DialSSH is used with SSH.
	Dial func(ctx context.Context) (Transport, error)
	SSH  SSHOptions

	// OnEvent receives every daemon event (task.log, task.progress,
	// terminal.data, ...).
	OnEvent func(event string, data json.RawMessage)

	// OnPrompt is called for daemon "prompt" requests. It must answer via
	// the returned PromptAnswer; returning a context cancellation or
	// PromptAnswer{Cancelled:true} replies with code "cancelled". Nil
	// rejects prompts.
	OnPrompt func(ctx context.Context, req PromptRequest) (PromptAnswer, error)

	// OnClock supplies the host epoch for clock.request. Nil means
	// time.Now().Unix() (local time is forwarded automatically).
	OnClock func(ctx context.Context, req ClockRequest) (int64, error)

	// OnPackages handles packages.request. When nil and Packages is set,
	// the default PackageFetcher handler downloads/verifies and uploads.
	OnPackages func(ctx context.Context, req PackagesRequest, progress func(ResourceEvent)) (PackagesResult, error)

	// Packages powers the default package forwarding handler.
	Packages *PackageFetcher

	// OnResource receives clock/package forwarding progress events.
	OnResource func(ResourceEvent)

	// OnClosed is invoked once when an established connection drops or is
	// closed. It is not called for connection attempts that never succeeded.
	OnClosed func(error)

	// DisableForwarding turns off desktop internet forwarding (the local
	// HTTP proxy + SSH reverse port forward). Off by default: forwarding is
	// attempted for every transport that implements Forwarder.
	DisableForwarding bool

	HeartbeatInterval time.Duration // default 5s
	CallTimeout       time.Duration // default 120s when ctx has no deadline
	EventLogSize      int           // default 2000
	Logf              func(string)
}

// ForwardingStatus reports whether desktop internet is being forwarded to
// the phone for this control session.
type ForwardingStatus struct {
	Active   bool   `json:"active"`
	ProxyURL string `json:"proxyUrl,omitempty"`
}

// Client is a live control session with the on-device prpd daemon.
type Client struct {
	opts        ClientOptions
	callTimeout time.Duration
	hbInterval  time.Duration
	recentMax   int

	opMu sync.Mutex // serializes Connect/Close

	mu              sync.Mutex
	transport       Transport
	conn            *Conn
	snap            Snapshot
	connected       bool
	hbCancel        context.CancelFunc
	forwardListener net.Listener
	forwardProxy    *ProxyServer
	forwardCancel   context.CancelFunc
	proxyURL        string

	evMu     sync.Mutex
	eventSeq int64
	recent   []StoredEvent
}

// NewClient returns a Client; call Connect to open the session.
func NewClient(opts ClientOptions) *Client {
	c := &Client{opts: opts, callTimeout: opts.CallTimeout, hbInterval: opts.HeartbeatInterval, recentMax: opts.EventLogSize}
	if c.callTimeout <= 0 {
		c.callTimeout = 120 * time.Second
	}
	if c.hbInterval <= 0 {
		c.hbInterval = 5 * time.Second
	}
	if c.recentMax <= 0 {
		c.recentMax = 2000
	}
	return c
}

func (c *Client) logf(format string, args ...any) {
	if c.opts.Logf != nil {
		c.opts.Logf(fmt.Sprintf(format, args...))
	}
}

// Connect dials SSH, starts `prpd session`, performs hello + state.get and
// starts the heartbeat loop. Calling Connect while already connected returns
// the current snapshot.
func (c *Client) Connect(ctx context.Context) (*Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	c.opMu.Lock()
	defer c.opMu.Unlock()

	c.mu.Lock()
	if c.connected {
		snap := c.snap
		c.mu.Unlock()
		c.evMu.Lock()
		snap.Events = append([]StoredEvent(nil), c.recent...)
		c.evMu.Unlock()
		return &snap, nil
	}
	c.mu.Unlock()

	var (
		transport Transport
		err       error
	)
	if c.opts.Dial != nil {
		transport, err = c.opts.Dial(ctx)
	} else {
		opts := c.opts.SSH
		if opts.Logf == nil {
			opts.Logf = c.opts.Logf
		}
		transport, err = DialSSH(ctx, opts)
	}
	if err != nil {
		return nil, err
	}

	rwc, err := transport.StartSession(ctx, SessionCommand)
	if err != nil {
		_ = transport.Close()
		return nil, err
	}

	c.evMu.Lock()
	c.eventSeq = 0
	c.recent = nil
	c.evMu.Unlock()

	conn := NewConn(rwc)
	conn.SetEventLogSize(c.recentMax)
	conn.SetOnEvent(func(ev Event) {
		c.recordEvent(ev)
		if c.opts.OnEvent != nil {
			c.opts.OnEvent(ev.Event, ev.Data)
		}
	})
	conn.SetHandler("prompt", c.handlePrompt)
	conn.SetHandler("clock.request", c.handleClock)
	conn.SetHandler("packages.request", func(hctx context.Context, req IncomingRequest) (any, *ProtocolError, error) {
		return c.handlePackages(hctx, transport, req)
	})
	var closeOnce sync.Once
	conn.SetOnClosed(func(cerr error) {
		closeOnce.Do(func() { c.onConnClosed(conn, cerr) })
	})
	conn.Start()

	fail := func(stage string, err error) (*Snapshot, error) {
		_ = conn.Close()
		_ = transport.Close()
		return nil, fmt.Errorf("prp: %s: %w", stage, err)
	}

	helloCtx, cancel := context.WithTimeout(ctx, c.callTimeout)
	rawHello, err := conn.Call(helloCtx, "hello", map[string]any{
		"proto":  ProtocolVersion,
		"client": map[string]any{"name": "peacock-gui"},
	})
	cancel()
	if err != nil {
		return fail("hello", err)
	}
	var hello HelloResult
	if err := json.Unmarshal(rawHello, &hello); err != nil {
		return fail("hello decode", err)
	}

	stateCtx, cancelState := context.WithTimeout(ctx, c.callTimeout)
	rawState, err := conn.Call(stateCtx, "state.get", nil)
	cancelState()
	if err != nil {
		return fail("state.get", err)
	}
	var st State
	if err := json.Unmarshal(rawState, &st); err != nil {
		return fail("state decode", err)
	}

	snap := Snapshot{
		Proto:        hello.Proto,
		SessionID:    hello.SessionID,
		Device:       hello.Device,
		Capabilities: hello.Capabilities,
		State:        st,
		ActiveTask:   st.ActiveTask,
		LastResult:   st.LastResult,
	}
	if snap.Device.Codename == "" && snap.Device.Port == "" {
		snap.Device = st.Device
	}
	if snap.Device.Name == "" && st.Device.Name != "" {
		snap.Device.Name = st.Device.Name
	}
	if snap.Device.Port == "" && st.Device.Port != "" {
		snap.Device.Port = st.Device.Port
	}
	if snap.Device.Codename == "" && st.Device.Codename != "" {
		snap.Device.Codename = st.Device.Codename
	}
	if snap.ActiveTask == nil {
		snap.ActiveTask = hello.ActiveTask
	}
	if snap.LastResult == nil {
		snap.LastResult = hello.LastResult
	}

	c.mu.Lock()
	// If the connection dropped while we were handshaking, don't mark
	// ourselves connected to a dead conn.
	select {
	case <-conn.Done():
		c.mu.Unlock()
		_ = transport.Close()
		return nil, fmt.Errorf("prp: connection closed during handshake: %w", conn.Err())
	default:
	}
	hbCtx, hbCancel := context.WithCancel(context.Background())
	c.transport = transport
	c.conn = conn
	c.snap = snap
	c.connected = true
	c.hbCancel = hbCancel
	c.mu.Unlock()

	go c.heartbeatLoop(hbCtx, conn)
	c.startForwarding(transport)
	c.evMu.Lock()
	snap.Events = append([]StoredEvent(nil), c.recent...)
	c.evMu.Unlock()
	c.logf("prp: connected to %s (session %s)", snap.Device.Name, snap.SessionID)
	return &snap, nil
}

// Close ends the control session. OnClosed fires asynchronously through the
// connection teardown path.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.mu.Lock()
	conn := c.conn
	hbCancel := c.hbCancel
	c.hbCancel = nil
	c.mu.Unlock()
	if hbCancel != nil {
		hbCancel()
	}
	c.stopForwarding()
	if conn == nil {
		return nil
	}
	return conn.Close()
}

func (c *Client) onConnClosed(conn *Conn, err error) {
	c.mu.Lock()
	if c.conn != conn {
		c.mu.Unlock()
		return
	}
	hbCancel := c.hbCancel
	transport := c.transport
	c.conn = nil
	c.transport = nil
	c.connected = false
	c.hbCancel = nil
	c.mu.Unlock()

	if hbCancel != nil {
		hbCancel()
	}
	c.stopForwarding()
	if transport != nil {
		_ = transport.Close()
	}
	if c.opts.OnClosed != nil {
		if err == nil {
			err = ErrClosed
		}
		c.opts.OnClosed(err)
	}
}

// Connected reports whether a control session is live.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

// Snapshot returns the last snapshot (zero value before Connect).
func (c *Client) Snapshot() Snapshot {
	c.mu.Lock()
	snap := c.snap
	c.mu.Unlock()
	c.evMu.Lock()
	snap.Events = append([]StoredEvent(nil), c.recent...)
	c.evMu.Unlock()
	return snap
}

// ProxyURL returns the device-loopback proxy endpoint while internet
// forwarding is active, or "" when it is not.
func (c *Client) ProxyURL() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.proxyURL
}

// ForwardingStatus reports the current desktop-to-phone internet forwarding
// state.
func (c *Client) ForwardingStatus() ForwardingStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ForwardingStatus{Active: c.connected && c.proxyURL != "", ProxyURL: c.proxyURL}
}

func (c *Client) startForwarding(transport Transport) {
	if c.opts.DisableForwarding {
		return
	}
	fwd, ok := transport.(Forwarder)
	if !ok {
		return
	}
	proxy, err := StartProxy(c.opts.Logf)
	if err != nil {
		c.logf("prp: internet forwarding unavailable: %v", err)
		return
	}
	type listenResult struct {
		ln  net.Listener
		err error
	}
	ch := make(chan listenResult, 1)
	go func() {
		ln, err := fwd.Listen("tcp", "127.0.0.1:0")
		ch <- listenResult{ln: ln, err: err}
	}()
	var ln net.Listener
	select {
	case r := <-ch:
		if r.err != nil {
			_ = proxy.Close()
			c.logf("prp: reverse port forwarding unavailable: %v", r.err)
			return
		}
		ln = r.ln
	case <-time.After(3 * time.Second):
		_ = proxy.Close()
		c.logf("prp: reverse port forwarding request timed out")
		go func() {
			if r := <-ch; r.ln != nil {
				_ = r.ln.Close()
			}
		}()
		return
	}
	port := listenerPort(ln.Addr())
	if port <= 0 {
		_ = ln.Close()
		_ = proxy.Close()
		c.logf("prp: reverse port forwarding returned an invalid port")
		return
	}
	proxyURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	ctx, cancel := context.WithCancel(context.Background())
	c.mu.Lock()
	if !c.connected {
		c.mu.Unlock()
		cancel()
		_ = ln.Close()
		_ = proxy.Close()
		return
	}
	c.forwardListener = ln
	c.forwardProxy = proxy
	c.forwardCancel = cancel
	c.proxyURL = proxyURL
	c.mu.Unlock()
	go c.forwardLoop(ctx, ln, proxy.Addr())
	c.logf("prp: internet forwarding ready at %s", proxyURL)
}

func listenerPort(addr net.Addr) int {
	if addr == nil {
		return 0
	}
	host, port, err := net.SplitHostPort(addr.String())
	if err != nil || host == "" {
		return 0
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return 0
	}
	return n
}

func (c *Client) forwardLoop(ctx context.Context, ln net.Listener, proxyAddr string) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			c.logf("prp: reverse forwarding stopped: %v", err)
			// The control session may still be live, but the phone can no
			// longer reach the desktop proxy. Clear the stale endpoint so new
			// installs do not claim forwarding is available.
			c.clearForwarding(ln)
			return
		}
		go c.bridgeForwarded(ctx, conn, proxyAddr)
	}
}

func (c *Client) bridgeForwarded(ctx context.Context, conn net.Conn, proxyAddr string) {
	defer conn.Close()
	if ctx.Err() != nil {
		return
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	local, err := dialer.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		c.logf("prp: connect forwarded socket to local proxy: %v", err)
		return
	}
	defer local.Close()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(local, conn)
		closeWrite(local)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(conn, local)
		closeWrite(conn)
		done <- struct{}{}
	}()
	select {
	case <-done:
	case <-ctx.Done():
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (c *Client) stopForwarding() {
	c.clearForwarding(nil)
}

// clearForwarding tears down forwarding state. When only is non-nil the
// teardown is skipped unless that exact listener is still the active one, so a
// late exit from an old forward loop cannot clear a newer session's proxy.
func (c *Client) clearForwarding(only net.Listener) {
	c.mu.Lock()
	if only != nil && c.forwardListener != only {
		c.mu.Unlock()
		return
	}
	ln := c.forwardListener
	proxy := c.forwardProxy
	cancel := c.forwardCancel
	c.forwardListener = nil
	c.forwardProxy = nil
	c.forwardCancel = nil
	c.proxyURL = ""
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if proxy != nil {
		_ = proxy.Close()
	}
}

// RecentEvents returns the desktop-side recent event ring.
func (c *Client) RecentEvents(limit int) []StoredEvent {
	c.evMu.Lock()
	defer c.evMu.Unlock()
	n := len(c.recent)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]StoredEvent, n)
	copy(out, c.recent[len(c.recent)-n:])
	return out
}

func (c *Client) recordEvent(ev Event) {
	c.evMu.Lock()
	c.eventSeq++
	c.recent = append(c.recent, StoredEvent{
		Seq:   c.eventSeq,
		Event: ev.Event,
		Data:  cloneRaw(ev.Data),
		TS:    time.Now().Unix(),
	})
	if len(c.recent) > c.recentMax {
		c.recent = append([]StoredEvent(nil), c.recent[len(c.recent)-c.recentMax:]...)
	}
	c.evMu.Unlock()
}

// Call issues a protocol request. The returned error is a *ProtocolError
// when the daemon replied ok:false.
func (c *Client) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return nil, ErrNotConnected
	}
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline && c.callTimeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, c.callTimeout)
		defer cancel()
	}
	return conn.Call(callCtx, method, params)
}

// CallString is a JSON-string friendly wrapper for Wails bindings.
func (c *Client) CallString(ctx context.Context, method, paramsJSON string) (string, error) {
	var params any
	if paramsJSON != "" {
		params = json.RawMessage(paramsJSON)
	}
	raw, err := c.Call(ctx, method, params)
	if err != nil {
		return "", err
	}
	if len(raw) == 0 {
		return "null", nil
	}
	return string(raw), nil
}

// State fetches a fresh full state snapshot.
func (c *Client) State(ctx context.Context) (*State, error) {
	raw, err := c.Call(ctx, "state.get", nil)
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("prp: decode state: %w", err)
	}
	return &st, nil
}

// TaskLogs returns buffered task log lines since sinceSeq.
func (c *Client) TaskLogs(ctx context.Context, taskID string, sinceSeq int64) (*TaskLogs, error) {
	params := map[string]any{}
	if taskID != "" {
		params["taskId"] = taskID
	}
	if sinceSeq > 0 {
		params["sinceSeq"] = sinceSeq
	}
	raw, err := c.Call(ctx, "task.logs", params)
	if err != nil {
		return nil, err
	}
	var logs TaskLogs
	if err := json.Unmarshal(raw, &logs); err != nil {
		return nil, fmt.Errorf("prp: decode task logs: %w", err)
	}
	return &logs, nil
}

func (c *Client) heartbeatLoop(ctx context.Context, conn *Conn) {
	ticker := time.NewTicker(c.hbInterval)
	defer ticker.Stop()
	unanswered := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-conn.Done():
			return
		case <-ticker.C:
			hbCtx, cancel := context.WithTimeout(ctx, c.hbInterval)
			_, err := conn.Call(hbCtx, "session.heartbeat", map[string]any{})
			cancel()
			if err == nil {
				if unanswered > 0 {
					c.logf("prp: heartbeat recovered after %d unanswered request(s)", unanswered)
				}
				unanswered = 0
				continue
			}
			if ctx.Err() != nil {
				return
			}
			select {
			case <-conn.Done():
				return
			default:
			}
			if errors.Is(err, ErrClosed) || errors.Is(err, context.Canceled) {
				return
			}
			if errors.Is(err, context.DeadlineExceeded) {
				// prpd is single-threaded and can stall inside blocking
				// on-device work (network or NTP checks) while the SSH
				// transport stays up. Keep the control session alive and keep
				// pinging so prpd handles a queued heartbeat when it resumes.
				unanswered++
				if unanswered == 1 {
					c.logf("prp: heartbeat waiting for daemon response; keeping control session open: %v", err)
				}
				continue
			}
			var perr *ProtocolError
			if errors.As(err, &perr) {
				unanswered++
				if unanswered == 1 {
					c.logf("prp: heartbeat rejected by daemon; keeping control session open: %v", err)
				}
				continue
			}
			// A transport write failure means the link itself is gone; close
			// the connection so OnClosed fires and the UI reconnects.
			c.logf("prp: heartbeat write failed, closing control session: %v", err)
			_ = conn.Close()
			return
		}
	}
}

// --- daemon -> desktop request handlers -------------------------------------

func (c *Client) handlePrompt(ctx context.Context, req IncomingRequest) (any, *ProtocolError, error) {
	var pr PromptRequest
	if err := json.Unmarshal(req.Params, &pr); err != nil {
		return nil, &ProtocolError{Code: "bad_params", Message: "invalid prompt params"}, nil
	}
	if pr.PromptID == "" {
		pr.PromptID = req.ID
	}
	if c.opts.OnPrompt == nil {
		return nil, &ProtocolError{Code: "cancelled", Message: "desktop has no prompt handler"}, nil
	}
	ans, err := c.opts.OnPrompt(ctx, pr)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, ErrPromptCancelled) {
			return nil, &ProtocolError{Code: "cancelled", Message: "cancelled by user"}, nil
		}
		msg := err.Error()
		if ans.Error != "" {
			msg = ans.Error
		}
		code := "prompt_failed"
		if ans.Cancelled {
			code = "cancelled"
		}
		return nil, &ProtocolError{Code: code, Message: msg}, nil
	}
	if ans.Cancelled {
		return nil, &ProtocolError{Code: "cancelled", Message: "cancelled by user"}, nil
	}
	if ans.Error != "" {
		return nil, &ProtocolError{Code: "prompt_failed", Message: ans.Error}, nil
	}
	values := ans.Values
	if values == nil {
		values = map[string]any{}
	}
	return map[string]any{"values": values}, nil, nil
}

func (c *Client) emitResource(ev ResourceEvent) {
	if c.opts.OnResource != nil {
		c.opts.OnResource(ev)
	}
}

func (c *Client) handleClock(ctx context.Context, req IncomingRequest) (any, *ProtocolError, error) {
	var cr ClockRequest
	if err := json.Unmarshal(req.Params, &cr); err != nil {
		return nil, &ProtocolError{Code: "bad_params", Message: "invalid clock request"}, nil
	}
	c.emitResource(ResourceEvent{
		Kind:      "clock",
		RequestID: cr.RequestID,
		TaskID:    cr.TaskID,
		Status:    "requested",
		Message:   "Forwarding the computer clock to the device",
	})
	var (
		epoch int64
		err   error
	)
	if c.opts.OnClock != nil {
		epoch, err = c.opts.OnClock(ctx, cr)
	} else {
		epoch = time.Now().Unix()
	}
	if err != nil || epoch <= 0 {
		if err == nil {
			err = errors.New("clock value is invalid")
		}
		c.emitResource(ResourceEvent{
			Kind:      "clock",
			RequestID: cr.RequestID,
			TaskID:    cr.TaskID,
			Status:    "error",
			Message:   err.Error(),
			Error:     err.Error(),
		})
		return nil, &ProtocolError{Code: "clock_failed", Message: err.Error()}, nil
	}
	t := time.Unix(epoch, 0).UTC().Format(time.RFC3339)
	c.emitResource(ResourceEvent{
		Kind:      "clock",
		RequestID: cr.RequestID,
		TaskID:    cr.TaskID,
		Status:    "done",
		Message:   "Sent desktop time " + t,
	})
	return map[string]any{"epoch": epoch}, nil, nil
}

func (c *Client) handlePackages(ctx context.Context, transport Transport, req IncomingRequest) (any, *ProtocolError, error) {
	var pr PackagesRequest
	if err := json.Unmarshal(req.Params, &pr); err != nil {
		return nil, &ProtocolError{Code: "bad_params", Message: "invalid packages request"}, nil
	}
	emit := func(ev ResourceEvent) {
		ev.Kind = "packages"
		if ev.RequestID == "" {
			ev.RequestID = pr.RequestID
		}
		if ev.TaskID == "" {
			ev.TaskID = pr.TaskID
		}
		c.emitResource(ev)
	}
	names := make([]string, 0, len(pr.Packages))
	for _, p := range pr.Packages {
		if p.Version != "" {
			names = append(names, p.Name+"="+p.Version)
		} else {
			names = append(names, p.Name)
		}
	}
	emit(ResourceEvent{
		Status:  "requested",
		Total:   len(pr.Packages),
		Message: fmt.Sprintf("Device requested %d package(s): %v", len(pr.Packages), names),
	})

	handler := c.opts.OnPackages
	var (
		res PackagesResult
		err error
	)
	if handler == nil && c.opts.Packages != nil {
		handler = func(hctx context.Context, req PackagesRequest, progress func(ResourceEvent)) (PackagesResult, error) {
			return c.opts.Packages.ForwardRequest(hctx, transport, req, progress)
		}
	}
	if handler != nil {
		res, err = handler(ctx, pr, emit)
	} else {
		err = errors.New("package forwarding is not configured")
	}
	if err != nil {
		res = PackagesResult{OK: false, Error: err.Error()}
	}
	if !res.OK {
		if res.Error == "" {
			res.Error = "package forwarding failed"
		}
		emit(ResourceEvent{Status: "error", Error: res.Error, Message: res.Error})
		return res, nil, nil
	}
	if res.Path == "" {
		res.Path = pr.DestDir
	}
	emit(ResourceEvent{
		Status:  "done",
		Message: "Uploaded packages to the device",
		Total:   len(pr.Packages),
		Percent: 100,
	})
	return res, nil, nil
}
