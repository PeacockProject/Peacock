package native

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"peacock/internal/builder"
	"peacock/internal/chroot"
	"peacock/internal/manifest"
	"peacock/internal/runner"
)

// Options configures one native package build.
type Options struct {
	// PortsRoot is the peacock-ports checkout (for lib/build and aliases).
	PortsRoot string
	WorkDir   string
	Flavor    string
	Arch      string
	// OutDir defaults to <WorkDir>/native-packages/<flavor>/<arch>.
	OutDir string
	// License overrides [native].license / the "custom" fallback.
	License string
	// Depends overrides the runtime dependency list.
	Depends []string
	// SignKey is a host path to a private signing key. Alpine/abuild uses it
	// (with <key>.pub) instead of generating a local throwaway key.
	SignKey string
	// Jobs is the parallel build width (default: NumCPU).
	Jobs int
	// RecipeOnly stops after generating the recipe (the stage is still
	// populated so the recipe's metadata is accurate).
	RecipeOnly bool
	// KeepBuild leaves the chroot build dir in place for inspection.
	KeepBuild bool
	// KeepRecipe copies the generated recipe next to the artifact.
	KeepRecipe bool
	// Rootfs selects or creates the flavor root.
	Rootfs RootfsOptions
}

// Result describes a completed native build.
type Result struct {
	Package   string
	Version   string
	Flavor    string
	Arch      string
	Artifact  string
	RecipeDir string
	StageDir  string
	BuildDir  string
}

// buildRootInRoot is where per-package build dirs live inside the native
// root. Keeping it out of /build avoids colliding with the feather build
// chroot layout.
const buildRootInRoot = "/peacock-build"

// Build runs the port's phase model inside a target-flavor root, turns the
// resulting stage tree into a native package with that distro's packager,
// and copies the artifact into the output directory.
func Build(ctx context.Context, pkg *manifest.Package, opts Options) (Result, error) {
	if pkg == nil {
		return Result{}, fmt.Errorf("native build: no package")
	}
	if opts.PortsRoot == "" {
		return Result{}, fmt.Errorf("native build: ports root is required")
	}
	if opts.WorkDir == "" {
		return Result{}, fmt.Errorf("native build: work directory is required")
	}
	if pkg.ManifestDir == "" {
		return Result{}, fmt.Errorf("native build: %s has no manifest directory", pkg.Package.Name)
	}
	conv, err := ConventionsFor(opts.Flavor, opts.Arch)
	if err != nil {
		return Result{}, err
	}
	if opts.Jobs <= 0 {
		opts.Jobs = runtime.NumCPU()
	}

	ropts := opts.Rootfs
	ropts.Flavor = opts.Flavor
	ropts.Arch = opts.Arch
	ropts.WorkDir = opts.WorkDir
	ropts.PortsRoot = opts.PortsRoot
	root, err := EnsureRootfs(ctx, ropts)
	if err != nil {
		return Result{}, err
	}

	if err := chroot.MountWithSudo(root); err != nil {
		return Result{}, fmt.Errorf("mount native root: %w", err)
	}
	defer func() {
		if err := chroot.UnmountWithSudo(root); err != nil {
			runner.Logf("warning: unmount native root %s: %v\n", root, err)
		}
	}()

	if conv.PackageManager == "pacman" {
		ensurePacmanKeyring(root)
		if err := ensurePacmanChrootConfig(root); err != nil {
			return Result{}, fmt.Errorf("configure pacman in native root: %w", err)
		}
	}
	// A cached root may have been created when the host had different DNS.
	if err := writeRootFile(root, "etc/resolv.conf", bestResolvConf(), 0o644); err != nil {
		return Result{}, fmt.Errorf("refresh native root DNS: %w", err)
	}
	deps := append(essentials(conv), resolveBuildDeps(pkg, conv)...)
	if err := installPackages(root, conv, deps); err != nil {
		return Result{}, err
	}

	// Build dependencies are installed and repository metadata is fresh, so
	// this is the point where the flavor's package set is known. Refuse to
	// build against a version the port has not declared support for.
	if err := CheckConstraints(root, conv, pkg); err != nil {
		return Result{}, err
	}

	buildName := sanitizeFilename(pkg.Package.Name + "-" + pkg.Package.Version)
	buildDir := filepath.Join(root, "peacock-build", buildName)
	buildDirInRoot := buildRootInRoot + "/" + buildName
	if err := prepareNativeBuildDir(buildDir); err != nil {
		return Result{}, err
	}

	runner.Logf("Building native package %s %s for %s/%s in %s\n",
		pkg.Package.Name, pkg.Package.Version, opts.Flavor, opts.Arch, buildDir)

	if err := copyPortTree(pkg.ManifestDir, buildDir); err != nil {
		return Result{}, err
	}
	if err := stageSource(ctx, pkg, opts, buildDir); err != nil {
		return Result{}, err
	}
	if err := stageNativeBuildLib(opts.PortsRoot, buildDir); err != nil {
		return Result{}, err
	}
	if err := writeNativeDriver(pkg, conv, buildDir, opts.Jobs); err != nil {
		return Result{}, err
	}

	if err := chrootRun(root, "cd "+shellQuote(buildDirInRoot)+" && /bin/sh ./peacock-native-build.sh"); err != nil {
		return Result{}, fmt.Errorf("build phases for %s: %w", pkg.Package.Name, err)
	}

	stageDir := filepath.Join(buildDir, "stage")
	if emptyDir(stageDir) {
		return Result{}, fmt.Errorf("%s build phases produced an empty stage tree", pkg.Package.Name)
	}
	// Recipe generation writes package metadata (Debian's DEBIAN/control)
	// into the stage, which the in-chroot phases created as root. Hand the
	// tree to the invoking user for that step; ownership is restored before
	// the packager runs.
	if err := sudoChown(stageDir, strconv.Itoa(currentUID()), strconv.Itoa(currentGID())); err != nil {
		return Result{}, err
	}

	in := newRecipeInput(pkg, conv, buildDir, buildDirInRoot, opts)
	plan, err := generateRecipe(in)
	if err != nil {
		return Result{}, err
	}

	outDir := opts.OutDir
	if outDir == "" {
		outDir = filepath.Join(opts.WorkDir, "native-packages", opts.Flavor, opts.Arch)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return Result{}, fmt.Errorf("create output dir: %w", err)
	}

	result := Result{
		Package:  pkg.Package.Name,
		Version:  pkg.Package.Version,
		Flavor:   opts.Flavor,
		Arch:     opts.Arch,
		StageDir: stageDir,
		BuildDir: buildDir,
	}

	if opts.KeepRecipe || opts.RecipeOnly {
		recipeDir := filepath.Join(outDir, buildName+"-recipe")
		if err := copyRecipeFiles(plan.RecipeFiles, recipeDir); err != nil {
			return Result{}, err
		}
		result.RecipeDir = recipeDir
	}

	if opts.RecipeOnly {
		if !opts.KeepBuild {
			_ = sudoRemoveAll(buildDir)
		}
		return result, nil
	}

	// The stage goes back to root so package payloads record root ownership.
	if err := sudoChown(stageDir, "0", "0"); err != nil {
		return Result{}, err
	}

	runAsUID, runAsGID := "", ""
	if plan.RunAsBuild {
		uid, gid, err := ensureBuildUser(root, conv)
		if err != nil {
			return Result{}, err
		}
		if conv.PackageManager == "apk" {
			if err := ensureAbuildKey(root, uid, gid, opts.SignKey); err != nil {
				return Result{}, err
			}
		}
		runAsUID, runAsGID = uid, gid
		// The packager runs as an unprivileged user. It must own the build
		// dir, while the stage tree stays root-owned so files land in the
		// package as root (fakeroot records that ownership).
		if err := sudoChown(buildDir, uid, gid); err != nil {
			return Result{}, err
		}
		if err := chmodReadable(stageDir); err != nil {
			return Result{}, err
		}
	}

	for _, argv := range plan.Commands {
		runner.Logf("Running packager %s for %s\n", conv.Packager, pkg.Package.Name)
		if plan.RunAsBuild {
			if err := chrootRunAsUser(root, runAsUID, runAsGID, argv); err != nil {
				return Result{}, fmt.Errorf("%s: %w", conv.Packager, err)
			}
		} else if err := chrootRunArgv(root, argv); err != nil {
			return Result{}, fmt.Errorf("%s: %w", conv.Packager, err)
		}
	}

	artifact, err := findArtifact(plan.ArtifactGlob)
	if err != nil {
		return Result{}, fmt.Errorf("%s produced no package: %w", conv.Packager, err)
	}
	dest := filepath.Join(outDir, filepath.Base(artifact))
	if err := sudoCopy(artifact, dest); err != nil {
		return Result{}, err
	}
	if err := sudoChownHost(dest); err != nil {
		return Result{}, err
	}
	result.Artifact = dest

	if !opts.KeepBuild {
		if err := sudoRemoveAll(buildDir); err != nil {
			runner.Logf("warning: clean build dir %s: %v\n", buildDir, err)
		}
		result.BuildDir = ""
		result.StageDir = ""
	}
	return result, nil
}

// prepareNativeBuildDir creates an empty build dir owned by the invoking
// user so the host-side staging code can write to it without sudo.
func prepareNativeBuildDir(dir string) error {
	for _, args := range [][]string{
		{"rm", "-rf", dir},
		{"mkdir", "-p", dir},
		{"chown", "-R", fmt.Sprintf("%d:%d", currentUID(), currentGID()), dir},
	} {
		cmd := exec.Command("sudo", args...)
		cmd.Stdout = runner.LogWriter()
		cmd.Stderr = runner.LogWriter()
		if err := runner.RunCmd(cmd); err != nil {
			return fmt.Errorf("prepare build dir %s: %w", dir, err)
		}
	}
	return nil
}

// stageSource downloads the port's source archive (if any) and places it in
// the build dir under a recognizable archive name so default_prepare's glob
// finds it.
func stageSource(ctx context.Context, pkg *manifest.Package, opts Options, buildDir string) error {
	url, checksum := pkg.SourceFor(opts.Arch)
	if strings.TrimSpace(url) == "" {
		return nil
	}
	b, err := builder.NewBuilder(filepath.Join(opts.WorkDir, "peacock-cache"))
	if err != nil {
		return err
	}
	tarball, err := b.Download(url, checksum)
	if err != nil {
		return fmt.Errorf("download source for %s: %w", pkg.Package.Name, err)
	}
	dst := filepath.Join(buildDir, nativeArchiveBasename(url, tarball))
	if err := copyFileHost(tarball, dst); err != nil {
		return fmt.Errorf("stage source archive: %w", err)
	}
	return nil
}

// copyPortTree copies the port directory into the build dir, skipping the
// manifest itself and VCS metadata. Subdirectories (config snippets, patches)
// come along so build.sh can reference them.
func copyPortTree(srcDir, dstDir string) error {
	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if rel == "package.toml" || rel == ".git" || strings.HasPrefix(rel, ".git"+string(filepath.Separator)) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		dst := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(target, dst)
		}
		return copyFileHost(path, dst)
	})
}

// stageNativeBuildLib copies peacock-ports/lib/build/*.sh into the build dir
// so the driver can source the shared phase library.
func stageNativeBuildLib(portsRoot, buildDir string) error {
	libSrc := filepath.Join(portsRoot, "lib", "build")
	entries, err := os.ReadDir(libSrc)
	if err != nil {
		return fmt.Errorf("read %s: %w", libSrc, err)
	}
	libDst := filepath.Join(buildDir, ".peacock-buildlib")
	if err := os.MkdirAll(libDst, 0o755); err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sh") {
			continue
		}
		if err := copyFileHost(filepath.Join(libSrc, e.Name()), filepath.Join(libDst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// writeNativeDriver generates the phase driver. It mirrors the feather
// builder's newModelScript, adding the flavor layout contract and the
// packager identity as exported variables.
func writeNativeDriver(pkg *manifest.Package, conv Conventions, buildDir string, jobs int) error {
	buildType := pkg.Build.Type
	if buildType == "" {
		buildType = "raw"
	}
	hasBuildSh := fileExists(filepath.Join(buildDir, "build.sh"))

	var b strings.Builder
	b.WriteString("#!/bin/sh\nset -e\n")
	b.WriteString("pkgname=" + shellQuote(pkg.Package.Name) + "\n")
	b.WriteString("pkgver=" + shellQuote(pkg.Package.Version) + "\n")
	b.WriteString("srcdir=\"$PWD\"\n")
	b.WriteString("builddir=\"$PWD\"\n")
	b.WriteString("pkgdir=\"$PWD/stage\"\n")
	b.WriteString("jobs=" + shellQuote(strconv.Itoa(jobs)) + "\n")

	prefix := strings.TrimSpace(pkg.Build.Prefix)
	if prefix == "" {
		prefix = conv.Prefix
	}
	b.WriteString("prefix=" + shellQuote(prefix) + "\n")
	for _, kv := range []struct{ name, val string }{
		{"configure_args", pkg.Build.ConfigureArgs},
		{"make_args", pkg.Build.MakeArgs},
		{"make_install_args", pkg.Build.MakeInstallArgs},
		{"patches", pkg.Build.Patches},
		{"strip", pkg.Build.Strip},
		{"kernel_config", pkg.Build.KernelConfig},
		{"prp_kernel_config", pkg.Build.PRPKernelConfig},
	} {
		if kv.val != "" {
			b.WriteString(kv.name + "=" + shellQuote(kv.val) + "\n")
		}
	}

	env := conv.Env()
	env["PEACOCK_JOBS"] = strconv.Itoa(jobs)
	env["PEACOCK_LIBC"] = conv.Libc
	env["PEACOCK_PKGNAME"] = pkg.Package.Name
	env["PEACOCK_PKGVERSION"] = pkg.Package.Version
	if archEnv := archEnvName(conv.Arch); archEnv != "" {
		env["ARCH"] = archEnv
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteString("export " + k + "=" + shellQuote(env[k]) + "\n")
	}

	b.WriteString(". ./.peacock-buildlib/default.sh\n")
	b.WriteString(". ./.peacock-buildlib/" + buildType + ".sh\n")
	if hasBuildSh {
		b.WriteString(". ./build.sh\n")
	}
	b.WriteString("run_phases\n")

	return os.WriteFile(filepath.Join(buildDir, "peacock-native-build.sh"), []byte(b.String()), 0o755)
}

// ensureBuildUser returns the chroot's unprivileged build user, creating it
// when the base image lacks one.
func ensureBuildUser(root string, conv Conventions) (uid, gid string, err error) {
	if uid, gid, err = chrootIDs(root, "build"); err != nil {
		switch conv.PackageManager {
		case "apk":
			err = chrootRun(root, "addgroup -S abuild 2>/dev/null || true; "+
				"adduser -D -s /bin/sh build 2>/dev/null || true; "+
				"addgroup build abuild 2>/dev/null || true")
		default:
			err = chrootRun(root, "useradd -m -s /bin/sh build 2>/dev/null || true")
		}
		if err != nil {
			return "", "", fmt.Errorf("create build user in %s: %w", root, err)
		}
		if uid, gid, err = chrootIDs(root, "build"); err != nil {
			return "", "", err
		}
	}
	// abuild-keygen writes $HOME/.abuild, and the packagers want a stable
	// HOME. /build is outside the per-package build dir so the key survives.
	if err := chrootRun(root, "install -d -o build -g build -m 755 /build"); err != nil {
		return "", "", err
	}
	return uid, gid, nil
}

// ensureAbuildKey makes sure the build user has a signing key. With an
// explicit key, the caller's private key is installed and used. Otherwise a
// throwaway local key is generated so abuild can produce a signed package;
// distribution builds should pass the distro's published key.
func ensureAbuildKey(root, uid, gid, signKey string) error {
	if signKey != "" {
		pub := signKey + ".pub"
		if !fileExists(signKey) || !fileExists(pub) {
			return fmt.Errorf("sign key %s (and %s.pub) not found", signKey, signKey)
		}
		keyDir := "/peacock-build/keys"
		if err := chrootRun(root, "install -d -m 700 "+shellQuote(keyDir)); err != nil {
			return err
		}
		name := filepath.Base(signKey)
		privDst := keyDir + "/" + name
		pubDst := keyDir + "/" + name + ".pub"
		if err := sudoCopy(signKey, filepath.Join(root, strings.TrimPrefix(privDst, "/"))); err != nil {
			return err
		}
		if err := sudoCopy(pub, filepath.Join(root, strings.TrimPrefix(pubDst, "/"))); err != nil {
			return err
		}
		if err := chrootRun(root, "chmod 600 "+shellQuote(privDst)+" && chmod 644 "+shellQuote(pubDst)+
			" && chown -R "+uid+":"+gid+" "+shellQuote(keyDir)+
			" && install -m 644 "+shellQuote(pubDst)+" /etc/apk/keys/"); err != nil {
			return err
		}
		conf := "/peacock-build/abuild.conf"
		body := "PACKAGER_PRIVKEY=\"" + privDst + "\"\nPACKAGER_PUBKEY=\"" + pubDst + "\"\n"
		if err := writeRootFile(root, strings.TrimPrefix(conf, "/"), body, 0o644); err != nil {
			return err
		}
		return chrootRun(root, "chown "+uid+":"+gid+" "+shellQuote(conf))
	}

	existing, _ := chrootOutput(root, "ls /build/.abuild/*.rsa 2>/dev/null | head -n1")
	if existing != "" {
		return nil
	}
	runner.Logf("Generating a local abuild signing key (pass --sign-key to use a published key)\n")
	if err := chrootRunAsUser(root, uid, gid, []string{"/bin/sh", "-c", "abuild-keygen -a -n -q"}); err != nil {
		return fmt.Errorf("abuild-keygen: %w", err)
	}
	return chrootRun(root, "install -m 644 /build/.abuild/*.rsa.pub /etc/apk/keys/")
}

func chrootRunAsUser(root, uid, gid string, argv []string) error {
	argv = withChrootPath(argv, "export HOME=/build USER=build LOGNAME=build; ")
	args := []string{"chroot"}
	if groups, err := chrootOutput(root, "id -G "+shellQuote("build")); err == nil {
		if list := strings.Join(strings.Fields(groups), ","); list != "" {
			args = append(args, "--groups="+list)
		}
	}
	args = append(args, "--userspec="+uid+":"+gid, root)
	args = append(args, argv...)
	cmd := exec.Command("sudo", args...)
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()
	return runner.RunCmd(cmd)
}

// withChrootPath prepends the standard in-chroot PATH (and any extra
// exports) to a `/bin/sh -c` command. sudo replaces PATH with its
// secure_path before exec, which drops /sbin on this host — and apk lives
// there. Setting PATH inside the shell avoids depending on sudoers.
func withChrootPath(argv []string, extra string) []string {
	if len(argv) != 3 || argv[0] != "/bin/sh" || argv[1] != "-c" {
		return argv
	}
	return []string{"/bin/sh", "-c",
		extra + "export PATH=/usr/sbin:/usr/bin:/sbin:/bin; " + argv[2]}
}

// ensurePacmanChrootConfig adapts pacman.conf to a bare build chroot:
//
//   - DisableSandboxFilesystem/DisableSandboxSyscalls: pacman 7's download
//     sandbox needs Landlock and user namespaces, which the chroot does not
//     provide; pacman fails closed instead of falling back.
//   - CheckSpace: libmount cannot resolve the cachedir mount point when the
//     root is a chroot on the host filesystem, so the check aborts every
//     transaction.
//
// The native root is a disposable build tree, so both changes are safe here.
func ensurePacmanChrootConfig(root string) error {
	path := filepath.Join(root, "etc", "pacman.conf")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(string(data), "\n")
	out := make([]string, 0, len(lines)+2)
	inserted := false
	for _, line := range lines {
		if !inserted && strings.TrimSpace(line) == "[options]" {
			out = append(out, line, "DisableSandboxFilesystem", "DisableSandboxSyscalls")
			inserted = true
			continue
		}
		// Drop stray copies from other sections (older roots may have them
		// appended at the end of the file).
		switch strings.TrimSpace(line) {
		case "DisableSandboxFilesystem", "DisableSandboxSyscalls":
			continue
		case "CheckSpace":
			out = append(out, "#CheckSpace")
			continue
		}
		out = append(out, line)
	}
	if !inserted {
		out = append(out, "DisableSandboxFilesystem", "DisableSandboxSyscalls")
	}
	return writeRootFile(root, "etc/pacman.conf", strings.Join(out, "\n"), 0o644)
}

// ensurePacmanKeyring initializes the pacman keyring on a base image that
// ships an empty one. Best-effort: a root that already has keys is untouched.
func ensurePacmanKeyring(root string) {
	gnupg := filepath.Join(root, "etc", "pacman.d", "gnupg")
	if dirExists(gnupg) {
		if entries, err := os.ReadDir(gnupg); err == nil && len(entries) > 0 {
			return
		}
	}
	runner.Logf("Initializing pacman keyring in %s\n", root)
	if err := chrootRun(root, "pacman-key --init && "+
		"(pacman-key --populate archlinuxarm || pacman-key --populate archlinux)"); err != nil {
		runner.Logf("warning: pacman keyring init failed (package install may fail): %v\n", err)
	}
}

func findArtifact(pattern string) (string, error) {
	if i := strings.Index(pattern, "**"); i >= 0 {
		base := pattern[:i]
		suffix := strings.TrimPrefix(pattern[i+2:], "/")
		var matches []string
		_ = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if ok, _ := filepath.Match(suffix, d.Name()); ok {
				matches = append(matches, path)
			}
			return nil
		})
		return newestMatch(matches, pattern)
	}
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return "", err
	}
	return newestMatch(matches, pattern)
}

func newestMatch(matches []string, pattern string) (string, error) {
	if len(matches) == 0 {
		return "", fmt.Errorf("no file matching %s", pattern)
	}
	sort.Slice(matches, func(i, j int) bool {
		si, _ := os.Stat(matches[i])
		sj, _ := os.Stat(matches[j])
		if si == nil || sj == nil {
			return matches[i] < matches[j]
		}
		return si.ModTime().After(sj.ModTime())
	})
	return matches[0], nil
}

func copyRecipeFiles(files []string, dstDir string) error {
	if err := os.RemoveAll(dstDir); err != nil {
		return err
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	for _, src := range files {
		if !fileExists(src) {
			continue
		}
		if err := copyFileHost(src, filepath.Join(dstDir, filepath.Base(src))); err != nil {
			return err
		}
	}
	return nil
}

func sudoRemoveAll(path string) error {
	cmd := exec.Command("sudo", "rm", "-rf", path)
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()
	return runner.RunCmd(cmd)
}

func chmodReadable(path string) error {
	cmd := exec.Command("sudo", "chmod", "-R", "a+rX", path)
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()
	return runner.RunCmd(cmd)
}

func copyFileHost(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func nativeArchiveBasename(sourceURL, tarball string) string {
	for _, c := range []string{sourceURL, tarball} {
		if c == "" {
			continue
		}
		b := filepath.Base(c)
		for _, ext := range []string{".tar.gz", ".tgz", ".tar.xz", ".tar.zst", ".tar.bz2", ".tar"} {
			if strings.HasSuffix(b, ext) {
				return b
			}
		}
	}
	return "source.tar.gz"
}

func archEnvName(arch string) string {
	switch NormalizeArch(arch) {
	case "aarch64":
		return "arm64"
	case "armv7h":
		return "arm"
	case "x86_64":
		return "x86_64"
	default:
		return NormalizeArch(arch)
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func emptyDir(path string) bool {
	entries, err := os.ReadDir(path)
	return err != nil || len(entries) == 0
}
