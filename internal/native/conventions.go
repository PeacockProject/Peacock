// Package native turns a peacock-ports manifest into a distro-native
// package. It reuses the port's build.sh/phase library to populate a stage
// tree, generates the distro's own recipe (PKGBUILD, APKBUILD, debian/control,
// RPM spec, or xbps metadata), and runs that distro's packager inside a
// target-flavor chroot.
//
// The flavor conventions table below is the contract between a port and the
// distro it is being packaged for: a build.sh writes into $pkgdir using
// $FLAVOR_BINDIR, $FLAVOR_LIBDIR, $FLAVOR_SYSTEMD_UNITDIR, and friends, so
// the same port lands files where each distro expects them.
package native

import (
	"fmt"
	"strings"
)

// ValidFlavors lists the distros the native recipe builder can target.
// Unlike config.ValidFlavors (the feather build chroot list), this includes
// every flavor whose device rootfs can host native packages.
var ValidFlavors = []string{
	"arch", "debian", "alpine", "kali", "opensuse", "fedora", "void",
}

// IsValidFlavor reports whether s is a native-build flavor.
func IsValidFlavor(s string) bool {
	for _, f := range ValidFlavors {
		if f == s {
			return true
		}
	}
	return false
}

// Conventions describes a flavor's filesystem layout and package tooling.
// All paths are absolute paths inside the target root (they do not include
// $pkgdir). Build scripts consume the Env map.
type Conventions struct {
	Flavor string
	// Arch is the Peacock/device arch (aarch64, armv7h, x86_64).
	Arch string
	// NativeArch is the arch spelling the package format expects
	// (aarch64, arm64, armv7hl, ...).
	NativeArch string

	Prefix        string
	Bindir        string
	SBindir       string
	Libdir        string
	Libexecdir    string
	Includedir    string
	Datadir       string
	Sysconfdir    string
	Localstatedir string
	Runstatedir   string

	// SystemdUnitDir is where system units go. InitDir is the SysV/OpenRC
	// script directory, and ServiceDir is the runit service directory.
	SystemdUnitDir string
	InitDir        string
	ServiceDir     string
	// Init is the flavor's default init system: systemd, openrc, or runit.
	Init string

	PackageManager string
	Packager       string
	PackageExt     string
	Libc           string
}

// NormalizeArch maps common architecture spellings onto the Peacock arch
// names used throughout the builder (aarch64, armv7h, x86_64).
func NormalizeArch(arch string) string {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "", "auto":
		return ""
	case "arm64", "aarch64":
		return "aarch64"
	case "arm", "armv7", "armv7l", "armv7h", "armhf":
		return "armv7h"
	case "amd64", "x86_64", "x86-64":
		return "x86_64"
	default:
		return strings.ToLower(strings.TrimSpace(arch))
	}
}

// ConventionsFor returns the layout and packager for flavor/arch.
func ConventionsFor(flavor, arch string) (Conventions, error) {
	if !IsValidFlavor(flavor) {
		return Conventions{}, fmt.Errorf("invalid native flavor %q (valid: %v)", flavor, ValidFlavors)
	}
	arch = NormalizeArch(arch)
	if arch == "" {
		return Conventions{}, fmt.Errorf("native build requires a target architecture")
	}

	c := Conventions{
		Flavor:        flavor,
		Arch:          arch,
		Prefix:        "/usr",
		Bindir:        "/usr/bin",
		SBindir:       "/usr/sbin",
		Libexecdir:    "/usr/libexec",
		Includedir:    "/usr/include",
		Datadir:       "/usr/share",
		Sysconfdir:    "/etc",
		Localstatedir: "/var",
		Runstatedir:   "/run",
		Libc:          "glibc",
	}

	switch flavor {
	case "arch":
		c.NativeArch = arch
		c.Libdir = "/usr/lib"
		c.SystemdUnitDir = "/usr/lib/systemd/system"
		c.InitDir = "/etc/init.d"
		c.Init = "systemd"
		c.PackageManager = "pacman"
		c.Packager = "makepkg"
		c.PackageExt = ".pkg.tar.zst"

	case "alpine":
		c.NativeArch = mapArch(arch, "aarch64", "armv7", "x86_64")
		c.Libdir = "/usr/lib"
		c.SystemdUnitDir = "/usr/lib/systemd/system"
		c.InitDir = "/etc/init.d"
		c.Init = "openrc"
		c.PackageManager = "apk"
		c.Packager = "abuild"
		c.PackageExt = ".apk"
		c.Libc = "musl"

	case "debian", "kali":
		c.NativeArch = mapArch(arch, "arm64", "armhf", "amd64")
		c.Libdir = "/usr/lib/" + debMultiarch(arch)
		c.SystemdUnitDir = "/lib/systemd/system"
		c.InitDir = "/etc/init.d"
		c.Init = "systemd"
		c.PackageManager = "apt"
		c.Packager = "dpkg-deb"
		c.PackageExt = ".deb"

	case "opensuse":
		c.NativeArch = mapArch(arch, "aarch64", "armv7hl", "x86_64")
		c.Libdir = "/usr/lib64"
		c.SystemdUnitDir = "/usr/lib/systemd/system"
		c.InitDir = "/etc/init.d"
		c.Init = "systemd"
		c.PackageManager = "zypper"
		c.Packager = "rpmbuild"
		c.PackageExt = ".rpm"

	case "fedora":
		c.NativeArch = mapArch(arch, "aarch64", "armv7hl", "x86_64")
		c.Libdir = "/usr/lib64"
		c.SystemdUnitDir = "/usr/lib/systemd/system"
		c.InitDir = "/etc/rc.d/init.d"
		c.Init = "systemd"
		c.PackageManager = "dnf"
		c.Packager = "rpmbuild"
		c.PackageExt = ".rpm"

	case "void":
		c.NativeArch = mapArch(arch, "aarch64", "armv7l", "x86_64")
		c.Libdir = "/usr/lib"
		c.SystemdUnitDir = "/usr/lib/systemd/system"
		c.InitDir = "/etc/init.d"
		c.ServiceDir = "/etc/sv"
		c.Init = "runit"
		c.PackageManager = "xbps"
		c.Packager = "xbps-create"
		c.PackageExt = ".xbps"
	}

	return c, nil
}

// Env returns the shell-visible variables exported to the port's build
// script. FLAVOR_* is the stable public contract; PEACOCK_* mirrors the
// build identity.
func (c Conventions) Env() map[string]string {
	env := map[string]string{
		"PEACOCK_FLAVOR":          c.Flavor,
		"PEACOCK_NATIVE":          "1",
		"PEACOCK_TARGET_ARCH":     c.Arch,
		"PEACOCK_PACKAGE_MANAGER": c.PackageManager,
		"PEACOCK_PACKAGER":        c.Packager,
		"PEACOCK_LIBC":            c.Libc,

		"FLAVOR":               c.Flavor,
		"FLAVOR_ARCH":          c.Arch,
		"FLAVOR_NATIVE_ARCH":   c.NativeArch,
		"FLAVOR_PREFIX":        c.Prefix,
		"FLAVOR_BINDIR":        c.Bindir,
		"FLAVOR_SBINDIR":       c.SBindir,
		"FLAVOR_LIBDIR":        c.Libdir,
		"FLAVOR_LIBEXECDIR":    c.Libexecdir,
		"FLAVOR_INCLUDEDIR":    c.Includedir,
		"FLAVOR_DATADIR":       c.Datadir,
		"FLAVOR_SYSCONFDIR":    c.Sysconfdir,
		"FLAVOR_LOCALSTATEDIR": c.Localstatedir,
		"FLAVOR_RUNSTATEDIR":   c.Runstatedir,

		"FLAVOR_SYSTEMD_UNITDIR": c.SystemdUnitDir,
		"FLAVOR_INITDIR":         c.InitDir,
		"FLAVOR_SERVICEDIR":      c.ServiceDir,
		"FLAVOR_INIT":            c.Init,
	}
	return env
}

// PackageArch returns the arch spelling for the generated package. A port
// that marks itself architecture-independent via [native].arch gets the
// flavor's noarch spelling; everything else gets the target arch.
func (c Conventions) PackageArch(pkgArch []string) string {
	noarch := false
	for _, a := range pkgArch {
		switch strings.ToLower(strings.TrimSpace(a)) {
		case "any", "noarch", "all":
			noarch = true
		}
	}
	if !noarch {
		return c.NativeArch
	}
	switch c.Flavor {
	case "arch":
		return "any"
	case "alpine", "opensuse", "fedora", "void":
		return "noarch"
	case "debian", "kali":
		return "all"
	default:
		return "noarch"
	}
}

func mapArch(arch, aarch64, armv7, x86_64 string) string {
	switch NormalizeArch(arch) {
	case "aarch64":
		return aarch64
	case "armv7h":
		return armv7
	case "x86_64":
		return x86_64
	default:
		return arch
	}
}

// debMultiarch is the Debian multiarch tuple used for the library
// directory. Debian packages shared libraries under /usr/lib/<tuple>.
func debMultiarch(arch string) string {
	switch NormalizeArch(arch) {
	case "aarch64":
		return "aarch64-linux-gnu"
	case "armv7h":
		return "arm-linux-gnueabihf"
	case "x86_64":
		return "x86_64-linux-gnu"
	default:
		return NormalizeArch(arch) + "-linux-gnu"
	}
}
