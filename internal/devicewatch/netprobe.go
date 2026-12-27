package devicewatch

// netprobe.go — PRP recovery detection over the USB RNDIS link.
//
// PRP brings up a gadget Ethernet interface with a well-known MAC
// (02:1a:11:00:00:02), serves DHCP on 172.16.42.0/24, and runs dropbear on
// 172.16.42.1:22. Detection:
//
//  1. find the RNDIS interface by MAC;
//  2. make sure the host has an address on 172.16.42.0/24 (try DHCP first
//     on Windows, on Linux assign the static fallback 172.16.42.20/24);
//  3. dial 172.16.42.1:22 and read the SSH banner.
//
// Full prpd authentication/handshake happens in internal/prp; this probe only
// classifies the transport state.

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"peacock/internal/oobe"
)

const (
	RNDISGadgetMAC = "02:1a:11:00:00:02"
	DefaultPRPAddr = "172.16.42.1:22"
	DefaultHostIP  = "172.16.42.20/24"
)

// ProbeRunFunc runs a host command and returns combined output.
type ProbeRunFunc func(ctx context.Context, argv ...string) ([]byte, error)

// NetProbe distinguishes the recovery SSH banner from the first-boot OOBE service.
type NetProbe struct {
	SysNetRoot    string
	interfaces    func() ([]net.Interface, error)
	Addr          string
	Interface     string // override; empty discovers by MAC
	EnsureAddress bool
	AlwaysDial    bool // dial even when no RNDIS interface is found (tests/manual config)
	Run           ProbeRunFunc
	Dial          func(ctx context.Context, network, addr string) (net.Conn, error)
	Logf          func(string)
}

// NewNetProbe returns a probe with production defaults.
func NewNetProbe() *NetProbe {
	p := &NetProbe{
		SysNetRoot:    "/sys/class/net",
		Addr:          DefaultPRPAddr,
		EnsureAddress: true,
		Run:           defaultProbeRun,
		Dial:          defaultProbeDial,
	}
	if runtime.GOOS == "windows" {
		p.interfaces = net.Interfaces
		p.EnsureAddress = false // The gadget supplies DHCP. ip and sudo are Linux-only.
	}
	return p
}

func defaultProbeRun(ctx context.Context, argv ...string) ([]byte, error) {
	if len(argv) == 0 {
		return nil, fmt.Errorf("empty command")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	return cmd.CombinedOutput()
}

func defaultProbeDial(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 1500 * time.Millisecond}
	return d.DialContext(ctx, network, addr)
}

func (p *NetProbe) run(ctx context.Context, argv ...string) ([]byte, error) {
	if p.Run == nil {
		return defaultProbeRun(ctx, argv...)
	}
	return p.Run(ctx, argv...)
}

func (p *NetProbe) dial(ctx context.Context, addr string) (net.Conn, error) {
	if p.Dial == nil {
		return defaultProbeDial(ctx, "tcp", addr)
	}
	return p.Dial(ctx, "tcp", addr)
}

// Probe prefers recovery and checks the OOBE banner when SSH is unavailable.
func (p *NetProbe) Probe(ctx context.Context) (*PRPInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sysRoot := p.SysNetRoot
	if sysRoot == "" {
		sysRoot = "/sys/class/net"
	}
	iface := p.Interface
	if iface == "" && p.interfaces != nil {
		adapters, err := p.interfaces()
		if err != nil {
			return nil, fmt.Errorf("listing network adapters: %w", err)
		}
		for _, adapter := range adapters {
			if adapter.Flags&net.FlagUp != 0 && adapter.HardwareAddr.String() == RNDISGadgetMAC {
				iface = adapter.Name
				break
			}
		}
	} else if iface == "" {
		iface = findRNDISInterface(sysRoot)
	}
	if iface == "" && !p.AlwaysDial {
		return nil, nil
	}
	if iface != "" && p.EnsureAddress {
		if err := EnsureRNDIS(ctx, iface, p.run); err != nil {
			if p.Logf != nil {
				p.Logf("prp: host RNDIS setup failed: " + err.Error())
			}
		}
	}
	addr := p.Addr
	if addr == "" {
		addr = DefaultPRPAddr
	}
	conn, err := p.dial(ctx, addr)
	if err != nil && addr == DefaultPRPAddr && iface != "" {
		setup, e := p.dial(ctx, oobe.Address)
		if e != nil {
			return nil, nil
		}
		defer setup.Close()
		setup.SetReadDeadline(time.Now().Add(time.Second))
		var b [len(oobe.Banner)]byte
		if _, e = io.ReadFull(setup, b[:]); e == nil && string(b[:]) == oobe.Banner {
			return &PRPInfo{Address: oobe.Address, Banner: oobe.Banner, OOBE: true}, nil
		}
		return nil, nil
	}
	if err != nil {
		return nil, nil
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 256)
	n, _ := conn.Read(buf)
	banner := strings.TrimSpace(string(buf[:n]))
	if !strings.HasPrefix(banner, "SSH-") {
		return nil, nil
	}
	return &PRPInfo{
		Address:  addr,
		Banner:   banner,
		Dropbear: strings.Contains(strings.ToLower(banner), "dropbear"),
	}, nil
}

// EnsureRNDIS makes sure iface is up and has the host-side static fallback
// address. If an address in 172.16.42.0/24 is already present it does nothing.
func EnsureRNDIS(ctx context.Context, iface string, run ProbeRunFunc) error {
	if run == nil {
		run = defaultProbeRun
	}
	out, err := run(ctx, "ip", "-4", "-o", "addr", "show", "dev", iface)
	if err == nil && strings.Contains(string(out), "172.16.42.") {
		return nil
	}
	if out, err := run(ctx, "sudo", "ip", "link", "set", "dev", iface, "up"); err != nil {
		return fmt.Errorf("bringing %s up: %w (%s)", iface, err, strings.TrimSpace(string(out)))
	}
	out, err = run(ctx, "sudo", "ip", "addr", "add", DefaultHostIP, "dev", iface)
	if err != nil && !strings.Contains(strings.ToLower(string(out)), "file exists") {
		return fmt.Errorf("assigning %s to %s: %w (%s)", DefaultHostIP, iface, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// findRNDISInterface returns the /sys/class/net entry whose MAC matches the
// PRP RNDIS gadget.
func findRNDISInterface(root string) string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		addrPath := filepath.Join(root, e.Name(), "address")
		data, err := os.ReadFile(addrPath)
		if err != nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(string(data)), RNDISGadgetMAC) {
			return e.Name()
		}
	}
	return ""
}

// FindRNDISInterface exposes interface discovery to bindings/tests.
func FindRNDISInterface(sysClassNet string) string {
	if sysClassNet == "" {
		sysClassNet = "/sys/class/net"
	}
	return findRNDISInterface(sysClassNet)
}
