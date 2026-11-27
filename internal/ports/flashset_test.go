package ports

import (
	"os"
	"path/filepath"
	"testing"
)

// writeFlashSetFile writes a fixture file, creating parent directories.
func writeFlashSetFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// flashSetTree returns an empty ports root wired through
// PEACOCK_PORTS_DIR so Resolve() ignores the dev checkout.
func flashSetTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mkPortsTree(t, root)
	t.Setenv("PEACOCK_PORTS_DIR", root)
	return root
}

// addDevicePort creates device/<name>/{device.toml,package.toml}. An
// empty soc omits the [device].soc key.
func addDevicePort(t *testing.T, root, name, soc string) {
	t.Helper()
	deviceToml := "[device]\nname = \"" + name + "\"\narchitecture = \"aarch64\"\n"
	if soc != "" {
		deviceToml += "soc = \"" + soc + "\"\n"
	}
	writeFlashSetFile(t, filepath.Join(root, "device", name, "device.toml"), deviceToml)
	writeFlashSetFile(t, filepath.Join(root, "device", name, "package.toml"),
		"[package]\nname = \"device-"+name+"\"\n")
}

// addPort creates a minimal device/<name>/package.toml.
func addPort(t *testing.T, root, name string) {
	t.Helper()
	writeFlashSetFile(t, filepath.Join(root, "device", name, "package.toml"),
		"[package]\nname = \""+name+"\"\n")
}

func TestResolveFlashSet_LK2NDBySoc(t *testing.T) {
	root := flashSetTree(t)
	addDevicePort(t, root, "xiaomi-daisy", "msm8953")
	addPort(t, root, "lk2nd-msm8953")
	addPort(t, root, "prp-xiaomi-daisy")

	set, found := ResolveFlashSet("xiaomi-daisy")
	if !found {
		t.Fatal("ResolveFlashSet() found=false, want true")
	}
	if set.Bootloader != "lk2nd-msm8953" {
		t.Errorf("Bootloader = %q, want lk2nd-msm8953", set.Bootloader)
	}
	if set.Recovery != "prp-xiaomi-daisy" {
		t.Errorf("Recovery = %q, want prp-xiaomi-daisy", set.Recovery)
	}
}

func TestResolveFlashSet_LK2NDPerDeviceFallback(t *testing.T) {
	root := flashSetTree(t)
	addDevicePort(t, root, "legacy-qcom", "")
	addPort(t, root, "lk2nd-legacy-qcom")

	set, found := ResolveFlashSet("legacy-qcom")
	if !found {
		t.Fatal("ResolveFlashSet() found=false, want true")
	}
	if set.Bootloader != "lk2nd-legacy-qcom" {
		t.Errorf("Bootloader = %q, want lk2nd-legacy-qcom", set.Bootloader)
	}
}

func TestResolveFlashSet_MinkernelPreferred(t *testing.T) {
	root := flashSetTree(t)
	addDevicePort(t, root, "oppo-a16", "mt6765")
	addPort(t, root, "minkernel-oppo-a16")
	addPort(t, root, "lk2nd-mt6765")

	set, found := ResolveFlashSet("oppo-a16")
	if !found {
		t.Fatal("ResolveFlashSet() found=false, want true")
	}
	if set.Bootloader != "minkernel-oppo-a16" {
		t.Errorf("Bootloader = %q, want minkernel-oppo-a16", set.Bootloader)
	}
}

func TestResolveFlashSet_PRPKernelVariant(t *testing.T) {
	root := flashSetTree(t)
	addDevicePort(t, root, "xiaomi-daisy", "msm8953")
	writeFlashSetFile(t, filepath.Join(root, "device", "linux-xiaomi-daisy", "package.toml"),
		"[package]\nname = \"linux-xiaomi-daisy\"\n\n[build]\nprp_kernel_config = \"config-prp\"\n")
	addPort(t, root, "prp-xiaomi-daisy")

	set, found := ResolveFlashSet("xiaomi-daisy")
	if !found {
		t.Fatal("ResolveFlashSet() found=false, want true")
	}
	if set.PRPKernel != "linux-xiaomi-daisy" {
		t.Errorf("PRPKernel = %q, want linux-xiaomi-daisy", set.PRPKernel)
	}
}

func TestResolveFlashSet_EmptyWhenNoPorts(t *testing.T) {
	root := flashSetTree(t)
	addDevicePort(t, root, "pinephone", "")

	set, found := ResolveFlashSet("pinephone")
	if !found {
		t.Fatal("ResolveFlashSet() found=false, want true")
	}
	if !set.Empty() {
		t.Errorf("FlashSet = %+v, want empty", set)
	}
}

func TestResolveFlashSet_NotFoundWithoutRoot(t *testing.T) {
	t.Setenv("PEACOCK_PORTS_DIR", filepath.Join(t.TempDir(), "missing"))
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())

	set, found := ResolveFlashSet("xiaomi-daisy")
	if found {
		t.Fatal("ResolveFlashSet() found=true without a ports tree, want false")
	}
	if set.Device != "xiaomi-daisy" {
		t.Errorf("Device = %q, want xiaomi-daisy", set.Device)
	}
}
