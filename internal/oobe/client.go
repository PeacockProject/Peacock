// Package oobe answers the current phone-owned setup page over USB.
package oobe

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"peacock/internal/prp"
)

const Address = "172.16.42.1:4242"
const Banner = "Peacock-OOBE/1\n"

type Field struct {
	Type        string `json:"type"`
	Label       string `json:"label"`
	Value       string `json:"value"`
	Placeholder string `json:"placeholder"`
	Options     string `json:"options"`
	Required    bool   `json:"required"`
}

type Page struct {
	Revision    uint64  `json:"revision"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Action      string  `json:"action"`
	Label       string  `json:"label"`
	Back        bool    `json:"back"`
	Error       string  `json:"error"`
	Internet    bool    `json:"internet"`
	Forwarding  bool    `json:"forwarding"`
	Progress    int     `json:"progress"`
	Fields      []Field `json:"fields"`
}

type frame struct {
	Page    *Page
	Tunnels []string
}

type answer struct {
	Revision uint64
	Action   string
	Values   []string
	Clock    int64
}

type Client struct {
	addr, fingerprint string
	ctx               context.Context
	cancel            context.CancelFunc
	mu                sync.Mutex
	page              *Page
	send              chan answer
}

// Fingerprint opens a discovery connection without sending a PIN or any
// setup data. The user compares the prefix before submitting the PIN.
func Fingerprint(addr string) (string, error) {
	c := &Client{addr: addr, ctx: context.Background()}
	conn, err := c.handshake(true)
	if err != nil {
		return "", err
	}
	conn.Close()
	return strings.ToUpper(c.fingerprint), nil
}

func (c *Client) dial() (net.Conn, error) { return c.handshake(false) }

func (c *Client) handshake(discover bool) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()
	raw, err := new(net.Dialer).DialContext(ctx, "tcp4", c.addr)
	if err != nil {
		return nil, err
	}
	raw.SetDeadline(time.Now().Add(5 * time.Second))
	var prefix [len(Banner)]byte
	if _, err = io.ReadFull(raw, prefix[:]); err != nil || string(prefix[:]) != Banner {
		raw.Close()
		return nil, errors.New("phone did not identify as PeacockOS setup")
	}
	conn := tls.Client(raw, &tls.Config{
		MinVersion: tls.VersionTLS13,
		// The phone generates an ephemeral certificate before it has a clock.
		// Pin the fingerprint shown on its display before sending the PIN.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 1 {
				sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
				prefix := hex.EncodeToString(sum[:6])
				if discover {
					c.fingerprint = prefix
					return nil
				}
				if prefix == c.fingerprint {
					return nil
				}
			}
			return errors.New("phone certificate does not match the setup code")
		},
	})
	if err = conn.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, err
	}
	return conn, nil
}

var pairCode = regexp.MustCompile(`^[0-9a-f]{12}[0-9]{6}$`)

func Connect(addr, code string) (*Client, error) {
	code = strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(code)))
	if !pairCode.MatchString(code) {
		return nil, errors.New("enter the six digits after the dash on your phone")
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{addr: addr, fingerprint: code[:12], ctx: ctx, cancel: cancel, send: make(chan answer, 1)}
	conn, err := c.dial()
	if err != nil {
		cancel()
		return nil, err
	}
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(nil, 128*1024)
	if json.NewEncoder(conn).Encode(map[string]string{"pin": code[12:]}) != nil || !scanner.Scan() {
		conn.Close()
		cancel()
		return nil, errors.New("pairing failed. Check the code and disconnect any other setup session before retrying")
	}
	go c.run(conn, scanner)
	return c, nil
}

func (c *Client) Close() { c.cancel() }

func (c *Client) Page() (*Page, error) {
	if c.ctx.Err() != nil {
		return nil, errors.New("phone disconnected. Pair again to resume setup")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.page, nil
}

func (c *Client) Answer(rev uint64, action string, values []string) error {
	p, err := c.Page()
	if err != nil {
		return err
	}
	if p == nil || p.Revision != rev || action == "" || !(action == p.Action || action == "back" && p.Back || action == "internet" && p.Internet) {
		return errors.New("the phone has changed the current question")
	}
	for _, v := range values {
		if len(v) > 255 || strings.ContainsAny(v, "\r\n\x00") {
			return errors.New("use a single line of at most 255 bytes per answer")
		}
	}
	select {
	case c.send <- answer{rev, action, values, time.Now().Unix()}:
		return nil
	default:
		return errors.New("waiting for the previous reply")
	}
}

func (c *Client) run(conn net.Conn, r *bufio.Scanner) {
	defer c.cancel()
	defer conn.Close()
	context.AfterFunc(c.ctx, func() { conn.Close() })
	enc := json.NewEncoder(conn)
	active := map[string]bool{}
	authorized := false
	for {
		var m frame
		if json.Unmarshal(r.Bytes(), &m) != nil {
			return
		}
		c.mu.Lock()
		c.page = m.Page
		c.mu.Unlock()
		seen := map[string]bool{}
		if authorized && len(m.Tunnels) <= 16 {
			for _, id := range m.Tunnels {
				if len(id) != 32 || seen[id] {
					continue
				}
				seen[id] = true
				if !active[id] {
					go c.tunnel(id)
				}
			}
		}
		active = seen
		var q answer
		select {
		case <-c.ctx.Done():
			return
		case q = <-c.send:
			if q.Action == "internet" {
				authorized = true
			}
		case <-time.After(200 * time.Millisecond):
			q.Action = "poll"
		}
		conn.SetDeadline(time.Now().Add(7 * time.Second))
		if err := enc.Encode(q); err != nil {
			if c.ctx.Err() == nil {
				log.Printf("OOBE control send (%s): %v", q.Action, err)
			}
			return
		}
		if !r.Scan() {
			if c.ctx.Err() == nil {
				log.Printf("OOBE control closed after %s: %v", q.Action, r.Err())
			}
			return
		}
	}
}

func (c *Client) tunnel(id string) {
	conn, err := c.dial()
	if err != nil {
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(c.ctx, func() { conn.Close() })
	defer stop()
	if json.NewEncoder(conn).Encode(map[string]string{"tunnel": id}) != nil {
		return
	}
	conn.SetDeadline(time.Time{})
	prp.ServeInternet(c.ctx, conn)
}
