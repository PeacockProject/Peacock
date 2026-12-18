package devicewatch

// probes.go — production probe adapters and fastboot output parsers.

import (
	"context"
	"regexp"
	"strings"

	"peacock/internal/adb"
	"peacock/internal/pipeline"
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

// PipelineFastbootProbe runs fastboot inside the flash chroot. Root returns
// the chroot root or an error while the flasher is not provisioned yet.
type PipelineFastbootProbe struct {
	Root func() (string, error)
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

func (p *PipelineFastbootProbe) Devices(ctx context.Context) ([]string, error) {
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

func (p *PipelineFastbootProbe) GetVar(ctx context.Context, serial, key string) (string, error) {
	root, err := p.root()
	if err != nil {
		return "", err
	}
	return pipeline.FastbootGetVar(ctx, root, serial, key)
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
