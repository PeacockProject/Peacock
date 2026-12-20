package devicewatch

// devicewatch.go — polls USB/ADB/fastboot/PRP transports and emits a
// debounced, catalog-enriched DeviceState.
//
// Priority when several transports are visible:
//
//	prp > adb > adb_unauthorized > fastboot > mtp > none
//
// Probes are tried in that order and the first hit wins, which also keeps the
// watcher from spawning unnecessary chroot probes once ADB answers.

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"peacock/internal/adb"
	"peacock/internal/catalog"
	"peacock/internal/minkernel"
)

// State names match the plan's DTO.
const (
	StateNone            = "none"
	StateMTP             = "mtp"
	StateADBUnauthorized = "adb_unauthorized"
	StateADB             = "adb"
	StateFastboot        = "fastboot"
	StateOOBE            = "oobe"
	StatePRP             = "prp"
)

// Unlock values.
const (
	UnlockLocked   = "locked"
	UnlockUnlocked = "unlocked"
	UnlockUnknown  = "unknown"
)

// MTPInfo is the USB descriptor view of an MTP-mode device.
type MTPInfo struct {
	Minkernel    bool   `json:"minkernel"`
	VID          string `json:"vid"`
	PID          string `json:"pid"`
	Manufacturer string `json:"manufacturer"`
	Product      string `json:"product"`
	Serial       string `json:"serial,omitempty"`
	MTPInterface bool   `json:"mtpInterface"`
}

// FastbootInfo is what the bootloader reports.
type FastbootInfo struct {
	MinkernelVersion        string `json:"minkernelVersion"`
	MinkernelVersionChecked bool   `json:"minkernelVersionChecked"`
	Serial                  string `json:"serial"`
	Product                 string `json:"product"`
	Unlocked                string `json:"unlocked"`
	CurrentSlot             string `json:"currentSlot,omitempty"`
	Minkernel               bool   `json:"minkernel"`
	// MinKernel-only probes: PRP recovery presence/version from the recovery
	// image marker footer, and whether peacock_boot holds a bootable OS.
	// Checked is true only when the MinKernel command answered definitively
	// (installed, or FAIL no marker/OS); older builds or errors leave it false.
	// ProbeError keeps the transport/timeout diagnostic for the hub without
	// turning an optional firmware probe into a device error.
	PRPInstalled         bool   `json:"prpInstalled"`
	PRPVersion           string `json:"prpVersion,omitempty"`
	PRPVersionUnreadable bool   `json:"prpVersionUnreadable,omitempty"`
	PRPChecked           bool   `json:"prpChecked"`
	PRPProbeError        string `json:"prpProbeError,omitempty"`
	OSInstalled          bool   `json:"osInstalled"`
	OSChecked            bool   `json:"osChecked"`
	OSProbeError         string `json:"osProbeError,omitempty"`
}

// PRPInfo is a reachable recovery-side agent.
type PRPInfo struct {
	OOBE       bool   `json:"-"`
	Address    string `json:"address"`
	Banner     string `json:"banner,omitempty"`
	Dropbear   bool   `json:"dropbear"`
	Codename   string `json:"codename,omitempty"`
	Port       string `json:"port,omitempty"`
	Name       string `json:"name,omitempty"`
	PRPVersion string `json:"prpVersion,omitempty"`
	Channel    string `json:"channel,omitempty"`
}

// DeviceState is the JSON DTO emitted as `device:state`.
type DeviceState struct {
	State          string        `json:"state"`
	Serial         string        `json:"serial"`
	Manufacturer   string        `json:"manufacturer"`
	Model          string        `json:"model"`
	Codename       string        `json:"codename"`
	AndroidVersion string        `json:"androidVersion"`
	Unlock         string        `json:"unlock"`
	MTP            *MTPInfo      `json:"mtp,omitempty"`
	Fastboot       *FastbootInfo `json:"fastboot,omitempty"`
	PRP            *PRPInfo      `json:"prp,omitempty"`
	MatchedPort    string        `json:"matchedPort"`
	Supported      bool          `json:"supported"`
	Error          string        `json:"error,omitempty"`
}

// ADBProbe is the subset of internal/adb the watcher needs.
type ADBProbe interface {
	Devices(ctx context.Context) ([]adb.Device, error)
	Props(ctx context.Context, serial string) (map[string]string, error)
}

// FastbootProbe abstracts fastboot discovery + getvar + MinKernel oem probes.
type FastbootProbe interface {
	Devices(ctx context.Context) ([]string, error)
	GetVar(ctx context.Context, serial, key string) (string, error)
	OEM(ctx context.Context, serial, command string) (string, error)
}

// PRPProbe reports a PRP recovery agent reachable over USB networking.
type PRPProbe interface {
	Probe(ctx context.Context) (*PRPInfo, error)
}

// MTPProbe reports an MTP/Android USB device.
type MTPProbe interface {
	Probe(ctx context.Context) (*MTPInfo, error)
}

// Watcher aggregates probes and emits debounced state transitions.
type Watcher struct {
	ADB        ADBProbe
	Fastboot   FastbootProbe
	PRP        PRPProbe
	MTP        MTPProbe
	Catalog    func() *catalog.Catalog
	PRPDetails func() *PRPInfo
	// MinkernelHint maps a MinKernel fastboot serial to the catalog port last
	// pushed to it. The MinKernel product string is shared across devices, so
	// this hint (or a serial-derived codename) identifies the catalog port.
	MinkernelHint func(serial string) string
	Interval      time.Duration
	Debounce      time.Duration
	OnState       func(DeviceState)
	// Manual checks share the polling loop so transport probes never overlap.
	Checks <-chan chan DeviceState

	// ProbeTimeout bounds each individual probe call (default 2s) so one
	// wedged transport command cannot stall watcher updates across reboots.
	ProbeTimeout time.Duration
	// SkipFastboot lets the app hand the fastboot transport to an active
	// flash task instead of racing it with watcher probes.
	SkipFastboot func() bool

	nowFn func() time.Time

	mu           sync.Mutex
	hasEmitted   bool
	emittedFP    string
	last         DeviceState
	pendingSet   bool
	pendingFP    string
	pendingSince time.Time
}

// NewWatcher returns a watcher with production defaults.
func NewWatcher() *Watcher {
	return &Watcher{
		Interval: time.Second,
		Debounce: 700 * time.Millisecond,
		nowFn:    time.Now,
	}
}

func (w *Watcher) now() time.Time {
	if w.nowFn != nil {
		return w.nowFn()
	}
	return time.Now()
}

// Run polls until ctx is cancelled. Each Step may emit OnState at most once
// per stable state change.
func (w *Watcher) Run(ctx context.Context) {
	interval := w.Interval
	if interval <= 0 {
		interval = time.Second
	}
	w.Step(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.Step(ctx)
		case reply := <-w.Checks:
			state, _ := w.Step(ctx)
			select {
			case reply <- state:
			case <-ctx.Done():
				return
			}
		}
	}
}

// Step probes once and applies the debounce filter. It returns the currently
// emitted state and whether this call emitted a new transition.
func (w *Watcher) Step(ctx context.Context) (DeviceState, bool) {
	cand := w.ProbeOnce(ctx)
	fp := stateFingerprint(cand)
	now := w.now()

	var emit *DeviceState
	w.mu.Lock()
	if w.hasEmitted && fp == w.emittedFP {
		w.pendingSet = false
		w.pendingFP = ""
		last := w.last
		w.mu.Unlock()
		return last, false
	}
	if !w.pendingSet || w.pendingFP != fp {
		w.pendingFP = fp
		w.pendingSince = now
		w.pendingSet = true
	}
	// An actual transport reply is enough to show a connected phone.
	// Debounce disappearance, weak USB fallbacks and transient probe changes.
	confirmed := cand.State == StateOOBE || cand.State == StatePRP || cand.State == StateADB ||
		cand.State == StateADBUnauthorized || cand.State == StateFastboot
	newDevice := !w.hasEmitted || w.last.State != cand.State || w.last.Serial != cand.Serial
	if (confirmed && newDevice) || w.Debounce <= 0 || now.Sub(w.pendingSince) >= w.Debounce {
		w.emittedFP = fp
		w.last = cand
		w.hasEmitted = true
		w.pendingSet = false
		w.pendingFP = ""
		cp := cand
		emit = &cp
	}
	last := w.last
	w.mu.Unlock()

	if emit != nil {
		if w.OnState != nil {
			w.OnState(*emit)
		}
		return *emit, true
	}
	return last, false
}

// LastState returns the last emitted state (zero value before the first emit).
func (w *Watcher) LastState() DeviceState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

// ProbeOnce performs a single raw probe pass without debouncing.
func (w *Watcher) ProbeOnce(ctx context.Context) DeviceState {
	var errs []string
	timeout := w.ProbeTimeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}

	if w.PRP != nil {
		info, err := runProbeCall(ctx, timeout, w.PRP.Probe)
		if err == nil && info != nil {
			if info.OOBE {
				return DeviceState{State: StateOOBE, Serial: info.Address, Unlock: UnlockUnknown}
			}
			if info.Address == "" {
				info.Address = "172.16.42.1:22"
			}
			if w.PRPDetails != nil {
				if d := w.PRPDetails(); d != nil {
					mergePRPDetails(info, d)
				}
			}
			st := DeviceState{
				State:       StatePRP,
				Serial:      info.Address,
				Codename:    info.Codename,
				Unlock:      UnlockUnknown,
				PRP:         info,
				MatchedPort: info.Port,
			}
			w.enrich(&st, info.Codename, "", "", "")
			return st
		}
		if err != nil {
			errs = append(errs, "prp: "+err.Error())
		}
	}

	if w.ADB != nil {
		devs, err := runProbeCall(ctx, timeout, w.ADB.Devices)
		if err != nil {
			errs = append(errs, "adb: "+err.Error())
		} else {
			for _, d := range devs {
				if d.State != "device" {
					continue
				}
				st := DeviceState{
					State:  StateADB,
					Serial: d.Serial,
					Unlock: UnlockUnknown,
				}
				props, perr := runProbeCall(ctx, timeout, func(c context.Context) (map[string]string, error) {
					return w.ADB.Props(c, d.Serial)
				})
				if perr != nil {
					st.Error = "adb props: " + perr.Error()
					props = nil
				}
				codename := firstNonEmpty(props["ro.product.device"], props["ro.product.vendor.device"])
				hardware := props["ro.boot.hardware"]
				product := props["ro.product.name"]
				st.Manufacturer = strings.TrimSpace(props["ro.product.manufacturer"])
				st.Model = strings.TrimSpace(props["ro.product.model"])
				st.Codename = codename
				st.AndroidVersion = strings.TrimSpace(props["ro.build.version.release"])
				st.Unlock = unlockFromProps(props)
				if st.Model == "" {
					st.Model = d.Model
				}
				if st.Codename == "" {
					st.Codename = d.Device
				}
				w.enrich(&st, codename, product, hardware, "")
				return st
			}
			for _, d := range devs {
				if d.State != "unauthorized" {
					continue
				}
				st := DeviceState{
					State:  StateADBUnauthorized,
					Serial: d.Serial,
					Unlock: UnlockUnknown,
				}
				if d.Model != "" {
					st.Model = d.Model
				}
				return st
			}
		}
	}

	skipFastboot := w.SkipFastboot != nil && w.SkipFastboot()
	if w.Fastboot != nil && !skipFastboot {
		serials, err := runProbeCall(ctx, timeout, w.Fastboot.Devices)
		if err != nil {
			errs = append(errs, "fastboot: "+err.Error())
		} else if len(serials) > 0 {
			serial := serials[0]
			fb := &FastbootInfo{Serial: serial, Unlocked: UnlockUnknown}
			out, gerr := runProbeCall(ctx, timeout, func(c context.Context) (string, error) {
				return w.Fastboot.GetVar(c, serial, "product")
			})
			if gerr == nil {
				fb.Product = ParseFastbootValue(out, "product")
				if fb.Product == "" {
					fb.Product = minkernel.ParseFastbootProduct(out)
				}
			}
			fb.Minkernel = minkernel.IsProduct(fb.Product) || minkernel.IsSerial(serial)
			// MinKernel fastboot can leave unsupported getvar keys hanging
			// until timeout; product is all the hub needs to identify it.
			if fb.Minkernel {
				w.probeMinkernel(ctx, timeout, fb)
			} else {
				out, gerr = runProbeCall(ctx, timeout, func(c context.Context) (string, error) {
					return w.Fastboot.GetVar(c, serial, "unlocked")
				})
				if gerr == nil {
					fb.Unlocked = ParseFastbootUnlocked(out)
				}
				out, gerr = runProbeCall(ctx, timeout, func(c context.Context) (string, error) {
					return w.Fastboot.GetVar(c, serial, "current-slot")
				})
				if gerr == nil {
					fb.CurrentSlot = ParseFastbootValue(out, "current-slot")
				}
			}
			st := DeviceState{
				State:    StateFastboot,
				Serial:   serial,
				Codename: fb.Product,
				Unlock:   fb.Unlocked,
				Fastboot: fb,
			}
			w.enrich(&st, fb.Product, fb.Product, "", "")
			return st
		}
	}

	if w.MTP != nil {
		info, err := runProbeCall(ctx, timeout, w.MTP.Probe)
		if err != nil {
			errs = append(errs, "mtp: "+err.Error())
		} else if info != nil {
			st := DeviceState{
				State:        StateMTP,
				Serial:       info.Serial,
				Manufacturer: info.Manufacturer,
				Model:        info.Product,
				Unlock:       UnlockUnknown,
				MTP:          info,
			}
			// Keep USB discovery distinct from fastboot enumeration, but share
			// the same status snapshot and fingerprint for both transports.
			if info.Minkernel {
				st.Fastboot = &FastbootInfo{Minkernel: true, Serial: info.Serial, Product: info.Product, Unlocked: UnlockUnknown}
				if !skipFastboot && w.Fastboot != nil && info.Serial != "" {
					w.probeMinkernel(ctx, timeout, st.Fastboot)
				}
			}
			w.enrich(&st, "", "", "", info.VID)
			return st
		}
	}

	st := DeviceState{State: StateNone, Unlock: UnlockUnknown}
	if len(errs) > 0 {
		st.Error = strings.Join(errs, "; ")
	}
	return st
}

func (w *Watcher) probeMinkernel(ctx context.Context, timeout time.Duration, fb *FastbootInfo) {
	serial := fb.Serial
	if serial == "MinKernel-msm8953" {
		out, err := runProbeCall(ctx, timeout, func(c context.Context) (string, error) {
			return w.Fastboot.GetVar(c, serial, "minkernel-version")
		})
		if err == nil {
			fb.MinkernelVersion, fb.MinkernelVersionChecked = parseMinkernelVersion(out)
		}
	}
	// Both OEM probes are read-only and one-shot; failures (for
	// example an older MinKernel without them) leave the flags
	// false without failing the watcher tick. Keep the error on
	// the fastboot snapshot so timeouts stay diagnosable.
	var perr error
	fb.PRPInstalled, fb.PRPVersion, fb.PRPVersionUnreadable, fb.PRPChecked, perr = w.probePRPInstall(ctx, timeout, serial)
	if perr != nil {
		fb.PRPProbeError = perr.Error()
	}
	fb.OSInstalled, fb.OSChecked, perr = w.probeOSInstall(ctx, timeout, serial)
	if perr != nil {
		fb.OSProbeError = perr.Error()
	}
}

func (w *Watcher) probePRPInstall(ctx context.Context, timeout time.Duration, serial string) (bool, string, bool, bool, error) {
	out, err := runProbeCall(ctx, timeout, func(c context.Context) (string, error) {
		return w.Fastboot.OEM(c, serial, "installedprp")
	})
	if err != nil {
		return false, "", false, false, fmt.Errorf("installedprp: %w", err)
	}
	installed, version, unreadable, reported := ParseFastbootPRPInstalled(out)
	if !reported {
		return false, "", false, false, probeReplyError("installedprp", out)
	}
	return installed, version, unreadable, reported, nil
}

func (w *Watcher) probeOSInstall(ctx context.Context, timeout time.Duration, serial string) (bool, bool, error) {
	out, err := runProbeCall(ctx, timeout, func(c context.Context) (string, error) {
		return w.Fastboot.OEM(c, serial, "installedos")
	})
	if err != nil {
		return false, false, fmt.Errorf("installedos: %w", err)
	}
	installed, reported := ParseFastbootOSInstalled(out)
	if !reported {
		return false, false, probeReplyError("installedos", out)
	}
	return installed, reported, nil
}

// Fastboot returns remote failures as output because some FAIL replies
// are valid negative probe answers. Preserve diagnostics for all others.
func probeReplyError(command, out string) error {
	reply := strings.TrimSpace(out)
	if reply == "" {
		reply = "empty fastboot response"
	}
	return fmt.Errorf("%s: %.512s", command, reply)
}

// runProbeCall enforces a hard wall-clock bound even if a probe backend
// ignores context cancellation (for example a stuck subprocess).
func runProbeCall[T any](ctx context.Context, timeout time.Duration, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	if timeout <= 0 {
		return fn(ctx)
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := fn(cctx)
		ch <- result{v: v, err: err}
	}()
	select {
	case r := <-ch:
		return r.v, r.err
	case <-cctx.Done():
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		return zero, fmt.Errorf("probe timed out after %s", timeout)
	}
}

func mergePRPDetails(dst, src *PRPInfo) {
	if src.Address != "" {
		dst.Address = src.Address
	}
	if src.Banner != "" {
		dst.Banner = src.Banner
	}
	if src.Codename != "" {
		dst.Codename = src.Codename
	}
	if src.Port != "" {
		dst.Port = src.Port
	}
	if src.Name != "" {
		dst.Name = src.Name
	}
	if src.PRPVersion != "" {
		dst.PRPVersion = src.PRPVersion
	}
	if src.Channel != "" {
		dst.Channel = src.Channel
	}
}

func (w *Watcher) enrich(st *DeviceState, codename, product, hardware, vid string) {
	var cat *catalog.Catalog
	if w.Catalog != nil {
		cat = w.Catalog()
	}
	if cat == nil {
		if st.State == StatePRP && st.PRP != nil && st.PRP.Port != "" {
			st.MatchedPort = st.PRP.Port
		}
		return
	}
	var matched *catalog.Device
	switch st.State {
	case StatePRP:
		port := ""
		codenamePRP := ""
		if st.PRP != nil {
			port = st.PRP.Port
			codenamePRP = st.PRP.Codename
		}
		if port != "" {
			matched = cat.FindByPort(port)
		}
		if matched == nil {
			matched = cat.Match(catalog.MatchInput{Port: port, Codename: firstNonEmpty(codenamePRP, codename)})
		}
	case StateADB:
		matched = cat.Match(catalog.MatchInput{Codename: codename, Product: product, Hardware: hardware})
	case StateFastboot:
		if st.Fastboot != nil && st.Fastboot.Minkernel {
			matched = w.matchMinkernel(cat, st)
		} else {
			matched = cat.Match(catalog.MatchInput{Codename: codename, Product: product, Hardware: hardware})
		}
	case StateMTP:
		if st.MTP != nil && st.MTP.Minkernel {
			matched = w.matchMinkernel(cat, st)
			if matched != nil {
				st.Model = matched.Name
			}
		} else {
			matched = cat.Match(catalog.MatchInput{USBVID: vid})
		}
	default:
		return
	}
	if matched == nil {
		return
	}
	st.MatchedPort = matched.Port
	st.Supported = matched.FlashMethod != "qemu"
	if st.Manufacturer == "" {
		st.Manufacturer = matched.Manufacturer
	}
	if st.Model == "" && st.State != StatePRP {
		st.Model = matched.Name
	}
	if st.State == StatePRP && st.PRP != nil {
		if st.PRP.Codename == "" {
			st.PRP.Codename = matched.Port
		}
		if st.PRP.Port == "" {
			st.PRP.Port = matched.Port
		}
		if st.PRP.Name == "" {
			st.PRP.Name = matched.Name
		}
		if st.Codename == "" {
			st.Codename = matched.Port
		}
	}
}

// matchMinkernel resolves a MinKernel fastboot device to a catalog
// port. The MinKernel product string is the same across models, so it cannot
// match by codename directly. A serial-derived codename (QCOM's
// MinKernel-ginkgo) is checked first, then the port remembered from the flash
// that put the phone into MinKernel. Both paths require a catalog entry whose
// bootloader kind is minkernel.
func (w *Watcher) matchMinkernel(cat *catalog.Catalog, st *DeviceState) *catalog.Device {
	if cat == nil {
		return nil
	}
	isMinkernelDevice := func(d *catalog.Device) bool {
		return d != nil && strings.EqualFold(strings.TrimSpace(d.Bootloader.Kind), "minkernel")
	}
	if c := minkernel.SerialCodename(st.Serial); c != "" {
		if m := cat.Match(catalog.MatchInput{Codename: c}); isMinkernelDevice(m) {
			return m
		}
	}
	if w.MinkernelHint != nil {
		if hint := strings.TrimSpace(w.MinkernelHint(st.Serial)); hint != "" {
			if m := cat.FindByPort(hint); isMinkernelDevice(m) {
				return m
			}
		}
	}
	return nil
}

func stateFingerprint(s DeviceState) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%s|%s|%s|%s|%s|%s|%s|%t|%s",
		s.State, s.Serial, s.Manufacturer, s.Model, s.Codename, s.AndroidVersion, s.Unlock, s.MatchedPort, s.Supported, s.Error)
	if s.MTP != nil {
		fmt.Fprintf(&b, "|mtp:%s:%s:%t:%t", s.MTP.VID, s.MTP.PID, s.MTP.MTPInterface, s.MTP.Minkernel)
	}
	if s.Fastboot != nil {
		fmt.Fprintf(&b, "|fb:%s:%s:%s:%t", s.Fastboot.Serial, s.Fastboot.Product, s.Fastboot.Unlocked, s.Fastboot.Minkernel)
		if s.Fastboot.Minkernel {
			fmt.Fprintf(&b, ":mk=%t:%s", s.Fastboot.MinkernelVersionChecked, s.Fastboot.MinkernelVersion)
			fmt.Fprintf(&b, ":prp=%t:%s:%t:%t:%s:os=%t:%t:%s", s.Fastboot.PRPInstalled, s.Fastboot.PRPVersion, s.Fastboot.PRPVersionUnreadable, s.Fastboot.PRPChecked, s.Fastboot.PRPProbeError, s.Fastboot.OSInstalled, s.Fastboot.OSChecked, s.Fastboot.OSProbeError)
		}
	}
	if s.PRP != nil {
		fmt.Fprintf(&b, "|prp:%s:%s:%s:%s", s.PRP.Address, s.PRP.Port, s.PRP.Codename, s.PRP.PRPVersion)
	}
	return b.String()
}

// unlockFromProps derives the bootloader lock state from Android properties.
func unlockFromProps(props map[string]string) string {
	if props == nil {
		return UnlockUnknown
	}
	locked := strings.ToLower(strings.TrimSpace(props["ro.boot.flash.locked"]))
	vb := strings.ToLower(strings.TrimSpace(props["ro.boot.verifiedbootstate"]))
	if locked == "0" {
		return UnlockUnlocked
	}
	if locked == "1" {
		return UnlockLocked
	}
	if vb == "orange" || vb == "yellow" {
		return UnlockUnlocked
	}
	if vb == "green" {
		return UnlockLocked
	}
	return UnlockUnknown
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
