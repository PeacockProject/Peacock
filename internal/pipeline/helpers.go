package pipeline

// Lifted from cmd/peacock/build.go. These are the cross-phase helpers
// the build pipeline (and the standalone build-packages / bisect
// subcommands on the cobra side) consume. Exported names — UpperCamel —
// are the ones cmd/peacock still needs to reach directly; the rest stay
// package-internal.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"peacock/internal/builder"
	"peacock/internal/chroot"
	"peacock/internal/config"
	"peacock/internal/manifest"
	"peacock/internal/runner"
)

// buildCompleteMarker is dropped into a package's in-chroot build dir once its
// stage is fully populated, before the .feather is written. It lets a later
// run distinguish a build that finished but wasn't packaged (salvageable) from
// one that was interrupted mid-build (must be rebuilt).
const buildCompleteMarker = ".peacock-build-complete"

// execCommand wraps runner.Run so the rest of the helpers don't have to
// thread the runner package through their parameter lists.
func execCommand(name string, arg ...string) error {
	return runner.Run(name, arg...)
}

// UnmountPeacockMounts walks /proc/self/mountinfo and unmounts every
// mountpoint nested under the well-known peacock chroot dirs. The
// cobra signal handler calls this directly so a Ctrl-C teardown
// doesn't leave dev / proc / sys mounts dangling under build-chroot/
// or image-build-chroot/.
func UnmountPeacockMounts(workDir string) error {
	roots := []string{
		filepath.Join(workDir, "build-chroot"),
		filepath.Join(workDir, "image-build-chroot"),
	}
	mounts, err := mountPointsUnder(roots)
	if err != nil {
		return err
	}
	for _, mp := range mounts {
		if err := chroot.UnmountPathWithSudo(mp); err != nil {
			// Build log (visible in the GUI), not os.Stderr (invisible there).
			fmt.Fprintf(runner.LogWriter(), "warning: failed to unmount %s: %v (may leave a stale mount for the next run)\n", mp, err)
		}
	}
	return nil
}

func unmountRootfsSubmounts(rootfsPath string) error {
	if rootfsPath == "" {
		return nil
	}
	mounts, err := mountPointsUnder([]string{rootfsPath})
	if err != nil {
		return err
	}
	for _, mp := range mounts {
		if err := chroot.UnmountPathWithSudo(mp); err != nil {
			// Build log (visible in the GUI), not os.Stderr (invisible there).
			fmt.Fprintf(runner.LogWriter(), "warning: failed to unmount %s: %v (may leave a stale mount for the next run)\n", mp, err)
		}
	}
	return nil
}

func mountPointsUnder(roots []string) ([]string, error) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}

	normalizedRoots := make([]string, 0, len(roots))
	for _, root := range roots {
		cleanRoot := filepath.Clean(root)
		if cleanRoot == "" || cleanRoot == "." || cleanRoot == "/" {
			continue
		}
		normalizedRoots = append(normalizedRoots, cleanRoot)
	}

	set := make(map[string]struct{})
	lines := strings.Split(string(data), "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}

		mp := filepath.Clean(decodeMountInfoPath(fields[4]))
		for _, root := range normalizedRoots {
			if mp == root || strings.HasPrefix(mp, root+string(os.PathSeparator)) {
				set[mp] = struct{}{}
				break
			}
		}
	}

	out := make([]string, 0, len(set))
	for mp := range set {
		out = append(out, mp)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) == len(out[j]) {
			return out[i] > out[j]
		}
		return len(out[i]) > len(out[j])
	})
	return out, nil
}

func decodeMountInfoPath(path string) string {
	var b strings.Builder
	b.Grow(len(path))
	for i := 0; i < len(path); i++ {
		if path[i] == '\\' && i+3 < len(path) &&
			path[i+1] >= '0' && path[i+1] <= '7' &&
			path[i+2] >= '0' && path[i+2] <= '7' &&
			path[i+3] >= '0' && path[i+3] <= '7' {
			val := (path[i+1]-'0')*64 + (path[i+2]-'0')*8 + (path[i+3] - '0')
			b.WriteByte(val)
			i += 3
			continue
		}
		b.WriteByte(path[i])
	}
	return b.String()
}

func kernelArtifactExists(buildDir string) bool {
	if buildDir == "" {
		return false
	}
	candidates := []string{
		filepath.Join(buildDir, "zImage"),
		filepath.Join(buildDir, "Image.gz"),
		filepath.Join(buildDir, "Image"),
		filepath.Join(buildDir, "arch", "arm", "boot", "zImage"),
		filepath.Join(buildDir, "arch", "arm64", "boot", "Image.gz"),
		filepath.Join(buildDir, "arch", "arm64", "boot", "Image"),
	}
	for _, p := range candidates {
		if fileExistsFile(p) {
			return true
		}
	}
	return false
}

func dtbPreferenceTokens(deviceName string) []string {
	deviceName = strings.ToLower(strings.TrimSpace(deviceName))
	if deviceName == "" {
		return nil
	}
	raw := strings.FieldsFunc(deviceName, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
	seen := map[string]bool{}
	out := make([]string, 0, len(raw)+1)
	for _, t := range raw {
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	if !seen[deviceName] {
		out = append(out, deviceName)
	}
	return out
}

func discoverKernelDTB(kernelBuildDir, deviceName string) string {
	if kernelBuildDir == "" {
		return ""
	}

	roots := []string{
		filepath.Join(kernelBuildDir, "dtbs"),
		filepath.Join(kernelBuildDir, "arch", "arm", "boot", "dts"),
		filepath.Join(kernelBuildDir, "arch", "arm64", "boot", "dts"),
	}

	first := ""
	best := ""
	bestScore := 0
	tokens := dtbPreferenceTokens(deviceName)
	for _, root := range roots {
		if !fileExists(root) {
			continue
		}
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() {
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(info.Name()), ".dtb") {
				return nil
			}
			if first == "" {
				first = path
			}
			if len(tokens) == 0 {
				return nil
			}
			lowerName := strings.ToLower(info.Name())
			score := 0
			for _, token := range tokens {
				if strings.Contains(lowerName, token) {
					score++
				}
			}
			if score > bestScore {
				bestScore = score
				best = path
			}
			return nil
		})
	}
	if best != "" {
		return best
	}
	return first
}

func stageExtlinuxBootAssets(rootfsPath, kernelPath, initramfsPath, cmdline, dtbPath string) error {
	bootDir := filepath.Join(rootfsPath, "boot")
	extlinuxDir := filepath.Join(bootDir, "extlinux")
	if err := execCommand("sudo", "mkdir", "-p", extlinuxDir); err != nil {
		return err
	}

	if err := execCommand("sudo", "install", "-m", "0644", kernelPath, filepath.Join(bootDir, "zImage")); err != nil {
		return err
	}
	// Keep a generic kernel filename for easier manual debugging.
	_ = execCommand("sudo", "install", "-m", "0644", kernelPath, filepath.Join(bootDir, "vmlinuz"))

	if err := execCommand("sudo", "install", "-m", "0644", initramfsPath, filepath.Join(bootDir, "initramfs.cpio.gz")); err != nil {
		return err
	}
	// Compatibility alias used by existing helper scripts.
	_ = execCommand("sudo", "install", "-m", "0644", initramfsPath, filepath.Join(bootDir, "initramfs-linux.img"))

	dtbLine := ""
	if dtbPath != "" && fileExistsFile(dtbPath) {
		dtbDir := filepath.Join(bootDir, "dtbs")
		if err := execCommand("sudo", "mkdir", "-p", dtbDir); err != nil {
			return err
		}
		dtbName := filepath.Base(dtbPath)
		if err := execCommand("sudo", "install", "-m", "0644", dtbPath, filepath.Join(dtbDir, dtbName)); err != nil {
			return err
		}
		dtbLine = fmt.Sprintf("    fdt /dtbs/%s\n", dtbName)
	}

	normalizedCmdline := strings.TrimSpace(strings.ReplaceAll(cmdline, "\n", " "))
	conf := fmt.Sprintf(`default peacock
label peacock
    linux /zImage
    initrd /initramfs.cpio.gz
%s    append %s
`, dtbLine, normalizedCmdline)

	tmp, err := os.CreateTemp("", "peacock-extlinux-*.conf")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(conf); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	defer os.Remove(tmpPath)

	return execCommand("sudo", "install", "-m", "0644", tmpPath, filepath.Join(extlinuxDir, "extlinux.conf"))
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func fileExistsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func pacmanArch(arch string) string {
	if arch == "armv7" {
		return "armv7h"
	}
	return arch
}

// packagesStoreDir is the per-arch built-package store, a sibling of the
// cache dir (mirrors builder.Builder.PackagesDir).
func packagesStoreDir(cacheDir string) string {
	return filepath.Join(filepath.Dir(cacheDir), "packages")
}

func cachedArtifactPath(cacheDir, name, version, arch string) string {
	pacArch := pacmanArch(arch)
	archDir := filepath.Join(packagesStoreDir(cacheDir), pacArch)
	// .feather packages in the per-arch store (packages/<arch>/...),
	// arch-name alt dir for back-compat with raw arch naming.
	candidates := []string{
		filepath.Join(archDir, fmt.Sprintf("%s-%s-%s.feather", name, version, pacArch)),
		filepath.Join(packagesStoreDir(cacheDir), arch, fmt.Sprintf("%s-%s-%s.feather", name, version, arch)),
	}
	for _, path := range candidates {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	// (Legacy pacman .pkg.tar.gz artifacts are a different format and are
	// not reused — they get rebuilt as .feather on demand.)
	return ""
}

// dirHasDTB reports whether dir contains at least one .dtb file (recursively).
func dirHasDTB(dir string) bool {
	var found bool
	_ = filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(info.Name()), ".dtb") {
			found = true
		}
		return nil
	})
	return found
}

func extractKernelFromPackage(pkgPath, workDir string) (string, error) {
	dest := filepath.Join(workDir, "kernel-cache", filepath.Base(pkgPath))
	if err := os.MkdirAll(dest, 0755); err != nil {
		return "", err
	}
	zImagePath := filepath.Join(dest, "zImage")
	// Reuse a prior extraction only if it's COMPLETE — kernel image AND DTBs. An
	// older extractor pulled only zImage, leaving an empty dtbs/; returning that
	// made discoverKernelDTB find no DTB, so extlinux shipped with no `fdt`
	// directive and lk2nd failed to boot ("No DTB configured").
	if fileExistsFile(zImagePath) && dirHasDTB(filepath.Join(dest, "dtbs")) {
		return dest, nil
	}
	// .feather payload under files/: the kernel image is at files/boot/zImage
	// and the device trees at files/boot/dtbs/. Strip files/boot/ so they
	// land at dest/zImage and dest/dtbs/ (where discoverKernelDTB looks).
	cmd := exec.Command("tar", "-xzf", pkgPath, "-C", dest, "--strip-components=2", "files/boot/zImage", "files/boot/dtbs")
	if err := runner.RunCmd(cmd); err != nil {
		return "", fmt.Errorf("failed to extract zImage from %s: %w", pkgPath, err)
	}
	if !fileExistsFile(zImagePath) {
		return "", fmt.Errorf("zImage not found in %s", pkgPath)
	}
	// Enforce the SAME invariant the cache-reuse check above documents: a
	// kernel feather with no dtbs/ would ship extlinux with no `fdt` and brick
	// boot ("No DTB configured"). The fresh path previously only checked zImage.
	if !dirHasDTB(filepath.Join(dest, "dtbs")) {
		return "", fmt.Errorf("no DTB found in %s (files/boot/dtbs/ missing or empty) — would boot with no fdt", pkgPath)
	}
	return dest, nil
}

func extractBusyboxFromPackage(pkgPath, workDir string) (string, error) {
	dest := filepath.Join(workDir, "busybox-cache", filepath.Base(pkgPath))
	if err := os.MkdirAll(dest, 0755); err != nil {
		return "", err
	}
	busyboxPath := filepath.Join(dest, "busybox")
	if fileExistsFile(busyboxPath) {
		return dest, nil
	}
	// .feather packages carry the payload under files/; busybox is at
	// files/usr/bin/busybox. Strip that prefix so it lands at dest/busybox.
	cmd := exec.Command("tar", "-xzf", pkgPath, "-C", dest, "--strip-components=3", "files/usr/bin/busybox")
	if err := runner.RunCmd(cmd); err != nil {
		return "", fmt.Errorf("failed to extract busybox from %s: %w", pkgPath, err)
	}
	if !fileExistsFile(busyboxPath) {
		return "", fmt.Errorf("busybox not found in %s", pkgPath)
	}
	return dest, nil
}

func extractRefresherFromPackage(pkgPath, workDir string) (string, error) {
	dest := filepath.Join(workDir, "refresher-cache", filepath.Base(pkgPath))
	if err := os.MkdirAll(dest, 0755); err != nil {
		return "", err
	}
	refresherPath := filepath.Join(dest, "usr", "bin", "msm-fb-refresher")
	if fileExistsFile(refresherPath) {
		return dest, nil
	}
	cmd := exec.Command("tar", "-xzf", pkgPath, "-C", dest, "usr/bin/msm-fb-refresher")
	if err := runner.RunCmd(cmd); err != nil {
		return "", fmt.Errorf("failed to extract msm-fb-refresher from %s: %w", pkgPath, err)
	}
	if !fileExistsFile(refresherPath) {
		return "", fmt.Errorf("msm-fb-refresher not found in %s", pkgPath)
	}
	return dest, nil
}

func isMounted(path string) bool {
	cmd := exec.Command("mountpoint", "-q", path)
	return runner.RunCmd(cmd) == nil
}

func findPaths(root string, names map[string]struct{}) ([]string, error) {
	var found []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if _, ok := names[filepath.Base(path)]; ok {
				found = append(found, path)
				return filepath.SkipDir
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return found, nil
}

type preparedBuildDeps struct {
	Bin       []string
	Inc       []string
	Lib       []string
	LD        []string
	Artifacts []string
}

func boolPtr(v bool) *bool {
	return &v
}

// LocalPackageManifestPath finds peacock-ports/<category>/<name>/package.toml in
// ANY top-level category dir (base, device, compat, tools, …) and returns the
// first hit. Categories are NOT hardcoded — a new category (e.g. tools/) works
// with no code change; non-port dirs (lib, docs, flavors) never match because
// they hold no <name>/package.toml. Used to decide whether a dependency is
// locally built or fetched from a remote repo.
func LocalPackageManifestPath(name string) (string, bool) {
	if id, ok := strings.CutPrefix(name, "device-"); ok && id != "" && filepath.Base(id) == id {
		path := filepath.Join(portsRoot, "device", id, "package.toml")
		if pkg, err := manifest.LoadPackage(path); err == nil && pkg.Package.Name == name {
			return path, true
		}
	}
	matches, err := filepath.Glob(filepath.Join(portsRoot, "*", name, "package.toml"))
	if err != nil || len(matches) == 0 {
		return "", false
	}
	// Precedence when a name appears in multiple categories: device overrides
	// base (device-specific specialization), then everything else. Keeps a new
	// category from silently shadowing an existing port; not a hardcoded list.
	rank := func(p string) int {
		switch filepath.Base(filepath.Dir(filepath.Dir(p))) {
		case "device":
			return 0
		case "base":
			return 1
		default:
			return 2
		}
	}
	best := matches[0]
	for _, m := range matches[1:] {
		if rank(m) < rank(best) {
			best = m
		}
	}
	return best, true
}

// FindCachedPackageArtifact returns the path to a cached .feather package
// for pkg+arch, or "" when none is present. The per-arch package store
// (packages/<arch>/<name>-<version>-<pkgrel>-<arch>.feather) encodes name,
// version, and arch in the path, so a hit is already the right package —
// no need to crack the archive open to re-check.
func FindCachedPackageArtifact(b *builder.Builder, pkg *manifest.Package, targetArch string) string {
	return cachedArtifactPath(b.CacheDir, pkg.Package.Name, pkg.FullVersionFor(targetArch), targetArch)
}

// locatePeacockMkinitfs returns the absolute path to the peacock-mkinitfs
// binary, preferring (in order):
//
//  1. <portBuildDir>/usr/bin/peacock-mkinitfs    — fresh build from the port.
//  2. <portBuildDir>/stage/usr/bin/peacock-mkinitfs — staged install layout.
//  3. <portBuildDir>/peacock-mkinitfs            — top-level Makefile output.
//  4. exec.LookPath("peacock-mkinitfs")          — system install / dev shell.
//
// Returns "" when nothing resolves; the caller should treat that as fatal.
func locatePeacockMkinitfs(portBuildDir string) string {
	if portBuildDir != "" {
		candidates := []string{
			filepath.Join(portBuildDir, "usr", "bin", "peacock-mkinitfs"),
			filepath.Join(portBuildDir, "stage", "usr", "bin", "peacock-mkinitfs"),
			filepath.Join(portBuildDir, "peacock-mkinitfs"),
		}
		for _, c := range candidates {
			if fileExistsFile(c) {
				return c
			}
		}
	}
	if p, err := exec.LookPath("peacock-mkinitfs"); err == nil {
		return p
	}
	return ""
}

// buildPortForInitramfs loads a port package from peacock-ports/base/<name>
// and produces (or reuses a cached) build directory containing its staged
// payload (sbin/, lib/, etc.). Used to source util-linux + lvm2 binaries for
// the initramfs after the PRP vendor tree was dropped.
//
// Returns the build-dir path, or an error. A build failure here is FATAL: the
// initramfs needs these tools (blkid/partx, dmsetup/dm-linear), so silently
// skipping a failed port would produce a broken image reported as success.
func buildPortForInitramfs(b *builder.Builder, name, targetArch, workDir, useQemuFlag, crossCompileFlag string) (string, error) {
	manifestPath, ok := LocalPackageManifestPath(name)
	if !ok {
		return "", fmt.Errorf("no local port manifest for %s (needed for initramfs)", name)
	}
	pkg, err := manifest.LoadPackage(manifestPath)
	if err != nil {
		return "", fmt.Errorf("loading %s manifest for initramfs: %w", name, err)
	}

	// Compute the build-dir path so we can reuse a previous in-chroot build
	// without re-running the full pipeline when only the .pkg.tar.gz is cached.
	_, chrootArch, err := resolveBuildOptions(pkg, targetArch, useQemuFlag, crossCompileFlag)
	if err != nil {
		return "", fmt.Errorf("resolving build options for %s: %w", name, err)
	}
	buildChrootDir := filepath.Join(workDir, "build-chroot", chrootArch)
	buildDirHint := filepath.Join(buildChrootDir, "build", fmt.Sprintf("%s-%s-%s", pkg.Package.Name, pkg.FullVersionFor(targetArch), targetArch))

	artifactPath := FindCachedPackageArtifact(b, pkg, targetArch)
	if artifactPath != "" && fileExists(buildDirHint) {
		runner.Logf("Reusing cached %s build dir at %s\n", name, buildDirHint)
		return buildDirHint, nil
	}
	// No cached .feather, but a prior run completed this build (marker present)
	// and was killed before packaging — re-package the existing stage rather
	// than rebuild from scratch. The marker guarantees the stage is complete,
	// so we never cache a half-built package.
	if artifactPath == "" && fileExists(filepath.Join(buildDirHint, buildCompleteMarker)) {
		if _, err := b.PackageArtifact(buildDirHint, pkg, targetArch); err != nil {
			runner.Logf("Warning: re-packaging completed %s build dir failed (%v); rebuilding\n", name, err)
		} else {
			runner.Logf("Packaged %s from a previously-completed build dir (skipped rebuild)\n", name)
			return buildDirHint, nil
		}
	}
	if artifactPath != "" {
		runner.Logf("Cached %s package present but build dir missing; rebuilding for initramfs\n", name)
	}

	runner.Logf("Building %s for initramfs...\n", name)
	buildDir, _, err := BuildPackageInChrootStep(b, pkg, targetArch, workDir, useQemuFlag, crossCompileFlag)
	if err != nil {
		return "", fmt.Errorf("building %s for initramfs: %w", name, err)
	}
	return buildDir, nil
}

// BuildPackageInChrootStep performs the full package-build pipeline for a single
// package: resolve build options, prepare a build environment for the right
// arch, stage build_dep_packages, run the build, and emit the final .feather.
// In sandbox mode each local dependency is built recursively in its own
// sandbox and overlaid onto the consumer; otherwise the legacy chroot path is
// used. It does NOT consult the artifact cache — callers that want to skip
// rebuilds should check FindCachedPackageArtifact first. Returns the build
// directory and the produced artifact path.
func BuildPackageInChrootStep(b *builder.Builder, pkg *manifest.Package, targetArch, workDir, useQemuFlag, crossCompileFlag string) (string, string, error) {
	opts, chrootArch, err := resolveBuildOptions(pkg, targetArch, useQemuFlag, crossCompileFlag)
	if err != nil {
		return "", "", fmt.Errorf("resolving build options: %w", err)
	}

	if hb := HostBuild(); hb != nil && hb.Enabled {
		if cfg := Sandbox(); cfg != nil && cfg.Enabled {
			return "", "", fmt.Errorf("host-build and sandbox modes are mutually exclusive")
		}
		buildDir, err := b.BuildPackageOnHost(pkg, targetArch, opts, builder.HostOptions{
			WorkDir:  hostBuildWorkDir(hb, workDir),
			SeedRoot: hb.SeedRoot,
		})
		if err != nil {
			return "", "", fmt.Errorf("host build: %w", err)
		}
		return finishPackageBuild(b, pkg, targetArch, buildDir)
	}

	if cfg := Sandbox(); cfg != nil && cfg.Enabled {
		sbWork := sandboxWorkDir(cfg, workDir)
		extra, err := prepareSandboxBuildDeps(b, cfg, pkg, targetArch, chrootArch, sbWork, map[string]bool{
			pkg.Package.Name: true,
		})
		if err != nil {
			return "", "", fmt.Errorf("preparing build_dep_packages: %w", err)
		}
		opts.ExtraPath = extra.Bin
		opts.ExtraInclude = extra.Inc
		opts.ExtraLib = extra.Lib
		opts.ExtraLdLib = extra.LD

		sysrootInstalls, err := prepareSandboxSysrootDeps(b, cfg, pkg, targetArch, chrootArch, sbWork, map[string]bool{
			pkg.Package.Name: true,
		})
		if err != nil {
			return "", "", fmt.Errorf("preparing build_dep_sysroot: %w", err)
		}

		rootfsPath, err := sandboxRootfsFor(cfg, sbWork, chrootArch)
		if err != nil {
			return "", "", err
		}
		sb := sandboxOptions(cfg, workDir, rootfsPath)
		sb.ExtraInstalls = extra.Artifacts
		sb.SysrootInstalls = sysrootInstalls
		sb.BuildDepsStaged = true

		buildDir, err := b.BuildPackageInSandbox(pkg, targetArch, opts, sb)
		if err != nil {
			return "", "", fmt.Errorf("building package in sandbox: %w", err)
		}
		return finishPackageBuild(b, pkg, targetArch, buildDir)
	}

	buildChrootDir := filepath.Join(workDir, "build-chroot", chrootArch)
	buildDepChrootRoot := filepath.Join(workDir, "build-dep-chroot", builder.HostArchString())
	useQemu := opts.UseQemu != nil && *opts.UseQemu

	if err := b.EnsureBuildChroot(buildChrootDir, chrootArch, useQemu); err != nil {
		return "", "", fmt.Errorf("ensuring build chroot: %w", err)
	}
	if err := ensureBuildChrootBootstrap(b, buildChrootDir, chrootArch); err != nil {
		return "", "", fmt.Errorf("bootstrapping build chroot: %w", err)
	}
	extraPaths, err := prepareBuildDepPackages(b, pkg, targetArch, chrootArch, buildChrootDir, buildDepChrootRoot)
	if err != nil {
		return "", "", fmt.Errorf("preparing build_dep_packages: %w", err)
	}
	opts.ExtraPath = extraPaths.Bin
	opts.ExtraInclude = extraPaths.Inc
	opts.ExtraLib = extraPaths.Lib
	opts.ExtraLdLib = extraPaths.LD

	buildDir, err := b.BuildPackageInChroot(pkg, targetArch, buildChrootDir, opts)
	if err != nil {
		return "", "", fmt.Errorf("building package: %w", err)
	}
	return finishPackageBuild(b, pkg, targetArch, buildDir)
}

// finishPackageBuild marks the stage complete before packaging and emits the
// .feather. Shared by the legacy chroot and sandbox paths.
func finishPackageBuild(b *builder.Builder, pkg *manifest.Package, targetArch, buildDir string) (string, string, error) {
	// Mark the build complete (stage fully populated) before packaging. If the
	// process dies in the gap before PackageArtifact writes the .feather, a
	// later run can trust this stage and re-package it instead of rebuilding.
	_ = os.WriteFile(filepath.Join(buildDir, buildCompleteMarker), nil, 0o644)
	artifactPath, err := b.PackageArtifact(buildDir, pkg, targetArch)
	if err != nil {
		return buildDir, "", fmt.Errorf("packaging artifact: %w", err)
	}
	return buildDir, artifactPath, nil
}

func prepareBuildDepPackages(b *builder.Builder, pkg *manifest.Package, consumingArch, consumingChrootArch, chrootRoot, buildDepChrootRoot string) (preparedBuildDeps, error) {
	if len(pkg.Build.BuildDepPackages) == 0 {
		return preparedBuildDeps{}, nil
	}

	if err := ensureBuildDepBootstrap(b, buildDepChrootRoot); err != nil {
		return preparedBuildDeps{}, err
	}

	var extra preparedBuildDeps
	for _, depPkg := range pkg.Build.BuildDepPackages {
		depManifest, err := resolveBuildDepManifest(depPkg)
		if err != nil {
			return preparedBuildDeps{}, err
		}
		depArch, followTarget := buildDepArch(depManifest, consumingArch, consumingChrootArch)
		if followTarget {
			depManifest.Build.TargetArch = depArch
		}
		artifactPath, err := buildOrCacheArtifact(b, depManifest, depPkg, depArch, consumingChrootArch, chrootRoot, buildDepChrootRoot)
		if err != nil {
			return preparedBuildDeps{}, err
		}

		// Install the dep package into the build chroot via feather, which
		// overlays it at its layout root (system -> /, app -> /apps/<name>,
		// compat -> /compat/<runtime>). The DB is sandboxed under the chroot
		// via FTR_DB_ROOT. The build then finds the dep's tools on the
		// standard PATH.
		ftr, err := builder.FtrBinary()
		if err != nil {
			return preparedBuildDeps{}, err
		}
		dbRoot := filepath.Join(chrootRoot, "var", "lib", "feather")
		if err := execCommand("sudo", "env", "FTR_DB_ROOT="+dbRoot,
			ftr, "install", "--root", chrootRoot, "--allow-unsigned", artifactPath); err != nil {
			return preparedBuildDeps{}, fmt.Errorf("failed to ftr-install build_dep_package %s: %w", depPkg, err)
		}

		extra.Artifacts = append(extra.Artifacts, artifactPath)
		extra = addBuildDepPrefix(extra, depManifest)
	}

	return extra, nil
}

// prepareSandboxBuildDeps builds every local build_dep_package for pkg in its
// own sandbox, recursively, and returns the .feather artifacts to overlay onto
// the consumer. stack holds the producer packages currently being prepared so
// a dependency cycle fails instead of recursing forever.
func prepareSandboxBuildDeps(b *builder.Builder, cfg *SandboxConfig, pkg *manifest.Package, targetArch, chrootArch, workDir string, stack map[string]bool) (preparedBuildDeps, error) {
	if len(pkg.Build.BuildDepPackages) == 0 {
		return preparedBuildDeps{}, nil
	}

	var extra preparedBuildDeps
	for _, depPkg := range pkg.Build.BuildDepPackages {
		depManifest, artifactPath, err := buildSandboxDepArtifact(b, cfg, depPkg, targetArch, chrootArch, workDir, stack)
		if err != nil {
			return preparedBuildDeps{}, fmt.Errorf("preparing build_dep_package %s: %w", depPkg, err)
		}
		extra.Artifacts = append(extra.Artifacts, artifactPath)
		extra = addBuildDepPrefix(extra, depManifest)
	}

	return extra, nil
}

// prepareSandboxSysrootDeps builds every local build_dep_sysroot port for the
// target arch and returns the .feather artifacts to merge into the cross
// toolchain's /usr/<triple> sysroot. They are target libraries, not host
// tools, so they never overlay the build root's /usr.
func prepareSandboxSysrootDeps(b *builder.Builder, cfg *SandboxConfig, pkg *manifest.Package, targetArch, chrootArch, workDir string, stack map[string]bool) ([]string, error) {
	if len(pkg.Build.BuildDepSysroot) == 0 {
		return nil, nil
	}

	artifacts := make([]string, 0, len(pkg.Build.BuildDepSysroot))
	for _, depPkg := range pkg.Build.BuildDepSysroot {
		_, artifactPath, err := buildSandboxDepArtifact(b, cfg, depPkg, targetArch, chrootArch, workDir, stack)
		if err != nil {
			return nil, fmt.Errorf("preparing build_dep_sysroot %s: %w", depPkg, err)
		}
		artifacts = append(artifacts, artifactPath)
	}
	return artifacts, nil
}

// buildSandboxDepArtifact builds (or reuses) one local dependency for the
// arch chosen by buildDepArch, recursing through its own build_dep_packages.
// stack holds the producer packages currently being prepared so a dependency
// cycle fails instead of recursing forever.
func buildSandboxDepArtifact(b *builder.Builder, cfg *SandboxConfig, depPkg string, targetArch, chrootArch, workDir string, stack map[string]bool) (*manifest.Package, string, error) {
	depManifest, err := resolveBuildDepManifest(depPkg)
	if err != nil {
		return nil, "", err
	}
	producer := depManifest.Package.Name
	depArch, followTarget := buildDepArch(depManifest, targetArch, chrootArch)
	if followTarget {
		depManifest.Build.TargetArch = depArch
	}

	artifactPath := cachedArtifactPath(b.CacheDir, depPkg, depManifest.FullVersionFor(depArch), depArch)
	if artifactPath != "" {
		return depManifest, artifactPath, nil
	}
	if stack[producer] {
		return nil, "", fmt.Errorf(
			"build dependency cycle: %s is already being built for this package", producer)
	}
	depOpts, depChrootArch, err := resolveBuildOptions(depManifest, depArch, "", "")
	if err != nil {
		return nil, "", fmt.Errorf("resolving build options: %w", err)
	}

	stack[producer] = true
	sub, err := prepareSandboxBuildDeps(b, cfg, depManifest, depArch, depChrootArch, workDir, stack)
	delete(stack, producer)
	if err != nil {
		return nil, "", err
	}
	depOpts.ExtraPath = sub.Bin
	depOpts.ExtraInclude = sub.Inc
	depOpts.ExtraLib = sub.Lib
	depOpts.ExtraLdLib = sub.LD

	rootfsPath, err := sandboxRootfsFor(cfg, workDir, depChrootArch)
	if err != nil {
		return nil, "", err
	}
	sb := sandboxOptions(cfg, workDir, rootfsPath)
	sb.ExtraInstalls = sub.Artifacts
	sb.BuildDepsStaged = true

	if len(depManifest.Build.BuildDepSysroot) > 0 {
		sysrootInstall, err := prepareSandboxSysrootDeps(b, cfg, depManifest, depArch, depChrootArch, workDir, stack)
		if err != nil {
			return nil, "", err
		}
		sb.SysrootInstalls = sysrootInstall
	}

	buildDir, err := b.BuildPackageInSandbox(depManifest, depArch, depOpts, sb)
	if err != nil {
		return nil, "", fmt.Errorf("building in sandbox: %w", err)
	}
	_, artifactPath, err = finishPackageBuild(b, depManifest, depArch, buildDir)
	if err != nil {
		return nil, "", fmt.Errorf("packaging: %w", err)
	}
	// A -prp dependency is a subpackage: PackageArtifact returns the parent's
	// main artifact, so resolve the requested subpackage.
	if depPkg != depManifest.Package.Name {
		artifactPath = cachedArtifactPath(b.CacheDir, depPkg, depManifest.FullVersionFor(depArch), depArch)
		if artifactPath == "" {
			return nil, "", fmt.Errorf(
				"build of %s did not produce subpackage %s", depManifest.Package.Name, depPkg)
		}
	}
	return depManifest, artifactPath, nil
}

// resolveBuildDepManifest loads the port that produces a build_dep_package.
// Most deps name their own port; a -prp subpackage is produced by its parent
// kernel port, which emits <parent>-prp.feather when it declares
// prp_kernel_config.
func resolveBuildDepManifest(depPkg string) (*manifest.Package, error) {
	if found, _ := LocalPackageManifestPath(depPkg); found != "" {
		pm, err := manifest.LoadPackage(found)
		if err != nil {
			return nil, fmt.Errorf("failed to load build_dep_package %s: %w", depPkg, err)
		}
		return pm, nil
	}
	if strings.HasSuffix(depPkg, "-prp") {
		parent := strings.TrimSuffix(depPkg, "-prp")
		parentPath, ok := LocalPackageManifestPath(parent)
		if !ok {
			return nil, fmt.Errorf("build_dep_package %s: no port, and no parent port %q", depPkg, parent)
		}
		pm, err := manifest.LoadPackage(parentPath)
		if err != nil {
			return nil, fmt.Errorf("failed to load build_dep_package %s: %w", depPkg, err)
		}
		if pm.Build.PRPKernelConfig == "" {
			return nil, fmt.Errorf("build_dep_package %s: parent %q builds no -prp subpackage", depPkg, parent)
		}
		return pm, nil
	}
	return nil, fmt.Errorf("build_dep_package %s not found in any peacock-ports category", depPkg)
}

// addBuildDepPrefix wires a dependency's layout prefix onto the build env
// paths so its bin/lib/include are found. A no-op for /usr (already
// standard); needed for app/compat-layout deps.
func addBuildDepPrefix(extra preparedBuildDeps, depManifest *manifest.Package) preparedBuildDeps {
	prefix := depManifest.ResolvedPrefix()
	extra.Bin = appendUnique(extra.Bin, filepath.Join(prefix, "bin"), filepath.Join(prefix, "sbin"))
	extra.Inc = appendUnique(extra.Inc, filepath.Join(prefix, "include"))
	extra.Lib = appendUnique(extra.Lib, filepath.Join(prefix, "lib"), filepath.Join(prefix, "lib64"))
	extra.LD = appendUnique(extra.LD, filepath.Join(prefix, "lib"), filepath.Join(prefix, "lib64"))
	return extra
}

// buildDepArch picks the architecture a local build_dep_package is built for.
//
//   - An explicit build.target_arch wins: kernels and other ports pinned to a
//     device architecture must always produce that architecture.
//   - A target artifact that declares c-toolchain (busybox, dropbear, libnl,
//     util-linux) follows the consuming target, so a cross build stages target
//     objects and the capability resolves the target's cross compiler.
//   - Everything else follows the chroot the consuming build executes in:
//     host tools (a prebuilt toolchain tarball, bash, make, ...) in a cross
//     build, and target libraries (util-linux) in a qemu build. They must not
//     follow the target across a cross build, where they would be built for
//     the wrong architecture.
//
// followTarget reports whether the caller must pin pm.Build.TargetArch so the
// ARCH/toolchain environment resolves for the target instead of the chroot.
func buildDepArch(pm *manifest.Package, consumingArch, consumingChrootArch string) (arch string, followTarget bool) {
	if pm.Build.TargetArch != "" {
		return pm.Build.TargetArch, false
	}
	if consumingArch != "" && hasBuildCapability(pm, "c-toolchain") {
		return consumingArch, true
	}
	if consumingChrootArch != "" {
		return consumingChrootArch, false
	}
	return consumingArch, false
}

func hasBuildCapability(pm *manifest.Package, want string) bool {
	for _, cap := range pm.Build.Capabilities {
		if cap == want {
			return true
		}
	}
	return false
}

// buildDepChrootFor picks the chroot that can execute a dependency build.
// Host-arch deps always use the persistent host build-dep chroot. Foreign deps
// can only use the consuming build's target chroot (qemu); any other foreign
// chroot combination has no provisioned root and must fail instead of falling
// back to the host chroot and silently producing host-arch objects.
func buildDepChrootFor(wantPkg, depChrootArch, consumingChrootArch, targetChrootRoot, buildDepChrootRoot string) (string, error) {
	switch depChrootArch {
	case builder.HostArchString():
		return buildDepChrootRoot, nil
	case consumingChrootArch:
		return targetChrootRoot, nil
	default:
		return "", fmt.Errorf(
			"build_dep_package %s needs a %s chroot, but the consuming build runs in %s; set use_qemu/cross_compile on the dependency port or build the consumer under qemu",
			wantPkg, depChrootArch, consumingChrootArch)
	}
}

// buildOrCacheArtifact returns the cached .feather for wantPkg — building
// buildManifest (the port that produces it) if absent. wantPkg may differ
// from buildManifest's name when it's a subpackage (e.g. linux-<dev>-prp
// produced by the linux-<dev> port).
//
// Foreign-arch deps must run in the target chroot under qemu (or cross-compile
// from the host chroot when the manifest declares a prefix). Building them in
// the host chroot without a cross prefix silently produces host-arch objects;
// that used to leave an x86_64 libblkid.a in an aarch64 lvm2 build.
//
// depArch is the arch the artifact must target; the dep's own manifest decides
// whether that means the host chroot (cross) or the target chroot (qemu). A
// dep that needs a chroot this build does not provide fails loudly instead of
// silently building in the wrong one.
func buildOrCacheArtifact(b *builder.Builder, buildManifest *manifest.Package, wantPkg, depArch, consumingChrootArch, targetChrootRoot, buildDepChrootRoot string) (string, error) {
	if p := cachedArtifactPath(b.CacheDir, wantPkg, buildManifest.FullVersionFor(depArch), depArch); p != "" {
		return p, nil
	}
	opts, chrootArch, err := resolveBuildOptions(buildManifest, depArch, "", "")
	if err != nil {
		return "", fmt.Errorf("resolving build options for %s: %w", buildManifest.Package.Name, err)
	}
	buildRoot, err := buildDepChrootFor(wantPkg, chrootArch, consumingChrootArch, targetChrootRoot, buildDepChrootRoot)
	if err != nil {
		return "", err
	}
	buildDir, err := b.BuildPackageInChroot(buildManifest, depArch, buildRoot, opts)
	if err != nil {
		return "", fmt.Errorf("failed to build %s in chroot: %w", buildManifest.Package.Name, err)
	}
	if _, err := b.PackageArtifact(buildDir, buildManifest, depArch); err != nil {
		return "", fmt.Errorf("failed to package %s: %w", buildManifest.Package.Name, err)
	}
	p := cachedArtifactPath(b.CacheDir, wantPkg, buildManifest.FullVersionFor(depArch), depArch)
	if p == "" {
		return "", fmt.Errorf("build of %s did not produce subpackage %s", buildManifest.Package.Name, wantPkg)
	}
	return p, nil
}

func appendUnique(dst []string, vals ...string) []string {
	for _, v := range vals {
		seen := false
		for _, e := range dst {
			if e == v {
				seen = true
				break
			}
		}
		if !seen {
			dst = append(dst, v)
		}
	}
	return dst
}

func ensureBuildDepBootstrap(b *builder.Builder, root string) error {
	hostArch := builder.HostArchString()
	if err := b.EnsureBuildChroot(root, hostArch, false); err != nil {
		return fmt.Errorf("failed to ensure build-dep chroot: %w", err)
	}
	if _, err := os.Stat(filepath.Join(root, "usr", "bin", "make")); err == nil {
		if _, err := os.Stat(filepath.Join(root, "usr", "bin", "gcc")); err == nil {
			return nil
		}
	}
	return bootstrapBaseDevel(b, root)
}

func ensureBuildChrootBootstrap(b *builder.Builder, root string, chrootArch string) error {
	if chrootArch != builder.HostArchString() {
		return nil
	}
	if err := b.EnsureBuildChroot(root, chrootArch, false); err != nil {
		return fmt.Errorf("failed to ensure build chroot: %w", err)
	}
	if _, err := os.Stat(filepath.Join(root, "usr", "bin", "gcc")); err == nil {
		if _, err := os.Stat(filepath.Join(root, "usr", "bin", "python")); err == nil {
			return nil
		}
	}
	return bootstrapBaseDevel(b, root)
}

func bootstrapBaseDevel(b *builder.Builder, root string) error {
	return bootstrapPacmanPackages(b, root, []string{"base-devel", "python"})
}

func bootstrapPacmanPackages(b *builder.Builder, root string, packages []string) error {
	confPath := filepath.Join(root, "etc", "pacman.conf")
	confData, err := os.ReadFile(confPath)
	if err != nil {
		return fmt.Errorf("failed to read pacman.conf: %w", err)
	}
	var confLines []string
	for _, line := range strings.Split(string(confData), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "DownloadUser") {
			confLines = append(confLines, "#"+line)
			continue
		}
		confLines = append(confLines, line)
	}
	tmpConf := filepath.Join(os.TempDir(), fmt.Sprintf("peacock-pacman-%d.conf", time.Now().UnixNano()))
	if err := os.WriteFile(tmpConf, []byte(strings.Join(confLines, "\n")), 0644); err != nil {
		return fmt.Errorf("failed to write pacman bootstrap config: %w", err)
	}
	defer os.Remove(tmpConf)

	if err := execCommand("sudo", "mkdir", "-p", filepath.Join(root, "var", "cache", "pacman", "pkg")); err != nil {
		return fmt.Errorf("failed to create pacman cache dir: %w", err)
	}
	_ = execCommand("sudo", "chown", "-R", "root:root", filepath.Join(root, "var", "lib", "pacman"))
	syncDir := filepath.Join(root, "var", "lib", "pacman", "sync")
	_ = execCommand("sudo", "sh", "-c", fmt.Sprintf("rm -rf %q/download-*", syncDir))
	_ = execCommand("sudo", "pacman-key", "--gpgdir", filepath.Join(root, "etc", "pacman.d", "gnupg"), "--init")
	_ = execCommand("sudo", "pacman-key", "--gpgdir", filepath.Join(root, "etc", "pacman.d", "gnupg"), "--populate", "archlinux")
	// Primary cachedir is the persistent host-arch distro cache so a fresh
	// build chroot reuses base-devel/python downloads instead of re-fetching;
	// the chroot-local and host caches stay as read fallbacks. pacman writes
	// new downloads to the first writable cachedir.
	args := []string{
		"pacman",
		"-Sy",
		"--noconfirm",
		"--root", root,
		"--dbpath", filepath.Join(root, "var", "lib", "pacman"),
		"--cachedir", b.DistroPkgCacheDir("arch", builder.HostArchString()),
		"--cachedir", filepath.Join(root, "var", "cache", "pacman", "pkg"),
		"--cachedir", "/var/cache/pacman/pkg",
		"--config", tmpConf,
	}
	args = append(args, packages...)
	if err := execCommand("sudo", args...); err != nil {
		return fmt.Errorf("failed to bootstrap packages in chroot: %w", err)
	}
	_ = execCommand("sudo", "rm", "-rf", filepath.Join(root, "var", "cache", "pacman", "pkg", "*"))
	return nil
}

func parseUseQemu(flag string) (*bool, error) {
	switch flag {
	case "auto", "":
		return nil, nil
	case "true":
		val := true
		return &val, nil
	case "false":
		val := false
		return &val, nil
	default:
		return nil, fmt.Errorf("invalid --use-qemu value: %s (expected auto|true|false)", flag)
	}
}

func resolveBuildOptions(pkg *manifest.Package, targetArch string, useQemuFlag string, crossCompileFlag string) (builder.BuildOptions, string, error) {
	flagUseQemu, err := parseUseQemu(useQemuFlag)
	if err != nil {
		return builder.BuildOptions{}, "", err
	}

	crossCompile := crossCompileFlag
	if crossCompile == "" {
		crossCompile = pkg.Build.CrossCompile
	}

	useQemu := flagUseQemu
	if useQemu == nil {
		useQemu = pkg.Build.UseQemu
	}

	if useQemu == nil {
		if crossCompile != "" {
			val := false
			useQemu = &val
		} else if targetArch != builder.HostArchString() {
			val := true
			useQemu = &val
		} else {
			val := false
			useQemu = &val
		}
	}

	chrootArch := targetArch
	if useQemu != nil && !*useQemu {
		chrootArch = builder.HostArchString()
	}

	return builder.BuildOptions{
		UseQemu:      useQemu,
		CrossCompile: crossCompile,
		Flavor:       config.Flavor(),
	}, chrootArch, nil
}

func estimateImageSizeMB(rootfsPath string, emptyRootfs bool) int {
	if emptyRootfs {
		const minMB = 768
		const overheadMB = 64

		usedMB := duSizeMB(rootfsPath)
		size := usedMB + overheadMB
		if size < minMB {
			size = minMB
		}
		// Round up to nearest 64MB for compact debug images.
		size = ((size + 63) / 64) * 64
		return size
	}

	const minMB = 2048
	const overheadMB = 256

	usedMB := duSizeMB(rootfsPath)
	if usedMB <= 0 {
		return minMB
	}
	// 30% headroom + fixed overhead
	size := (usedMB*13 + 9) / 10
	size += overheadMB
	if size < minMB {
		size = minMB
	}
	// Round up to nearest 256MB
	size = ((size + 255) / 256) * 256
	return size
}

func duSizeMB(path string) int {
	out, err := exec.Command("sudo", "du", "-s", "-B1M", path).Output()
	if err != nil {
		out, err = exec.Command("sudo", "du", "-m", "-s", path).Output()
		if err != nil {
			return 0
		}
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return 0
	}
	val, err := strconv.Atoi(fields[0])
	if err != nil {
		return 0
	}
	return val
}
