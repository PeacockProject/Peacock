package devicewatch

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"peacock/internal/adb"
	"peacock/internal/catalog"
)

const testCatalogTOML = `schema = 1
channel = "edge"

[[device]]
port = "xiaomi-daisy"
name = "Xiaomi Mi A2 Lite"
manufacturer = "Xiaomi"
arch = "aarch64"
status = "stable"
codenames = ["daisy"]
aliases = ["xiaomi-daisy"]
usb_vids = ["2717"]
flash_method = "fastboot-bootimg"
prp = { image = true }
bootloader = { kind = "none" }
`

func testCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.ParseCatalog([]byte(testCatalogTOML))
	if err != nil {
		t.Fatalf("ParseCatalog: %v", err)
	}
	return cat
}

type fakeADB struct {
	devices []adb.Device
	props   map[string]map[string]string
	err     error
}

func (f *fakeADB) Devices(ctx context.Context) ([]adb.Device, error) {
	return f.devices, f.err
}

func (f *fakeADB) Props(ctx context.Context, serial string) (map[string]string, error) {
	if f.props == nil {
		return map[string]string{}, nil
	}
	return f.props[serial], nil
}

type fakeFastboot struct {
	oemMu   sync.Mutex
	serials []string
	vars    map[string]string
	oems    map[string]string
	oemErrs map[string]error
	oemHook func(ctx context.Context, command string) (string, error)
	keys    []string
	oemCmds []string
	err     error
}

func (f *fakeFastboot) Devices(ctx context.Context) ([]string, error) {
	return f.serials, f.err
}

func (f *fakeFastboot) GetVar(ctx context.Context, serial, key string) (string, error) {
	f.keys = append(f.keys, key)
	if v, ok := f.vars[key]; ok {
		return v, nil
	}
	return "", nil
}

func (f *fakeFastboot) OEM(ctx context.Context, serial, command string) (string, error) {
	f.oemMu.Lock()
	f.oemCmds = append(f.oemCmds, command)
	f.oemMu.Unlock()
	if f.oemHook != nil {
		return f.oemHook(ctx, command)
	}
	if err := f.oemErrs[command]; err != nil {
		return "", err
	}
	if v, ok := f.oems[command]; ok {
		return v, nil
	}
	return "", nil
}

type fakePRP struct {
	info *PRPInfo
	err  error
}

func (f *fakePRP) Probe(ctx context.Context) (*PRPInfo, error) {
	return f.info, f.err
}

type fakeMTP struct {
	mu   sync.Mutex
	info *MTPInfo
	err  error
}

func (f *fakeMTP) Probe(ctx context.Context) (*MTPInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.info, f.err
}

func (f *fakeMTP) set(info *MTPInfo) {
	f.mu.Lock()
	f.info = info
	f.mu.Unlock()
}

func TestProbePriority(t *testing.T) {
	ctx := context.Background()
	prp := &fakePRP{info: &PRPInfo{Address: DefaultPRPAddr, Dropbear: true}}
	adbProbe := &fakeADB{devices: []adb.Device{{Serial: "SER", State: "device"}}}
	fb := &fakeFastboot{serials: []string{"FBSER"}, vars: map[string]string{"product": "product: daisy"}}
	mtp := &fakeMTP{info: &MTPInfo{VID: "2717", Product: "Mi A2 Lite"}}

	w := NewWatcher()
	w.PRP = prp
	w.ADB = adbProbe
	w.Fastboot = fb
	w.MTP = mtp
	w.Catalog = func() *catalog.Catalog { return testCatalog(t) }

	st := w.ProbeOnce(ctx)
	if st.State != StatePRP || st.PRP == nil || !st.PRP.Dropbear {
		t.Fatalf("priority 1 state = %+v", st)
	}

	prp.info = nil
	st = w.ProbeOnce(ctx)
	if st.State != StateADB {
		t.Fatalf("priority 2 state = %s, want adb", st.State)
	}
	if st.Unlock != UnlockUnknown {
		t.Fatalf("unlock = %s", st.Unlock)
	}

	adbProbe.devices = []adb.Device{{Serial: "SER", State: "unauthorized"}}
	st = w.ProbeOnce(ctx)
	if st.State != StateADBUnauthorized || st.Serial != "SER" {
		t.Fatalf("priority 3 state = %+v", st)
	}

	adbProbe.devices = nil
	st = w.ProbeOnce(ctx)
	if st.State != StateFastboot || st.Fastboot == nil || st.Fastboot.Product != "daisy" {
		t.Fatalf("priority 4 state = %+v", st)
	}

	fb.serials = nil
	st = w.ProbeOnce(ctx)
	if st.State != StateMTP || st.MTP == nil || st.MatchedPort != "xiaomi-daisy" || !st.Supported {
		t.Fatalf("priority 5 state = %+v", st)
	}

	mtp.info = nil
	st = w.ProbeOnce(ctx)
	if st.State != StateNone || st.Unlock != UnlockUnknown {
		t.Fatalf("priority 6 state = %+v", st)
	}
}

func TestProbeADBPropsAndCatalogMatch(t *testing.T) {
	props := map[string]string{
		"ro.product.device":         "daisy",
		"ro.product.manufacturer":   "Xiaomi",
		"ro.product.model":          "Mi A2 Lite",
		"ro.product.name":           "daisy",
		"ro.boot.hardware":          "qcom",
		"ro.build.version.release":  "10",
		"ro.boot.flash.locked":      "0",
		"ro.boot.verifiedbootstate": "orange",
	}
	cases := []struct {
		name string
		edit func(map[string]string)
		want string
	}{
		{"flash locked 0", nil, UnlockUnlocked},
		{"flash locked 1", func(p map[string]string) { p["ro.boot.flash.locked"] = "1" }, UnlockLocked},
		{"verified orange", func(p map[string]string) {
			delete(p, "ro.boot.flash.locked")
			p["ro.boot.verifiedbootstate"] = "orange"
		}, UnlockUnlocked},
		{"verified green", func(p map[string]string) {
			delete(p, "ro.boot.flash.locked")
			p["ro.boot.verifiedbootstate"] = "green"
		}, UnlockLocked},
		{"unknown", func(p map[string]string) {
			delete(p, "ro.boot.flash.locked")
			delete(p, "ro.boot.verifiedbootstate")
		}, UnlockUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := make(map[string]string, len(props))
			for k, v := range props {
				p[k] = v
			}
			if tc.edit != nil {
				tc.edit(p)
			}
			w := NewWatcher()
			w.ADB = &fakeADB{
				devices: []adb.Device{{Serial: "SER", State: "device"}},
				props:   map[string]map[string]string{"SER": p},
			}
			w.Catalog = func() *catalog.Catalog { return testCatalog(t) }
			st := w.ProbeOnce(context.Background())
			if st.State != StateADB || st.Serial != "SER" || st.Manufacturer != "Xiaomi" || st.Model != "Mi A2 Lite" ||
				st.Codename != "daisy" || st.AndroidVersion != "10" || st.Unlock != tc.want ||
				st.MatchedPort != "xiaomi-daisy" || !st.Supported {
				t.Fatalf("state = %+v", st)
			}
		})
	}
}

func TestProbeFastbootVars(t *testing.T) {
	w := NewWatcher()
	w.Fastboot = &fakeFastboot{
		serials: []string{"ABSER"},
		vars: map[string]string{
			"product":      "(bootloader) product: daisy\nall: done",
			"unlocked":     "unlocked: yes\nfinished",
			"current-slot": "current-slot: a\nfinished",
		},
	}
	w.Catalog = func() *catalog.Catalog { return testCatalog(t) }
	st := w.ProbeOnce(context.Background())
	if st.State != StateFastboot || st.Serial != "ABSER" || st.Unlock != UnlockUnlocked || st.Codename != "daisy" {
		t.Fatalf("state = %+v", st)
	}
	if st.Fastboot == nil || st.Fastboot.Product != "daisy" || st.Fastboot.CurrentSlot != "a" {
		t.Fatalf("fastboot = %+v", st.Fastboot)
	}
	if st.MatchedPort != "xiaomi-daisy" || !st.Supported {
		t.Fatalf("catalog match = %q supported=%v", st.MatchedPort, st.Supported)
	}
}

const testMinkernelCatalogTOML = `schema = 1
channel = "edge"

[[device]]
port = "xiaomi-daisy"
name = "Xiaomi Mi A2 Lite"
manufacturer = "Xiaomi"
arch = "aarch64"
codenames = ["daisy"]
aliases = ["xiaomi-daisy"]
flash_method = "fastboot-bootimg"
bootloader = { kind = "minkernel", package = "minkernel-xiaomi-daisy", image = "mk/xiaomi-daisy" }

[device.flash]
boot_partition = "boot_a"
partitions = ["recovery"]
require_product = "MinKernel"

[[device]]
port = "xiaomi-ginkgo"
name = "Xiaomi Redmi Note 8"
manufacturer = "Xiaomi"
arch = "aarch64"
codenames = ["ginkgo"]
aliases = ["xiaomi-ginkgo"]
flash_method = "fastboot-bootimg"
bootloader = { kind = "minkernel", package = "minkernel-xiaomi-ginkgo", image = "mk/xiaomi-ginkgo" }

[device.flash]
boot_partition = "boot"
partitions = ["recovery"]
require_product = ""

[[device]]
port = "oppo-a16"
name = "OPPO A16"
manufacturer = "OPPO"
arch = "aarch64"
codenames = ["oppo6765", "a16"]
aliases = ["oppo-a16"]
flash_method = "fastboot-bootimg"
bootloader = { kind = "minkernel", package = "minkernel-oppo-a16", image = "mk/oppo-a16" }

[device.flash]
boot_partition = "boot"
partitions = ["recovery"]
require_product = ""

[[device]]
port = "samsung-jflte"
name = "Samsung Galaxy S4 (Qualcomm)"
manufacturer = "Samsung"
arch = "armv7"
codenames = ["jflte"]
aliases = ["samsung-jflte"]
flash_method = "heimdall-bootimg"
bootloader = { kind = "lk2nd", package = "lk2nd-msm8960" }

[device.flash]
partitions = ["recovery"]
`

func testMinkernelCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.ParseCatalog([]byte(testMinkernelCatalogTOML))
	if err != nil {
		t.Fatalf("ParseCatalog: %v", err)
	}
	return cat
}

func TestProbeMinkernelFastbootBySerialCodename(t *testing.T) {
	fb := &fakeFastboot{
		serials: []string{"MinKernel-ginkgo"},
		vars: map[string]string{
			"product":  "product: MinKernel\nfinished. total time: 0.001s\n",
			"unlocked": "unlocked: yes\n",
		},
	}
	w := NewWatcher()
	w.Fastboot = fb
	w.Catalog = func() *catalog.Catalog { return testMinkernelCatalog(t) }
	st := w.ProbeOnce(context.Background())
	if st.State != StateFastboot || st.Fastboot == nil || !st.Fastboot.Minkernel {
		t.Fatalf("state = %+v fastboot=%+v", st, st.Fastboot)
	}
	if st.Fastboot.Product != "MinKernel" || st.MatchedPort != "xiaomi-ginkgo" || !st.Supported {
		t.Fatalf("matched = %q supported=%v product=%q", st.MatchedPort, st.Supported, st.Fastboot.Product)
	}
	if len(fb.keys) != 1 || fb.keys[0] != "product" {
		t.Fatalf("MinKernel probe queried %v, want only product", fb.keys)
	}
}

func TestProbeMinkernelFastbootProductsAndHint(t *testing.T) {
	cases := []struct {
		name       string
		serial     string
		productOut string
		hint       string
		wantPort   string
		wantHinted bool
	}{
		{
			name:       "QCOM product via serial hint",
			serial:     "MinKernel-msm8953",
			productOut: "product: MinKernel\n",
			hint:       "xiaomi-daisy",
			wantPort:   "xiaomi-daisy",
			wantHinted: true,
		},
		{
			name:       "QCOM mixed-case Minkernel branding",
			serial:     "MinKernel-msm8953",
			productOut: "(bootloader) product: Minkernel\r\n",
			hint:       "xiaomi-daisy",
			wantPort:   "xiaomi-daisy",
			wantHinted: true,
		},
		{
			name:       "MTK shipped typo raw response",
			serial:     "R58M123ABC",
			productOut: "OKAYMimKermel23",
			hint:       "oppo-a16",
			wantPort:   "oppo-a16",
			wantHinted: true,
		},
		{
			name:       "MTK typo with product key",
			serial:     "R58M123ABC",
			productOut: "product: MimKermel23\n",
			hint:       "oppo-a16",
			wantPort:   "oppo-a16",
			wantHinted: true,
		},
		{
			name:       "unmatched MinKernel product stays unmatched",
			serial:     "R58MUNKNOWN",
			productOut: "product: OKAYMimKermel23\n",
			hint:       "",
			wantPort:   "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var hintedSerial string
			w := NewWatcher()
			w.Fastboot = &fakeFastboot{
				serials: []string{tc.serial},
				vars:    map[string]string{"product": tc.productOut},
			}
			w.Catalog = func() *catalog.Catalog { return testMinkernelCatalog(t) }
			w.MinkernelHint = func(serial string) string {
				if serial == tc.serial {
					hintedSerial = serial
					return tc.hint
				}
				return ""
			}
			st := w.ProbeOnce(context.Background())
			if st.State != StateFastboot || st.Fastboot == nil || !st.Fastboot.Minkernel {
				t.Fatalf("state = %+v fastboot=%+v", st, st.Fastboot)
			}
			if tc.wantHinted && hintedSerial != tc.serial {
				t.Fatalf("hint requested for %q, want %q", hintedSerial, tc.serial)
			}
			if st.MatchedPort != tc.wantPort {
				t.Fatalf("MatchedPort = %q, want %q", st.MatchedPort, tc.wantPort)
			}
			if tc.wantPort != "" && !st.Supported {
				t.Fatalf("supported = false for matched port %q", st.MatchedPort)
			}
		})
	}
}

func TestProbeMinkernelHintRequiresMinkernelRecipe(t *testing.T) {
	w := NewWatcher()
	w.Fastboot = &fakeFastboot{
		serials: []string{"MinKernel-msm8953"},
		vars:    map[string]string{"product": "product: MinKernel\n"},
	}
	w.Catalog = func() *catalog.Catalog { return testMinkernelCatalog(t) }
	w.MinkernelHint = func(string) string { return "samsung-jflte" }
	st := w.ProbeOnce(context.Background())
	if st.Fastboot == nil || !st.Fastboot.Minkernel {
		t.Fatalf("fastboot = %+v", st.Fastboot)
	}
	if st.MatchedPort != "" || st.Supported {
		t.Fatalf("matched non-Minkernel port: %q supported=%v", st.MatchedPort, st.Supported)
	}
}

func TestProbeStockFastbootMinkernelDeviceNotFlagged(t *testing.T) {
	w := NewWatcher()
	w.Fastboot = &fakeFastboot{
		serials: []string{"18002ff0"},
		vars:    map[string]string{"product": "product: daisy\n"},
	}
	w.Catalog = func() *catalog.Catalog { return testMinkernelCatalog(t) }
	st := w.ProbeOnce(context.Background())
	if st.State != StateFastboot || st.Fastboot == nil {
		t.Fatalf("state = %+v", st)
	}
	if st.Fastboot.Minkernel {
		t.Fatalf("stock fastboot flagged as MinKernel: %+v", st.Fastboot)
	}
	if st.MatchedPort != "xiaomi-daisy" {
		t.Fatalf("MatchedPort = %q, want xiaomi-daisy", st.MatchedPort)
	}
}

func TestProbeMinkernelPRPAndOSStatus(t *testing.T) {
	fb := &fakeFastboot{
		serials: []string{"MinKernel-msm8953"},
		vars:    map[string]string{"product": "product: MinKernel\n"},
		oems: map[string]string{
			"installedprp": "(bootloader) prp-version=0.0.46\nOKAY [  0.001s]\n",
			"installedos":  "(bootloader) os-installed=yes\nOKAY [  0.001s]\n",
		},
	}
	w := NewWatcher()
	w.Fastboot = fb
	w.Catalog = func() *catalog.Catalog { return testMinkernelCatalog(t) }
	w.MinkernelHint = func(string) string { return "xiaomi-daisy" }
	st := w.ProbeOnce(context.Background())
	if st.State != StateFastboot || st.Fastboot == nil || !st.Fastboot.Minkernel {
		t.Fatalf("state = %+v fastboot=%+v", st, st.Fastboot)
	}
	if !st.Fastboot.PRPInstalled || st.Fastboot.PRPVersion != "0.0.46" || !st.Fastboot.PRPChecked || !st.Fastboot.OSInstalled || !st.Fastboot.OSChecked {
		t.Fatalf("fastboot status = %+v", st.Fastboot)
	}
	if strings.Join(fb.oemCmds, ",") != "installedprp,installedos" {
		t.Fatalf("oem commands = %v", fb.oemCmds)
	}
	if st.MatchedPort != "xiaomi-daisy" || !st.Supported {
		t.Fatalf("matched = %q supported=%v", st.MatchedPort, st.Supported)
	}
}

func TestProbeMinkernelPRPAndOSFailReplies(t *testing.T) {
	fb := &fakeFastboot{
		serials: []string{"MinKernel-msm8953"},
		vars:    map[string]string{"product": "product: MinKernel\n"},
		oems: map[string]string{
			"installedprp": "FAILED (remote: 'no prp')\nfastboot: error: Command failed\n",
			"installedos":  "FAILED (remote: 'no bootable os')\nfastboot: error: Command failed\n",
		},
	}
	w := NewWatcher()
	w.Fastboot = fb
	w.Catalog = func() *catalog.Catalog { return testMinkernelCatalog(t) }
	w.MinkernelHint = func(string) string { return "xiaomi-daisy" }
	st := w.ProbeOnce(context.Background())
	if st.Fastboot == nil {
		t.Fatalf("state = %+v", st)
	}
	if st.Fastboot.PRPInstalled || st.Fastboot.PRPVersion != "" || st.Fastboot.PRPVersionUnreadable || !st.Fastboot.PRPChecked || st.Fastboot.OSInstalled || !st.Fastboot.OSChecked {
		t.Fatalf("failed probes should be reported absent: %+v", st.Fastboot)
	}
	if st.Error != "" {
		t.Fatalf("optional probe FAIL must not set state error: %q", st.Error)
	}
}

func TestProbeMinkernelPRPInvalidVersion(t *testing.T) {
	fb := &fakeFastboot{
		serials: []string{"MinKernel-msm8953"},
		vars:    map[string]string{"product": "product: MinKernel\n"},
		oems: map[string]string{
			"installedprp": "(bootloader) prp-version=invalid\nOKAY [  0.001s]\n",
			"installedos":  "(bootloader) os-installed=yes\nOKAY [  0.001s]\n",
		},
	}
	w := NewWatcher()
	w.Fastboot = fb
	w.Catalog = func() *catalog.Catalog { return testMinkernelCatalog(t) }
	w.MinkernelHint = func(string) string { return "xiaomi-daisy" }
	st := w.ProbeOnce(context.Background())
	if st.Fastboot == nil {
		t.Fatalf("state = %+v", st)
	}
	if !st.Fastboot.PRPInstalled || st.Fastboot.PRPVersion != "" || !st.Fastboot.PRPVersionUnreadable || !st.Fastboot.PRPChecked {
		t.Fatalf("malformed marker should be installed+unreadable: %+v", st.Fastboot)
	}
	if st.Error != "" {
		t.Fatalf("malformed marker must not set state error: %q", st.Error)
	}
}

func TestProbeMinkernelOEMTimeoutRecorded(t *testing.T) {
	fb := &fakeFastboot{
		serials: []string{"MinKernel-msm8953"},
		vars:    map[string]string{"product": "product: MinKernel\n"},
		oemHook: func(ctx context.Context, command string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		},
	}
	w := NewWatcher()
	w.Fastboot = fb
	w.Catalog = func() *catalog.Catalog { return testMinkernelCatalog(t) }
	w.MinkernelHint = func(string) string { return "xiaomi-daisy" }
	w.ProbeTimeout = 20 * time.Millisecond
	st := w.ProbeOnce(context.Background())
	if st.State != StateFastboot || st.Fastboot == nil {
		t.Fatalf("state = %+v", st)
	}
	if st.Fastboot.PRPInstalled || st.Fastboot.PRPChecked || !strings.Contains(st.Fastboot.PRPProbeError, "installedprp") || !strings.Contains(st.Fastboot.PRPProbeError, "timed out") {
		t.Fatalf("prp probe error = %+v", st.Fastboot)
	}
	if st.Fastboot.OSInstalled || st.Fastboot.OSChecked || !strings.Contains(st.Fastboot.OSProbeError, "installedos") {
		t.Fatalf("os probe error = %+v", st.Fastboot)
	}
	if st.Error != "" {
		t.Fatalf("optional probe timeout must not set state error: %q", st.Error)
	}
}

func TestStateFingerprintIncludesProbeDiagnostics(t *testing.T) {
	base := DeviceState{
		State: StateFastboot,
		Fastboot: &FastbootInfo{
			Serial: "MinKernel-msm8953", Product: "MinKernel", Minkernel: true,
			PRPInstalled: true, PRPVersion: "0.0.46", PRPChecked: true,
		},
	}
	same := base
	sameFB := *base.Fastboot
	same.Fastboot = &sameFB
	if stateFingerprint(base) != stateFingerprint(same) {
		t.Fatal("identical fastboot state must share a fingerprint")
	}
	unreadable := base
	unreadableFB := *base.Fastboot
	unreadableFB.PRPVersion = ""
	unreadableFB.PRPVersionUnreadable = true
	unreadable.Fastboot = &unreadableFB
	if stateFingerprint(base) == stateFingerprint(unreadable) {
		t.Fatal("unreadable version must change the fingerprint")
	}
	failed := base
	failedFB := *base.Fastboot
	failedFB.PRPProbeError = "installedprp: probe timed out after 2s"
	failed.Fastboot = &failedFB
	if stateFingerprint(base) == stateFingerprint(failed) {
		t.Fatal("probe error must change the fingerprint")
	}
}

func TestProbeMinkernelOEMUnsupportedLeavesUnchecked(t *testing.T) {
	fb := &fakeFastboot{
		serials: []string{"MinKernel-msm8953"},
		vars:    map[string]string{"product": "product: MinKernel\n"},
		oems: map[string]string{
			"installedprp": "FAILED (remote: 'not implemented in stage0')\nfastboot: error: Command failed\n",
			"installedos":  "FAILED (remote: 'unknown command')\nfastboot: error: Command failed\n",
		},
	}
	w := NewWatcher()
	w.Fastboot = fb
	w.Catalog = func() *catalog.Catalog { return testMinkernelCatalog(t) }
	w.MinkernelHint = func(string) string { return "xiaomi-daisy" }
	st := w.ProbeOnce(context.Background())
	if st.Fastboot == nil || st.Fastboot.PRPChecked || st.Fastboot.OSChecked {
		t.Fatalf("unknown command must leave status unchecked: %+v", st.Fastboot)
	}
	if !strings.Contains(st.Fastboot.PRPProbeError, "not implemented in stage0") || !strings.Contains(st.Fastboot.OSProbeError, "unknown command") {
		t.Fatalf("lost remote diagnostics: %+v", st.Fastboot)
	}
	if st.Fastboot.PRPInstalled || st.Fastboot.OSInstalled || st.Error != "" {
		t.Fatalf("unexpected flags/error: %+v", st)
	}
}

func TestProbeNonMinkernelSkipsOEM(t *testing.T) {
	fb := &fakeFastboot{
		serials: []string{"18002ff0"},
		vars:    map[string]string{"product": "product: daisy\n", "unlocked": "unlocked: yes\n"},
		oems: map[string]string{
			"installedprp": "FAILED (remote: 'no prp')\n",
			"installedos":  "FAILED (remote: 'no bootable os')\n",
		},
	}
	w := NewWatcher()
	w.Fastboot = fb
	w.Catalog = func() *catalog.Catalog { return testMinkernelCatalog(t) }
	st := w.ProbeOnce(context.Background())
	if st.State != StateFastboot || st.Fastboot == nil || st.Fastboot.Minkernel {
		t.Fatalf("state = %+v", st)
	}
	if len(fb.oemCmds) != 0 {
		t.Fatalf("stock fastboot was probed with oem commands: %v", fb.oemCmds)
	}
}

func TestParseFastbootOEMHelpers(t *testing.T) {
	cases := []struct {
		name        string
		out         string
		wantIn      bool
		wantVer     string
		wantUnread  bool
		wantChecked bool
	}{
		{"bootloader prefix", "(bootloader) prp-version=0.0.46\nOKAY [  0.001s]\n", true, "0.0.46", false, true},
		{"bare payload", "prp-version=0.0.46\nOKAY [  0.001s]\n", true, "0.0.46", false, true},
		{"crlf and spaces", "  (bootloader) prp-version = 0.0.46\r\nOKAY [ 0.001s]\r\n", true, "0.0.46", false, true},
		{"unknown version", "(bootloader) prp-version=unknown\nOKAY [ 0.001s]\n", true, "", true, true},
		{"empty marker", "prp-version=\nOKAY", true, "", true, true},
		{"malformed marker", "prp-version=garbage", true, "", true, true},
		{"invalid version", "(bootloader) prp-version=invalid\nOKAY [  0.001s]\n", true, "", true, true},
		{"no marker", "FAILED (remote: 'no prp')\nfastboot: error: Command failed\n", false, "", false, true},
		{"old firmware", "FAILED (remote: 'unknown command')\nfastboot: error: Command failed\n", false, "", false, false},
		{"transport noise", "usb_read failed: No such device\n", false, "", false, false},
		{"empty", "", false, "", false, false},
	}
	for _, tc := range cases {
		gotIn, gotVer, gotUnread, gotChecked := ParseFastbootPRPInstalled(tc.out)
		if gotIn != tc.wantIn || gotVer != tc.wantVer || gotUnread != tc.wantUnread || gotChecked != tc.wantChecked {
			t.Errorf("%s: installed=%v version=%q unreadable=%v checked=%v, want %v %q %v %v", tc.name, gotIn, gotVer, gotUnread, gotChecked, tc.wantIn, tc.wantVer, tc.wantUnread, tc.wantChecked)
		}
	}
	if ok, checked := ParseFastbootOSInstalled("(bootloader) os-installed=yes\nOKAY [  0.001s]\n"); !ok || !checked {
		t.Errorf("os-installed=yes: installed=%v checked=%v", ok, checked)
	}
	if ok, checked := ParseFastbootOSInstalled("(bootloader) os-installed = yes\r\nOKAY\r\n"); !ok || !checked {
		t.Errorf("os-installed=yes spaced: installed=%v checked=%v", ok, checked)
	}
	if ok, checked := ParseFastbootOSInstalled("FAILED (remote: 'no bootable os')\n"); ok || !checked {
		t.Errorf("no bootable os: installed=%v checked=%v", ok, checked)
	}
	if ok, checked := ParseFastbootOSInstalled("FAILED (remote: 'peacock_boot not found')\n"); ok || !checked {
		t.Errorf("peacock_boot not found: installed=%v checked=%v", ok, checked)
	}
	if ok, checked := ParseFastbootOSInstalled("(bootloader) os-installed=no\nOKAY [ 0.001s]\n"); ok || !checked {
		t.Errorf("os-installed=no: installed=%v checked=%v", ok, checked)
	}
	for _, out := range []string{
		"FAILED (remote: 'unknown command')\n",
		"usb_read failed: No such device\n",
		"",
	} {
		if ok, checked := ParseFastbootOSInstalled(out); ok || checked {
			t.Errorf("ParseFastbootOSInstalled(%q) = %v,%v, want false,false", out, ok, checked)
		}
	}
}

func TestParseFastbootHelpers(t *testing.T) {
	if got := ParseFastbootValue("product: daisy_global\n", "product"); got != "daisy_global" {
		t.Fatalf("ParseFastbootValue = %q", got)
	}
	if got := ParseFastbootValue("partition-size:lk2nd: 0x1e00000", "product"); got != "" {
		t.Fatalf("ParseFastbootValue(product) = %q", got)
	}
	if got := ParseFastbootUnlocked("unlocked: yes\n"); got != UnlockUnlocked {
		t.Fatalf("yes -> %s", got)
	}
	if got := ParseFastbootUnlocked("unlocked: no\n"); got != UnlockLocked {
		t.Fatalf("no -> %s", got)
	}
	if got := ParseFastbootUnlocked("???"); got != UnlockUnknown {
		t.Fatalf("unknown -> %s", got)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSysfsMTPProbe(t *testing.T) {
	root := t.TempDir()
	// Strong MTP match: class 6/1/1.
	writeFile(t, filepath.Join(root, "1-1", "idVendor"), "2717\n")
	writeFile(t, filepath.Join(root, "1-1", "idProduct"), "ff40\n")
	writeFile(t, filepath.Join(root, "1-1", "manufacturer"), "Xiaomi\n")
	writeFile(t, filepath.Join(root, "1-1", "product"), "Mi A2 Lite\n")
	writeFile(t, filepath.Join(root, "1-1", "serial"), "abc123\n")
	writeFile(t, filepath.Join(root, "1-1:1.0", "bInterfaceClass"), "06\n")
	writeFile(t, filepath.Join(root, "1-1:1.0", "bInterfaceSubClass"), "01\n")
	writeFile(t, filepath.Join(root, "1-1:1.0", "bInterfaceProtocol"), "01\n")
	// Unrelated hub.
	writeFile(t, filepath.Join(root, "2-0:1.0", "bInterfaceClass"), "09\n")
	writeFile(t, filepath.Join(root, "2-0", "idVendor"), "1d6b\n")
	writeFile(t, filepath.Join(root, "2-0", "idProduct"), "0002\n")

	p := &SysfsMTPProbe{Root: root}
	info, err := p.Probe(context.Background())
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if info == nil {
		t.Fatal("Probe = nil")
	}
	want := &MTPInfo{VID: "2717", PID: "ff40", Manufacturer: "Xiaomi", Product: "Mi A2 Lite", Serial: "abc123", MTPInterface: true}
	if !reflect.DeepEqual(info, want) {
		t.Fatalf("info = %+v, want %+v", info, want)
	}
}

func TestSysfsMTPProbeVIDFallbackAndEmpty(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "1-1", "idVendor"), "04e8")
	writeFile(t, filepath.Join(root, "1-1", "idProduct"), "6860")
	writeFile(t, filepath.Join(root, "1-1", "product"), "Galaxy S4")
	info, err := (&SysfsMTPProbe{Root: root}).Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info == nil || info.Minkernel || info.MTPInterface || info.Manufacturer != "Samsung" || info.Product != "Galaxy S4" {
		t.Fatalf("info = %+v", info)
	}

	empty := t.TempDir()
	writeFile(t, filepath.Join(empty, "1-1", "idVendor"), "1d6b")
	info, err = (&SysfsMTPProbe{Root: empty}).Probe(context.Background())
	if err != nil || info != nil {
		t.Fatalf("empty probe = %+v, %v", info, err)
	}
}

func TestNetProbe(t *testing.T) {
	sysNet := t.TempDir()
	writeFile(t, filepath.Join(sysNet, "lo", "address"), "00:00:00:00:00:00\n")
	writeFile(t, filepath.Join(sysNet, "rndis0", "address"), RNDISGadgetMAC+"\n")

	var argvLog [][]string
	probe := NewNetProbe()
	probe.interfaces = nil
	probe.EnsureAddress = true
	probe.SysNetRoot = sysNet
	probe.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != DefaultPRPAddr {
			t.Fatalf("dial addr = %q", addr)
		}
		client, server := net.Pipe()
		go func() {
			server.Write([]byte("SSH-2.0-dropbear_2022.83\r\n"))
			server.Close()
		}()
		return client, nil
	}
	probe.Run = func(ctx context.Context, argv ...string) ([]byte, error) {
		argvLog = append(argvLog, append([]string(nil), argv...))
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "addr show dev rndis0"):
			return nil, errors.New("exit status 1") // no address yet
		case strings.Contains(joined, "ip addr add"):
			return []byte("RTNETLINK answers: File exists"), errors.New("exit status 2")
		}
		return nil, nil
	}
	info, err := probe.Probe(context.Background())
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if info == nil || info.Address != DefaultPRPAddr || !info.Dropbear || !strings.Contains(info.Banner, "dropbear") {
		t.Fatalf("info = %+v", info)
	}
	wantCalls := [][]string{
		{"ip", "-4", "-o", "addr", "show", "dev", "rndis0"},
		{"sudo", "ip", "link", "set", "dev", "rndis0", "up"},
		{"sudo", "ip", "addr", "add", DefaultHostIP, "dev", "rndis0"},
	}
	if !reflect.DeepEqual(argvLog, wantCalls) {
		t.Fatalf("calls = %v, want %v", argvLog, wantCalls)
	}
}

func TestNetProbeSkipsWithoutRNDIS(t *testing.T) {
	probe := NewNetProbe()
	probe.interfaces = nil
	probe.SysNetRoot = t.TempDir()
	dialed := false
	probe.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialed = true
		return nil, errors.New("no route")
	}
	info, err := probe.Probe(context.Background())
	if err != nil || info != nil {
		t.Fatalf("Probe = %+v, %v", info, err)
	}
	if dialed {
		t.Fatal("probe must not dial without RNDIS interface")
	}
}

func TestEnsureRNDISAlreadyConfigured(t *testing.T) {
	var calls [][]string
	run := func(ctx context.Context, argv ...string) ([]byte, error) {
		calls = append(calls, append([]string(nil), argv...))
		return []byte("3: usb0    inet 172.16.42.30/24 scope global usb0\n"), nil
	}
	if err := EnsureRNDIS(context.Background(), "usb0", run); err != nil {
		t.Fatalf("EnsureRNDIS: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %v", calls)
	}
}

func TestManualCheckRunsBetweenPolls(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	w := NewWatcher()
	w.Interval = time.Hour
	w.Debounce = 0
	checks := make(chan chan DeviceState, 1)
	w.Checks = checks
	reply := make(chan DeviceState, 1)
	checks <- reply
	go w.Run(ctx)
	select {
	case got := <-reply:
		if got.State != StateNone {
			t.Fatalf("unexpected manual check result: %v", got.State)
		}
	case <-ctx.Done():
		t.Fatal("manual probe did not complete between polls")
	}
}

func TestWatcherDebounceAndFlickerSuppression(t *testing.T) {
	now := time.Unix(1000, 0)
	w := NewWatcher()
	w.Debounce = 700 * time.Millisecond
	w.nowFn = func() time.Time { return now }
	mtp := &fakeMTP{}
	w.MTP = mtp

	var events []DeviceState
	w.OnState = func(s DeviceState) { events = append(events, s) }

	ctx := context.Background()
	// Initial none state must also be stable for the debounce window.
	if _, emitted := w.Step(ctx); emitted {
		t.Fatal("initial step emitted before debounce")
	}
	now = now.Add(700 * time.Millisecond)
	if st, emitted := w.Step(ctx); !emitted || st.State != StateNone {
		t.Fatalf("initial emit: %+v emitted=%v", st, emitted)
	}

	// Candidate MTP appears, then disappears before debounce -> no flicker.
	now = now.Add(time.Second)
	mtp.set(&MTPInfo{VID: "2717", Product: "Mi A2 Lite"})
	if _, emitted := w.Step(ctx); emitted {
		t.Fatal("MTP emitted immediately")
	}
	now = now.Add(300 * time.Millisecond)
	mtp.set(nil)
	if _, emitted := w.Step(ctx); emitted {
		t.Fatal("MTP emitted after flicker back to none")
	}
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}

	// MTP appears again and stays stable for 700ms.
	now = now.Add(200 * time.Millisecond)
	mtp.set(&MTPInfo{VID: "2717", Product: "Mi A2 Lite"})
	if _, emitted := w.Step(ctx); emitted {
		t.Fatal("MTP emitted too early")
	}
	now = now.Add(500 * time.Millisecond)
	if _, emitted := w.Step(ctx); emitted {
		t.Fatal("MTP emitted before debounce elapsed")
	}
	now = now.Add(200 * time.Millisecond)
	st, emitted := w.Step(ctx)
	if !emitted || st.State != StateMTP {
		t.Fatalf("MTP emit: %+v emitted=%v", st, emitted)
	}
	if len(events) != 2 || events[1].State != StateMTP {
		t.Fatalf("events = %+v", events)
	}
	// Stable state does not re-emit.
	now = now.Add(time.Second)
	if _, emitted := w.Step(ctx); emitted {
		t.Fatal("stable state re-emitted")
	}
}

type blockingPRP struct {
	release chan struct{}
}

func (b *blockingPRP) Probe(ctx context.Context) (*PRPInfo, error) {
	<-b.release
	return nil, nil
}

type countingFastboot struct {
	fakeFastboot
	devicesCalls int
}

func (c *countingFastboot) Devices(ctx context.Context) ([]string, error) {
	c.devicesCalls++
	return c.fakeFastboot.Devices(ctx)
}

func TestProbeTimeoutKeepsWatcherMoving(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	w := NewWatcher()
	w.PRP = &blockingPRP{release: release}
	w.Fastboot = &fakeFastboot{
		serials: []string{"FBSER"},
		vars:    map[string]string{"product": "product: daisy"},
	}
	w.ProbeTimeout = 30 * time.Millisecond

	start := time.Now()
	st := w.ProbeOnce(context.Background())
	elapsed := time.Since(start)
	if st.State != StateFastboot || st.Fastboot == nil || st.Fastboot.Product != "daisy" {
		t.Fatalf("state after PRP probe timeout = %+v", st)
	}
	if elapsed > time.Second {
		t.Fatalf("ProbeOnce took %v, want bounded by ProbeTimeout", elapsed)
	}

	w.Fastboot = nil
	st = w.ProbeOnce(context.Background())
	if st.State != StateNone || !strings.Contains(st.Error, "probe timed out after 30ms") {
		t.Fatalf("timed-out probe state = %+v", st)
	}
}

func TestProbeSkipFastbootHandsTransportToFlash(t *testing.T) {
	fb := &countingFastboot{fakeFastboot: fakeFastboot{
		serials: []string{"FBSER"},
		vars:    map[string]string{"product": "product: daisy"},
	}}
	skip := true
	w := NewWatcher()
	w.Fastboot = fb
	w.SkipFastboot = func() bool { return skip }

	if st := w.ProbeOnce(context.Background()); st.State != StateNone || fb.devicesCalls != 0 {
		t.Fatalf("skipped fastboot probe state = %+v devicesCalls=%d", st, fb.devicesCalls)
	}
	skip = false
	if st := w.ProbeOnce(context.Background()); st.State != StateFastboot || fb.devicesCalls != 1 {
		t.Fatalf("fastboot probe state = %+v devicesCalls=%d", st, fb.devicesCalls)
	}
}

func TestSysfsMinkernel(t *testing.T) {
	for _, tc := range []struct{ product, serial, manufacturer string }{
		{"MinKernel", "MinKernel-msm8953", "MinKernel"}, {"MimKermel23", "GUCINNG6FAVW99OR", ""}, {"OKAYMimKermel23", "mtk", ""}, {"", "MinKernel-ginkgo", ""}, {"", "", "MinKernel"},
	} {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "1-1", "idVendor"), "04e8")
		for name, value := range map[string]string{"idVendor": "18d1", "idProduct": "4ee0", "product": tc.product, "serial": tc.serial, "manufacturer": tc.manufacturer} {
			writeFile(t, filepath.Join(root, "1-9", name), value)
		}
		for name, value := range map[string]string{"bInterfaceClass": "ff", "bInterfaceSubClass": "42", "bInterfaceProtocol": "03"} {
			writeFile(t, filepath.Join(root, "1-9:1.0", name), value)
		}
		info, err := probeMTPRoot(root)
		if err != nil || info == nil || !info.Minkernel || info.MTPInterface || info.PID != "4ee0" {
			t.Fatalf("%+v: %+v %v", tc, info, err)
		}
	}
}

func TestMinkernelUSBStatus(t *testing.T) {
	for _, tc := range []struct{ serial, hint, want string }{
		{"MinKernel-msm8953", "xiaomi-daisy", "xiaomi-daisy"}, {"MinKernel-ginkgo", "", "xiaomi-ginkgo"}, {"mtk", "samsung-jflte", ""},
	} {
		w := NewWatcher()
		w.Catalog = func() *catalog.Catalog { return testMinkernelCatalog(t) }
		w.MinkernelHint = func(string) string { return tc.hint }
		w.MTP = &fakeMTP{info: &MTPInfo{Minkernel: true, Serial: tc.serial, VID: "2717"}}
		w.Fastboot = &fakeFastboot{oems: map[string]string{"installedprp": "prp-version=0.0.45-1", "installedos": "os-installed=yes"}}
		st := w.ProbeOnce(context.Background())
		if st.State != StateMTP || st.MatchedPort != tc.want || st.Supported != (tc.want != "") || st.Fastboot == nil || st.Fastboot.PRPVersion != "0.0.45-1" || !st.Fastboot.OSInstalled {
			t.Fatalf("%+v: %+v %+v", tc, st, st.Fastboot)
		}
		before := stateFingerprint(st)
		st.MTP.Minkernel = false
		if before == stateFingerprint(st) {
			t.Fatal("missing USB flag")
		}
		st.MTP.Minkernel = true
		w.SkipFastboot = func() bool { return true }
		skipped := w.ProbeOnce(context.Background())
		if skipped.Fastboot.PRPChecked || stateFingerprint(skipped) == before {
			t.Fatal("expected distinct unchecked status")
		}
	}
}

func TestHostFastbootFirstPoll(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fastboot")
	script := `#!/bin/sh
case "$*" in
  devices) echo "MinKernel-daisy fastboot" ;;
  "-s MinKernel-daisy getvar product") echo "product: MinKernel" >&2 ;;
  "-s MinKernel-daisy oem installedprp") echo "(bootloader) prp-version=0.0.47" >&2 ;;
  "-s MinKernel-daisy oem installedos") echo "FAILED (remote: 'no bootable os')" >&2; exit 1 ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	p := &PipelineFastbootProbe{HostPath: path}
	w := NewWatcher()
	w.Fastboot = p
	st, ok := w.Step(context.Background())
	if !ok || st.Fastboot == nil || st.Fastboot.PRPVersion != "0.0.47" || !st.Fastboot.OSChecked || st.Fastboot.OSInstalled {
		t.Fatalf("first poll %+v", st.Fastboot)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 'no permissions fastboot'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	called := false
	p.Root = func() (string, error) { called = true; return "", errNotReady }
	if serials, err := p.Devices(context.Background()); !called || err != nil || len(serials) != 0 {
		t.Fatalf("fallback: %t %v %v", called, serials, err)
	}
	if _, ok := p.hostQuery(context.Background(), "MinKernel-daisy", "getvar", "product"); ok {
		t.Fatal("stale host serial")
	}
}

func TestSetupBannerOverRNDIS(t *testing.T) {
	for _, banner := range []string{"Peacock-OOBE/1\n", "Other server\n"} {
		p := NewNetProbe()
		p.Interface = "usb0"
		p.EnsureAddress = false
		p.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr == DefaultPRPAddr {
				return nil, errors.New("no ssh")
			}
			if addr != "172.16.42.1:4242" {
				return nil, errors.New("unexpected address")
			}
			a, b := net.Pipe()
			go func() { defer b.Close(); b.Write([]byte(banner)) }()
			return a, nil
		}
		w := NewWatcher()
		w.PRP = p
		st := w.ProbeOnce(context.Background())
		if (st.State == StateOOBE) != (banner == "Peacock-OOBE/1\n") || st.PRP != nil {
			t.Fatalf("%q: %+v", banner, st)
		}
	}
}

func TestDaisyVersionProbe(t *testing.T) {
	for _, tt := range []struct {
		out, want string
		ok        bool
	}{
		{"minkernel-version: \nFinished. Total time: 0.002s\n", "", true},
		{"minkernel-version: 0.0.22\r\n", "0.0.22", true},
		{"FAILED (remote: unknown)", "", false}, {"", "", false}, {"minkernel-version: garbage", "", false},
	} {
		v, ok := parseMinkernelVersion(tt.out)
		if v != tt.want || ok != tt.ok {
			t.Fatalf("%q: %q %t", tt.out, v, ok)
		}
	}
}

func TestPausedFastbootDoesNotReportDaisyAsMTP(t *testing.T) {
	root := t.TempDir()
	for name, value := range map[string]string{"idVendor": "18d1", "idProduct": "d00d", "product": "Android", "serial": "daisy-test-serial"} {
		writeFile(t, filepath.Join(root, "1-9", name), value)
	}
	for name, value := range map[string]string{"bInterfaceClass": "ff", "bInterfaceSubClass": "42", "bInterfaceProtocol": "03"} {
		writeFile(t, filepath.Join(root, "1-9:1.0", name), value)
	}
	w := NewWatcher()
	w.MTP = &SysfsMTPProbe{Root: root}
	w.SkipFastboot = func() bool { return true }
	if st := w.ProbeOnce(context.Background()); st.State != StateNone {
		t.Fatalf("paused fastboot misclassified: %+v", st)
	}
}

func TestNativeRNDISDiscovery(t *testing.T) {
	mac, err := net.ParseMAC(RNDISGadgetMAC)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		flags net.Flags
		ssh   bool
		want  string
	}{
		{"disconnected", 0, false, StateNone},
		{"recovery", net.FlagUp, true, StatePRP},
		{"first boot", net.FlagUp, false, StateOOBE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewNetProbe()
			p.EnsureAddress = false
			p.interfaces = func() ([]net.Interface, error) {
				return []net.Interface{
					{Name: "Wi-Fi", Flags: net.FlagUp},
					{Name: "Ethernet 2", Flags: tc.flags, HardwareAddr: mac},
				}, nil
			}
			p.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
				if tc.flags == 0 {
					t.Error("dialed with disconnected adapter")
				}
				banner := "Peacock-OOBE/1\n"
				if addr == DefaultPRPAddr {
					if !tc.ssh {
						return nil, errors.New("connection refused")
					}
					banner = "SSH-2.0-dropbear\r\n"
				}
				a, b := net.Pipe()
				go func() { defer b.Close(); b.Write([]byte(banner)) }()
				return a, nil
			}
			w := NewWatcher()
			w.PRP = p
			if got := w.ProbeOnce(context.Background()); got.State != tc.want {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestPortableUSBInfo(t *testing.T) {
	const id = `USB\VID_18D1&PID_4EE2&MI_00\7&123&0&0000`
	for _, compat := range []string{`USB\MS_COMP_MTP`, `USB\Class_06&SubClass_01&Prot_01`} {
		got := portableUSBInfo(id, []string{compat})
		if got == nil || got.VID != "18d1" || got.PID != "4ee2" || got.Serial != "" || !got.MTPInterface {
			t.Fatalf("got %+v", got)
		}
	}
	if portableUSBInfo(id, []string{`USB\Class_FF&SubClass_42&Prot_03`}) != nil {
		t.Fatal("fastboot mistaken for MTP")
	}
}
