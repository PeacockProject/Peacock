// Package toolchain resolves a port's abstract build capabilities (e.g.
// "c-toolchain") into concrete PeacockOS packages, per libc (glibc or
// musl) and build mode (native or cross), using
// peacock-ports/toolchains.toml.
//
// The retired axis was the base-distro build flavor (arch/debian/alpine).
// PeacockOS base packages declare [package].libc instead; guest flavors
// never select the build environment.
//
// See Peacock/docs/design/peacockos-build-environment.md for the design.
package toolchain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"peacock/internal/manifest"
	"peacock/internal/ports"
)

// Root overrides the directory holding toolchains.toml. Empty (default)
// resolves it under the peacock-ports tree. Tests set this to a fixture
// dir.
var Root = ""

// entry is one (libc, mode, capability) cell: either a package list or an
// explicit unsupported reason. Exactly one should be set.
type entry struct {
	Packages    []string `toml:"packages"`
	Unsupported string   `toml:"unsupported"`
}

// file mirrors toolchains.toml.
//
//	[triples.<libc>]  arch -> GNU triple
//	[libc.<libc>.<mode>.<capability>]  -> entry
type file struct {
	Triples map[string]map[string]string           `toml:"triples"`
	Libc    map[string]map[string]map[string]entry `toml:"libc"`
}

// Resolution is the result of resolving a port's capabilities.
type Resolution struct {
	// Packages to install into the build environment for the resolved
	// capabilities (in addition to the port's plain build_deps).
	Packages []string
	// CrossCompile is the derived CROSS_COMPILE prefix (e.g.
	// "aarch64-linux-gnu-") when a cross-named compiler is used, else "".
	// Musl builds always set it because musl-cross-<arch> is a cross
	// toolchain even when the target arch is the host arch. Callers honor
	// an explicit port [build].cross_compile over this.
	CrossCompile string
}

// loadFile reads + parses toolchains.toml from the resolved root.
func loadFile() (*file, string, error) {
	root := Root
	if root == "" {
		if r, ok := ports.Resolve(); ok {
			root = r
		} else {
			root = "peacock-ports"
		}
	}
	path := filepath.Join(root, "toolchains.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, path, fmt.Errorf("toolchain: read %s: %w", path, err)
	}
	var f file
	if err := toml.Unmarshal(data, &f); err != nil {
		return nil, path, fmt.Errorf("toolchain: parse %s: %w", path, err)
	}
	return &f, path, nil
}

// Resolve turns a port's capabilities into concrete packages + a derived
// CROSS_COMPILE. libc is the package's [package].libc (empty defaults to
// glibc). cross selects the cross vs native package set; targetArch +
// tripleOverride determine the {triple}/{arch} substitutions and the
// derived prefix.
//
// Every failure (invalid libc, unknown capability, no entry for the
// libc/mode, an "unsupported" cell, a missing triple/arch for a
// referenced token) returns an error at this point — before any build
// work — so a bad combo fails fast rather than mid-build.
func Resolve(capabilities []string, targetArch, tripleOverride, libcName string, cross bool) (Resolution, error) {
	var res Resolution

	libcName = strings.TrimSpace(libcName)
	if libcName == "" {
		libcName = manifest.LibcGlibc
	}
	if !manifest.IsValidLibc(libcName) {
		return res, fmt.Errorf("toolchain: invalid libc %q (valid: %s)", libcName, strings.Join(manifest.ValidLibcs, ", "))
	}

	// Glibc native builds with no capabilities need no table at all. Musl
	// and cross builds always consult it to derive CROSS_COMPILE.
	if len(capabilities) == 0 && !cross && libcName != manifest.LibcMusl {
		return res, nil
	}

	f, path, err := loadFile()
	if err != nil {
		return res, err
	}

	mode := "native"
	if cross {
		mode = "cross"
	}

	triple := tripleOverride
	if triple == "" && targetArch != "" {
		triple = f.Triples[libcName][targetArch]
	}
	if libcName == manifest.LibcMusl && targetArch != "" && triple == "" {
		return res, fmt.Errorf("toolchain: no %s triple for target arch %q in %s", libcName, targetArch, path)
	}

	arch := portArch(targetArch)

	if len(capabilities) > 0 {
		modes, ok := f.Libc[libcName]
		if !ok {
			return res, fmt.Errorf("toolchain: libc %q has no toolchain table in %s", libcName, path)
		}
		caps, ok := modes[mode]
		if !ok {
			return res, fmt.Errorf("toolchain: libc %q has no %q block in %s", libcName, mode, path)
		}
		for _, cap := range capabilities {
			e, ok := caps[cap]
			if !ok {
				return res, fmt.Errorf("toolchain: capability %q undefined for libc %q (%s) in %s", cap, libcName, mode, path)
			}
			if e.Unsupported != "" {
				return res, fmt.Errorf("toolchain: capability %q (%s/%s) unsupported: %s", cap, libcName, mode, e.Unsupported)
			}
			for _, p := range e.Packages {
				sub, err := substitute(p, triple, arch, targetArch)
				if err != nil {
					return res, err
				}
				res.Packages = append(res.Packages, sub)
			}
		}
	}

	// Musl always uses the <triple>- prefixed cross compiler. Glibc only
	// derives a prefix when cross-building.
	if cross || libcName == manifest.LibcMusl {
		res.CrossCompile = deriveCC(f, libcName, targetArch, tripleOverride)
	}
	return res, nil
}

// deriveCC computes the CROSS_COMPILE prefix from the triple
// (override -> table). Returns "" if neither yields a triple.
func deriveCC(f *file, libcName, targetArch, tripleOverride string) string {
	t := tripleOverride
	if t == "" && targetArch != "" {
		t = f.Triples[libcName][targetArch]
	}
	if t == "" {
		return ""
	}
	return t + "-"
}

// portArch maps a target arch to the name used by PeacockOS toolchain
// packages (musl-cross-<arch>, cross-gcc-<arch>). armv7h and armv7 share
// the armv7 package.
func portArch(targetArch string) string {
	switch targetArch {
	case "armv7", "armv7h":
		return "armv7"
	case "aarch64", "x86_64":
		return targetArch
	default:
		return targetArch
	}
}

// substitute expands {triple} / {arch} in a package string, fail-fast
// when a referenced token has no value for the arch.
func substitute(pkg, triple, arch, targetArch string) (string, error) {
	if strings.Contains(pkg, "{triple}") {
		if triple == "" {
			return "", fmt.Errorf("toolchain: %q needs {triple} but no triple for arch %q", pkg, targetArch)
		}
		pkg = strings.ReplaceAll(pkg, "{triple}", triple)
	}
	if strings.Contains(pkg, "{arch}") {
		if arch == "" {
			return "", fmt.Errorf("toolchain: %q needs {arch} but no target arch was given", pkg)
		}
		pkg = strings.ReplaceAll(pkg, "{arch}", arch)
	}
	return pkg, nil
}
