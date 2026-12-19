package prp

// proxy.go: loopback HTTP proxy for forwarding desktop internet to the phone.
//
// The desktop starts this proxy on 127.0.0.1:0 and exposes it to prpd over an
// SSH reverse port forward. It supports both CONNECT tunnels (HTTPS) and plain
// HTTP proxy requests (absolute-form URLs). Upstream connections are made
// directly with net.Dial, deliberately ignoring any desktop proxy environment
// so forwarding can never loop back into itself.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const maxProxyHeaderBytes = 64 * 1024

var (
	errProxyHeadTooLarge = errors.New("proxy request headers too large")
	errProxyHeadMissing  = errors.New("proxy request has no request line")
)

// ProxyServer is a local HTTP proxy listening on desktop loopback.
type ProxyServer struct {
	ln     net.Listener
	url    string
	dial   func(network, addr string) (net.Conn, error)
	logf   func(string)
	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
	done   chan struct{}
	once   sync.Once
}

// StartProxy starts a proxy on 127.0.0.1 with an ephemeral port. Close it when
// the control session ends.
func StartProxy(logf func(string)) (*ProxyServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("prp: start local proxy: %w", err)
	}
	p := &ProxyServer{
		ln:    ln,
		url:   "http://" + ln.Addr().String(),
		logf:  logf,
		conns: make(map[net.Conn]struct{}),
		done:  make(chan struct{}),
	}
	go p.serve()
	return p, nil
}

// URL returns the local proxy endpoint (http://127.0.0.1:port).
func (p *ProxyServer) URL() string {
	if p == nil {
		return ""
	}
	return p.url
}

// Addr returns the local proxy's host:port for direct dialing.
func (p *ProxyServer) Addr() string {
	if p == nil || p.ln == nil {
		return ""
	}
	return p.ln.Addr().String()
}

// Close stops the listener and closes active proxy connections.
func (p *ProxyServer) Close() error {
	if p == nil {
		return nil
	}
	var err error
	p.once.Do(func() {
		p.mu.Lock()
		p.closed = true
		conns := make([]net.Conn, 0, len(p.conns))
		for c := range p.conns {
			conns = append(conns, c)
		}
		p.mu.Unlock()
		err = p.ln.Close()
		for _, c := range conns {
			_ = c.Close()
		}
		<-p.done
	})
	return err
}

func (p *ProxyServer) logfMsg(format string, args ...any) {
	if p.logf != nil {
		p.logf(fmt.Sprintf(format, args...))
	}
}

func (p *ProxyServer) serve() {
	defer close(p.done)
	for {
		conn, err := p.ln.Accept()
		if err != nil {
			p.mu.Lock()
			closed := p.closed
			p.mu.Unlock()
			if closed || errors.Is(err, net.ErrClosed) {
				return
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			p.logfMsg("prp: local proxy accept: %v", err)
			return
		}
		if !p.track(conn) {
			_ = conn.Close()
			continue
		}
		go func(c net.Conn) {
			defer p.untrack(c)
			p.handle(c)
		}(conn)
	}
}

func (p *ProxyServer) track(c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.conns[c] = struct{}{}
	return true
}

func (p *ProxyServer) untrack(c net.Conn) {
	p.mu.Lock()
	delete(p.conns, c)
	p.mu.Unlock()
	_ = c.Close()
}

func (p *ProxyServer) dialUpstream(network, addr string) (net.Conn, error) {
	if p.dial != nil {
		return p.dial(network, addr)
	}
	d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	return d.Dial(network, addr)
}

func (p *ProxyServer) handle(client net.Conn) {
	_ = client.SetReadDeadline(time.Now().Add(30 * time.Second))
	br := bufio.NewReaderSize(client, 16*1024)
	lines, err := readProxyHead(br)
	if err != nil {
		writeProxyError(client, http.StatusBadRequest, "Bad Request")
		return
	}
	fields := strings.Fields(lines[0])
	if len(fields) != 3 || !strings.HasPrefix(fields[2], "HTTP/") {
		writeProxyError(client, http.StatusBadRequest, "Bad Request")
		return
	}
	method, target, proto := fields[0], fields[1], fields[2]
	headers := lines[1:]

	if method == "CONNECT" {
		p.handleConnect(client, br, target)
		return
	}
	p.handleHTTP(client, br, method, target, proto, headers)
}

func (p *ProxyServer) handleConnect(client net.Conn, br *bufio.Reader, target string) {
	host, port, err := net.SplitHostPort(target)
	if err != nil || host == "" || port == "" {
		writeProxyError(client, http.StatusBadRequest, "Bad CONNECT target")
		return
	}
	upstream, err := p.dialUpstream("tcp", net.JoinHostPort(host, port))
	if err != nil {
		writeProxyError(client, http.StatusBadGateway, "Bad Gateway")
		return
	}
	defer upstream.Close()
	_ = client.SetReadDeadline(time.Time{})
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	tunnel(client, br, upstream)
}

func (p *ProxyServer) handleHTTP(client net.Conn, br *bufio.Reader, method, target, proto string, headers []string) {
	u, err := url.Parse(target)
	if err != nil {
		writeProxyError(client, http.StatusBadRequest, "Bad URL")
		return
	}
	if u.Scheme == "" {
		host := headerValue(headers, "Host")
		if host == "" {
			writeProxyError(client, http.StatusBadRequest, "Missing Host header")
			return
		}
		u, err = url.Parse("http://" + host + target)
		if err != nil {
			writeProxyError(client, http.StatusBadRequest, "Bad URL")
			return
		}
	}
	if !strings.EqualFold(u.Scheme, "http") {
		writeProxyError(client, http.StatusBadRequest, "Only http:// URLs and CONNECT are supported")
		return
	}
	if u.Hostname() == "" {
		writeProxyError(client, http.StatusBadRequest, "Missing host")
		return
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	upstream, err := p.dialUpstream("tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		writeProxyError(client, http.StatusBadGateway, "Bad Gateway")
		return
	}
	defer upstream.Close()

	var reqHead strings.Builder
	reqHead.WriteString(method)
	reqHead.WriteByte(' ')
	reqHead.WriteString(u.RequestURI())
	reqHead.WriteByte(' ')
	reqHead.WriteString(proto)
	reqHead.WriteString("\r\n")
	for _, line := range headers {
		name := line
		if i := strings.IndexByte(line, ':'); i >= 0 {
			name = strings.TrimSpace(line[:i])
		}
		switch strings.ToLower(name) {
		case "proxy-connection", "proxy-authorization":
			continue
		}
		reqHead.WriteString(line)
		reqHead.WriteString("\r\n")
	}
	reqHead.WriteString("\r\n")
	if _, err := io.WriteString(upstream, reqHead.String()); err != nil {
		writeProxyError(client, http.StatusBadGateway, "Bad Gateway")
		return
	}
	_ = client.SetReadDeadline(time.Time{})
	tunnel(client, br, upstream)
}

func readProxyHead(br *bufio.Reader) ([]string, error) {
	var lines []string
	total := 0
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && len(lines) == 0 {
				return nil, errProxyHeadMissing
			}
			return nil, err
		}
		total += len(line)
		if total > maxProxyHeaderBytes {
			return nil, errProxyHeadTooLarge
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			if len(lines) == 0 {
				continue
			}
			return lines, nil
		}
		lines = append(lines, trimmed)
		if len(lines) > 256 {
			return nil, errProxyHeadTooLarge
		}
	}
}

func headerValue(lines []string, name string) string {
	for _, line := range lines {
		i := strings.IndexByte(line, ':')
		if i < 0 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(line[:i]), name) {
			return strings.TrimSpace(line[i+1:])
		}
	}
	return ""
}

func writeProxyError(w io.Writer, status int, msg string) {
	body := msg + "\n"
	_, _ = fmt.Fprintf(w, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		status, http.StatusText(status), len(body), body)
}

func tunnel(client net.Conn, clientReader io.Reader, upstream net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, clientReader)
		closeWrite(upstream)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, upstream)
		closeWrite(client)
		done <- struct{}{}
	}()
	<-done
	<-done
}

type closeWriter interface {
	CloseWrite() error
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(closeWriter); ok {
		_ = cw.CloseWrite()
	}
}

// ServeInternet reuses the PRP proxy parser on one authenticated OOBE stream.
// Resolve once and dial the checked IP so a phone cannot use setup to reach
// desktop loopback, private networks or arbitrary non-web ports.
func ServeInternet(ctx context.Context, stream net.Conn) {
	p := ProxyServer{dial: func(network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || (port != "443" && port != "80") {
			return nil, errors.New("expected a web port")
		}
		timeout, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		ips, err := net.DefaultResolver.LookupNetIP(timeout, "ip", host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			ip = ip.Unmap()
			if !ip.IsGlobalUnicast() || ip.IsPrivate() || sharedNetwork.Contains(ip) {
				continue
			}
			upstream, err := new(net.Dialer).DialContext(timeout, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return &sessionConn{Conn: upstream, stop: context.AfterFunc(ctx, func() { upstream.Close() })}, nil
			}
		}
		return nil, errors.New("no reachable public address")
	}}
	p.handle(stream)
}

var sharedNetwork = netip.MustParsePrefix("100.64.0.0/10")

type sessionConn struct {
	net.Conn
	stop func() bool
}

func (c *sessionConn) Close() error      { c.stop(); return c.Conn.Close() }
func (c *sessionConn) CloseWrite() error { closeWrite(c.Conn); return nil }
