package native

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"peacock/internal/builder"
	"peacock/internal/manifest"
	"peacock/internal/runner"
)

func currentUID() int { return os.Getuid() }
func currentGID() int { return os.Getgid() }

// essentials returns the tooling the packager itself needs. Port-specific
// compilers and libraries stay in [build].build_deps.
func essentials(c Conventions) []string {
	switch c.PackageManager {
	case "pacman":
		return []string{"bash", "fakeroot", "findutils", "coreutils", "sed", "grep", "gawk", "tar", "gzip", "patch", "make"}
	case "apk":
		// abuild pulls build-base/fakeroot; bash is for ports that use it.
		return []string{"abuild", "fakeroot", "bash", "findutils", "coreutils", "sed", "grep", "gawk", "tar", "gzip", "patch", "make"}
	case "apt":
		// dpkg-deb ships in dpkg itself; fakeroot is cheap and lets ports
		// that expect it work unchanged.
		return []string{"fakeroot", "findutils", "coreutils", "sed", "grep", "gawk", "tar", "gzip", "patch"}
	case "zypper":
		// openSUSE has no rpm-sign package; rpmsign ships in rpm itself and
		// rpm-build pulls it in. createrepo_c writes the repo metadata.
		return []string{"rpm-build", "createrepo_c", "findutils", "coreutils", "sed", "grep", "gawk", "tar", "gzip", "patch", "make"}
	case "dnf":
		// Fedora splits rpmsign into rpm-sign, which rpm-build does not pull
		// in; createrepo_c writes the repo metadata.
		return []string{"rpm-build", "rpm-sign", "createrepo_c", "findutils", "coreutils", "sed", "grep", "gawk", "tar", "gzip", "patch", "make"}
	case "xbps":
		// xz/zstd unpack the source archives: Void's minimal rootfs ships
		// tar but neither decompressor, so `tar -xJf` fails with ENOENT.
		return []string{"xbps", "findutils", "coreutils", "sed", "grep", "gawk", "tar", "gzip", "xz", "zstd", "patch", "make"}
	default:
		return nil
	}
}

// resolveBuildDeps translates the port's canonical (Arch-shaped) build_deps
// through the flavor alias table, expands base-devel, and applies a few
// distro naming quirks that aren't worth a table entry.
func resolveBuildDeps(pkg *manifest.Package, c Conventions) []string {
	deps := append([]string{}, pkg.Build.BuildDeps...)
	deps = append(deps, pkg.Native.Makedepends...)

	// Canonicalise known naming quirks first so the alias table sees the
	// flavor's own spelling (for example Fedora's pkgconf-pkg-config). Then
	// let the table rewrite library/header packages and expand base-devel
	// only if the table did not already map it.
	for i, d := range deps {
		deps[i] = buildDepAlias(c.Flavor, d)
	}
	deps = builder.ResolveBuildDeps(deps, c.Flavor)

	out := make([]string, 0, len(deps))
	for _, d := range deps {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if d == "base-devel" {
			out = append(out, baseDevelFor(c)...)
			continue
		}
		out = append(out, d)
	}
	return dedupeStrings(out)
}

func baseDevelFor(c Conventions) []string {
	switch c.Flavor {
	case "arch":
		return []string{"base-devel"}
	case "alpine":
		return []string{"build-base"}
	case "debian", "kali":
		return []string{"build-essential"}
	case "opensuse", "fedora":
		return []string{"gcc", "gcc-c++", "make"}
	case "void":
		return []string{"base-devel"}
	default:
		return nil
	}
}

func buildDepAlias(flavor, dep string) string {
	switch flavor {
	case "opensuse", "fedora":
		switch dep {
		case "g++":
			return "gcc-c++"
		case "pkg-config":
			return "pkgconf"
		}
		if flavor == "fedora" {
			switch dep {
			case "ninja":
				return "ninja-build"
			}
		}
	case "void":
		if dep == "pkg-config" {
			return "pkgconf"
		}
	}
	return dep
}

// resolveRuntimeDeps derives the native package's runtime dependencies from
// the port metadata. [native].depends (or the CLI override) wins; otherwise
// [package].depends plus the build dependency lists and the init-specific
// list for the flavor are used.
func resolveRuntimeDeps(pkg *manifest.Package, c Conventions, override []string) []string {
	deps := append([]string{}, override...)
	if len(deps) == 0 {
		deps = append(deps, pkg.Native.Depends...)
	}
	if len(deps) == 0 {
		deps = append(deps, pkg.Package.Depends...)
		deps = append(deps, pkg.Build.Dependencies...)
		switch c.Init {
		case "systemd":
			deps = append(deps, pkg.Build.DependenciesSystemd...)
		case "openrc":
			deps = append(deps, pkg.Build.DependenciesOpenRC...)
		case "runit":
			// Void's service manager is runit; ports that only describe
			// OpenRC/systemd deps still usually need the same libraries.
			deps = append(deps, pkg.Build.DependenciesOpenRC...)
		}
	}
	deps = builder.ResolveNativeDeps(deps, c.Flavor)

	out := make([]string, 0, len(deps))
	for _, d := range deps {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		out = append(out, formatDep(d, c.Flavor))
	}
	return dedupeStrings(out)
}

// formatDep rewrites a canonical dependency constraint into the flavor's
// syntax. Arch/Alpine/Void already accept the canonical `name>=version`
// form; Debian wants `name (>= version)` and RPM wants spaces.
func formatDep(dep, flavor string) string {
	name, op, ver := splitDep(dep)
	if op == "" {
		// xbps requires a versioned pattern; "name" alone fails dependency
		// parsing with "can't guess pkgname". Official Void packages use
		// "name>=0" for unversioned dependencies.
		if flavor == "void" {
			return name + ">=0"
		}
		return name
	}
	switch flavor {
	case "debian", "kali":
		debOp := op
		switch op {
		case ">":
			debOp = ">>"
		case "<":
			debOp = "<<"
		}
		return fmt.Sprintf("%s (%s %s)", name, debOp, ver)
	case "opensuse", "fedora":
		return fmt.Sprintf("%s %s %s", name, op, ver)
	default:
		return name + op + ver
	}
}

func splitDep(dep string) (name, op, ver string) {
	dep = strings.TrimSpace(dep)
	for _, candidate := range []string{">=", "<=", "!=", "=", ">", "<"} {
		if i := strings.Index(dep, candidate); i > 0 {
			return strings.TrimSpace(dep[:i]), candidate, strings.TrimSpace(dep[i+len(candidate):])
		}
	}
	return dep, "", ""
}

// installPackages installs distro packages into root with the flavor's own
// package manager. It is a no-op for an empty list.
func installPackages(root string, c Conventions, packages []string) error {
	packages = dedupeStrings(packages)
	if len(packages) == 0 {
		return nil
	}
	if err := ensurePackageSources(root, c); err != nil {
		return err
	}
	runner.Logf("Installing %s packages: %s\n", c.Flavor, strings.Join(packages, " "))
	cmd := packageManagerCommand(c, packages)
	if err := chrootRun(root, cmd); err != nil {
		return fmt.Errorf("%s install (%s): %w", c.PackageManager, strings.Join(packages, " "), err)
	}
	return nil
}

func packageManagerCommand(c Conventions, packages []string) string {
	quoted := make([]string, len(packages))
	for i, p := range packages {
		quoted[i] = shellQuote(p)
	}
	args := strings.Join(quoted, " ")
	switch c.PackageManager {
	case "pacman":
		return "pacman -Sy --needed --noconfirm " + args
	case "apk":
		return "apk add --no-cache " + args
	case "apt":
		return "apt-get update && apt-get install -y --no-install-recommends " + args
	case "zypper":
		// --force-resolution lets zypper replace the rootfs's busybox
		// applets (busybox-diffutils) with the real packages rpm-build
		// requires, instead of stopping at an interactive prompt.
		return "zypper -n --gpg-auto-import-keys refresh && zypper -n install -y --force-resolution " + args
	case "dnf":
		return "dnf -y --setopt=install_weak_deps=False install " + args
	case "xbps":
		// The rootfs archive is dated in the flavor blueprint and can be
		// behind current repos. Installing into that stale set conflicts
		// (a newer libuuid breaks the root's util-linux), so update xbps
		// itself first, then the whole system, before adding build deps.
		return "xbps-install -Suy xbps && xbps-install -Suy && xbps-install -S -y " + args
	default:
		return "false"
	}
}

// ensurePackageSources fills in the one gap the minimal container images
// sometimes have: no configured package repository.
func ensurePackageSources(root string, c Conventions) error {
	switch c.Flavor {
	case "alpine":
		path := filepath.Join(root, "etc", "apk", "repositories")
		if data, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(data)) != "" {
			return nil
		}
		return writeRootFile(root, "etc/apk/repositories",
			"https://dl-cdn.alpinelinux.org/alpine/v3.24/main\n"+
				"https://dl-cdn.alpinelinux.org/alpine/v3.24/community\n", 0o644)
	case "debian":
		return ensureDebSources(root, "http://deb.debian.org/debian", "trixie")
	case "kali":
		return ensureDebSources(root, "http://http.kali.org/kali", "kali-rolling")
	default:
		return nil
	}
}

func ensureDebSources(root, mirror, suite string) error {
	path := filepath.Join(root, "etc", "apt", "sources.list")
	if data, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(data)) != "" {
		return nil
	}
	line := fmt.Sprintf("deb %s %s main contrib non-free non-free-firmware\n", mirror, suite)
	return writeRootFile(root, "etc/apt/sources.list", line, 0o644)
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}
