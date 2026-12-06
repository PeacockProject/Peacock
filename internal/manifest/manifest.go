package manifest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Device represents the device.toml structure
type Device struct {
	Device struct {
		Name         string `toml:"name"`
		Architecture string `toml:"architecture"`
		FlashMethod  string `toml:"flash_method"`
		SoC          string `toml:"soc"`
		// Status is the port maturity. Recognised values:
		//   "stable"       — daily-driveable
		//   "testing"      — mostly works
		//   "experimental" — basic boot, many features missing
		//   "partial"      — only some features work
		//   "unsupported"  — listed for reference only
		Status string `toml:"status"`
	} `toml:"device"`

	// Support is a free-form map of feature → state, surfaced by the
	// peacock-builder GUI's "What works on this device" matrix.
	// Conventional keys: calls, sms, wifi, bluetooth, touch, gpu,
	// battery, audio, camrear, camfront, gps, sensors, modem. State
	// values: "ok" | "partial" | "none". Notes go in <key>_note.
	Support map[string]string `toml:"support"`

	Quirks struct {
		KeepFbRefresherWithDM bool `toml:"keep_fb_refresher_with_dm"`
		XorgForceVT1          bool `toml:"xorg_force_vt1"`
		UseFbRefresher        bool `toml:"use_fb_refresher"`
		LegacyRootfsExt4      bool `toml:"legacy_rootfs_ext4"`
	} `toml:"quirks"`

	Boot struct {
		GenerateBootImg bool   `toml:"generate_bootimg"`
		Cmdline         string `toml:"cmdline"`
		Android         struct {
			PageSize      int    `toml:"page_size"`
			Base          string `toml:"base"`
			KernelOffset  string `toml:"kernel_offset"`
			RamdiskOffset string `toml:"ramdisk_offset"`
			SecondOffset  string `toml:"second_offset"`
			TagsOffset    string `toml:"tags_offset"`
		} `toml:"android"`
	} `toml:"boot"`
}

// Install captures the [install] table introduced in Phase 1 of the
// meta-distro migration. All fields are optional; absent in TOML means
// zero-value here, and ResolvedLayout / ResolvedPrefix on Package fill
// the gaps with sensible defaults.
type Install struct {
	Layout string   `toml:"layout"`
	Prefix string   `toml:"prefix"`
	Files  []string `toml:"files"`
}

// Native is the optional [native] table. It only affects `peacock
// build-native`; feather builds ignore it. Keep it small: the port's
// [package] table remains the source of truth for name, version, and
// description, and the build environment derives the rest.
type Native struct {
	// License is the distro package license string (SPDX or the distro's
	// accepted identifier). Defaults to "custom".
	License string `toml:"license"`
	// URL is the package homepage. Defaults to https://peacockos.org.
	URL string `toml:"url"`
	// Arch lists package architectures. "any"/"noarch"/"all" marks the
	// package architecture-independent; an empty list means the target
	// arch. Per-arch native names (arm64, armv7hl, ...) are derived from
	// the target, so only the noarch marker is interpreted today.
	Arch []string `toml:"arch"`
	// Depends overrides the runtime dependencies derived from [package]
	// and [build]. Empty means derive them.
	Depends []string `toml:"depends"`
	// Makedepends adds native build dependencies on top of [build].build_deps.
	Makedepends []string `toml:"makedepends"`
	// Provides / Conflicts / Replaces are native package metadata lists.
	Provides  []string `toml:"provides"`
	Conflicts []string `toml:"conflicts"`
	Replaces  []string `toml:"replaces"`
	// Constraints pins package versions the target flavor must provide
	// for this build. The outer key is a flavor name ("void") or "*" for
	// every flavor; the inner map pairs a native package name with a
	// comma-separated requirement such as ">=48,<49". Constraints are
	// checked against the flavor root before the build phases run, and
	// the build fails when a package is missing or out of range.
	Constraints map[string]map[string]string `toml:"constraints"`
}

// BuildSource is one per-architecture source archive. Ports that repack a
// distro package (build.type = "binary") use [build.sources.<arch>] instead
// of the single [build].source/checksum pair. Pkgrel overrides the package
// release for that arch (Arch ships the same pkgver with different pkgrel on
// different arches); empty falls back to [package].pkgrel.
type BuildSource struct {
	URL      string `toml:"url"`
	Checksum string `toml:"sha256"`
	Pkgrel   string `toml:"pkgrel"`
}

// Package represents a package.toml metdata
type Package struct {
	Package struct {
		Name    string `toml:"name"`
		Version string `toml:"version"`
		// Pkgrel is the distro package release suffix (Arch pkgrel).
		// Empty means "1" so existing manifests keep their
		// <name>-<version>-1-<arch>.feather artifact names.
		Pkgrel      string   `toml:"pkgrel"`
		Description string   `toml:"description"`
		Provides    []string `toml:"provides"`
		Depends     []string `toml:"depends"`
		// Libc selects the target C library for a PeacockOS base package:
		// "glibc" (default) or "musl". It selects the compiler family
		// resolved from peacock-ports/toolchains.toml, not a rootfs or a
		// package channel.
		Libc string `toml:"libc"`
		// Flavor is the legacy build-flavor filter. It is retired for
		// PeacockOS base packages (use Libc instead) and is retained for
		// guest/compat metadata and back-compat parsing.
		Flavor  []string `toml:"flavor"`
		Runtime string   `toml:"runtime"`
	} `toml:"package"`

	Build struct {
		Dependencies        []string `toml:"dependencies"`
		DependenciesOpenRC  []string `toml:"dependencies_openrc"`
		DependenciesSystemd []string `toml:"dependencies_systemd"`
		BuildDeps           []string `toml:"build_deps"`
		BuildDepPackages    []string `toml:"build_dep_packages"`
		// BuildDepSysroot lists local ports built for the target and merged
		// into the cross toolchain's /usr/<triple> sysroot before the build.
		// Use it for target libraries (ncurses, openssl, zlib) that a cross
		// build compiles and links against. Unlike build_dep_packages these
		// are never installed over the build root's host /usr. Requires a
		// cross toolchain (capabilities or build.cross_compile).
		BuildDepSysroot []string `toml:"build_dep_sysroot"`
		UseQemu         *bool    `toml:"use_qemu"`
		CrossCompile    string   `toml:"cross_compile"`
		// TargetArch is the architecture this port's artifacts target
		// (e.g. "aarch64" for a kernel). Drives capability resolution
		// (which triple / cross toolchain) and the derived CROSS_COMPILE.
		// Empty = host-native build.
		TargetArch string `toml:"target_arch"`
		// Capabilities are abstract build requirements (e.g. "c-toolchain")
		// resolved per libc × build mode × target arch via
		// peacock-ports/toolchains.toml. Ports declare what they need;
		// Peacock installs the matching toolchain packages. See
		// docs/design/toolchain-capabilities.md.
		Capabilities []string `toml:"capabilities"`
		// Triple overrides the GNU triple looked up from target_arch (e.g.
		// a port that needs "arm-eabi" rather than the standard
		// "arm-linux-gnueabihf"). Flows into both package resolution and
		// the derived CROSS_COMPILE so they can't disagree.
		Triple string `toml:"triple"`
		// KernelConfig / PRPKernelConfig name the in-port config files a
		// kernel build script consumes, exposed to the script as
		// $KERNEL_CONFIG / $PRP_KERNEL_CONFIG. A kernel port that sets
		// PRPKernelConfig builds a second, PRP-trimmed kernel in the same
		// source tree (staged as zImage-prp), so the recovery reuses the
		// already-downloaded source + toolchain instead of a separate
		// linux-<dev>-prp port. Empty = no kernel config / no PRP variant.
		KernelConfig    string `toml:"kernel_config"`
		PRPKernelConfig string `toml:"prp_kernel_config"`
		// Type selects the default build phase set (lib/build/<type>.sh):
		// raw | make | autotools | kernel | bootloader | cross. Empty
		// defaults to raw. A port's build.sh overrides individual phases.
		// Replaces inline Script.
		Type string `toml:"type"`
		// Phase-default knobs consumed by the lib/build phases, exposed to
		// the build as $-vars of the same name.
		Prefix          string `toml:"prefix"`
		ConfigureArgs   string `toml:"configure_args"`
		MakeArgs        string `toml:"make_args"`
		MakeInstallArgs string `toml:"make_install_args"`
		Patches         string `toml:"patches"`
		Strip           string `toml:"strip"`
		// Script is the legacy inline build script. Deprecated and being
		// migrated to build.sh + Type; retained only until the sweep
		// completes so unconverted ports keep building.
		Script   string `toml:"script"`
		Source   string `toml:"source"`
		Checksum string `toml:"checksum"`
		// Sources overrides Source/Checksum per target arch. Keys are
		// target arch names ("aarch64", "x86_64", "armv7"). A missing
		// arch falls back to Source/Checksum.
		Sources map[string]BuildSource `toml:"sources"`
	} `toml:"build"`

	Install Install `toml:"install"`

	// Native carries optional per-package metadata for the native recipe
	// builder (peacock build-native). Everything here is optional: name,
	// version, description, and the dependency lists are derived from the
	// port manifest when unset. It exists because distro package metadata
	// (license, noarch, provides/replaces) has no equivalent in the feather
	// manifest.
	Native Native `toml:"native"`

	// Provides / Conflicts are optional capability tables. The TOML
	// shape is `capability = "version-or-glob"`. Absent in source =
	// nil map here; existing callers that don't read these are
	// unaffected.
	Provides  map[string]string `toml:"provides"`
	Conflicts map[string]string `toml:"conflicts"`

	ManifestDir string // Directory containing package.toml, not loaded from TOML
}

// ResolvedLayout returns the install layout (system | app | compat |
// meta). Defaults to "system" so ports that don't carry an [install]
// table behave as before.
func (p *Package) ResolvedLayout() string {
	if p == nil {
		return "system"
	}
	if p.Install.Layout != "" {
		return p.Install.Layout
	}
	return "system"
}

// FullVersion returns the artifact version: <version>-<pkgrel>, with pkgrel
// defaulting to "1". Existing ports therefore keep the historical
// <name>-<version>-1-<arch>.feather naming.
func (p *Package) FullVersion() string {
	return p.FullVersionFor("")
}

// FullVersionFor is FullVersion with a per-arch pkgrel override from
// [build.sources.<arch>].pkgrel.
func (p *Package) FullVersionFor(arch string) string {
	if p == nil {
		return ""
	}
	return p.Package.Version + "-" + p.PkgrelFor(arch)
}

// PkgrelFor returns the package release for arch, defaulting to "1".
func (p *Package) PkgrelFor(arch string) string {
	if p == nil {
		return "1"
	}
	if s, ok := p.Build.Sources[arch]; ok {
		if rel := strings.TrimSpace(s.Pkgrel); rel != "" {
			return rel
		}
	}
	rel := strings.TrimSpace(p.Package.Pkgrel)
	if rel == "" {
		rel = "1"
	}
	return rel
}

// SourceFor returns the source URL + checksum for targetArch. An explicit
// [build.sources.<arch>] entry wins; otherwise the legacy single
// source/checksum pair is used.
func (p *Package) SourceFor(targetArch string) (string, string) {
	if p == nil {
		return "", ""
	}
	if s, ok := p.Build.Sources[targetArch]; ok && strings.TrimSpace(s.URL) != "" {
		return s.URL, s.Checksum
	}
	return p.Build.Source, p.Build.Checksum
}

// ResolvedPrefix returns the prefix used to derive dependency search
// paths in the build environment (bin/, lib/, include/, ...). If the
// manifest sets [install].prefix explicitly we use it verbatim;
// otherwise we derive a default from the layout.
//
// For layout=system this is "/usr" even though feather overlays the
// stage tree at "/": system packages install into the FHS /usr tree
// (or /bin, /sbin, /etc, ...), so their tools and libraries are found
// at /usr/bin, /usr/lib, and so on. For app/compat this is the real
// on-disk overlay root.
func (p *Package) ResolvedPrefix() string {
	if p == nil {
		return "/usr"
	}
	if p.Install.Prefix != "" {
		return p.Install.Prefix
	}
	switch p.ResolvedLayout() {
	case "system":
		return "/usr"
	case "app":
		return "/apps/" + p.Package.Name
	case "compat":
		rt := p.Package.Runtime
		if rt == "" {
			rt = "unknown"
		}
		return "/compat/" + rt
	default:
		return "/usr"
	}
}

const (
	// LibcGlibc is the native PeacockOS ABI used by the base, build
	// rootfs, and desktop packages.
	LibcGlibc = "glibc"
	// LibcMusl is the static recovery/initramfs ABI built with the musl
	// cross toolchain.
	LibcMusl = "musl"
)

// ValidLibcs lists the accepted [package].libc values.
var ValidLibcs = []string{LibcGlibc, LibcMusl}

// IsValidLibc reports whether name is a recognised libc.
func IsValidLibc(name string) bool {
	for _, l := range ValidLibcs {
		if name == l {
			return true
		}
	}
	return false
}

// ResolvedLibc returns the package's target libc, defaulting to glibc so
// manifests written before the libc axis keep their existing behaviour.
func (p *Package) ResolvedLibc() string {
	if p == nil {
		return LibcGlibc
	}
	libc := strings.TrimSpace(p.Package.Libc)
	if libc == "" {
		return LibcGlibc
	}
	return libc
}

// SupportsFlavor reports whether this port participates in builds for
// the given base-distro flavor. A manifest that omits `flavor` lists
// all flavors implicitly.
//
// Deprecated: flavor is no longer the PeacockOS base build axis. Base
// packages use Libc; this remains for guest/compat metadata.
func (p *Package) SupportsFlavor(name string) bool {
	if p == nil || len(p.Package.Flavor) == 0 {
		return true
	}
	for _, f := range p.Package.Flavor {
		if f == name {
			return true
		}
	}
	return false
}

// ConstraintsFor returns the native package-version requirements that
// apply to flavor. The "*" table applies to every flavor; entries in a
// flavor-specific table override the wildcard for the same package.
func (p *Package) ConstraintsFor(flavor string) map[string]string {
	if p == nil || len(p.Native.Constraints) == 0 {
		return nil
	}
	out := make(map[string]string)
	for name, spec := range p.Native.Constraints["*"] {
		out[name] = spec
	}
	for name, spec := range p.Native.Constraints[flavor] {
		out[name] = spec
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// LoadPackage loads a package.toml
func LoadPackage(path string) (*Package, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read package manifest: %w", err)
	}

	var pkg Package
	if err := toml.Unmarshal(data, &pkg); err != nil {
		return nil, fmt.Errorf("failed to parse package manifest: %w", err)
	}

	// layout="peacock" wrote packages under the retired /peacock overlay.
	// Reject it instead of silently accepting it as layout=system, so an
	// old manifest fails with a fixable error.
	if pkg.Install.Layout == "peacock" {
		return nil, fmt.Errorf("%s: [install].layout = \"peacock\" was removed when the base became the root filesystem; use layout = \"system\" and install at the final path", path)
	}

	// libc is the only build axis for PeacockOS base packages. An explicit
	// unknown value is a manifest bug, not a reason to fall back silently.
	if libc := strings.TrimSpace(pkg.Package.Libc); libc != "" && !IsValidLibc(libc) {
		return nil, fmt.Errorf("%s: [package].libc = %q is invalid (valid: %s)", path, libc, strings.Join(ValidLibcs, ", "))
	}

	pkg.ManifestDir = filepath.Dir(path)
	return &pkg, nil
}

// LoadDevice loads a device.toml
func LoadDevice(path string) (*Device, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read device manifest: %w", err)
	}

	var dev Device
	if err := toml.Unmarshal(data, &dev); err != nil {
		return nil, fmt.Errorf("failed to parse device manifest: %w", err)
	}

	return &dev, nil
}
