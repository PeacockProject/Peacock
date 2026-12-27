package builder

// Sandbox build path. This is the "new" environment behind the
// BuildEnvironment seam: no sudo, no chroot, no mount. bwrap owns the
// namespaces, overlay, /proc, /dev, /sys, and DNS.
//
// The sandbox is PeacockOS-native. Its rootfs is the package authority: the
// rootfs feather DB says what is already installed, and missing build
// dependencies are installed with the rootfs's own ftr and feather.conf
// before the build script runs. No distro package manager participates.

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"peacock/internal/featherroot"
	"peacock/internal/manifest"
	"peacock/internal/rootfs"
	"peacock/internal/runner"
	"peacock/internal/sandbox"
)

// SandboxOptions configures a sandbox-backed package build.
type SandboxOptions struct {
	// Rootfs is either a rootfs artifact dir (containing rootfs.toml +
	// tree/) or the normalized tree itself. Empty resolves the conventional
	// <WorkDir>/rootfs/<chrootArch> artifact.
	Rootfs string
	// WorkDir is the host build work dir. Build dirs land in
	// <WorkDir>/build, and only that build root is bound at /work. The rest
	// of WorkDir (rootfs artifact, package store, sandbox state, logs) is
	// not visible inside the sandbox.
	WorkDir string
	// Network keeps the host network namespace. Dependency downloads need
	// it; set false for a fully offline build.
	Network bool
	// Env is forwarded into the sandbox.
	Env map[string]string
	// ExtraInstalls are .feather artifacts installed into the per-build
	// overlay before the build script runs. The pipeline uses this for
	// build_dep_packages: each dependency is built separately and its
	// artifact is overlaid here.
	ExtraInstalls []string
	// BuildDepsStaged tells BuildPackageInSandbox that the caller already
	// built and staged build_dep_packages via ExtraInstalls. Without it, a
	// package that declares build_dep_packages is rejected instead of
	// silently building without its dependencies.
	BuildDepsStaged bool
	// SysrootInstalls are target .feather artifacts merged into the cross
	// toolchain's /usr/<triple> sysroot before the build. They are target
	// libraries (headers, shared libs, pkg-config files), not host tools,
	// so they are copied under the sysroot instead of over the build root.
	SysrootInstalls []string
}

type sandboxBuildEnv struct {
	runner     *sandbox.Runner
	workDir    string
	stateDir   string
	rootfsTree string
	chrootArch string

	pendingDeps []string

	installedSet    map[string]bool
	installedLoaded bool
	installedErr    error
}

// BuildPackageInSandbox builds a package inside a bwrap sandbox. It skips
// EnsureBuildChroot, sudo mounts, the qemu master-root dance, and all
// host-root package installation; the rootfs + sandbox provide those.
func (b *Builder) BuildPackageInSandbox(pkg *manifest.Package, targetArch string, opts BuildOptions, sb SandboxOptions) (string, error) {
	plan, err := resolveBuildPlan(pkg, targetArch, opts)
	if err != nil {
		return "", err
	}
	if len(pkg.Build.BuildDepPackages) > 0 && !sb.BuildDepsStaged {
		return "", fmt.Errorf(
			"package %s uses build_dep_packages, which must be built and staged by the caller "+
				"through SandboxOptions.ExtraInstalls",
			pkg.Package.Name)
	}
	if sb.WorkDir == "" {
		return "", fmt.Errorf("sandbox build requires a work dir")
	}

	env, err := newSandboxBuildEnv(b, sb, plan)
	if err != nil {
		return "", err
	}
	defer func() {
		if err := env.Close(); err != nil {
			runner.Logf("warning: closing sandbox environment: %v\n", err)
		}
	}()
	return b.buildPackageInEnv(pkg, targetArch, env, opts, plan)
}

func newSandboxBuildEnv(b *Builder, sb SandboxOptions, plan *buildPlan) (*sandboxBuildEnv, error) {
	rootfsArg := sb.Rootfs
	if rootfsArg == "" {
		rootfsArg = rootfs.DefaultDir(sb.WorkDir, plan.ChrootArch)
	}
	rootfsTree, err := resolveRootfsTree(rootfsArg, plan.ChrootArch)
	if err != nil {
		return nil, err
	}

	stateParent := filepath.Join(sb.WorkDir, "sandbox")
	if err := os.MkdirAll(stateParent, 0o755); err != nil {
		return nil, fmt.Errorf("sandbox: create state parent: %w", err)
	}
	stateDir, err := os.MkdirTemp(stateParent, "build-")
	if err != nil {
		return nil, fmt.Errorf("sandbox: create build state dir: %w", err)
	}

	env := make(map[string]string, len(sb.Env)+2)
	for k, v := range sb.Env {
		env[k] = v
	}
	env["PEACOCK_SANDBOX"] = "1"
	env["PEACOCK_JOBS"] = envOr("PEACOCK_JOBS", "4")

	extraBinds, err := localRepoBinds(rootfsTree)
	if err != nil {
		_ = os.RemoveAll(stateDir)
		return nil, err
	}

	// Older developer rootfs snapshots pinned genmirror's retired /peacock
	// endpoint. Keep the rootfs digest and its signing key intact by binding
	// the corrected config only into the temporary port sandbox.
	if b.PortPublicKey != "" {
		bind, err := portMirrorConfig(rootfsTree, stateDir, plan.ChrootArch)
		if err != nil {
			_ = os.RemoveAll(stateDir)
			return nil, err
		}
		if bind != nil {
			extraBinds = append(extraBinds, *bind)
			runner.Logln("Using genmirror /edge for the legacy /peacock sandbox repository")
		}
	}

	// Bind only the build root, never the whole work dir: the rootfs
	// artifact, package store, and per-build overlay state live under
	// WorkDir and must stay unwritable from inside the sandbox.
	sr, err := sandbox.New(sandbox.Options{
		Rootfs:     rootfsTree,
		HostWork:   filepath.Join(sb.WorkDir, "build"),
		StateDir:   stateDir,
		Network:    sb.Network,
		Env:        env,
		ExtraBinds: extraBinds,
	})
	if err != nil {
		_ = os.RemoveAll(stateDir)
		return nil, err
	}
	if err := seedUsrMergeLinks(sr.UpperDir(), sr.Rootfs()); err != nil {
		_ = sr.Close()
		_ = os.RemoveAll(stateDir)
		return nil, fmt.Errorf("sandbox: seed overlay links: %w", err)
	}
	for _, artifact := range sb.ExtraInstalls {
		if err := installSandboxFeather(sr, rootfsTree, artifact); err != nil {
			_ = sr.Close()
			_ = os.RemoveAll(stateDir)
			return nil, err
		}
	}
	if len(sb.SysrootInstalls) > 0 {
		triple := strings.TrimSuffix(plan.CrossCompile, "-")
		if triple == "" {
			_ = sr.Close()
			_ = os.RemoveAll(stateDir)
			return nil, fmt.Errorf("sandbox: SysrootInstalls require a cross toolchain")
		}
		prefix := filepath.Join("usr", triple)
		for _, artifact := range sb.SysrootInstalls {
			if err := mergeFeatherIntoDir(artifact, sr.UpperDir(), prefix); err != nil {
				_ = sr.Close()
				_ = os.RemoveAll(stateDir)
				return nil, fmt.Errorf("sandbox: stage %s into cross sysroot: %w", filepath.Base(artifact), err)
			}
		}
	}
	return &sandboxBuildEnv{
		runner:     sr,
		workDir:    sb.WorkDir,
		stateDir:   stateDir,
		rootfsTree: rootfsTree,
		chrootArch: plan.ChrootArch,
	}, nil
}

// localRepoBinds exposes file:// repositories named by the rootfs's own
// feather.conf at the same absolute path inside the sandbox. The rootfs
// config stays authoritative: this adds no repo, URL, name, or trust root.
func localRepoBinds(rootfsTree string) ([]sandbox.Bind, error) {
	confPath := filepath.Join(rootfsTree, "etc", "feather", "feather.conf")
	data, err := os.ReadFile(confPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("sandbox: read rootfs feather config %s: %w", confPath, err)
	}
	var conf struct {
		Repos []struct {
			URL string `toml:"url"`
		} `toml:"repos"`
	}
	if err := toml.Unmarshal(data, &conf); err != nil {
		return nil, fmt.Errorf("sandbox: parse rootfs feather config %s: %w", confPath, err)
	}
	var binds []sandbox.Bind
	seen := make(map[string]bool)
	for _, repo := range conf.Repos {
		url := strings.TrimSpace(repo.URL)
		if !strings.HasPrefix(url, "file://") {
			continue
		}
		path := strings.TrimPrefix(url, "file://")
		if path == "" {
			continue
		}
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("sandbox: file:// repo %q in %s must use an absolute path", url, confPath)
		}
		path = filepath.Clean(path)
		if seen[path] {
			continue
		}
		seen[path] = true
		fi, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("sandbox: local repo %s from %s: %w", path, confPath, err)
		}
		if !fi.IsDir() {
			return nil, fmt.Errorf("sandbox: local repo %s from %s is not a directory", path, confPath)
		}
		binds = append(binds, sandbox.Bind{Source: path, Target: path, ReadOnly: true})
	}
	return binds, nil
}

// installSandboxFeather installs a .feather into the writable overlay upper.
// ftr runs inside the same sandbox as the build, with the overlay mounted at
// /, so package hooks execute against the rootfs and cannot reach the host
// home or signing keys. The rootfs's own ftr is used; the artifact is bound
// in read-only and all writes go to the overlay upper.
func installSandboxFeather(sr *sandbox.Runner, rootfsTree, artifact string) error {
	if err := seedUsrMergeLinks(sr.UpperDir(), sr.Rootfs()); err != nil {
		return fmt.Errorf("sandbox: seed overlay links: %w", err)
	}
	ftr, err := sandboxFtr(sr, rootfsTree)
	if err != nil {
		return err
	}
	info, err := os.Stat(artifact)
	if err != nil {
		return fmt.Errorf("sandbox: build dependency %s: %w", artifact, err)
	}
	if info.IsDir() {
		return fmt.Errorf("sandbox: build dependency %s is a directory, want a .feather", artifact)
	}

	const artifactTarget = "/run/peacock-dep.feather"
	argv := append([]string{ftr}, sandboxFeatherInstallArgs("/", artifactTarget)...)
	err = sr.Run(argv, sandbox.RunOptions{
		Dir: "/",
		Env: map[string]string{
			"FTR_DB_ROOT": "/var/lib/feather",
			"FTR_CONFIG":  "/etc/feather/feather.conf",
		},
		Binds: []sandbox.Bind{
			{Source: artifact, Target: artifactTarget, ReadOnly: true},
		},
	})
	if err != nil {
		return fmt.Errorf("sandbox: install build dependency %s: %w", filepath.Base(artifact), err)
	}
	return nil
}

// mergeFeatherIntoDir extracts a .feather's files/ payload below
// root/prefix. Cross sysroot dependencies use this to expose target headers
// and libraries to the compiler at /usr/<triple> without installing them
// over the build root. Package payload paths are untrusted input: anything
// that escapes prefix is rejected.
func mergeFeatherIntoDir(artifact, root, prefix string) error {
	file, err := os.Open(artifact)
	if err != nil {
		return err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("open %s: %w", filepath.Base(artifact), err)
	}
	defer gz.Close()

	prefixDir := filepath.Join(root, filepath.FromSlash(prefix))
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := path.Clean(hdr.Name)
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return fmt.Errorf("payload path escapes sysroot: %q", hdr.Name)
		}
		if name == "manifest.toml" || name == "hooks" || strings.HasPrefix(name, "hooks/") {
			continue
		}
		if name == "." || name == "files" {
			continue
		}
		if !strings.HasPrefix(name, "files/") {
			continue
		}
		rel := path.Clean(strings.TrimPrefix(name, "files/"))
		if rel == "." {
			continue
		}
		if rel == ".." || strings.HasPrefix(rel, "../") || path.IsAbs(rel) {
			return fmt.Errorf("payload path escapes sysroot: %q", hdr.Name)
		}
		dst := filepath.Join(prefixDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, os.FileMode(hdr.Mode)&0o777); err != nil {
				return err
			}
		case tar.TypeReg:
			out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(hdr.Mode)&0o777)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			_ = os.Remove(dst)
			if err := os.Symlink(hdr.Linkname, dst); err != nil {
				return err
			}
		default:
			// Device nodes, fifos, and hard links never appear in a
			// package stage; ignoring them keeps the sysroot regular.
		}
	}
	return nil
}

// sandboxFtr returns the in-sandbox ftr path. It checks the rootfs lower and
// the overlay upper, since a local build dependency may have installed ftr.
func sandboxFtr(sr *sandbox.Runner, rootfsTree string) (string, error) {
	for _, root := range []string{rootfsTree, sr.UpperDir()} {
		path := filepath.Join(root, "usr", "bin", "ftr")
		fi, err := os.Stat(path)
		if err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return "/usr/bin/ftr", nil
		}
	}
	return "", fmt.Errorf("sandbox: rootfs has no executable /usr/bin/ftr")
}

// sandboxFeatherInstallArgs spells out every ftr layout prefix for the
// sandbox root. --root only covers layout=system; the explicit app/compat/
// data prefixes make the target layout unambiguous and keep this helper
// correct if the install root ever moves off /.
func sandboxFeatherInstallArgs(root, artifact string) []string {
	return []string{
		"install",
		"--root", root,
		"--apps-prefix", filepath.Join(root, "apps"),
		"--compat-prefix", filepath.Join(root, "compat"),
		"--data-prefix", filepath.Join(root, "data"),
		"--allow-unsigned",
		artifact,
	}
}

// seedUsrMergeLinks creates the rootfs's relative top-level usr-merge links
// (bin, sbin, lib, lib64) in the overlay upper, along with their targets.
// Absolute links are skipped: following one on the host would escape the
// overlay. A missing link is left alone so a real rootfs directory still
// merges normally.
func seedUsrMergeLinks(upper, rootfs string) error {
	for _, name := range []string{"bin", "sbin", "lib", "lib64"} {
		dest, err := os.Readlink(filepath.Join(rootfs, name))
		if err != nil || filepath.IsAbs(dest) {
			continue
		}
		target := filepath.Clean(filepath.Join(upper, dest))
		rel, err := filepath.Rel(upper, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("sandbox: rootfs usr-merge link %s escapes the overlay: %q", name, dest)
		}
		if err := os.MkdirAll(target, 0o755); err != nil {
			return err
		}
		linkPath := filepath.Join(upper, name)
		if _, err := os.Lstat(linkPath); err == nil {
			continue
		}
		if err := os.Symlink(dest, linkPath); err != nil {
			return err
		}
	}
	return nil
}

// resolveRootfsTree accepts either an artifact dir (rootfs.toml + tree/) or
// a bare normalized tree, and returns the tree path. Artifact dirs get the
// strict build check: native feather DB, ftr, no distro state, and feather in
// the recorded package set. Bare trees are accepted for fixtures and local
// development; the first ftr invocation still fails if they are incomplete.
func resolveRootfsTree(arg, arch string) (string, error) {
	arg, err := filepath.Abs(arg)
	if err != nil {
		return "", err
	}
	if fi, err := os.Stat(filepath.Join(arg, rootfs.TreeName)); err == nil && fi.IsDir() {
		if _, err := rootfs.VerifyForBuild(arg, arch, []string{"feather"}, false); err != nil {
			return "", err
		}
		return rootfs.TreePath(arg), nil
	}
	if fi, err := os.Stat(arg); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("sandbox: rootfs %s is not a directory or rootfs artifact", arg)
	}
	return arg, nil
}

func (e *sandboxBuildEnv) Kind() string { return "sandbox" }

func (e *sandboxBuildEnv) ToolPathPrefix() string { return "" }

func (e *sandboxBuildEnv) WorkRootInEnv() string { return "/work" }

func (e *sandboxBuildEnv) PrepareBuildDir(name string) (string, error) {
	dir := filepath.Join(e.workDir, "build", name)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// InstallPackages records build dependencies that the rootfs does not
// already provide. The rootfs feather DB is authoritative, and anything it
// owns is skipped instead of being reinstalled. Missing packages are
// installed with the rootfs's own ftr and feather.conf in the same sandbox
// (same overlay) immediately before the build script runs. No pacman/apk/apt
// invocation ever happens at build time.
func (e *sandboxBuildEnv) InstallPackages(packages []string) error {
	if len(packages) == 0 {
		return nil
	}
	provided, err := e.installedProvides()
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(packages))
	missing := make([]string, 0, len(packages))
	for _, spec := range packages {
		name := depName(spec)
		if name == "" || provided[name] || seen[name] {
			continue
		}
		seen[name] = true
		missing = append(missing, name)
	}
	if len(missing) == 0 {
		return nil
	}
	conf := filepath.Join(e.rootfsTree, "etc", "feather", "feather.conf")
	if _, err := os.Stat(conf); err != nil {
		return fmt.Errorf(
			"sandbox: rootfs does not provide build dependencies %s and has no %s",
			strings.Join(missing, ", "), conf)
	}
	e.pendingDeps = append(e.pendingDeps, missing...)
	return nil
}

// installedProvides returns every package name and capability recorded in
// the rootfs lower DB and the per-build overlay upper DB. Parsed from the
// host side, so it needs no sandbox run.
func (e *sandboxBuildEnv) installedProvides() (map[string]bool, error) {
	if e.installedLoaded {
		return e.installedSet, e.installedErr
	}
	e.installedLoaded = true
	lower, err := featherroot.ReadDB(filepath.Join(e.rootfsTree, "var", "lib", "feather"))
	if err != nil {
		e.installedErr = err
		return nil, err
	}
	upper, err := featherroot.ReadDB(filepath.Join(e.runner.UpperDir(), "var", "lib", "feather"))
	if err != nil {
		e.installedErr = err
		return nil, err
	}
	set := make(map[string]bool, len(lower)+len(upper))
	add := func(pkgs []featherroot.Installed) {
		for _, p := range pkgs {
			if name := depName(p.Name); name != "" {
				set[name] = true
			}
			for _, cap := range p.Provides {
				if name := depName(cap); name != "" {
					set[name] = true
				}
			}
		}
	}
	add(lower)
	add(upper)
	e.installedSet = set
	return set, nil
}

func (e *sandboxBuildEnv) Run(argv []string) error {
	if len(e.pendingDeps) == 0 {
		return e.runner.Run(argv, sandbox.RunOptions{Dir: "/"})
	}
	deps := append([]string(nil), e.pendingDeps...)
	ftr, err := sandboxFtr(e.runner, e.rootfsTree)
	if err != nil {
		return err
	}
	// Install the missing build dependencies in the same bwrap session as
	// the build command. Splitting them into separate Runs forces overlayfs
	// to re-mount a large upper (a toolchain install is hundreds of
	// megabytes), and the kernel can hold the old upper busy long enough to
	// exhaust the mount retry window.
	var script strings.Builder
	fmt.Fprintf(&script, "(%s sync && %s install --root / --arch %s --apps-prefix /apps --compat-prefix /compat --data-prefix /data",
		shellQuote(ftr), shellQuote(ftr), shellQuote(e.chrootArch))
	for _, dep := range deps {
		fmt.Fprintf(&script, " %s", shellQuote(dep))
	}
	script.WriteString(") || exit 97\n")
	script.WriteString("exec")
	for _, arg := range argv {
		fmt.Fprintf(&script, " %s", shellQuote(arg))
	}
	err = e.runner.Run([]string{"/bin/sh", "-c", script.String()}, sandbox.RunOptions{
		Dir: "/",
		Env: map[string]string{
			"FTR_DB_ROOT": "/var/lib/feather",
			"FTR_CONFIG":  "/etc/feather/feather.conf",
		},
	})
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 97 {
			return fmt.Errorf(
				"sandbox: install build dependencies %s: %w",
				strings.Join(deps, ", "), err)
		}
		return err
	}
	e.pendingDeps = nil
	return nil
}

// depName strips a version constraint ("foo>=1.2", "foo=1.2") from a
// dependency or provides spec, leaving the bare name.
func depName(spec string) string {
	spec = strings.TrimSpace(spec)
	for i := 0; i < len(spec); i++ {
		switch spec[i] {
		case '>', '<', '=', '!':
			return strings.TrimSpace(spec[:i])
		}
	}
	return spec
}

// shellQuote quotes one argument for /bin/sh.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (e *sandboxBuildEnv) Close() error {
	err := e.runner.Close()
	if e.stateDir != "" {
		_ = os.RemoveAll(e.stateDir)
	}
	return err
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func portMirrorConfig(root, state, arch string) (*sandbox.Bind, error) {
	const target = "/etc/feather/feather.conf"
	data, err := os.ReadFile(filepath.Join(root, target))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	const host = "https://genmirror.peacockos.org/"
	oldURL := host + "peacock/" + arch
	newURL := host + "edge/" + arch
	lines := strings.Split(string(data), "\n")
	changed := false
	for i, line := range lines {
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != "url" {
			continue
		}
		v = strings.TrimSpace(v)
		if v == `"`+oldURL+`"` || v == "'"+oldURL+"'" {
			lines[i] = strings.Replace(line, oldURL, newURL, 1)
			changed = true
		}
	}
	if !changed {
		return nil, nil
	}
	path := filepath.Join(state, "port-feather.conf")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0644); err != nil {
		return nil, err
	}
	return &sandbox.Bind{Source: path, Target: target, ReadOnly: true}, nil
}
