package builder

// Operator-only bootstrap build path. This runs a port's normal phases
// directly on the host, with a seed tree as the compiler sysroot. It exists
// for the one-time toolchain publication: no sandbox, no chroot, no sudo,
// no package manager. It is not reachable from the worker or CI; the CLI
// rejects those callers before this code runs.
//
// The seed is not special metadata. It is a PeacockOS tree assembled by ftr
// from signed packages, and the packages built here are ordinary packages
// once they are signed and published.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"peacock/internal/manifest"
	"peacock/internal/runner"
)

// HostOptions configures the native bootstrap build path.
type HostOptions struct {
	// WorkDir is the host work root; build dirs land under
	// <WorkDir>/build.
	WorkDir string
	// SeedRoot is the PeacockOS seed/sysroot tree. It must already exist.
	SeedRoot string
}

// BuildPackageOnHost builds a package directly on the host against a seed
// sysroot. It is native only; a foreign-architecture bootstrap must run on
// that architecture's native host.
func (b *Builder) BuildPackageOnHost(pkg *manifest.Package, targetArch string, opts BuildOptions, host HostOptions) (string, error) {
	if targetArch != HostArchString() {
		return "", fmt.Errorf("host-build is native only: target %s on host %s (bootstrap on a native %s host)",
			targetArch, HostArchString(), targetArch)
	}
	if len(pkg.Build.BuildDepPackages) > 0 {
		return "", fmt.Errorf("host-build does not stage build_dep_packages; build %s through the normal sandbox first", pkg.Package.Name)
	}
	env, err := newHostBuildEnv(host)
	if err != nil {
		return "", err
	}
	plan, err := resolveBuildPlan(pkg, targetArch, opts)
	if err != nil {
		return "", err
	}
	if plan.BuildType == "binary" {
		return "", fmt.Errorf("host-build refuses binary repacks: %s", pkg.Package.Name)
	}
	if plan.Cross {
		return "", fmt.Errorf("host-build is native only: %s resolves a cross toolchain", pkg.Package.Name)
	}
	runner.Logf("Host build: seed %s, work %s\n", env.seedRoot, env.buildRoot)
	return b.buildPackageInEnv(pkg, targetArch, env, opts, plan)
}

type hostBuildEnv struct {
	buildRoot string
	seedRoot  string
}

func newHostBuildEnv(opts HostOptions) (*hostBuildEnv, error) {
	if strings.TrimSpace(opts.WorkDir) == "" {
		return nil, fmt.Errorf("host-build requires a work dir")
	}
	if strings.TrimSpace(opts.SeedRoot) == "" {
		return nil, fmt.Errorf("host-build requires a seed root")
	}
	seed, err := filepath.Abs(opts.SeedRoot)
	if err != nil {
		return nil, err
	}
	if fi, err := os.Stat(seed); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("host-build seed %s is not a directory", seed)
	}
	buildRoot := filepath.Join(opts.WorkDir, "host-build")
	if err := os.MkdirAll(buildRoot, 0o755); err != nil {
		return nil, fmt.Errorf("host-build: create %s: %w", buildRoot, err)
	}
	return &hostBuildEnv{buildRoot: buildRoot, seedRoot: seed}, nil
}

func (e *hostBuildEnv) Kind() string { return "host" }

// ToolPathPrefix puts the seed's tools before the host's. Until a tool is
// installed in the seed, the host copy still resolves.
func (e *hostBuildEnv) ToolPathPrefix() string { return e.seedRoot }

func (e *hostBuildEnv) WorkRootInEnv() string { return e.buildRoot }

func (e *hostBuildEnv) PrepareBuildDir(name string) (string, error) {
	dir := filepath.Join(e.buildRoot, name)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// InstallPackages never invokes a package manager. Dependencies already in
// the seed are satisfied; anything else is expected to come from the host
// tool set until its own port has been published (make, bison, perl, ...).
func (e *hostBuildEnv) InstallPackages(packages []string) error {
	if len(packages) == 0 {
		return nil
	}
	installed := e.seedPackages()
	for _, spec := range packages {
		name := depName(spec)
		if name == "" || installed[name] {
			continue
		}
		runner.Logf("host-build: %s is not in the seed DB; using the host tool or library\n", name)
	}
	return nil
}

// seedPackages returns the package names recorded in the seed's feather DB.
// A missing DB means an empty seed, not an error.
func (e *hostBuildEnv) seedPackages() map[string]bool {
	out := map[string]bool{}
	entries, err := os.ReadDir(filepath.Join(e.seedRoot, "var", "lib", "feather", "local"))
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(e.seedRoot, "var", "lib", "feather", "local", entry.Name(), "manifest.toml"))
		if err != nil {
			continue
		}
		name := manifestField(data, "name")
		if name != "" {
			out[name] = true
		}
	}
	return out
}

// manifestField extracts a quoted string from the [package] table of a
// feather manifest without pulling in a second parser here.
func manifestField(data []byte, key string) string {
	prefix := key + " = \""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, prefix) && strings.HasSuffix(line, "\"") {
			return strings.TrimSuffix(strings.TrimPrefix(line, prefix), "\"")
		}
	}
	return ""
}

func (e *hostBuildEnv) Run(argv []string) error {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = e.environ()
	return runner.RunCmd(cmd)
}

func (e *hostBuildEnv) Close() error { return nil }

// environ hands the compiler off to the seed once it exists. Before that,
// the host compiler builds binutils/glibc/prerequisites as designed. When
// the seed GCC is present it is invoked with --sysroot so target headers and
// libraries always come from the seed; host make/bison/perl still resolve
// from PATH until their ports are installed.
func (e *hostBuildEnv) environ() []string {
	env := os.Environ()
	// Seed tools are dynamically linked and carry no rpath. Their shared
	// libraries live in the seed, but the seed has no loader yet while the
	// first glibc is built. Point those tools at the seed's usr/lib (and
	// usr/lib64 for GCC target libraries) while the host loader and host
	// libc still provide the runtime. Never add the seed's /lib or /lib64:
	// that would shadow the host libc for host tools.
	libPath := filepath.Join(e.seedRoot, "usr", "lib64") + ":" + filepath.Join(e.seedRoot, "usr", "lib")
	env = prependEnv(env, "LD_LIBRARY_PATH", libPath)

	// Once the seed carries a usable target libc, ports that configure
	// --with-<lib>=/usr need the seed root in front of that path. This also
	// tells the GCC recipe to pass --with-build-sysroot, whether the seed
	// compiler exists yet or the host compiler is still doing the build.
	if fileExists(filepath.Join(e.seedRoot, "usr", "include", "stdio.h")) {
		env = setEnv(env, "PEACOCK_SYSROOT", e.seedRoot)
		// Configure scripts consult pkg-config for target libraries. The
		// host pkg-config binary may run, but every .pc file and every -I/-L
		// it returns must resolve inside the seed, never the host /usr.
		pkgDirs := strings.Join([]string{
			filepath.Join(e.seedRoot, "usr", "lib", "pkgconfig"),
			filepath.Join(e.seedRoot, "usr", "lib64", "pkgconfig"),
			filepath.Join(e.seedRoot, "usr", "share", "pkgconfig"),
		}, ":")
		env = setEnv(env, "PKG_CONFIG_PATH", pkgDirs)
		env = setEnv(env, "PKG_CONFIG_LIBDIR", pkgDirs)
		env = setEnv(env, "PKG_CONFIG_SYSROOT_DIR", e.seedRoot)
	}

	cc := filepath.Join(e.seedRoot, "usr", "bin", "gcc")
	cxx := filepath.Join(e.seedRoot, "usr", "bin", "g++")
	if isExecutable(cc) {
		env = setEnv(env, "CC", cc+" --sysroot="+e.seedRoot)
		if isExecutable(cxx) {
			env = setEnv(env, "CXX", cxx+" --sysroot="+e.seedRoot)
		}
		return env
	}
	// Before the seed GCC exists, the host compiler builds the seed packages.
	// Once the seed glibc is installed, target headers and libraries must come
	// from the seed; the host compiler and its own runtime still run host
	// tools. The GCC build additionally needs the *_FOR_TARGET flags because
	// its stage-1 compiler is built here but target libraries are not.
	if isDir(filepath.Join(e.seedRoot, "usr", "include")) {
		sysroot := "--sysroot=" + e.seedRoot
		if fileExists(filepath.Join(e.seedRoot, "usr", "include", "stdio.h")) {
			ccHost := strings.TrimSpace(os.Getenv("CC"))
			if ccHost == "" {
				ccHost = "gcc"
			}
			cxxHost := strings.TrimSpace(os.Getenv("CXX"))
			if cxxHost == "" {
				cxxHost = "g++"
			}
			env = setEnv(env, "CC", ccHost+" "+sysroot)
			env = setEnv(env, "CXX", cxxHost+" "+sysroot)
		}
		env = appendEnv(env, "CFLAGS_FOR_TARGET", sysroot)
		env = appendEnv(env, "CXXFLAGS_FOR_TARGET", sysroot)
		env = appendEnv(env, "LDFLAGS_FOR_TARGET", sysroot)
	}
	return env
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

func isExecutable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	for i, item := range env {
		if strings.HasPrefix(item, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}

func appendEnv(env []string, key, value string) []string {
	prefix := key + "="
	for i, item := range env {
		if strings.HasPrefix(item, prefix) {
			env[i] = item + " " + value
			return env
		}
	}
	return append(env, prefix+value)
}

func prependEnv(env []string, key, value string) []string {
	prefix := key + "="
	for i, item := range env {
		if strings.HasPrefix(item, prefix) {
			if cur := strings.TrimPrefix(item, prefix); cur != "" {
				value += ":" + cur
			}
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}
