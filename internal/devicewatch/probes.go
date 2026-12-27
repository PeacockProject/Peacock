package devicewatch

// probes.go — production probe adapters and fastboot output parsers.

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"sync/atomic"

	"peacock/internal/adb"
	"peacock/internal/pipeline"
	"peacock/internal/procgroup"
)

// ADBClientProbe adapts a lazily-resolved *adb.Client to ADBProbe. Get may
// return nil while the host adb / flash chroot is still being provisioned.
type ADBClientProbe struct {
	Get func() *adb.Client
}

func (p *ADBClientProbe) client() *adb.Client {
	if p == nil || p.Get == nil {
		return nil
	}
	return p.Get()
}

func (p *ADBClientProbe) Devices(ctx context.Context) ([]adb.Device, error) {
	c := p.client()
	if c == nil {
		return nil, nil
	}
	return c.Devices(ctx)
}

func (p *ADBClientProbe) Props(ctx context.Context, serial string) (map[string]string, error) {
	c := p.client()
	if c == nil {
		return nil, nil
	}
	return c.Props(ctx, serial)
}

// PipelineFastbootProbe prefers unprivileged host fastboot for discovery
// and read-only queries. Only use it for serials enumerated successfully
// on this pass. USB permission failures fall back to the flash chroot.
type PipelineFastbootProbe struct {
	Root       func() (string, error)
	HostPath   string
	hostSerial atomic.Pointer[string]
}

func (p *PipelineFastbootProbe) root() (string, error) {
	if p == nil || p.Root == nil {
		return "", errNotReady
	}
	return p.Root()
}

var errNotReady = probeError("flash chroot not provisioned")

type probeError string

func (e probeError) Error() string { return string(e) }

func (p *PipelineFastbootProbe) runHost(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, p.HostPath, args...)
	procgroup.Configure(cmd)
	return cmd.CombinedOutput()
}

func (p *PipelineFastbootProbe) Devices(ctx context.Context) ([]string, error) {
	if p.HostPath != "" {
		p.hostSerial.Store(nil)
		out, err := p.runHost(ctx, "devices")
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil && !strings.Contains(strings.ToLower(string(out)), "no permissions") {
			serials := pipeline.ParseFastbootDevices(out)
			if len(serials) > 0 {
				p.hostSerial.Store(&serials[0])
			}
			if len(serials) > 0 || len(strings.TrimSpace(string(out))) == 0 {
				return serials, nil
			}
		}
	}
	root, err := p.root()
	if err != nil {
		return nil, nil // not provisioned yet: treat as no fastboot device
	}
	serials, err := pipeline.FastbootDevices(ctx, root)
	if err != nil {
		// fastboot devices failing under chroot permissions is not "a device";
		// surface it only if it is a real tool error.
		return nil, err
	}
	return serials, nil
}

// Negative OEM answers (e.g. "no prp") are fastboot failures with useful
// output. Keep them for the parser, as the chroot implementation does.
func (p *PipelineFastbootProbe) hostQuery(ctx context.Context, serial, verb, arg string) (string, bool) {
	selected := p.hostSerial.Load()
	if selected == nil || *selected != serial {
		return "", false
	}
	out, err := p.runHost(ctx, "-s", serial, verb, arg)
	if ctx.Err() != nil {
		return "", true
	}
	return string(out), err == nil || (len(out) > 0 && !strings.Contains(strings.ToLower(string(out)), "permission"))
}

func (p *PipelineFastbootProbe) GetVar(ctx context.Context, serial, key string) (string, error) {
	if out, ok := p.hostQuery(ctx, serial, "getvar", key); ok {
		return out, ctx.Err()
	}
	root, err := p.root()
	if err != nil {
		return "", err
	}
	return pipeline.FastbootGetVar(ctx, root, serial, key)
}

// OEM runs a MinKernel `fastboot oem <command>` probe.
func (p *PipelineFastbootProbe) OEM(ctx context.Context, serial, command string) (string, error) {
	if out, ok := p.hostQuery(ctx, serial, "oem", command); ok {
		return out, ctx.Err()
	}
	root, err := p.root()
	if err != nil {
		return "", err
	}
	return pipeline.FastbootOEM(ctx, root, serial, command)
}

// ParseFastbootValue extracts `<key>: <value>` from fastboot getvar output
// (which may arrive on stderr and/or include a "(bootloader) " prefix).
func ParseFastbootValue(out, key string) string {
	re := regexp.MustCompile(`(?im)(?:^|\s)` + regexp.QuoteMeta(key) + `:\s*([^\s\r\n]+)`)
	m := re.FindStringSubmatch(out)
	if len(m) != 2 {
		return ""
	}
	v := strings.TrimSpace(m[1])
	if v == "" || strings.EqualFold(v, "not") {
		return ""
	}
	return v
}

// ParseFastbootUnlocked maps `getvar unlocked` output to locked/unlocked/unknown.
func ParseFastbootUnlocked(out string) string {
	raw := strings.ToLower(strings.TrimSpace(ParseFastbootValue(out, "unlocked")))
	switch raw {
	case "yes", "true", "1", "unlocked":
		return UnlockUnlocked
	case "no", "false", "0", "locked":
		return UnlockLocked
	default:
		return UnlockUnknown
	}
}

var (
	fastbootPRPVersionRe = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)+(?:[-+~._]?[a-zA-Z0-9]+)*$`)
	fastbootPRPPayloadRe = regexp.MustCompile(`(?im)\bprp-version[ \t]*=[ \t]*([^\s\r\n]*)`)
	fastbootPRPAbsentRe  = regexp.MustCompile(`(?im)^\s*FAILED\s*\(\s*remote:\s*['"]?no prp['"]?\s*\)`)
	fastbootOSPayloadRe  = regexp.MustCompile(`(?im)\bos-installed\s*=\s*yes\b`)
	fastbootOSAbsentRe   = regexp.MustCompile(`(?im)^\s*FAILED\s*\(\s*remote:\s*['"]?(?:no bootable os|peacock_boot not found)['"]?\s*\)`)
	fastbootOSNoRe       = regexp.MustCompile(`(?im)\bos-installed\s*=\s*no\b`)
)

// ParseFastbootPRPInstalled interprets `oem installedprp` output. MinKernel
// answers with an INFO packet `prp-version=<version>` (host fastboot prints
// it with a "(bootloader) " prefix) or FAIL `no prp` when the recovery image
// has no PRP marker. A marker whose version line is malformed is reported as
// installed with an unreadable version (MinKernel emits `invalid`; older
// builds emitted `unknown`). Anything else (older MinKernel, transport
// error) leaves reported false.
func ParseFastbootPRPInstalled(out string) (installed bool, version string, unreadable bool, reported bool) {
	if m := fastbootPRPPayloadRe.FindStringSubmatch(out); len(m) == 2 {
		version = strings.TrimSpace(m[1])
		if !fastbootPRPVersionRe.MatchString(version) {
			return true, "", true, true
		}
		return true, version, false, true
	}
	if fastbootPRPAbsentRe.MatchString(out) {
		return false, "", false, true
	}
	return false, "", false, false
}

// ParseFastbootOSInstalled interprets `oem installedos` output. MinKernel
// answers `os-installed=yes` only when peacock_boot holds extlinux.conf plus
// its kernel and initrd, and FAIL when the boot partition is missing or holds
// no bootable entry.
func ParseFastbootOSInstalled(out string) (installed bool, reported bool) {
	if fastbootOSPayloadRe.MatchString(out) {
		return true, true
	}
	if fastbootOSAbsentRe.MatchString(out) || fastbootOSNoRe.MatchString(out) {
		return false, true
	}
	return false, false
}

// Older daisy firmware returns an explicit empty OKAY for unknown variables.
// Only a non-empty version can qualify for self-update.
var mkVersionLine = regexp.MustCompile(`(?im)^(?:\(bootloader\)[ \t]*)?minkernel-version:[ \t]*([0-9]+\.[0-9]+\.[0-9]+)?[ \t]*\r?$`)

func parseMinkernelVersion(out string) (string, bool) {
	m := mkVersionLine.FindStringSubmatch(out)
	if len(m) != 2 || strings.Contains(out, "FAILED") {
		return "", false
	}
	return m[1], true
}
