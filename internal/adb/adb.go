package adb

// adb.go — thin wrapper around the adb CLI.
//
// The binary normally runs from the host PATH; if the host has no adb, callers
// can point the client at the Alpine flash chroot's /usr/bin/adb via
// NewChroot. Arguments are built as `adb [-s serial] <command> ...`, prefixed
// with the chroot wrapper when needed.

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"peacock/internal/procgroup"
)

// Device is one line from `adb devices -l`.
type Device struct {
	Serial      string `json:"serial"`
	State       string `json:"state"`
	Product     string `json:"product,omitempty"`
	Model       string `json:"model,omitempty"`
	Device      string `json:"device,omitempty"`
	TransportID string `json:"transportId,omitempty"`
	USB         string `json:"usb,omitempty"`
	Raw         string `json:"raw,omitempty"`
}

// RunFunc executes argv and returns stdout/stderr separately.
type RunFunc func(ctx context.Context, argv []string) (stdout, stderr []byte, err error)

// Client runs adb commands.
type Client struct {
	// Prefix is the argv prefix before adb's own arguments, e.g.
	// ["adb"] or ["sudo", "chroot", root, "/usr/bin/adb"].
	Prefix []string
	// Prepare is an optional hook that mounts USB into the chroot and
	// returns a cleanup function. Called before every invocation.
	Prepare func() (func(), error)
	// Exec runs argv; nil uses os/exec.
	Exec RunFunc
}

// NewHost returns a client that invokes `adb` from PATH.
func NewHost() *Client {
	return &Client{Prefix: []string{"adb"}, Exec: execRun}
}

// NewChroot returns a client that runs adb inside root via sudo chroot.
// prepare (may be nil) is called before each command to bind USB devices.
func NewChroot(root string, prepare func() (func(), error)) *Client {
	return &Client{
		Prefix:  []string{"sudo", "chroot", root, "/usr/bin/adb"},
		Prepare: prepare,
		Exec:    execRun,
	}
}

// New picks host adb when root is empty, otherwise the chroot client.
func New(root string) *Client {
	if strings.TrimSpace(root) == "" {
		return NewHost()
	}
	return NewChroot(root, nil)
}

func execRun(ctx context.Context, argv []string) ([]byte, []byte, error) {
	if len(argv) == 0 {
		return nil, nil, fmt.Errorf("empty command")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return procgroup.KillGroup(cmd.Process.Pid)
	}
	cmd.WaitDelay = 2 * time.Second
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return out.Bytes(), errBuf.Bytes(), err
}

func (c *Client) run(ctx context.Context, args ...string) ([]byte, []byte, error) {
	if c.Exec == nil {
		c.Exec = execRun
	}
	if c.Prepare != nil {
		cleanup, err := c.Prepare()
		if err != nil {
			return nil, nil, fmt.Errorf("preparing USB access: %w", err)
		}
		if cleanup != nil {
			defer cleanup()
		}
	}
	prefix := c.Prefix
	if len(prefix) == 0 {
		prefix = []string{"adb"}
	}
	argv := make([]string, 0, len(prefix)+len(args))
	argv = append(argv, prefix...)
	argv = append(argv, args...)
	return c.Exec(ctx, argv)
}

func commandError(args []string, stderr []byte, err error) error {
	msg := strings.TrimSpace(string(stderr))
	if msg == "" {
		return fmt.Errorf("adb %s: %w", strings.Join(args, " "), err)
	}
	return fmt.Errorf("adb %s: %w: %s", strings.Join(args, " "), err, msg)
}

// Available reports whether the adb binary runs at all.
func (c *Client) Available(ctx context.Context) bool {
	_, _, err := c.run(ctx, "version")
	return err == nil
}

// Devices runs `adb devices -l` and parses the listing.
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	out, stderr, err := c.run(ctx, "devices", "-l")
	if err != nil {
		return nil, commandError([]string{"devices", "-l"}, stderr, err)
	}
	return ParseDevices(out), nil
}

// ParseDevices parses the stdout of `adb devices -l`.
func ParseDevices(out []byte) []Device {
	var devices []Device
	lines := strings.Split(string(out), "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		// "no permissions" is two words; adb prints e.g.
		// "????????????\tno permissions (user in plugdev group; ...); see [http://...]"
		rest := line
		idx := strings.IndexAny(rest, " \t")
		if idx < 0 {
			continue
		}
		serial := rest[:idx]
		rest = strings.TrimLeft(rest[idx:], " \t")
		var state string
		if strings.HasPrefix(rest, "no permissions") {
			state = "no permissions"
			rest = strings.TrimPrefix(rest, "no permissions")
		} else {
			fields := strings.Fields(rest)
			if len(fields) == 0 {
				continue
			}
			state = fields[0]
			rest = strings.TrimSpace(strings.TrimPrefix(rest, state))
		}
		dev := Device{Serial: serial, State: state, Raw: line}
		// Attribute section is a sequence of key:value tokens. Values like
		// "model:Pixel_3" have no spaces, but the no-permissions parenthetical
		// can; only parse tokens containing ':'.
		for _, tok := range strings.Fields(rest) {
			k, v, ok := strings.Cut(tok, ":")
			if !ok {
				continue
			}
			switch k {
			case "usb":
				dev.USB = v
			case "product":
				dev.Product = v
			case "model":
				dev.Model = strings.ReplaceAll(v, "_", " ")
			case "device":
				dev.Device = v
			case "transport_id":
				dev.TransportID = v
			}
		}
		devices = append(devices, dev)
	}
	return devices
}

// DevicesForState filters a listing to devices in the given state.
func DevicesForState(devices []Device, state string) []Device {
	var out []Device
	for _, d := range devices {
		if d.State == state {
			out = append(out, d)
		}
	}
	return out
}

// Shell runs a shell command and returns trimmed-agnostic stdout as a string.
func (c *Client) Shell(ctx context.Context, serial, command string) (string, error) {
	args := withSerial(serial, "shell", command)
	out, stderr, err := c.run(ctx, args...)
	if err != nil {
		return "", commandError(args, stderr, err)
	}
	return string(out), nil
}

// ExecOut runs a shell command and returns its raw stdout bytes.
func (c *Client) ExecOut(ctx context.Context, serial, command string) ([]byte, error) {
	args := withSerial(serial, "exec-out", command)
	out, stderr, err := c.run(ctx, args...)
	if err != nil {
		return nil, commandError(args, stderr, err)
	}
	return out, nil
}

// GetProp reads one Android system property.
func (c *Client) GetProp(ctx context.Context, serial, prop string) (string, error) {
	args := withSerial(serial, "shell", "getprop", prop)
	out, stderr, err := c.run(ctx, args...)
	if err != nil {
		return "", commandError(args, stderr, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// Props dumps all properties once and parses the [key]: [value] listing.
func (c *Client) Props(ctx context.Context, serial string) (map[string]string, error) {
	args := withSerial(serial, "shell", "getprop")
	out, stderr, err := c.run(ctx, args...)
	if err != nil {
		return nil, commandError(args, stderr, err)
	}
	return ParseProps(out), nil
}

// ParseProps parses `getprop` output lines of the form "[key]: [value]".
func ParseProps(out []byte) map[string]string {
	props := make(map[string]string)
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "[") {
			continue
		}
		closeKey := strings.Index(line, "]:")
		if closeKey < 1 {
			continue
		}
		key := line[1:closeKey]
		val := strings.TrimSpace(line[closeKey+2:])
		if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
			val = val[1 : len(val)-1]
		}
		props[key] = val
	}
	return props
}

// Reboot reboots the device into mode ("", "bootloader", "recovery", "sideload").
func (c *Client) Reboot(ctx context.Context, serial, mode string) error {
	args := withSerial(serial, "reboot")
	if mode != "" {
		args = append(args, mode)
	}
	_, stderr, err := c.run(ctx, args...)
	if err != nil {
		return commandError(args, stderr, err)
	}
	return nil
}

// Push copies a local file to the device.
func (c *Client) Push(ctx context.Context, serial, local, remote string) error {
	args := withSerial(serial, "push", local, remote)
	_, stderr, err := c.run(ctx, args...)
	if err != nil {
		return commandError(args, stderr, err)
	}
	return nil
}

// Root remounts adb as root when the build supports it (best effort).
func (c *Client) Root(ctx context.Context, serial string) error {
	args := withSerial(serial, "root")
	_, stderr, err := c.run(ctx, args...)
	if err != nil {
		return commandError(args, stderr, err)
	}
	return nil
}

func withSerial(serial string, rest ...string) []string {
	args := make([]string, 0, len(rest)+2)
	if serial != "" {
		args = append(args, "-s", serial)
	}
	args = append(args, rest...)
	return args
}
