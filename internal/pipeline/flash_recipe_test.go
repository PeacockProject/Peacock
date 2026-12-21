package pipeline

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"peacock/internal/catalog"
)

type toolCall struct {
	tool string
	args []string
}

type fakeToolRunner struct {
	calls   []toolCall
	respond func(ctx context.Context, tool string, args []string) ([]byte, []byte, error)
}

func (f *fakeToolRunner) Run(ctx context.Context, tool string, args ...string) ([]byte, []byte, error) {
	cp := append([]string(nil), args...)
	f.calls = append(f.calls, toolCall{tool: tool, args: cp})
	if f.respond != nil {
		return f.respond(ctx, tool, cp)
	}
	return nil, nil, nil
}

func (f *fakeToolRunner) has(tool string, args ...string) bool {
	for _, c := range f.calls {
		if c.tool == tool && reflect.DeepEqual(c.args, args) {
			return true
		}
	}
	return false
}

func (f *fakeToolRunner) count(tool string) int {
	n := 0
	for _, c := range f.calls {
		if c.tool == tool {
			n++
		}
	}
	return n
}

func hasArgContaining(args []string, sub string) bool {
	for _, a := range args {
		if strings.Contains(a, sub) {
			return true
		}
	}
	return false
}

func writeTempImage(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFlashFastbootSimple(t *testing.T) {
	img := writeTempImage(t, "prp.img", []byte("fake recovery"))
	runner := &fakeToolRunner{}
	runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		if tool == "fastboot" && hasArgContaining(args, "getvar") && args[len(args)-1] == "product" {
			// fastboot historically prints getvar results on stderr and exits 1.
			return nil, []byte("product: MinKernel\nfinished. total time: 0.001s\n"), errors.New("exit status 1")
		}
		return nil, nil, nil
	}
	plan := FlashPlan{
		Method: "fastboot-bootimg",
		Recipe: catalog.FlashRecipe{
			Partitions:     []string{"recovery"},
			RequireProduct: "MinKernel",
			SetActive:      "a",
		},
		Image:  img,
		Reboot: "system",
	}
	var logs []string
	var phases []string
	err := runFlashPlan(context.Background(), runner, "SER123", plan, func(phase string, pct int, msg string) {
		phases = append(phases, phase)
	}, func(line string) { logs = append(logs, line) })
	if err != nil {
		t.Fatalf("runFlashPlan: %v", err)
	}
	if !runner.has("fastboot", "-s", "SER123", "getvar", "product") {
		t.Fatalf("missing getvar product: %+v", runner.calls)
	}
	if !runner.has("fastboot", "-s", "SER123", "flash", "recovery", img) {
		t.Fatalf("missing flash recovery: %+v", runner.calls)
	}
	if !runner.has("fastboot", "-s", "SER123", "set_active", "a") {
		t.Fatalf("missing set_active: %+v", runner.calls)
	}
	if !runner.has("fastboot", "-s", "SER123", "reboot") {
		t.Fatalf("missing reboot: %+v", runner.calls)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "flashing "+img+" -> recovery") {
		t.Fatalf("logs missing flash line: %v", logs)
	}
	if len(phases) == 0 || phases[len(phases)-1] != "done" {
		t.Fatalf("phases = %v", phases)
	}
}

func TestFlashFastbootProductMismatch(t *testing.T) {
	img := writeTempImage(t, "prp.img", []byte("fake recovery"))
	runner := &fakeToolRunner{}
	runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		return nil, []byte("product: stockrom\n"), nil
	}
	plan := FlashPlan{
		Method: "fastboot-bootimg",
		Recipe: catalog.FlashRecipe{Partitions: []string{"recovery"}, RequireProduct: "MinKernel"},
		Image:  img,
	}
	err := runFlashPlan(context.Background(), runner, "SER", plan, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "fastboot product is not MinKernel") {
		t.Fatalf("err = %v, want product mismatch", err)
	}
	for _, c := range runner.calls {
		if hasArgContaining(c.args, "flash") {
			t.Fatalf("flash must not run on product mismatch: %+v", c)
		}
	}
}

func TestFlashFastbootSplitBoot(t *testing.T) {
	img := writeTempImage(t, "prp.img", []byte("fake recovery"))
	bootImg := writeTempImage(t, "lk2nd.img", []byte("lk2nd image"))
	runner := &fakeToolRunner{}
	runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "getvar partition-size:lk2nd"):
			return nil, []byte("partition-size:lk2nd: 0x1e00000\n"), nil
		case strings.Contains(joined, "set_active"):
			return nil, []byte("set_active not supported"), errors.New("exit status 1")
		}
		return nil, nil, nil
	}
	plan := FlashPlan{
		Method: "fastboot-bootimg",
		Recipe: catalog.FlashRecipe{
			LK2NDSplitBoot: true,
			BootPartition:  "boot",
			LK2NDPartition: "lk2nd",
			SetActive:      "a",
		},
		Image:           img,
		BootloaderImage: bootImg,
	}
	var logs []string
	err := runFlashPlan(context.Background(), runner, "SER", plan, nil, func(l string) { logs = append(logs, l) })
	if err != nil {
		t.Fatalf("runFlashPlan: %v", err)
	}
	if !runner.has("fastboot", "-s", "SER", "flash", "lk2nd", bootImg) {
		t.Fatalf("missing lk2nd flash: %+v", runner.calls)
	}
	if !runner.has("fastboot", "-s", "SER", "flash", "boot", img) {
		t.Fatalf("missing boot flash: %+v", runner.calls)
	}
	if runner.count("fastboot") != 6 {
		// devices, getvar partition-size, pre set_active, lk2nd flash, boot
		// flash, post set_active.
		t.Fatalf("fastboot calls = %d (%+v)", runner.count("fastboot"), runner.calls)
	}
	if runner.has("fastboot", "-s", "SER", "flash", "recovery", img) {
		t.Fatal("split-boot must not flash recovery in non-split loop")
	}
	text := strings.Join(logs, "\n")
	if !strings.Contains(text, "A/B lk2nd split-boot mode enabled") || strings.Count(text, "warning: set_active a unsupported") != 2 {
		t.Fatalf("logs = %v", logs)
	}
}

func TestFlashFastbootSplitBootMissingPartition(t *testing.T) {
	img := writeTempImage(t, "prp.img", []byte("fake recovery"))
	runner := &fakeToolRunner{}
	runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		return nil, []byte("partition-size:lk2nd: not found\n"), nil
	}
	plan := FlashPlan{
		Method: "fastboot-bootimg",
		Recipe: catalog.FlashRecipe{LK2NDSplitBoot: true, BootPartition: "boot", LK2NDPartition: "lk2nd"},
		Image:  img,
	}
	err := runFlashPlan(context.Background(), runner, "SER", plan, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "lk2nd partition not visible") {
		t.Fatalf("err = %v", err)
	}
}

func TestFlashAdbDD(t *testing.T) {
	payload := bytes.Repeat([]byte("A"), 5000)
	img := writeTempImage(t, "prp.img", payload)
	runner := &fakeToolRunner{}
	runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		if tool != "adb" {
			return nil, nil, nil
		}
		joined := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(joined, "devices -l"):
			return []byte("List of devices attached\nSER123\tdevice usb:1-1\n"), nil, nil
		case hasArgContaining(args, "exec-out"):
			// 5000 bytes -> ceil(5000/4096) = 2 blocks = 8192 bytes.
			readback := make([]byte, 8192)
			copy(readback, payload)
			return readback, nil, nil
		}
		return nil, nil, nil
	}
	plan := FlashPlan{
		Method: "adb-dd",
		Recipe: catalog.FlashRecipe{RecoveryBlock: "/dev/block/mmcblk0p21"},
		Image:  img,
		Reboot: "recovery",
	}
	var logs []string
	err := runFlashPlan(context.Background(), runner, "SER123", plan, nil, func(l string) { logs = append(logs, l) })
	if err != nil {
		t.Fatalf("runFlashPlan: %v", err)
	}
	if !runner.has("adb", "devices", "-l") {
		t.Fatalf("missing adb devices: %+v", runner.calls)
	}
	if !runner.has("adb", "-s", "SER123", "push", img, "/tmp/prp-recovery.img") {
		t.Fatalf("missing push: %+v", runner.calls)
	}
	if !runner.has("adb", "-s", "SER123", "shell", "dd if=/tmp/prp-recovery.img of=/dev/block/mmcblk0p21 bs=4M conv=fsync && sync && rm -f /tmp/prp-recovery.img") {
		t.Fatalf("missing dd shell: %+v", runner.calls)
	}
	if !runner.has("adb", "-s", "SER123", "exec-out", "dd if=/dev/block/mmcblk0p21 bs=4096 count=2 2>/dev/null") {
		t.Fatalf("missing readback: %+v", runner.calls)
	}
	if !runner.has("adb", "-s", "SER123", "reboot", "recovery") {
		t.Fatalf("missing reboot: %+v", runner.calls)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "verify: OK") {
		t.Fatalf("logs = %v", logs)
	}
}

func TestFlashAdbDDBadReadback(t *testing.T) {
	payload := bytes.Repeat([]byte("B"), 4096)
	img := writeTempImage(t, "prp.img", payload)
	runner := &fakeToolRunner{}
	runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		if hasArgContaining(args, "exec-out") {
			corrupt := append([]byte(nil), payload...)
			corrupt[10] ^= 0xff
			return corrupt, nil, nil
		}
		return nil, nil, nil
	}
	plan := FlashPlan{
		Method: "adb-dd",
		Recipe: catalog.FlashRecipe{RecoveryBlock: "/dev/block/by-name/recovery"},
		Image:  img,
	}
	err := runFlashPlan(context.Background(), runner, "SER", plan, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "verify failed") {
		t.Fatalf("err = %v, want verify failure", err)
	}
}

func TestFlashHeimdall(t *testing.T) {
	img := writeTempImage(t, "prp.img", []byte("fake recovery"))
	runner := &fakeToolRunner{}
	plan := FlashPlan{
		Method: "heimdall-bootimg",
		Recipe: catalog.FlashRecipe{Partitions: []string{"recovery"}},
		Image:  img,
		Reboot: "system",
	}
	if err := runFlashPlan(context.Background(), runner, "download-mode", plan, nil, nil); err != nil {
		t.Fatalf("runFlashPlan: %v", err)
	}
	if len(runner.calls) != 1 || runner.calls[0].tool != "heimdall" ||
		!reflect.DeepEqual(runner.calls[0].args, []string{"flash", "--RECOVERY", img}) {
		t.Fatalf("calls = %+v", runner.calls)
	}
}

func TestFlashUnsupportedMethod(t *testing.T) {
	plan := FlashPlan{Method: "qemu", Image: "/x"}
	if err := runFlashPlan(context.Background(), &fakeToolRunner{}, "", plan, nil, nil); err == nil {
		t.Fatal("expected qemu method error")
	}
}

func TestParseFastbootDevices(t *testing.T) {
	out := []byte("SERIAL1\tfastboot\nSERIAL2 fastboot\nnoise\nSER3\tbootloader\n")
	got := ParseFastbootDevices(out)
	want := []string{"SERIAL1", "SERIAL2"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseFastbootDevices = %v, want %v", got, want)
	}
}

func TestFlashMinkernelBootStage(t *testing.T) {
	mk := writeTempImage(t, "mk-daisy.img", []byte("minkernel boot image"))
	runner := &fakeToolRunner{}
	runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		if tool == "fastboot" && len(args) > 0 && args[len(args)-1] == "product" {
			return nil, []byte("product: daisy\nfinished. total time: 0.001s\n"), nil
		}
		return nil, nil, nil
	}
	plan := FlashPlan{
		Method: "fastboot-bootimg",
		Stage:  StageMinkernelBoot,
		Recipe: catalog.FlashRecipe{
			BootPartition:  "boot_a",
			Partitions:     []string{"recovery"},
			RequireProduct: "MinKernel",
		},
		BootloaderImage: mk,
		Reboot:          "system",
	}
	var logs []string
	var phases []string
	err := runFlashPlan(context.Background(), runner, "SER123", plan, func(phase string, pct int, msg string) {
		phases = append(phases, phase)
	}, func(line string) { logs = append(logs, line) })
	if err != nil {
		t.Fatalf("runFlashPlan: %v", err)
	}
	if !runner.has("fastboot", "-s", "SER123", "flash", "boot_a", mk) {
		t.Fatalf("missing boot_a flash: %+v", runner.calls)
	}
	if !runner.has("fastboot", "-s", "SER123", "getvar", "product") {
		t.Fatalf("missing product check: %+v", runner.calls)
	}
	if !runner.has("fastboot", "-s", "SER123", "reboot") {
		t.Fatalf("missing plain reboot: %+v", runner.calls)
	}
	for _, c := range runner.calls {
		if hasArgContaining(c.args, "recovery") {
			t.Fatalf("MinKernel boot stage must not touch recovery: %+v", c)
		}
		if c.tool == "fastboot" && len(c.args) >= 2 && c.args[len(c.args)-2] == "boot" {
			t.Fatalf("transient fastboot boot path reappeared: %+v", c)
		}
	}
	if len(phases) == 0 || phases[len(phases)-1] != "done" {
		t.Fatalf("phases = %v", phases)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "flashing "+mk+" -> boot_a") {
		t.Fatalf("logs = %v", logs)
	}
}

func TestFlashMinkernelBootStageRejectsMissingPartitionAndRunningMinKernel(t *testing.T) {
	mk := writeTempImage(t, "mk.img", []byte("minkernel"))
	plan := FlashPlan{Method: "fastboot", Stage: StageMinkernelBoot, Recipe: catalog.FlashRecipe{}, BootloaderImage: mk}
	err := runFlashPlan(context.Background(), &fakeToolRunner{}, "SER", plan, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "boot_partition") {
		t.Fatalf("err = %v, want missing boot_partition", err)
	}

	for _, product := range []string{"MinKernel", "OKAYMimKermel23"} {
		runner := &fakeToolRunner{}
		runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
			return nil, []byte("product: " + product + "\n"), nil
		}
		plan := FlashPlan{Method: "fastboot", Stage: StageMinkernelBoot, Recipe: catalog.FlashRecipe{BootPartition: "boot"}, BootloaderImage: mk}
		err := runFlashPlan(context.Background(), runner, "SER", plan, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "already running") {
			t.Fatalf("product %s: err = %v, want already running", product, err)
		}
		for _, c := range runner.calls {
			if hasArgContaining(c.args, "flash") {
				t.Fatalf("product %s: must not flash when MinKernel already runs: %+v", product, c)
			}
		}
	}
}

func TestFlashMinkernelPRPStageQCOM(t *testing.T) {
	img := writeTempImage(t, "prp.img", []byte("prp recovery"))
	runner := &fakeToolRunner{}
	runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		if tool == "fastboot" && args[len(args)-1] == "product" {
			return nil, []byte("product: MinKernel\nfinished. total time: 0.001s\n"), nil
		}
		return nil, nil, nil
	}
	plan := FlashPlan{
		Method: "fastboot-bootimg",
		Stage:  StageMinkernelPRP,
		Recipe: catalog.FlashRecipe{Partitions: []string{"recovery"}, RequireProduct: "MinKernel"},
		Image:  img,
		Reboot: "recovery",
	}
	var phases []string
	if err := runFlashPlan(context.Background(), runner, "SER123", plan, func(phase string, pct int, msg string) {
		phases = append(phases, phase)
	}, nil); err != nil {
		t.Fatalf("runFlashPlan: %v", err)
	}
	if !runner.has("fastboot", "-s", "SER123", "flash", "recovery", img) {
		t.Fatalf("missing flash recovery: %+v", runner.calls)
	}
	if !runner.has("fastboot", "-s", "SER123", "reboot", "recovery") {
		t.Fatalf("missing reboot recovery: %+v", runner.calls)
	}
	if runner.has("fastboot", "-s", "SER123", "reboot") {
		t.Fatalf("boot-to-PRP must not use plain reboot: %+v", runner.calls)
	}
	if runner.has("fastboot", "-s", "SER123", "oem", "recovery") {
		t.Fatalf("oem recovery should not run when reboot recovery succeeds: %+v", runner.calls)
	}
	if len(phases) == 0 || phases[len(phases)-1] != "done" {
		t.Fatalf("phases = %v", phases)
	}
}

func TestFlashMinkernelPRPStageQCOMRecoveryFallback(t *testing.T) {
	img := writeTempImage(t, "prp.img", []byte("prp recovery"))
	runner := &fakeToolRunner{}
	runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(joined, "getvar product"):
			return nil, []byte("product: MinKernel\n"), nil
		case strings.HasSuffix(joined, "reboot recovery"):
			return nil, []byte("FAIL"), errors.New("exit status 1")
		case strings.HasSuffix(joined, "oem recovery"):
			return nil, nil, nil
		}
		return nil, nil, nil
	}
	plan := FlashPlan{
		Method: "fastboot",
		Stage:  StageMinkernelPRP,
		Recipe: catalog.FlashRecipe{Partitions: []string{"recovery"}},
		Image:  img,
	}
	var logs []string
	if err := runFlashPlan(context.Background(), runner, "SER", plan, nil, func(l string) { logs = append(logs, l) }); err != nil {
		t.Fatalf("runFlashPlan: %v", err)
	}
	if !runner.has("fastboot", "-s", "SER", "oem", "recovery") {
		t.Fatalf("missing oem recovery fallback: %+v", runner.calls)
	}
	if runner.has("fastboot", "-s", "SER", "reboot") {
		t.Fatalf("fallback must not use plain reboot: %+v", runner.calls)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "trying oem recovery") {
		t.Fatalf("logs = %v", logs)
	}
}

func TestFlashMinkernelPRPStageStrictRecoveryBoot(t *testing.T) {
	img := writeTempImage(t, "prp.img", []byte("prp recovery"))
	cases := []struct {
		name        string
		product     string
		wantOEM     bool
		requireProd string
	}{
		{"QCOM both fail", "MinKernel", true, "MinKernel"},
		{"MTK reboot recovery fails", "OKAYMimKermel23", false, "MinKernel"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeToolRunner{}
			runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
				joined := strings.Join(args, " ")
				if strings.HasSuffix(joined, "getvar product") {
					return nil, []byte("product: " + tc.product + "\n"), nil
				}
				if strings.Contains(joined, "reboot recovery") || strings.Contains(joined, "oem recovery") {
					return nil, []byte("FAIL"), errors.New("exit status 1")
				}
				return nil, nil, nil
			}
			plan := FlashPlan{
				Method: "fastboot",
				Stage:  StageMinkernelPRP,
				Recipe: catalog.FlashRecipe{Partitions: []string{"recovery"}, RequireProduct: tc.requireProd},
				Image:  img,
			}
			err := runFlashPlan(context.Background(), runner, "SER", plan, nil, nil)
			if err == nil || !strings.Contains(err.Error(), "could not boot recovery") {
				t.Fatalf("err = %v, want strict boot recovery failure", err)
			}
			if !runner.has("fastboot", "-s", "SER", "flash", "recovery", img) {
				t.Fatalf("missing flash recovery: %+v", runner.calls)
			}
			if gotOEM := runner.has("fastboot", "-s", "SER", "oem", "recovery"); gotOEM != tc.wantOEM {
				t.Fatalf("oem recovery called = %v, want %v (%+v)", gotOEM, tc.wantOEM, runner.calls)
			}
			if runner.has("fastboot", "-s", "SER", "reboot") {
				t.Fatalf("strict boot must never fall back to plain reboot: %+v", runner.calls)
			}
		})
	}
}

func TestFlashMinkernelPRPStageAcceptsMTKProduct(t *testing.T) {
	img := writeTempImage(t, "prp.img", []byte("prp recovery"))
	runner := &fakeToolRunner{}
	runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		if tool == "fastboot" && args[len(args)-1] == "product" {
			return nil, []byte("product: OKAYMimKermel23\n"), nil
		}
		return nil, nil, nil
	}
	plan := FlashPlan{
		Method: "fastboot-bootimg",
		Stage:  StageMinkernelPRP,
		Recipe: catalog.FlashRecipe{Partitions: []string{"recovery"}, RequireProduct: "MinKernel"},
		Image:  img,
	}
	if err := runFlashPlan(context.Background(), runner, "SER", plan, nil, nil); err != nil {
		t.Fatalf("runFlashPlan: %v", err)
	}
	if !runner.has("fastboot", "-s", "SER", "flash", "recovery", img) {
		t.Fatalf("missing flash recovery: %+v", runner.calls)
	}
	if !runner.has("fastboot", "-s", "SER", "reboot", "recovery") {
		t.Fatalf("missing reboot recovery: %+v", runner.calls)
	}
}

func TestFlashMinkernelPRPStageRequiresMinKernel(t *testing.T) {
	img := writeTempImage(t, "prp.img", []byte("prp recovery"))
	runner := &fakeToolRunner{}
	runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		return nil, []byte("product: daisy\n"), nil
	}
	plan := FlashPlan{
		Method: "fastboot-bootimg",
		Stage:  StageMinkernelPRP,
		Recipe: catalog.FlashRecipe{Partitions: []string{"recovery"}},
		Image:  img,
	}
	err := runFlashPlan(context.Background(), runner, "SER", plan, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "not MinKernel") {
		t.Fatalf("err = %v, want not MinKernel", err)
	}
	for _, c := range runner.calls {
		if hasArgContaining(c.args, "flash") || hasArgContaining(c.args, "reboot") {
			t.Fatalf("must not flash or reboot from stock fastboot: %+v", c)
		}
	}
}

func TestFastbootOEM(t *testing.T) {
	runner := &fakeToolRunner{}
	runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		// fastboot 37 prints a non-empty OKAY payload as "(bootloader) ...";
		// a FAIL answer exits non-zero but still prints the reason.
		if args[len(args)-1] == "installedprp" {
			return []byte("(bootloader) prp-version=0.0.46\nOKAY [  0.001s]\n"), nil, errors.New("exit status 1")
		}
		return nil, []byte("FAILED (remote: 'no prp')\n"), errors.New("exit status 1")
	}
	out, err := fastbootOEM(context.Background(), runner, "SER", "installedprp")
	if err != nil {
		t.Fatalf("fastbootOEM with output and non-zero exit: %v", err)
	}
	if !strings.Contains(out, "prp-version=0.0.46") {
		t.Fatalf("out = %q", out)
	}
	if !runner.has("fastboot", "-s", "SER", "oem", "installedprp") {
		t.Fatalf("calls = %+v", runner.calls)
	}

	out, err = fastbootOEM(context.Background(), runner, "SER", "installedos")
	if err != nil || !strings.Contains(out, "no prp") {
		t.Fatalf("FAIL output: out=%q err=%v", out, err)
	}

	empty := &fakeToolRunner{respond: func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		return nil, nil, errors.New("exit status 1")
	}}
	if _, err := fastbootOEM(context.Background(), empty, "SER", "installedos"); err == nil {
		t.Fatal("empty output with non-zero exit should error")
	}
}

func TestFlashLegacyRebootFallbackPreserved(t *testing.T) {
	img := writeTempImage(t, "prp.img", []byte("prp recovery"))
	runner := &fakeToolRunner{}
	runner.respond = func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
		joined := strings.Join(args, " ")
		if strings.HasSuffix(joined, "reboot recovery") {
			return nil, []byte("unknown command"), errors.New("exit status 1")
		}
		return nil, nil, nil
	}
	plan := FlashPlan{
		Method: "fastboot-bootimg",
		Recipe: catalog.FlashRecipe{Partitions: []string{"recovery"}},
		Image:  img,
		Reboot: "recovery",
	}
	var logs []string
	if err := runFlashPlan(context.Background(), runner, "SER", plan, nil, func(l string) { logs = append(logs, l) }); err != nil {
		t.Fatalf("runFlashPlan: %v", err)
	}
	if !runner.has("fastboot", "-s", "SER", "reboot", "recovery") || !runner.has("fastboot", "-s", "SER", "reboot") {
		t.Fatalf("legacy fallback missing: %+v", runner.calls)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "trying plain reboot") {
		t.Fatalf("logs = %v", logs)
	}
}

func TestMinKernelBoot(t *testing.T) {
	for _, tc := range []struct {
		product     string
		recovery    bool
		args, reply string
		fail        bool
	}{
		{"MinKernel", true, "reboot recovery", "OKAY", false},
		{"MimKermel23", true, "reboot recovery", "OKAY", false},
		{"MinKernel", false, "oem boot", "OKAY", false},
		{"OKAYMimKermel23", false, "continue", "OKAY", false},
		{"Android", false, "", "", true},
		{"MinKernel", true, "reboot recovery", "FAILED (remote: bad target)", true},
		{"MinKernel", false, "oem boot", "not allowed", true},
		{"MimKermel23", false, "continue", "FAIL", true},
	} {
		r := &fakeToolRunner{respond: func(ctx context.Context, tool string, args []string) ([]byte, []byte, error) {
			if args[2] == "getvar" {
				return nil, []byte("product: " + tc.product), nil
			}
			return nil, []byte(tc.reply), nil
		}}
		err := minKernelBoot(context.Background(), r, "serial", tc.recovery)
		if (err != nil) != tc.fail || !r.has("fastboot", "-s", "serial", "getvar", "product") {
			t.Fatalf("%+v: %v %+v", tc, err, r.calls)
		}
		if tc.args == "" {
			if len(r.calls) != 1 {
				t.Fatal(r.calls)
			}
		} else if len(r.calls) != 2 || !r.has("fastboot", strings.Fields("-s serial "+tc.args)...) {
			t.Fatal(r.calls)
		}
	}
}

func TestFlashCommandHostAndChroot(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		root string
		want []string
	}{
		{"", []string{"fastboot", "-s", "daisy", "flash", "boot_a", "path with spaces.img"}},
		{"/flash", []string{"sudo", "chroot", "/flash", "/usr/bin/fastboot", "-s", "daisy", "flash", "boot_a", "path with spaces.img"}},
	} {
		cmd := flashCommand(ctx, tc.root, "fastboot", "-s", "daisy", "flash", "boot_a", "path with spaces.img")
		if !slices.Equal(cmd.Args, tc.want) {
			t.Errorf("root %q: got %q, want %q", tc.root, cmd.Args, tc.want)
		}
	}
}
