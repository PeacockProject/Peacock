package prp

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"peacock/internal/catalog"
)

// --- fake prpd peer ---------------------------------------------------------

type fakeTransport struct {
	rwc  io.ReadWriteCloser
	exec func(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer) error
}

func (t *fakeTransport) StartSession(ctx context.Context, command string) (io.ReadWriteCloser, error) {
	if command != SessionCommand {
		return nil, fmt.Errorf("unexpected session command %q", command)
	}
	return t.rwc, nil
}

func (t *fakeTransport) Exec(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer) error {
	if t.exec == nil {
		return errors.New("exec not configured")
	}
	return t.exec(ctx, command, stdin, stdout, stderr)
}

func (t *fakeTransport) Close() error { return nil }

type fakeDaemon struct {
	t      *testing.T
	client net.Conn
	server net.Conn

	writeMu sync.Mutex
	readMu  sync.Mutex

	mu       sync.Mutex
	handlers map[string]func(params json.RawMessage) (any, *ProtocolError)
	waiters  map[string]chan Frame
	nextID   atomic.Int64
	closed   chan struct{}
	closeOne sync.Once
}

func newFakeDaemon(t *testing.T) (*fakeDaemon, *fakeTransport) {
	t.Helper()
	client, server := net.Pipe()
	d := &fakeDaemon{
		t:        t,
		client:   client,
		server:   server,
		handlers: make(map[string]func(json.RawMessage) (any, *ProtocolError)),
		waiters:  make(map[string]chan Frame),
		closed:   make(chan struct{}),
	}
	go d.readLoop()
	t.Cleanup(func() {
		client.Close()
		server.Close()
	})
	return d, &fakeTransport{rwc: client}
}

func (d *fakeDaemon) setHandler(method string, fn func(params json.RawMessage) (any, *ProtocolError)) {
	d.mu.Lock()
	d.handlers[method] = fn
	d.mu.Unlock()
}

func (d *fakeDaemon) writeFrame(f Frame) error {
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	_, err = d.server.Write(data)
	return err
}

func (d *fakeDaemon) respond(id string, result any) {
	raw, _ := json.Marshal(result)
	ok := true
	_ = d.writeFrame(Frame{Type: "res", ID: id, OK: &ok, Result: raw})
}

func (d *fakeDaemon) respondError(id, code, msg string) {
	ok := false
	_ = d.writeFrame(Frame{Type: "res", ID: id, OK: &ok, Error: &ProtocolError{Code: code, Message: msg}})
}

func (d *fakeDaemon) sendEvent(name string, data any) {
	raw, _ := json.Marshal(data)
	_ = d.writeFrame(Frame{Type: "evt", Event: name, Data: raw})
}

func (d *fakeDaemon) sendRequest(method string, params any) string {
	id := fmt.Sprintf("d%d", d.nextID.Add(1))
	ch := make(chan Frame, 1)
	d.mu.Lock()
	d.waiters[id] = ch
	d.mu.Unlock()
	raw, _ := json.Marshal(params)
	if err := d.writeFrame(Frame{Type: "req", ID: id, Method: method, Params: raw}); err != nil {
		d.t.Errorf("sendRequest write: %v", err)
	}
	return id
}

func (d *fakeDaemon) awaitResponse(id string, timeout time.Duration) Frame {
	d.t.Helper()
	// The waiter entry stays in the map until the response is consumed so a
	// fast reply that arrives before awaitResponse runs is never dropped into
	// a deleted slot. The channel is buffered, so readLoop never blocks.
	d.mu.Lock()
	ch := d.waiters[id]
	d.mu.Unlock()
	if ch == nil {
		d.t.Fatalf("no waiter for request %s", id)
	}
	select {
	case f := <-ch:
		d.mu.Lock()
		delete(d.waiters, id)
		d.mu.Unlock()
		return f
	case <-time.After(timeout):
		d.t.Fatalf("timed out waiting for response to %s", id)
		return Frame{}
	}
}

func (d *fakeDaemon) readLoop() {
	defer d.closeOne.Do(func() { close(d.closed) })
	dec := json.NewDecoder(d.server)
	for {
		var f Frame
		if err := dec.Decode(&f); err != nil {
			return
		}
		switch f.Type {
		case "req":
			d.handleRequest(f)
		case "res":
			d.mu.Lock()
			ch := d.waiters[f.ID]
			d.mu.Unlock()
			if ch != nil {
				ch <- f
			}
		}
	}
}

func (d *fakeDaemon) handleRequest(f Frame) {
	d.mu.Lock()
	h := d.handlers[f.Method]
	d.mu.Unlock()
	if h == nil {
		switch f.Method {
		case "hello":
			var p struct {
				Proto int `json:"proto"`
			}
			_ = json.Unmarshal(f.Params, &p)
			if p.Proto != ProtocolVersion {
				d.respondError(f.ID, "unsupported_proto", "bad proto")
				return
			}
			d.respond(f.ID, defaultHello())
		case "state.get":
			d.respond(f.ID, defaultState())
		case "targets.list":
			d.respond(f.ID, []map[string]any{{"id": "/dev/mmcblk0p60", "label": "userdata (21.9 GiB)"}})
		case "session.heartbeat":
			d.respond(f.ID, map[string]any{})
		default:
			d.respondError(f.ID, "unsupported_method", "unknown "+f.Method)
		}
		return
	}
	go func() {
		res, perr := h(f.Params)
		if perr != nil {
			d.respondError(f.ID, perr.Code, perr.Message)
			return
		}
		d.respond(f.ID, res)
	}()
}

func defaultHello() map[string]any {
	return map[string]any{
		"proto":     1,
		"sessionId": "s-abcd",
		"device": map[string]any{
			"codename":   "daisy",
			"port":       "xiaomi-daisy",
			"name":       "Xiaomi Mi A2 Lite",
			"prpVersion": "0.5.0",
			"channel":    "edge",
		},
		"capabilities": map[string]any{
			"install": true, "flavors": true, "terminal": true,
			"prompts": true, "packages": true, "clock": true,
		},
		"activeTask": nil,
		"lastResult": nil,
	}
}

func defaultState() map[string]any {
	st := defaultHello()
	return map[string]any{
		"device": st["device"],
		"targets": []map[string]any{
			{"id": "/dev/mmcblk0p60", "label": "userdata (21.9 GiB)"},
		},
		"flavors": map[string]any{
			"flavors": []map[string]any{
				{"name": "arch", "default": true, "status": "default", "configured": true, "oobe": "configured"},
			},
			"current": "arch",
			"default": "arch",
		},
		"network":    map[string]any{"connected": true, "ssid": "lab", "ip": "192.168.1.5"},
		"clock":      map[string]any{"epoch": 1700000000, "valid": true, "ntpEnabled": true},
		"activeTask": nil,
		"lastResult": nil,
	}
}

// --- tests ------------------------------------------------------------------

func TestClientConnectSnapshotHeartbeatAndEvents(t *testing.T) {
	d, tr := newFakeDaemon(t)
	var hbCount atomic.Int32
	d.setHandler("session.heartbeat", func(params json.RawMessage) (any, *ProtocolError) {
		hbCount.Add(1)
		return map[string]any{}, nil
	})

	events := make(chan Event, 8)
	closed := make(chan error, 1)
	client := NewClient(ClientOptions{
		Dial: func(ctx context.Context) (Transport, error) {
			return tr, nil
		},
		HeartbeatInterval: 15 * time.Millisecond,
		OnEvent: func(event string, data json.RawMessage) {
			events <- Event{Event: event, Data: data}
		},
		OnClosed: func(err error) {
			closed <- err
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	snap, err := client.Connect(ctx)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if snap.Proto != 1 || snap.SessionID != "s-abcd" {
		t.Fatalf("snapshot proto/session = %d/%q", snap.Proto, snap.SessionID)
	}
	if snap.Device.Codename != "daisy" || snap.Device.Name != "Xiaomi Mi A2 Lite" {
		t.Fatalf("snapshot device = %+v", snap.Device)
	}
	if !snap.Capabilities.Install || !snap.Capabilities.Packages {
		t.Fatalf("capabilities = %+v", snap.Capabilities)
	}
	if len(snap.State.Targets) != 1 || snap.State.Targets[0].ID != "/dev/mmcblk0p60" {
		t.Fatalf("targets = %+v", snap.State.Targets)
	}
	if snap.State.Flavors.Default != "arch" || len(snap.State.Flavors.Flavors) != 1 {
		t.Fatalf("flavors = %+v", snap.State.Flavors)
	}

	// Idempotent Connect returns the cached snapshot.
	again, err := client.Connect(ctx)
	if err != nil || again.SessionID != "s-abcd" {
		t.Fatalf("second Connect = %+v, %v", again, err)
	}

	// Events flow to the callback and the desktop-side ring.
	d.sendEvent("task.progress", map[string]any{"taskId": "t1", "percent": 42})
	select {
	case ev := <-events:
		if ev.Event != "task.progress" {
			t.Fatalf("event = %+v", ev)
		}
		var data struct {
			TaskID  string `json:"taskId"`
			Percent int    `json:"percent"`
		}
		if err := json.Unmarshal(ev.Data, &data); err != nil || data.Percent != 42 {
			t.Fatalf("event data = %s (%v)", ev.Data, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for event")
	}
	if recent := client.RecentEvents(0); len(recent) != 1 || recent[0].Event != "task.progress" {
		t.Fatalf("recent events = %+v", recent)
	}

	// Heartbeats run while connected.
	deadline := time.Now().Add(2 * time.Second)
	for hbCount.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if hbCount.Load() < 2 {
		t.Fatalf("heartbeat count = %d, want >= 2", hbCount.Load())
	}

	// Typed call works and daemon errors stay typed.
	raw, err := client.Call(ctx, "targets.list", nil)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if len(raw) == 0 {
		t.Fatal("empty Call result")
	}
	_, err = client.Call(ctx, "does.not.exist", nil)
	var perr *ProtocolError
	if !errors.As(err, &perr) || perr.Code != "unsupported_method" {
		t.Fatalf("expected ProtocolError, got %v", err)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case cerr := <-closed:
		if cerr == nil {
			t.Fatal("OnClosed got nil error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnClosed not called")
	}
	if client.Connected() {
		t.Fatal("client still connected after Close")
	}
	if _, err := client.Call(ctx, "targets.list", nil); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Call after close = %v, want ErrNotConnected", err)
	}
}

func TestClientHeartbeatSurvivesDaemonStallAndClosesOnTransportLoss(t *testing.T) {
	d, tr := newFakeDaemon(t)
	var delay atomic.Int64
	delay.Store(int64(150 * time.Millisecond))
	var hbCount atomic.Int32
	d.setHandler("session.heartbeat", func(params json.RawMessage) (any, *ProtocolError) {
		hbCount.Add(1)
		if wait := time.Duration(delay.Load()); wait > 0 {
			time.Sleep(wait)
		}
		return map[string]any{}, nil
	})
	var logMu sync.Mutex
	var logs []string
	closed := make(chan error, 1)
	client := NewClient(ClientOptions{
		Dial:              func(ctx context.Context) (Transport, error) { return tr, nil },
		HeartbeatInterval: 20 * time.Millisecond,
		Logf: func(msg string) {
			logMu.Lock()
			logs = append(logs, msg)
			logMu.Unlock()
		},
		OnClosed: func(err error) { closed <- err },
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	// Let heartbeats miss the old 3-failure threshold (about 60ms here)
	// while the daemon handler is slow to answer.
	time.Sleep(140 * time.Millisecond)
	if !client.Connected() {
		t.Fatal("client closed a live session because heartbeats were unanswered")
	}
	select {
	case err := <-closed:
		t.Fatalf("OnClosed called during daemon stall: %v", err)
	default:
	}
	if hbCount.Load() < 3 {
		t.Fatalf("heartbeat attempts = %d, want >= 3 during stall", hbCount.Load())
	}

	delay.Store(0)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		logMu.Lock()
		recovered := false
		for _, line := range logs {
			if strings.Contains(line, "heartbeat recovered") {
				recovered = true
				break
			}
		}
		logMu.Unlock()
		if recovered {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	if !strings.Contains(joined, "heartbeat recovered") {
		t.Fatalf("heartbeats did not recover after daemon stall; logs=%q", joined)
	}
	if !client.Connected() {
		t.Fatal("client disconnected after heartbeat recovery")
	}

	// Real transport loss still closes the session and fires OnClosed.
	_ = d.server.Close()
	select {
	case err := <-closed:
		if err == nil {
			t.Fatal("OnClosed got nil error after transport loss")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnClosed not called after transport loss")
	}
	if client.Connected() {
		t.Fatal("client still connected after transport loss")
	}
}

func TestClientConnectErrors(t *testing.T) {
	d, tr := newFakeDaemon(t)
	d.setHandler("hello", func(params json.RawMessage) (any, *ProtocolError) {
		return nil, &ProtocolError{Code: "busy", Message: "another desktop session is active"}
	})
	client := NewClient(ClientOptions{
		Dial: func(ctx context.Context) (Transport, error) { return tr, nil },
	})
	_, err := client.Connect(context.Background())
	var perr *ProtocolError
	if !errors.As(err, &perr) || perr.Code != "busy" {
		t.Fatalf("Connect error = %v, want busy ProtocolError", err)
	}
	if client.Connected() {
		t.Fatal("client marked connected after failed hello")
	}
}

func TestClientPromptClockAndPackageForwarding(t *testing.T) {
	d, tr := newFakeDaemon(t)
	var prompts []PromptRequest
	var clockReq ClockRequest
	var resources []ResourceEvent
	var resMu sync.Mutex

	client := NewClient(ClientOptions{
		Dial: func(ctx context.Context) (Transport, error) { return tr, nil },
		OnPrompt: func(ctx context.Context, req PromptRequest) (PromptAnswer, error) {
			prompts = append(prompts, req)
			return PromptAnswer{Values: map[string]any{"flavor": "arch", "disk": "/dev/mmcblk0p60"}}, nil
		},
		OnClock: func(ctx context.Context, req ClockRequest) (int64, error) {
			clockReq = req
			return 1712345678, nil
		},
		OnPackages: func(ctx context.Context, req PackagesRequest, progress func(ResourceEvent)) (PackagesResult, error) {
			progress(ResourceEvent{Status: "downloading", Name: "peacock-base-1.0.feather", Percent: 50})
			return PackagesResult{OK: true, Source: "upload", Path: "/tmp/prpd/pkgs/pkg-t1-2"}, nil
		},
		OnResource: func(ev ResourceEvent) {
			resMu.Lock()
			resources = append(resources, ev)
			resMu.Unlock()
		},
	})
	if _, err := client.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close()

	// prompt request -> {values: {...}}
	id := d.sendRequest("prompt", map[string]any{
		"promptId": "p1",
		"kind":     "choose",
		"title":    "Choose a flavor",
		"message":  "Which flavor?",
		"fields": []map[string]any{
			{"id": "flavor", "type": "select", "label": "Flavor", "required": true,
				"options": []map[string]any{{"value": "arch", "label": "Arch Linux"}}},
		},
	})
	f := d.awaitResponse(id, 2*time.Second)
	if f.OK == nil || !*f.OK {
		t.Fatalf("prompt response not ok: %+v", f)
	}
	var promptRes struct {
		Values map[string]string `json:"values"`
	}
	if err := json.Unmarshal(f.Result, &promptRes); err != nil {
		t.Fatalf("prompt result decode: %v (%s)", err, f.Result)
	}
	if promptRes.Values["flavor"] != "arch" {
		t.Fatalf("prompt values = %+v", promptRes.Values)
	}
	if len(prompts) != 1 || prompts[0].PromptID != "p1" || len(prompts[0].Fields) != 1 {
		t.Fatalf("prompts = %+v", prompts)
	}

	// cancelled prompt -> error code cancelled
	d2, tr2 := newFakeDaemon(t)
	client2 := NewClient(ClientOptions{
		Dial: func(ctx context.Context) (Transport, error) { return tr2, nil },
		OnPrompt: func(ctx context.Context, req PromptRequest) (PromptAnswer, error) {
			return PromptAnswer{Cancelled: true}, nil
		},
	})
	if _, err := client2.Connect(context.Background()); err != nil {
		t.Fatalf("Connect2: %v", err)
	}
	id2 := d2.sendRequest("prompt", map[string]any{"promptId": "p2", "fields": []any{}})
	f2 := d2.awaitResponse(id2, 2*time.Second)
	if f2.OK == nil || *f2.OK || f2.Error == nil || f2.Error.Code != "cancelled" {
		t.Fatalf("cancelled prompt response = %+v", f2)
	}
	client2.Close()

	// clock.request -> {epoch}
	cid := d.sendRequest("clock.request", map[string]any{
		"requestId": "cr1", "taskId": "t1", "currentEpoch": 100, "reason": "installer requested clock sync",
	})
	cf := d.awaitResponse(cid, 2*time.Second)
	if cf.OK == nil || !*cf.OK {
		t.Fatalf("clock response not ok: %+v", cf)
	}
	var clockRes struct {
		Epoch int64 `json:"epoch"`
	}
	if err := json.Unmarshal(cf.Result, &clockRes); err != nil || clockRes.Epoch != 1712345678 {
		t.Fatalf("clock result = %s (%v)", cf.Result, err)
	}
	if clockReq.RequestID != "cr1" || clockReq.TaskID != "t1" {
		t.Fatalf("clock request = %+v", clockReq)
	}

	// packages.request -> {ok, source, path}
	pid := d.sendRequest("packages.request", map[string]any{
		"requestId": "pkg-t1-2", "taskId": "t1",
		"packages": []map[string]any{{"name": "peacock-base", "version": "1.0"}},
		"arch":     "aarch64", "repoUrl": "https://example.invalid/edge/aarch64",
		"destDir": "/tmp/prpd/pkgs/pkg-t1-2",
	})
	pf := d.awaitResponse(pid, 2*time.Second)
	if pf.OK == nil || !*pf.OK {
		t.Fatalf("packages response not ok: %+v", pf)
	}
	var pkgRes PackagesResult
	if err := json.Unmarshal(pf.Result, &pkgRes); err != nil {
		t.Fatalf("packages result decode: %v", err)
	}
	if !pkgRes.OK || pkgRes.Source != "upload" || pkgRes.Path != "/tmp/prpd/pkgs/pkg-t1-2" {
		t.Fatalf("packages result = %+v", pkgRes)
	}

	resMu.Lock()
	gotResources := append([]ResourceEvent(nil), resources...)
	resMu.Unlock()
	var sawClock, sawPkgDone bool
	for _, ev := range gotResources {
		if ev.Kind == "clock" && ev.Status == "done" {
			sawClock = true
		}
		if ev.Kind == "packages" && ev.Status == "downloading" && ev.Name == "peacock-base-1.0.feather" {
			sawPkgDone = true
		}
	}
	if !sawClock || !sawPkgDone {
		t.Fatalf("resource events = %+v", gotResources)
	}
}

// --- signed package forwarding ---------------------------------------------

type testFeatherKey struct {
	priv ed25519.PrivateKey
	pub  *catalog.PublicKey
}

func newTestFeatherKey(t *testing.T, label string) *testFeatherKey {
	t.Helper()
	seed := sha256.Sum256([]byte("prp-package-test-seed:" + label))
	priv := ed25519.NewKeyFromSeed(seed[:])
	pub := priv.Public().(ed25519.PublicKey)
	var keyID [8]byte
	copy(keyID[:], seed[:8])
	raw := make([]byte, 0, 42)
	var alg [2]byte
	binary.LittleEndian.PutUint16(alg[:], 0x4564)
	raw = append(raw, alg[:]...)
	raw = append(raw, keyID[:]...)
	raw = append(raw, pub...)
	text := "untrusted comment: test pubkey\n" + base64.StdEncoding.EncodeToString(raw) + "\n"
	pk, err := catalog.ParsePublicKey(text)
	if err != nil {
		t.Fatalf("ParsePublicKey: %v", err)
	}
	return &testFeatherKey{priv: priv, pub: pk}
}

func (k *testFeatherKey) sign(data []byte, comment string) string {
	sig := ed25519.Sign(k.priv, data)
	global := ed25519.Sign(k.priv, append(append([]byte{}, sig...), []byte(comment)...))
	raw := make([]byte, 0, 74)
	var alg [2]byte
	binary.LittleEndian.PutUint16(alg[:], 0x4564)
	raw = append(raw, alg[:]...)
	raw = append(raw, k.pub.KeyID[:]...)
	raw = append(raw, sig...)
	return "untrusted comment: test sig\n" +
		base64.StdEncoding.EncodeToString(raw) + "\n" +
		"trusted comment: " + comment + "\n" +
		base64.StdEncoding.EncodeToString(global) + "\n"
}

type testPkgSpec struct {
	name, version, arch string
	depends, provides   []string
	archive             string
	content             []byte
}

func buildTestRepo(t *testing.T, key *testFeatherKey, specs []testPkgSpec) (repoDir string, indexTOML []byte) {
	t.Helper()
	repoDir = t.TempDir()
	type tomlEntry struct {
		Name, Version, Arch, Archive, SHA256 string
		Size                                 int64
		Depends, Provides                    []string
	}
	entries := make([]tomlEntry, 0, len(specs))
	for _, s := range specs {
		archive := s.archive
		if archive == "" {
			archive = fmt.Sprintf("%s-%s.feather", s.name, s.version)
		}
		content := s.content
		if content == nil {
			content = []byte("feather:" + s.name + "-" + s.version)
		}
		if err := os.WriteFile(filepath.Join(repoDir, archive), content, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, archive+".sig"), []byte(key.sign(content, "test archive "+archive)), 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(content)
		entries = append(entries, tomlEntry{
			Name: s.name, Version: s.version, Arch: s.arch, Archive: archive,
			SHA256: hex.EncodeToString(sum[:]), Size: int64(len(content)),
			Depends: s.depends, Provides: s.provides,
		})
	}
	var buf bytes.Buffer
	for _, e := range entries {
		fmt.Fprintf(&buf, "[[package]]\nname = %q\nversion = %q\narchive = %q\nsha256 = %q\nsize = %d\n", e.Name, e.Version, e.Archive, e.SHA256, e.Size)
		if e.Arch != "" {
			fmt.Fprintf(&buf, "arch = %q\n", e.Arch)
		}
		if len(e.Depends) > 0 {
			fmt.Fprintf(&buf, "depends = [")
			for i, d := range e.Depends {
				if i > 0 {
					buf.WriteString(", ")
				}
				fmt.Fprintf(&buf, "%q", d)
			}
			buf.WriteString("]\n")
		}
		if len(e.Provides) > 0 {
			fmt.Fprintf(&buf, "provides = [")
			for i, d := range e.Provides {
				if i > 0 {
					buf.WriteString(", ")
				}
				fmt.Fprintf(&buf, "%q", d)
			}
			buf.WriteString("]\n")
		}
		buf.WriteString("\n")
	}
	indexTOML = buf.Bytes()
	if err := os.WriteFile(filepath.Join(repoDir, "index.toml"), indexTOML, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "index.toml.sig"), []byte(key.sign(indexTOML, "test index")), 0o644); err != nil {
		t.Fatal(err)
	}
	return repoDir, indexTOML
}

func startRepoServer(t *testing.T, repoDir, channel, arch string) *httptest.Server {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, channel, arch)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(repoDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(root)))
	t.Cleanup(srv.Close)
	return srv
}

func TestPackageFetcherResolvesVerifiesAndUploads(t *testing.T) {
	key := newTestFeatherKey(t, "main")
	repoDir, _ := buildTestRepo(t, key, []testPkgSpec{
		{name: "peacock-base", version: "1.0.0", arch: "aarch64", depends: []string{"device-daisy", "helper>=2"}},
		{name: "device-daisy", version: "1.0.0", arch: "aarch64", depends: []string{"linux-daisy"}},
		{name: "linux-daisy", version: "6.6.0", arch: "aarch64"},
		{name: "helper", version: "1.0.0", arch: "aarch64"},
		{name: "helper", version: "2.0.0", arch: "aarch64"},
		{name: "armv7-only", version: "1.0.0", arch: "armv7"},
	})
	srv := startRepoServer(t, repoDir, "edge", "aarch64")

	var execCmd string
	var tarEntries map[string][]byte
	var order []string
	tr := &fakeTransport{exec: func(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer) error {
		execCmd = command
		tarEntries = make(map[string][]byte)
		trd := tar.NewReader(stdin)
		for {
			hdr, err := trd.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			data, err := io.ReadAll(trd)
			if err != nil {
				return err
			}
			tarEntries[hdr.Name] = data
		}
		if orderData, ok := tarEntries["order.txt"]; ok {
			order = strings.Split(strings.TrimSpace(string(orderData)), "\n")
		}
		fmt.Fprintln(stdout, "/tmp/prpd/pkgs/pkg-t1-1")
		return nil
	}}

	var events []ResourceEvent
	fetcher := &PackageFetcher{
		Key:      key.pub,
		CacheDir: t.TempDir(),
	}
	res, err := fetcher.ForwardRequest(context.Background(), tr, PackagesRequest{
		RequestID: "pkg-t1-1",
		TaskID:    "t1",
		Packages:  []PackageRequestItem{{Name: "peacock-base"}},
		Arch:      "aarch64",
		RepoURL:   srv.URL + "/edge/aarch64",
		DestDir:   "/tmp/prpd/pkgs/pkg-t1-1",
	}, func(ev ResourceEvent) { events = append(events, ev) })
	if err != nil {
		t.Fatalf("ForwardRequest: %v", err)
	}
	if !res.OK || res.Source != "upload" || res.Path != "/tmp/prpd/pkgs/pkg-t1-1" {
		t.Fatalf("result = %+v", res)
	}
	if execCmd != ReceiveCommand+"pkg-t1-1" {
		t.Fatalf("exec command = %q", execCmd)
	}
	wantOrder := []string{
		"linux-daisy-6.6.0.feather",
		"device-daisy-1.0.0.feather",
		"helper-2.0.0.feather",
		"peacock-base-1.0.0.feather",
	}
	if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("order.txt = %v, want %v", order, wantOrder)
	}
	for _, name := range wantOrder {
		if _, ok := tarEntries[name]; !ok {
			t.Fatalf("tar missing %s (entries: %v)", name, keysOf(tarEntries))
		}
		if _, ok := tarEntries[name+".sig"]; !ok {
			t.Fatalf("tar missing %s.sig", name)
		}
	}
	if _, ok := tarEntries["helper-1.0.0.feather"]; ok {
		t.Fatal("tar included old helper version")
	}
	if _, ok := tarEntries["armv7-only-1.0.0.feather"]; ok {
		t.Fatal("tar included wrong-arch package")
	}

	statuses := map[string]bool{}
	for _, ev := range events {
		statuses[ev.Status] = true
	}
	for _, want := range []string{"resolving", "downloading", "uploading"} {
		if !statuses[want] {
			t.Fatalf("missing resource status %q in %+v", want, events)
		}
	}

	// Offline retry: index + archives come from the verified cache.
	srv.Close()
	var offlinePath string
	tr.exec = func(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer) error {
		trd := tar.NewReader(stdin)
		for {
			hdr, err := trd.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			data, _ := io.ReadAll(trd)
			if strings.HasSuffix(hdr.Name, ".feather") {
				offlinePath = string(data)
			}
		}
		fmt.Fprintln(stdout, "/tmp/prpd/pkgs/pkg-t1-2")
		return nil
	}
	res2, err := fetcher.ForwardRequest(context.Background(), tr, PackagesRequest{
		RequestID: "pkg-t1-2",
		Packages:  []PackageRequestItem{{Name: "peacock-base"}},
		Arch:      "aarch64",
		RepoURL:   srv.URL + "/edge/aarch64",
	}, nil)
	if err != nil || !res2.OK || res2.Path != "/tmp/prpd/pkgs/pkg-t1-2" {
		t.Fatalf("offline ForwardRequest = %+v, %v", res2, err)
	}
	if offlinePath == "" {
		t.Fatal("offline upload did not include an archive")
	}
}

func TestPackageFetcherRejectsTamperedArchiveAndBadIndex(t *testing.T) {
	key := newTestFeatherKey(t, "main")

	// Valid signed index, then tamper the archive bytes served on the server.
	repoDir, _ := buildTestRepo(t, key, []testPkgSpec{
		{name: "peacock-base", version: "1.0.0", arch: "aarch64"},
	})
	root := t.TempDir()
	dir := filepath.Join(root, "edge", "aarch64")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(repoDir)
	for _, e := range entries {
		data, _ := os.ReadFile(filepath.Join(repoDir, e.Name()))
		if e.Name() == "peacock-base-1.0.0.feather" {
			data = []byte("tampered archive bytes")
		}
		_ = os.WriteFile(filepath.Join(dir, e.Name()), data, 0o644)
	}
	badSrv := httptest.NewServer(http.FileServer(http.Dir(root)))
	defer badSrv.Close()

	tr := &fakeTransport{exec: func(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer) error {
		data, _ := io.ReadAll(stdin)
		t.Fatalf("upload should not run for a tampered archive (cmd=%s bytes=%d)", command, len(data))
		return nil
	}}
	fetcher := &PackageFetcher{Key: key.pub, CacheDir: t.TempDir()}
	res, err := fetcher.ForwardRequest(context.Background(), tr, PackagesRequest{
		RequestID: "pkg-bad",
		Packages:  []PackageRequestItem{{Name: "peacock-base"}},
		Arch:      "aarch64",
		RepoURL:   badSrv.URL + "/edge/aarch64",
	}, nil)
	if err == nil || res.OK {
		t.Fatalf("tampered archive accepted: %+v, %v", res, err)
	}

	// Index signed by a different key must fail closed.
	otherKey := newTestFeatherKey(t, "other")
	otherDir, _ := buildTestRepo(t, otherKey, []testPkgSpec{
		{name: "peacock-base", version: "1.0.0", arch: "aarch64"},
	})
	otherSrv := startRepoServer(t, otherDir, "edge", "aarch64")
	fetcher2 := &PackageFetcher{Key: key.pub, CacheDir: t.TempDir()}
	res2, err2 := fetcher2.ForwardRequest(context.Background(), tr, PackagesRequest{
		RequestID: "pkg-bad2",
		Packages:  []PackageRequestItem{{Name: "peacock-base"}},
		Arch:      "aarch64",
		RepoURL:   otherSrv.URL + "/edge/aarch64",
	}, nil)
	if err2 == nil || res2.OK {
		t.Fatalf("badly signed index accepted: %+v, %v", res2, err2)
	}
}

func keysOf(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestConnectedClientWithPackageFetcher(t *testing.T) {
	key := newTestFeatherKey(t, "main")
	repoDir, _ := buildTestRepo(t, key, []testPkgSpec{
		{name: "peacock-base", version: "1.0.0", arch: "aarch64"},
	})
	srv := startRepoServer(t, repoDir, "edge", "aarch64")

	d, tr := newFakeDaemon(t)
	tr.exec = func(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer) error {
		if _, err := io.Copy(io.Discard, stdin); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "/tmp/prpd/pkgs/pkg-t9-1")
		return nil
	}
	client := NewClient(ClientOptions{
		Dial:       func(ctx context.Context) (Transport, error) { return tr, nil },
		Packages:   &PackageFetcher{Key: key.pub, CacheDir: t.TempDir()},
		OnResource: func(ev ResourceEvent) {},
	})
	if _, err := client.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close()
	id := d.sendRequest("packages.request", map[string]any{
		"requestId": "pkg-t9-1", "taskId": "t9",
		"packages": []map[string]any{{"name": "peacock-base"}},
		"arch":     "aarch64", "repoUrl": srv.URL + "/edge/aarch64",
		"destDir": "/tmp/prpd/pkgs/pkg-t9-1",
	})
	f := d.awaitResponse(id, 5*time.Second)
	if f.OK == nil || !*f.OK {
		t.Fatalf("packages.request response = %+v", f)
	}
	var res PackagesResult
	if err := json.Unmarshal(f.Result, &res); err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Source != "upload" || res.Path != "/tmp/prpd/pkgs/pkg-t9-1" {
		t.Fatalf("packages result = %+v", res)
	}
}

// --- SSH known hosts --------------------------------------------------------

func TestKnownHostsTOFU(t *testing.T) {
	seed := sha256.Sum256([]byte("host-key-1"))
	key1, err := ssh.NewPublicKey(ed25519.NewKeyFromSeed(seed[:]).Public())
	if err != nil {
		t.Fatal(err)
	}
	seed2 := sha256.Sum256([]byte("host-key-2"))
	key2, err := ssh.NewPublicKey(ed25519.NewKeyFromSeed(seed2[:]).Public())
	if err != nil {
		t.Fatal(err)
	}
	kh := &KnownHosts{Dir: t.TempDir()}
	if err := kh.Check("172.16.42.1:22", key1); err != nil {
		t.Fatalf("first Check: %v", err)
	}
	if err := kh.Check("172.16.42.1:22", key1); err != nil {
		t.Fatalf("second Check same key: %v", err)
	}
	err = kh.Check("172.16.42.1:22", key2)
	var changed *HostKeyChangedError
	if !errors.As(err, &changed) {
		t.Fatalf("changed key error = %v", err)
	}
	if changed.NewFingerprint != ssh.FingerprintSHA256(key2) {
		t.Fatalf("fingerprints = %+v", changed)
	}
	// A refused change must leave the existing pin untouched.
	pinPath := filepath.Join(kh.Dir, safeHostName("172.16.42.1:22")+".pub")
	if raw, err := os.ReadFile(pinPath); err != nil {
		t.Fatalf("read pin after refusal: %v", err)
	} else if got, perr := parseKnownHostKey(string(raw)); perr != nil || !bytes.Equal(got.Marshal(), key1.Marshal()) {
		t.Fatalf("pin changed despite refusal: %v", perr)
	}
	kh.AcceptChanged = true
	if err := kh.Check("172.16.42.1:22", key2); err != nil {
		t.Fatalf("accepted changed key: %v", err)
	}
	if raw, err := os.ReadFile(pinPath); err != nil {
		t.Fatalf("read refreshed pin: %v", err)
	} else if got, perr := parseKnownHostKey(string(raw)); perr != nil || !bytes.Equal(got.Marshal(), key2.Marshal()) {
		t.Fatalf("pin not refreshed after accepted change: %v", perr)
	}
	kh.AcceptChanged = false
	if err := kh.Check("172.16.42.1:22", key2); err != nil {
		t.Fatalf("refreshed pin rejected: %v", err)
	}
}

func TestCompareFeatherVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"2.0.0", "1.9.9", 1},
		{"1.10", "1.9", 1},
		{"1.0", "1.0.1", -1},
	}
	for _, c := range cases {
		got := compareFeatherVersions(c.a, c.b)
		if (got < 0 && c.want >= 0) || (got > 0 && c.want <= 0) || (got == 0 && c.want != 0) {
			t.Errorf("compareFeatherVersions(%q,%q) = %d, want sign %d", c.a, c.b, got, c.want)
		}
	}
}

func TestPackageFetcherDefaultKeyFallback(t *testing.T) {
	t.Setenv("PEACOCK_GENMIRROR_PUBKEY", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PEACOCK_PORTS_DIR", t.TempDir())

	f := &PackageFetcher{CacheDir: t.TempDir()}
	key, err := f.publicKey()
	if err != nil {
		t.Fatalf("publicKey: %v", err)
	}
	if got, want := key.Fingerprint(), "AB68740F45487FFA"; got != want {
		t.Fatalf("fingerprint = %s, want %s", got, want)
	}
}
