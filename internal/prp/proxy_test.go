package prp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProxyServerHTTPAndConnect(t *testing.T) {
	// Ensure direct upstream dials never recurse into an environment proxy.
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")

	proxy, err := StartProxy(nil)
	if err != nil {
		t.Fatalf("StartProxy: %v", err)
	}
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.URL())
	if err != nil {
		t.Fatalf("parse proxy URL: %v", err)
	}
	if proxyURL.Hostname() != "127.0.0.1" || proxyURL.Port() == "" {
		t.Fatalf("proxy URL = %q, want loopback with port", proxy.URL())
	}

	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "plain-through-proxy")
	}))
	defer plain.Close()
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
	}
	resp, err := client.Get(plain.URL)
	if err != nil {
		t.Fatalf("plain GET through proxy: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "plain-through-proxy" {
		t.Fatalf("plain body = %q", body)
	}

	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "tls-through-connect")
	}))
	defer secure.Close()
	tlsClient := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}
	resp, err = tlsClient.Get(secure.URL)
	if err != nil {
		t.Fatalf("HTTPS GET through CONNECT: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "tls-through-connect" {
		t.Fatalf("tls body = %q", body)
	}

	if err := proxy.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := net.DialTimeout("tcp", proxy.Addr(), 300*time.Millisecond); err == nil {
		t.Fatal("proxy still accepting connections after Close")
	}
}

type forwardTransport struct {
	*fakeTransport
	ln        net.Listener
	listenErr error
	listens   atomic.Int32
}

func (f *forwardTransport) Listen(network, addr string) (net.Listener, error) {
	f.listens.Add(1)
	if f.listenErr != nil {
		return nil, f.listenErr
	}
	return f.ln, nil
}

func TestClientForwardingLifecycleAndTunnel(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")

	_, tr := newFakeDaemon(t)
	// A real loopback listener stands in for dropbear's reverse-forward port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("fake forward listener: %v", err)
	}
	ft := &forwardTransport{fakeTransport: tr, ln: ln}
	client := NewClient(ClientOptions{
		Dial:              func(ctx context.Context) (Transport, error) { return ft, nil },
		HeartbeatInterval: time.Hour,
	})
	snap, err := client.Connect(context.Background())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if snap.SessionID != "s-abcd" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if ft.listens.Load() != 1 {
		t.Fatalf("Listen calls = %d, want 1", ft.listens.Load())
	}
	wantDeviceProxy := "http://" + ln.Addr().String()
	if got := client.ProxyURL(); got != wantDeviceProxy {
		t.Fatalf("ProxyURL = %q, want %q", got, wantDeviceProxy)
	}
	status := client.ForwardingStatus()
	if !status.Active || status.ProxyURL != wantDeviceProxy {
		t.Fatalf("ForwardingStatus = %+v", status)
	}

	// Simulate the phone opening a connection to its forwarded loopback port
	// and sending an HTTP proxy request. It must reach the target via the
	// desktop proxy and the reverse-forward bridge.
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "forwarded-request-ok")
	}))
	defer target.Close()
	targetURL, _ := url.Parse(target.URL)
	phoneConn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial forwarded phone port: %v", err)
	}
	defer phoneConn.Close()
	req := "GET " + target.URL + "/hello HTTP/1.1\r\nHost: " + targetURL.Host +
		"\r\nConnection: close\r\n\r\n"
	if _, err := io.WriteString(phoneConn, req); err != nil {
		t.Fatalf("write forwarded request: %v", err)
	}
	_ = phoneConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	rawResp, err := io.ReadAll(phoneConn)
	if err != nil {
		t.Fatalf("read forwarded response: %v", err)
	}
	if !strings.Contains(string(rawResp), "forwarded-request-ok") {
		t.Fatalf("forwarded response = %q", rawResp)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := client.ProxyURL(); got != "" {
		t.Fatalf("ProxyURL after Close = %q, want empty", got)
	}
	if st := client.ForwardingStatus(); st.Active || st.ProxyURL != "" {
		t.Fatalf("ForwardingStatus after Close = %+v", st)
	}
	if _, err := net.DialTimeout("tcp", ln.Addr().String(), 300*time.Millisecond); err == nil {
		t.Fatal("forward listener still open after Close")
	}
}

func TestClientForwardingClearsStateWhenListenerDies(t *testing.T) {
	_, tr := newFakeDaemon(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("fake forward listener: %v", err)
	}
	ft := &forwardTransport{fakeTransport: tr, ln: ln}
	client := NewClient(ClientOptions{
		Dial:              func(ctx context.Context) (Transport, error) { return ft, nil },
		HeartbeatInterval: time.Hour,
	})
	if _, err := client.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	status := client.ForwardingStatus()
	if !status.Active || status.ProxyURL == "" {
		client.Close()
		t.Fatalf("ForwardingStatus after Connect = %+v, want active", status)
	}
	localURL, err := url.Parse(status.ProxyURL)
	if err != nil {
		client.Close()
		t.Fatalf("parse proxy URL: %v", err)
	}

	// Simulate the reverse-forward channel dying while SSH control stays up.
	_ = ln.Close()
	deadline := time.Now().Add(4 * time.Second)
	for client.ForwardingStatus().Active && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if st := client.ForwardingStatus(); st.Active || st.ProxyURL != "" {
		client.Close()
		t.Fatalf("ForwardingStatus after listener death = %+v, want inactive", st)
	}
	if got := client.ProxyURL(); got != "" {
		client.Close()
		t.Fatalf("ProxyURL after listener death = %q, want empty", got)
	}
	if !client.Connected() {
		client.Close()
		t.Fatal("control session marked disconnected when only forwarding stopped")
	}
	if _, err := net.DialTimeout("tcp", localURL.Host, 300*time.Millisecond); err == nil {
		client.Close()
		t.Fatal("local proxy still accepting connections after forward listener died")
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close after forwarding loss: %v", err)
	}
}

func TestClientForwardingDegradesGracefully(t *testing.T) {
	_, tr := newFakeDaemon(t)
	ft := &forwardTransport{fakeTransport: tr, listenErr: errors.New("forwarding denied")}
	client := NewClient(ClientOptions{
		Dial:              func(ctx context.Context) (Transport, error) { return ft, nil },
		HeartbeatInterval: time.Hour,
	})
	if _, err := client.Connect(context.Background()); err != nil {
		t.Fatalf("Connect must succeed without forwarding: %v", err)
	}
	defer client.Close()
	if ft.listens.Load() != 1 {
		t.Fatalf("Listen calls = %d, want 1", ft.listens.Load())
	}
	if st := client.ForwardingStatus(); st.Active || st.ProxyURL != "" {
		t.Fatalf("ForwardingStatus = %+v, want inactive", st)
	}
}

func TestClientForwardingDisabled(t *testing.T) {
	_, tr := newFakeDaemon(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("fake forward listener: %v", err)
	}
	defer ln.Close()
	ft := &forwardTransport{fakeTransport: tr, ln: ln}
	client := NewClient(ClientOptions{
		Dial:              func(ctx context.Context) (Transport, error) { return ft, nil },
		DisableForwarding: true,
		HeartbeatInterval: time.Hour,
	})
	if _, err := client.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close()
	if ft.listens.Load() != 0 {
		t.Fatalf("Listen calls = %d, want 0 when forwarding disabled", ft.listens.Load())
	}
	if client.ForwardingStatus().Active {
		t.Fatal("forwarding active despite DisableForwarding")
	}
}

func TestSetupProxyRejectsLocalAndNonWeb(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:443", "[::1]:443", "192.168.1.1:80", "169.254.169.254:80", "100.64.0.1:443", "8.8.8.8:22"} {
		a, b := net.Pipe()
		go func() { defer b.Close(); ServeInternet(context.Background(), b) }()
		a.SetDeadline(time.Now().Add(time.Second))
		io.WriteString(a, "CONNECT "+addr+" HTTP/1.1\r\n\r\n")
		data, err := io.ReadAll(a)
		a.Close()
		if err != nil || !strings.Contains(string(data), "502 Bad Gateway") {
			t.Fatalf("%s: %q %v", addr, data, err)
		}
	}
}
