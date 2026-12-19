package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"peacock/internal/catalog"
	"peacock/internal/devicewatch"
)

const flashGuardCatalogTOML = `schema = 1
channel = "edge"

[[device]]
port = "xiaomi-daisy"
name = "Xiaomi Mi A2 Lite"
manufacturer = "Xiaomi"
arch = "aarch64"
status = "stable"
codenames = ["daisy"]
flash_method = "fastboot-bootimg"
bootloader = { kind = "minkernel", image = "mk/xiaomi-daisy" }
flash = { boot_partition = "boot", partitions = ["recovery"], require_product = "MinKernel" }

[[device]]
port = "legacy-phone"
name = "Legacy Phone"
manufacturer = "Example"
arch = "aarch64"
status = "stable"
codenames = ["legacy"]
flash_method = "fastboot-bootimg"
bootloader = { kind = "lk2nd" }
flash = { partitions = ["recovery"] }

[[device]]
port = "qemu-phone"
name = "QEMU Phone"
arch = "aarch64"
flash_method = "qemu"

[[device]]
port = "minkernel-no-part"
name = "MinKernel No Part"
arch = "aarch64"
flash_method = "fastboot-bootimg"
bootloader = { kind = "minkernel" }
flash = { partitions = ["recovery"] }

[[device]]
port = "minkernel-adb"
name = "MinKernel ADB"
arch = "aarch64"
flash_method = "adb-dd"
bootloader = { kind = "minkernel" }
flash = { boot_partition = "boot" }

[[device]]
port = "legacy-no-method"
name = "Legacy No Method"
arch = "aarch64"
flash_method = ""
`

func newFlashGuardApp(t *testing.T) *App {
	t.Helper()
	cat, err := catalog.ParseCatalog([]byte(flashGuardCatalogTOML))
	if err != nil {
		t.Fatalf("ParseCatalog: %v", err)
	}
	a := NewApp()
	a.catalogData = cat
	a.minkernelHints = newMinkernelHintStore(filepath.Join(t.TempDir(), "hints.json"))
	t.Cleanup(func() {
		a.flashTaskMu.Lock()
		for id, cancel := range a.flashTasks {
			cancel()
			delete(a.flashTasks, id)
		}
		a.flashTaskMu.Unlock()
	})
	return a
}

func TestStartFlashMinkernelGuards(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*App)
		port  string
		want  string
	}{
		{"empty port", nil, "", "port is required"},
		{"busy", func(a *App) {
			a.flashTaskMu.Lock()
			a.flashTasks["in-flight"] = func() {}
			a.flashTaskMu.Unlock()
		}, "xiaomi-daisy", "already running"},
		{"unknown port", nil, "missing-port", "not in the signed catalog"},
		{"not minkernel recipe", nil, "legacy-phone", "does not use MinKernel"},
		{"not fastboot method", nil, "minkernel-adb", "does not use fastboot"},
		{"no boot partition", nil, "minkernel-no-part", "no boot_partition"},
		{"already flashed", func(a *App) { a.markMinkernelFlashed("xiaomi-daisy") }, "xiaomi-daisy", "already flashed"},
		{"prp state", func(a *App) {
			a.deviceMu.Lock()
			a.deviceState = devicewatch.DeviceState{State: devicewatch.StatePRP}
			a.deviceMu.Unlock()
		}, "xiaomi-daisy", "PRP recovery"},
		{"minkernel fastboot product", func(a *App) {
			a.deviceMu.Lock()
			a.deviceState = devicewatch.DeviceState{
				State:    devicewatch.StateFastboot,
				Fastboot: &devicewatch.FastbootInfo{Product: "MimKermel23"},
			}
			a.deviceMu.Unlock()
		}, "xiaomi-daisy", "MinKernel is already running"},
		{"minkernel fastboot serial", func(a *App) {
			a.deviceMu.Lock()
			a.deviceState = devicewatch.DeviceState{
				State:    devicewatch.StateFastboot,
				Fastboot: &devicewatch.FastbootInfo{Serial: "MinKernel-msm8953"},
			}
			a.deviceMu.Unlock()
		}, "xiaomi-daisy", "MinKernel is already running"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newFlashGuardApp(t)
			if tc.setup != nil {
				tc.setup(a)
			}
			id, err := a.StartFlashMinkernel(tc.port)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("StartFlashMinkernel(%q) = (%q, %v), want error containing %q", tc.port, id, err, tc.want)
			}
			if id != "" {
				t.Fatalf("task id = %q on rejected start", id)
			}
		})
	}
}

func TestStartFlashPRPGuards(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(*App)
		port   string
		method string
		want   string
	}{
		{"empty port", nil, "", "", "port is required"},
		{"busy", func(a *App) {
			a.flashTaskMu.Lock()
			a.flashTasks["in-flight"] = func() {}
			a.flashTaskMu.Unlock()
		}, "xiaomi-daisy", "", "already running"},
		{"unknown port", nil, "missing-port", "", "not in the signed catalog"},
		{"no flash method", nil, "legacy-no-method", "", "has no flash_method"},
		{"qemu", nil, "qemu-phone", "", "qemu targets cannot be flashed over USB"},
		{"minkernel wrong method", nil, "xiaomi-daisy", "adb-dd", "installs PRP from MinKernel fastboot"},
		{"legacy unsupported method", nil, "legacy-phone", "weird", "unsupported flash method"},
		{"prp state", func(a *App) {
			a.deviceMu.Lock()
			a.deviceState = devicewatch.DeviceState{State: devicewatch.StatePRP}
			a.deviceMu.Unlock()
		}, "xiaomi-daisy", "", "already in PRP recovery"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newFlashGuardApp(t)
			if tc.setup != nil {
				tc.setup(a)
			}
			id, err := a.StartFlashPRP(tc.port, tc.method)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("StartFlashPRP(%q, %q) = (%q, %v), want error containing %q", tc.port, tc.method, id, err, tc.want)
			}
			if id != "" {
				t.Fatalf("task id = %q on rejected start", id)
			}
		})
	}
}

func TestFlashTaskReservationAndMinkernelTracking(t *testing.T) {
	a := newFlashGuardApp(t)
	if a.flashBusy() {
		t.Fatal("fresh app reports a flash in progress")
	}
	if err := a.reserveFlashTask("one", func() {}); err != nil {
		t.Fatalf("reserve first task: %v", err)
	}
	if !a.flashBusy() {
		t.Fatal("flashBusy false after reserving task")
	}
	cancelled := false
	if err := a.reserveFlashTask("two", func() { cancelled = true }); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("reserve second task = %v, want busy error", err)
	}
	if !cancelled {
		t.Fatal("rejected task cancel func was not called")
	}
	if _, err := a.StartFlashMinkernel("xiaomi-daisy"); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("StartFlashMinkernel while busy = %v", err)
	}
	a.unregisterFlashTask("one")
	if a.flashBusy() {
		t.Fatal("flashBusy true after unregistering task")
	}
	if a.minkernelAlreadyFlashed("xiaomi-daisy") {
		t.Fatal("MinKernel unexpectedly marked flashed")
	}
	a.markMinkernelFlashed("xiaomi-daisy")
	if !a.minkernelAlreadyFlashed("xiaomi-daisy") {
		t.Fatal("MinKernel flash not recorded")
	}
	a.markMinkernelFlashed("  ")
	if a.minkernelAlreadyFlashed("") {
		t.Fatal("blank port was recorded")
	}
}

func TestFlashMethodLabelHidesRecipeNames(t *testing.T) {
	cases := map[string]string{
		"fastboot-bootimg": "fastboot",
		"fastboot":         "fastboot",
		"adb-dd":           "ADB",
		"heimdall":         "Download Mode",
		"custom":           "custom",
	}
	for method, want := range cases {
		if got := flashMethodLabel(method); got != want {
			t.Errorf("flashMethodLabel(%q) = %q, want %q", method, got, want)
		}
	}
}

func TestWaitFastbootMinkernelQueriesProductEveryPoll(t *testing.T) {
	var queries []string
	got, ok := waitFastbootMinkernelWith(
		context.Background(),
		time.Second,
		func(context.Context) ([]string, error) { return []string{"MinKernel-msm8953"}, nil },
		func(_ context.Context, serial, key string) (string, error) {
			queries = append(queries, serial+":"+key)
			return "product: not-minikernel\n", nil
		},
	)
	if !ok || got != "MinKernel-msm8953" {
		t.Fatalf("wait result = (%q, %v), want MinKernel serial match", got, ok)
	}
	if len(queries) != 1 || queries[0] != "MinKernel-msm8953:product" {
		t.Fatalf("getvar queries = %v, want getvar product sent even for MinKernel serial", queries)
	}

	queries = nil
	got, ok = waitFastbootMinkernelWith(
		context.Background(),
		time.Second,
		func(context.Context) ([]string, error) { return []string{"FB123"}, nil },
		func(_ context.Context, serial, key string) (string, error) {
			queries = append(queries, serial+":"+key)
			return "product: MimKermel23\n", nil
		},
	)
	if !ok || got != "FB123" {
		t.Fatalf("product match result = (%q, %v)", got, ok)
	}
	if len(queries) != 1 || queries[0] != "FB123:product" {
		t.Fatalf("product probe queries = %v", queries)
	}

	start := time.Now()
	queries = nil
	got, ok = waitFastbootMinkernelWith(
		context.Background(),
		25*time.Millisecond,
		func(context.Context) ([]string, error) { return []string{"FB123"}, nil },
		func(_ context.Context, serial, key string) (string, error) {
			queries = append(queries, serial+":"+key)
			return "product: daisy\n", nil
		},
	)
	if ok || got != "" {
		t.Fatalf("non-MinKernel wait result = (%q, %v), want timeout", got, ok)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("wait timeout took %v, want bounded", time.Since(start))
	}
	if len(queries) == 0 {
		t.Fatal("wait did not query product for non-MinKernel serial")
	}
}

func TestMinKernelActionGuards(t *testing.T) {
	a := newFlashGuardApp(t)
	const port = "xiaomi-daisy"
	for _, action := range []func(string) error{a.ContinueMinkernelBoot, a.RebootPRPRecovery} {
		a.flashTasks["busy"] = func() {}
		if err := action(port); err == nil || !strings.Contains(err.Error(), "already running") {
			t.Fatal(err)
		}
		delete(a.flashTasks, "busy")
		for _, st := range []devicewatch.DeviceState{
			{State: "adb", MatchedPort: port},
			{State: "fastboot", MatchedPort: port, Fastboot: &devicewatch.FastbootInfo{Serial: "stock"}},
			{State: "fastboot", MatchedPort: "legacy-phone", Fastboot: &devicewatch.FastbootInfo{Serial: "usb", Minkernel: true}},
			{State: "mtp", MatchedPort: "minkernel-no-part", MTP: &devicewatch.MTPInfo{Serial: "usb", Minkernel: true}},
		} {
			a.deviceState = st
			target := port
			if st.MatchedPort == "legacy-phone" {
				target = st.MatchedPort
			}
			if err := action(target); err == nil || a.flashBusy() {
				t.Fatalf("%+v: %v", st, err)
			}
		}
	}
	a.deviceState = devicewatch.DeviceState{State: "mtp", MatchedPort: port, MTP: &devicewatch.MTPInfo{Serial: "usb", Minkernel: true}, Fastboot: &devicewatch.FastbootInfo{Serial: "usb", Minkernel: true, OSChecked: true, PRPChecked: true, PRPInstalled: true, PRPVersion: "0.0.45-1"}}
	if err := a.ContinueMinkernelBoot(port); err == nil || !strings.Contains(err.Error(), "no bootable") || a.flashBusy() {
		t.Fatal(err)
	}
	if _, err := a.StartFlashMinkernel(port); err == nil || strings.Contains(err.Error(), "debugging") || !strings.Contains(err.Error(), "already running") {
		t.Fatal(err)
	}
	info := a.GetPRPRecoveryInfo("")
	if info.Status != "unavailable" || info.InstalledVersion != "0.0.45-1" || info.Error == "" {
		t.Fatal(info)
	}
}

func TestPRPRecoveryStatus(t *testing.T) {
	info := PRPRecoveryInfo{LatestVersion: "0.0.47-1"}
	check := func(want string) {
		t.Helper()
		if info.classify() != want {
			t.Fatalf("%+v: want %s", info, want)
		}
	}
	check("unknown")
	info.PRPChecked = true
	check("not_installed")
	info.Installed = true
	check("unreadable")
	info.InstalledVersion = "0.0.45-1"
	check("outdated")
	info.InstalledVersion = "0.0.47"
	check("current")
	info.InstalledVersion = "0.0.47-1"
	info.LatestVersion = "0.0.47-2"
	check("outdated")
	info.LatestVersion = "0.0.47-1"
	check("current")
	info.InstalledVersion = "0.0.48-1"
	check("current")
	info.VersionUnreadable = true
	check("unreadable")
}
