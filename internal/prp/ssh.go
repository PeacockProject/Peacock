package prp

// ssh.go — SSH transport to the PRP recovery environment's dropbear server.
//
// The recovery gadget network serves SSH on 172.16.42.1:22. Authentication is
// root with a blank password (the PRP convention), with public keys tried too
// when present. Host keys are pinned TOFU per device identity under
// ~/.local/var/peacock/known_hosts/. A changed key is refused with an explicit
// HostKeyChangedError unless the caller confirmed it; the GUI sets
// AcceptHostKeyChange because the ephemeral PRP initramfs regenerates its
// dropbear host key on every recovery boot and refreshes the pin.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	DefaultPRPAddr   = "172.16.42.1:22"
	SessionCommand   = "/usr/bin/prpd session"
	ReceiveCommand   = "/usr/bin/prpd receive-packages "
	knownHostsHeader = "# peacock PRP known host (TOFU)\n"
)

// Transport abstracts the SSH connection so tests can drive the protocol
// without a real dropbear server.
type Transport interface {
	StartSession(ctx context.Context, command string) (io.ReadWriteCloser, error)
	Exec(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer) error
	Close() error
}

// Forwarder is implemented by transports that support reverse TCP forwarding
// (the SSH client's Client.Listen). A returned listener yields connections
// opened from the phone's loopback to the desktop.
type Forwarder interface {
	Listen(network, addr string) (net.Listener, error)
}

// SSHOptions configures DialSSH.
type SSHOptions struct {
	Addr     string
	User     string
	Password string

	// KeyPaths are private keys to offer in addition to the blank password.
	// Empty means try ~/.ssh/id_ed25519, id_ecdsa, id_rsa when present.
	KeyPaths []string

	KnownHostsDir       string
	HostID              string // identity for the known_hosts file; default Addr
	AcceptHostKeyChange bool
	Timeout             time.Duration
	Logf                func(string)

	// Test seams.
	HostKeyCallback ssh.HostKeyCallback
	DialTCP         func(ctx context.Context, network, addr string) (net.Conn, error)
}

// DefaultKnownHostsDir is ~/.local/var/peacock/known_hosts.
func DefaultKnownHostsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "var", "peacock", "known_hosts")
}

// HostKeyChangedError is returned when a known host presents a different key.
type HostKeyChangedError struct {
	Host             string
	KnownFingerprint string
	NewFingerprint   string
}

func (e *HostKeyChangedError) Error() string {
	return fmt.Sprintf("PRP host key changed for %s (known %s, got %s); refusing silently. Confirm the device and retry with host-key confirmation enabled",
		e.Host, e.KnownFingerprint, e.NewFingerprint)
}

// KnownHosts is a directory of pinned host keys, one file per device identity.
type KnownHosts struct {
	Dir           string
	AcceptChanged bool
	Logf          func(string)
}

var unsafeHostChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safeHostName(host string) string {
	name := unsafeHostChars.ReplaceAllString(strings.TrimSpace(host), "_")
	name = strings.Trim(name, "._")
	if name == "" {
		name = "prp"
	}
	if len(name) > 96 {
		name = name[:96]
	}
	return name
}

// Check verifies key against the pinned entry for host, recording it on first
// use (TOFU). A changed key is refused unless AcceptChanged is set.
func (k *KnownHosts) Check(host string, key ssh.PublicKey) error {
	if k == nil || k.Dir == "" {
		return nil
	}
	if key == nil {
		return errors.New("prp: SSH server presented no host key")
	}
	path := filepath.Join(k.Dir, safeHostName(host)+".pub")
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("prp: read known host %s: %w", path, err)
	}
	if err == nil {
		known, perr := parseKnownHostKey(string(raw))
		if perr == nil && known != nil {
			if bytes.Equal(known.Marshal(), key.Marshal()) {
				return nil
			}
			change := &HostKeyChangedError{
				Host:             host,
				KnownFingerprint: ssh.FingerprintSHA256(known),
				NewFingerprint:   ssh.FingerprintSHA256(key),
			}
			if !k.AcceptChanged {
				return change
			}
			if k.Logf != nil {
				k.Logf("prp: trusting changed host key for " + host + " (" + change.NewFingerprint + ")")
			}
		} else if k.Logf != nil {
			k.Logf("prp: ignoring unreadable known_hosts entry " + path)
		}
	}
	if err := os.MkdirAll(k.Dir, 0o700); err != nil {
		return fmt.Errorf("prp: create known_hosts dir: %w", err)
	}
	content := knownHostsHeader + host + "\n" + key.Type() + " " + base64.StdEncoding.EncodeToString(key.Marshal()) + "\n"
	tmp, err := os.CreateTemp(k.Dir, ".known-host-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

func parseKnownHostKey(text string) (ssh.PublicKey, error) {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || !strings.HasPrefix(fields[0], "ssh-") && !strings.HasPrefix(fields[0], "ecdsa-") && !strings.HasPrefix(fields[0], "sk-") {
			continue
		}
		return ssh.ParsePublicKey(mustBase64(fields[1]))
	}
	return nil, errors.New("no key line")
}

func mustBase64(s string) []byte {
	b, _ := base64.StdEncoding.DecodeString(s)
	return b
}

// KnownHostCallback adapts KnownHosts to ssh.HostKeyCallback.
func (k *KnownHosts) Callback(host string) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		return k.Check(host, key)
	}
}

// SSHTransport is a live *ssh.Client implementing Transport.
type SSHTransport struct {
	client    *ssh.Client
	addr      string
	closeOnce sync.Once
}

// DialSSH connects to the PRP recovery SSH server.
func DialSSH(ctx context.Context, opts SSHOptions) (*SSHTransport, error) {
	addr := strings.TrimSpace(opts.Addr)
	if addr == "" {
		addr = DefaultPRPAddr
	}
	user := opts.User
	if user == "" {
		user = "root"
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 6 * time.Second
	}
	hostID := opts.HostID
	if hostID == "" {
		hostID = addr
	}

	hostKeyCallback := opts.HostKeyCallback
	if hostKeyCallback == nil {
		kh := &KnownHosts{
			Dir:           opts.KnownHostsDir,
			AcceptChanged: opts.AcceptHostKeyChange,
			Logf:          opts.Logf,
		}
		if kh.Dir == "" {
			kh.Dir = DefaultKnownHostsDir()
		}
		hostKeyCallback = kh.Callback(hostID)
	}

	var auths []ssh.AuthMethod
	if keys := loadSSHKeys(opts.KeyPaths, opts.Logf); len(keys) > 0 {
		auths = append(auths, ssh.PublicKeys(keys...))
	}
	// The PRP convention is root with a blank password over the USB link.
	auths = append(auths, ssh.Password(opts.Password))

	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            auths,
		HostKeyCallback: hostKeyCallback,
		Timeout:         timeout,
	}

	dialFn := opts.DialTCP
	if dialFn == nil {
		dialer := &net.Dialer{Timeout: timeout}
		dialFn = dialer.DialContext
	}
	netConn, err := dialFn(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("prp: dial %s: %w", addr, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = netConn.SetDeadline(deadline)
	} else {
		_ = netConn.SetDeadline(time.Now().Add(timeout))
	}
	cc, chans, reqs, err := ssh.NewClientConn(netConn, addr, cfg)
	if err != nil {
		netConn.Close()
		return nil, err
	}
	_ = netConn.SetDeadline(time.Time{})
	return &SSHTransport{client: ssh.NewClient(cc, chans, reqs), addr: addr}, nil
}

func loadSSHKeys(paths []string, logf func(string)) []ssh.Signer {
	if len(paths) == 0 {
		if home, err := os.UserHomeDir(); err == nil {
			for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
				p := filepath.Join(home, ".ssh", name)
				if _, err := os.Stat(p); err == nil {
					paths = append(paths, p)
				}
			}
		}
	}
	var keys []ssh.Signer
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		signer, err := ssh.ParsePrivateKey(data)
		if err != nil {
			if logf != nil {
				logf(fmt.Sprintf("prp: skipping SSH key %s: %v", p, err))
			}
			continue
		}
		keys = append(keys, signer)
	}
	return keys
}

// StartSession starts an exec session and returns its stdin/stdout as a
// ReadWriteCloser. stderr is forwarded to the configured logger if set.
func (t *SSHTransport) StartSession(ctx context.Context, command string) (io.ReadWriteCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sess, err := t.client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("prp: new SSH session: %w", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	if err := sess.Start(command); err != nil {
		sess.Close()
		return nil, fmt.Errorf("prp: start %q: %w", command, err)
	}
	sw := &sessionRWC{sess: sess, stdin: stdin, stdout: stdout}
	go func() {
		// Drain stderr so the channel never blocks; keep it out of the
		// protocol stream (prpd writes protocol on stdout only).
		_, _ = io.Copy(io.Discard, stderr)
	}()
	return sw, nil
}

// Exec runs a one-shot exec command with stdin/stdout/stderr plumbing.
func (t *SSHTransport) Exec(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer) error {
	sess, err := t.client.NewSession()
	if err != nil {
		return fmt.Errorf("prp: new SSH session: %w", err)
	}
	defer sess.Close()
	sess.Stdin = stdin
	if stdout != nil {
		sess.Stdout = stdout
	}
	if stderr != nil {
		sess.Stderr = stderr
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.Close()
		case <-done:
		}
	}()
	err = sess.Run(command)
	close(done)
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Listen asks the remote SSH server to open a listening socket and returns a
// listener whose accepted connections are tunnelled over the SSH session.
func (t *SSHTransport) Listen(network, addr string) (net.Listener, error) {
	if t == nil || t.client == nil {
		return nil, ErrNotConnected
	}
	return t.client.Listen(network, addr)
}

// Close closes the underlying SSH connection.
func (t *SSHTransport) Close() error {
	var err error
	t.closeOnce.Do(func() {
		if t.client != nil {
			err = t.client.Close()
		}
	})
	return err
}

// Addr returns the dialed address.
func (t *SSHTransport) Addr() string { return t.addr }

type sessionRWC struct {
	sess   *ssh.Session
	stdin  io.WriteCloser
	stdout io.Reader
	once   sync.Once
}

func (s *sessionRWC) Read(p []byte) (int, error)  { return s.stdout.Read(p) }
func (s *sessionRWC) Write(p []byte) (int, error) { return s.stdin.Write(p) }
func (s *sessionRWC) Close() error {
	s.once.Do(func() {
		_ = s.stdin.Close()
		_ = s.sess.Close()
	})
	return nil
}
