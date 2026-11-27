package ports

// flashset.go derives a device's "flashable set" — the bootloader and
// recovery (PRP) ports, plus any PRP-specific kernel — by checking which
// port directories exist under peacock-ports/device/. No hardcoded
// table: a new device's flashable set lights up automatically once its
// ports land. The system rootfs/image is built by the main pipeline and
// is NOT part of this set.

import (
	"os"
	"path/filepath"

	"peacock/internal/manifest"
)

// FlashSet names the ports that make up a device's flashable artifacts,
// in the order they must build: a PRP-specific kernel (if the device has
// one) is needed before the PRP recovery image; the bootloader is
// independent. Empty fields mean "no such port for this device" (e.g.
// PinePhone/x86 have no MTK/qcom bootloader).
type FlashSet struct {
	Device     string // device codename
	PRPKernel  string // kernel port that yields a PRP kernel — built before Recovery
	Bootloader string // minkernel-<dev> | lk2nd-<soc> | ""
	Recovery   string // prp-<dev> | ""
}

// kernelHasPRPVariant reports whether the main kernel port for the device
// builds a PRP-trimmed second kernel (it sets [build].prp_kernel_config).
// Such a port stages the PRP kernel under stage-prp/boot/zImage alongside the
// full zImage, so the recovery reuses it instead of a separate linux-<dev>-prp
// port.
func kernelHasPRPVariant(root, kernelPort string) bool {
	p := filepath.Join(root, "device", kernelPort, "package.toml")
	pkg, err := manifest.LoadPackage(p)
	if err != nil {
		return false
	}
	return pkg.Build.PRPKernelConfig != ""
}

// portExists reports whether device/<name>/package.toml is present under
// the resolved ports root.
func portExists(root, name string) bool {
	if root == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(root, "device", name, "package.toml"))
	return err == nil
}

// deviceSoc returns the device's [device].soc value, or "" when the
// manifest is absent or does not declare one.
func deviceSoc(root, device string) string {
	dev, err := manifest.LoadDevice(filepath.Join(root, "device", device, "device.toml"))
	if err != nil {
		return ""
	}
	return dev.Device.SoC
}

// ResolveFlashSet inspects peacock-ports for the device's bootloader,
// recovery, and PRP-kernel ports. It is read-only and never clones; call
// Ensure() first if the tree might be absent. found is false when the
// ports root can't be resolved at all.
func ResolveFlashSet(device string) (set FlashSet, found bool) {
	root, ok := Resolve()
	if !ok {
		return FlashSet{Device: device}, false
	}
	set.Device = device

	// PRP kernel: the main kernel port builds a PRP-trimmed variant in the
	// same source tree (it declares prp_kernel_config) and stages it under
	// stage-prp/boot/zImage. Separate linux-<dev>-prp ports are not part of
	// this set; PRP configs name them directly via KERNEL_PACKAGE.
	if name := "linux-" + device; kernelHasPRPVariant(root, name) {
		set.PRPKernel = name
	}

	// Bootloader: MTK devices use a per-device minkernel port. Qualcomm
	// lk2nd ports are SoC-wide (one image auto-detects every device on the
	// SoC), so resolve lk2nd-<soc> from device.toml first. Keep the
	// per-device lk2nd-<device> form as a fallback for one-off ports.
	// Prefer minkernel when both somehow exist (MTK is the in-tree default).
	soc := deviceSoc(root, device)
	switch {
	case portExists(root, "minkernel-"+device):
		set.Bootloader = "minkernel-" + device
	case soc != "" && portExists(root, "lk2nd-"+soc):
		set.Bootloader = "lk2nd-" + soc
	case portExists(root, "lk2nd-"+device):
		set.Bootloader = "lk2nd-" + device
	}

	// Recovery (PRP) image.
	if name := "prp-" + device; portExists(root, name) {
		set.Recovery = name
	}

	return set, true
}

// Empty reports whether the device has no bootloader and no recovery —
// i.e. nothing flashable beyond the system image (PinePhone, x86, …).
func (s FlashSet) Empty() bool {
	return s.Bootloader == "" && s.Recovery == ""
}
