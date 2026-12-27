package builder

// Build-environment boundary.
//
// The build core stages a source tree and runs the generated build script.
// It does not own privilege, mounts, rootfs bootstrap, or package-manager
// state; those belong to a BuildEnvironment implementation:
//
//   - chrootBuildEnv  legacy path: EnsureBuildChroot + sudo mount + chroot
//   - sandboxBuildEnv new path: bwrap user namespace + overlay rootfs
//
// Keeping the seam here is what lets `peacock build-packages --sandbox`
// run under an off-the-shelf sandbox without changing port build scripts.

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"peacock/internal/chroot"
	"peacock/internal/manifest"
	"peacock/internal/runner"
	"peacock/internal/toolchain"
)

// BuildEnvironment executes package builds in an isolated root.
type BuildEnvironment interface {
	// Kind names the environment for logs ("chroot", "sandbox").
	Kind() string
	// WorkRootInEnv is the path where build dirs live inside the
	// environment. The host path is returned by PrepareBuildDir.
	WorkRootInEnv() string
	// PrepareBuildDir creates/clears <work>/<name> and returns its host path.
	PrepareBuildDir(name string) (string, error)
	// InstallPackages installs distro build dependencies.
	InstallPackages(packages []string) error
	// Run executes argv inside the environment.
	Run(argv []string) error
	// ToolPathPrefix is a host path whose usr/bin, bin, usr/sbin, and sbin
	// are placed before the system PATH in generated build scripts. It is
	// empty for isolated environments; the host-build bootstrap uses it to
	// hand off from the host compiler to the seed compiler.
	ToolPathPrefix() string
	// Close releases mounts/overlays.
	Close() error
}

type buildPlan struct {
	Checkout       bool
	UseQemu        bool
	Cross          bool
	HostArch       string
	TargetArch     string
	ChrootArch     string
	CrossCompile   string
	Toolchain      toolchain.Resolution
	Libc           string
	Deps           []string
	BuildName      string
	UseNewModel    bool
	BuildType      string
	HasBuildSh     bool
	SourceURL      string
	SourceChecksum string
}

// resolveBuildPlan contains the privilege-free half of the old
// BuildPackageInChroot: model validation, qemu/cross selection, toolchain
// resolution, and dependency list assembly.
func resolveBuildPlan(pkg *manifest.Package, targetArch string, opts BuildOptions) (*buildPlan, error) {
	hasBuildSh := false
	if pkg.ManifestDir != "" {
		if _, err := os.Stat(filepath.Join(pkg.ManifestDir, "build.sh")); err == nil {
			hasBuildSh = true
		}
	}
	buildType := pkg.Build.Type
	if buildType == "" {
		buildType = "raw"
	}
	sourceURL, sourceChecksum := pkg.SourceFor(targetArch)
	useNewModel := hasBuildSh || buildType != "raw"
	if !useNewModel && sourceURL == "" && pkg.Build.Script == "" {
		return nil, fmt.Errorf("package %s has no build: add a build.sh, set [build].type, or provide [build].source + script", pkg.Package.Name)
	}

	useQemu := false
	if opts.UseQemu != nil {
		useQemu = *opts.UseQemu
	}
	hostArch := HostArchString()
	// A binary repack only extracts a distro package into the artifact; it
	// never compiles or executes target code, so use_qemu=false puts it in
	// the host rootfs without demanding a cross toolchain.
	cross := !useQemu && targetArch != hostArch && buildType != "binary"

	tcArch := pkg.Build.TargetArch
	if tcArch == "" {
		tcArch = targetArch
	}
	libcName := pkg.ResolvedLibc()
	tcRes, err := toolchain.Resolve(pkg.Build.Capabilities, tcArch, pkg.Build.Triple, libcName, cross)
	if err != nil {
		return nil, err
	}
	if opts.CrossCompile == "" && tcRes.CrossCompile != "" {
		opts.CrossCompile = tcRes.CrossCompile
	}
	if cross && opts.CrossCompile == "" {
		return nil, fmt.Errorf("cross-arch build requires a cross toolchain: set build.target_arch + capabilities (or build.cross_compile), or enable qemu")
	}

	chrootArch := targetArch
	if !useQemu {
		chrootArch = hostArch
	}

	// build_deps are normal PeacockOS package names. There is no
	// per-flavor alias table in the base build path.
	deps := append([]string(nil), pkg.Build.BuildDeps...)
	// The packaging tidy phase walks the staged tree with find(1). That is a
	// harness tool, not a port build input, so every build gets it. Without
	// it, a port that omits findutils from build_deps silently ships
	// unstripped ELF files.
	deps = append(deps, "findutils")
	deps = append(deps, tcRes.Packages...)

	return &buildPlan{
		UseQemu:        useQemu,
		Cross:          cross,
		HostArch:       hostArch,
		TargetArch:     targetArch,
		ChrootArch:     chrootArch,
		CrossCompile:   opts.CrossCompile,
		Toolchain:      tcRes,
		Libc:           libcName,
		Deps:           deps,
		BuildName:      pkg.Package.Name + "-" + pkg.FullVersionFor(targetArch) + "-" + targetArch,
		UseNewModel:    useNewModel,
		BuildType:      buildType,
		HasBuildSh:     hasBuildSh,
		SourceURL:      sourceURL,
		SourceChecksum: sourceChecksum,
	}, nil
}

// buildPackageInEnv is the shared build core. It installs deps, stages the
// source and phase library, writes the driver scripts, and runs them through
// the environment.
func (b *Builder) buildPackageInEnv(pkg *manifest.Package, targetArch string, env BuildEnvironment, opts BuildOptions, plan *buildPlan) (string, error) {
	if err := env.InstallPackages(plan.Deps); err != nil {
		return "", fmt.Errorf("failed to install build deps: %w", err)
	}

	buildDir, err := env.PrepareBuildDir(plan.BuildName)
	if err != nil {
		return "", err
	}

	if pkg.ManifestDir != "" {
		files, err := os.ReadDir(pkg.ManifestDir)
		if err == nil {
			for _, file := range files {
				if file.Name() == "package.toml" {
					continue
				}
				srcFile := filepath.Join(pkg.ManifestDir, file.Name())
				destFile := filepath.Join(buildDir, file.Name())

				in, err := os.Open(srcFile)
				if err != nil {
					continue
				}
				out, err := os.Create(destFile)
				if err != nil {
					in.Close()
					continue
				}
				_, _ = io.Copy(out, in)
				in.Close()
				out.Close()
			}
		}
	}

	runner.Logf("Building package %s %s for %s in %s (%s)\n", pkg.Package.Name, pkg.FullVersionFor(targetArch), targetArch, buildDir, env.Kind())

	tarball := ""
	if b.CheckoutPackage == pkg.Package.Name && b.CheckoutPackage != "" && strings.HasPrefix(plan.SourceURL, "file://") {
		plan.Checkout = true
		tarball = strings.TrimPrefix(plan.SourceURL, "file://")
	} else if plan.SourceURL != "" {
		tarball, err = b.Download(plan.SourceURL, plan.SourceChecksum)
		if err != nil {
			return "", fmt.Errorf("failed to download source: %w", err)
		}
	}

	if tarball != "" {
		if plan.UseNewModel {
			dst := filepath.Join(buildDir, archiveBasename(plan.SourceURL, tarball))
			if err := copyFileLocal(tarball, dst); err != nil {
				return "", fmt.Errorf("failed to stage source archive: %w", err)
			}
		} else {
			cmd := exec.Command("tar", "-xf", tarball, "-C", buildDir, "--strip-components=1")
			cmd.Stdout = runner.LogWriter()
			cmd.Stderr = runner.LogWriter()
			if err := runner.RunCmd(cmd); err != nil {
				return "", fmt.Errorf("failed to extract source: %w", err)
			}
		}
	}

	if plan.UseNewModel {
		if err := stageBuildLib(buildDir); err != nil {
			return "", fmt.Errorf("failed to stage build library: %w", err)
		}
	}

	if plan.UseNewModel || pkg.Build.Script != "" {
		if err := writeBuildScripts(pkg, buildDir, plan, opts, env); err != nil {
			return "", err
		}
		buildDirInEnv := env.WorkRootInEnv() + "/" + plan.BuildName
		driver := "/bin/sh ./peacock-build.sh"
		if b.IncrementalKernel && plan.UseNewModel && (plan.BuildType == "kernel" || strings.HasPrefix(pkg.Package.Name, "linux-") && (pkg.Build.KernelConfig != "" || pkg.Build.PRPKernelConfig != "")) {
			driver, err = kernelDriver(buildDir, pkg, plan, b.CleanKernel)
			if err != nil {
				return "", err
			}
			runner.Logf("Persistent kernel sources: %s.kbuild\n", buildDir)
		}
		if b.PortPublicKey != "" && pkg.Package.Name == "prp-"+b.PortPublicKeyDevice {
			lib, err := os.ReadFile(filepath.Join(buildDir, buildLibDirName, "default.sh"))
			if err != nil || !strings.Contains(string(lib), "PEACOCK_PORT_BUILD") {
				return "", fmt.Errorf("update peacock-ports to build a development recovery")
			}
			if err := copyFileLocal(b.PortPublicKey, filepath.Join(buildDir, ".port.pub")); err != nil {
				return "", err
			}
			driver = "export PEACOCK_PORT_BUILD=1; " + driver
		}
		argv := []string{"/bin/sh", "-c", "cd " + shQuote(buildDirInEnv) + " || exit 1; . ./peacock-env.sh || exit 1; " + driver}
		if err := env.Run(argv); err != nil {
			return "", fmt.Errorf("build script failed: %w", err)
		}
	}

	return buildDir, nil
}

func writeBuildScripts(pkg *manifest.Package, buildDir string, plan *buildPlan, opts BuildOptions, env BuildEnvironment) error {
	scriptPath := filepath.Join(buildDir, "peacock-build.sh")
	var scriptContent string
	if plan.UseNewModel {
		scriptContent = newModelScript(pkg, plan.BuildType, plan.HasBuildSh)
	} else {
		scriptContent = "#!/bin/sh\nset -e\n" + pkg.Build.Script + "\n"
	}
	if err := os.WriteFile(scriptPath, []byte(scriptContent), 0o755); err != nil {
		return err
	}

	archEnv := ""
	switch pkg.Build.TargetArch {
	case "armv7", "armv7h":
		archEnv = "arm"
	case "aarch64":
		archEnv = "arm64"
	case "x86_64":
		archEnv = "x86_64"
	}
	if archEnv == "" {
		// Arch-agnostic ports inherit the consuming target. ARCH is the
		// target architecture even in a cross build, where the chroot is
		// the host.
		switch plan.TargetArch {
		case "armv7", "armv7h":
			archEnv = "arm"
		case "aarch64":
			archEnv = "arm64"
		case "x86_64":
			archEnv = "x86_64"
		}
	}

	pathParts := []string{"/usr/sbin", "/usr/bin", "/sbin", "/bin"}
	if prefix := strings.TrimRight(env.ToolPathPrefix(), "/"); prefix != "" {
		pathParts = append([]string{
			prefix + "/usr/sbin",
			prefix + "/usr/bin",
			prefix + "/sbin",
			prefix + "/bin",
		}, pathParts...)
	}
	pathParts = append(pathParts, opts.ExtraPath...)
	pathParts = append(pathParts, "/usr/local/sbin", "/usr/local/bin")
	envLines := []string{
		"export PATH=" + strings.Join(pathParts, ":"),
	}
	if len(opts.ExtraInclude) > 0 && plan.CrossCompile == "" {
		envLines = append(envLines, "export C_INCLUDE_PATH="+strings.Join(opts.ExtraInclude, ":")+":${C_INCLUDE_PATH:-}")
	}
	if len(opts.ExtraLib) > 0 && plan.CrossCompile == "" {
		envLines = append(envLines, "export LIBRARY_PATH="+strings.Join(opts.ExtraLib, ":")+":${LIBRARY_PATH:-}")
	}
	if len(opts.ExtraLdLib) > 0 && plan.CrossCompile == "" {
		envLines = append(envLines, "export LD_LIBRARY_PATH="+strings.Join(opts.ExtraLdLib, ":")+":${LD_LIBRARY_PATH:-}")
	}
	if archEnv != "" {
		envLines = append(envLines, "export ARCH="+archEnv)
	}
	if plan.Libc != "" {
		envLines = append(envLines, "export PEACOCK_LIBC="+plan.Libc)
	}
	if plan.CrossCompile != "" {
		envLines = append(envLines, "export CROSS_COMPILE="+plan.CrossCompile)
	}
	if pkg.Build.KernelConfig != "" {
		envLines = append(envLines, "export KERNEL_CONFIG="+pkg.Build.KernelConfig)
	}
	if pkg.Build.PRPKernelConfig != "" {
		envLines = append(envLines, "export PRP_KERNEL_CONFIG="+pkg.Build.PRPKernelConfig)
	}
	if jobsStr := strings.TrimSpace(os.Getenv("PEACOCK_JOBS")); jobsStr != "" {
		if jobs, err := strconv.Atoi(jobsStr); err == nil && jobs > 0 {
			envLines = append(envLines, fmt.Sprintf("export PEACOCK_JOBS=%d", jobs))
		}
	}
	envScriptPath := filepath.Join(buildDir, "peacock-env.sh")
	envContent := "#!/bin/sh\n" + strings.Join(envLines, "\n") + "\n"
	return os.WriteFile(envScriptPath, []byte(envContent), 0o644)
}

// chrootBuildEnv is the legacy privileged environment. It keeps the
// existing EnsureBuildChroot + sudo mount + chroot behavior, including the
// qemu master-root convention, so the deployed build path is unchanged.
type chrootBuildEnv struct {
	b          *Builder
	root       string
	masterRoot string
	flavor     string
	arch       string
	closed     bool
}

func newChrootBuildEnv(b *Builder, root, chrootArch string, useQemu bool, flavor string) (*chrootBuildEnv, error) {
	if err := b.EnsureBuildChroot(root, chrootArch, useQemu); err != nil {
		return nil, err
	}

	// The deployed legacy path never used nested master-root execution: its
	// condition compared HostArchString() ("x86_64"/"aarch64") against
	// "amd64"/"arm64", which can never match. Keep masterRoot empty so the
	// fallback path stays byte-for-byte the deployed behavior. The sandbox
	// path is the replacement for the qemu master dance; qemu builds run
	// directly in the target chroot via binfmt, as they always have.
	masterRoot := ""

	if err := chroot.MountWithSudo(root); err != nil {
		return nil, err
	}
	if data, err := os.ReadFile("/etc/resolv.conf"); err == nil {
		_ = os.WriteFile(filepath.Join(root, "etc", "resolv.conf"), data, 0o644)
	}
	return &chrootBuildEnv{b: b, root: root, masterRoot: masterRoot, flavor: flavor, arch: chrootArch}, nil
}

func (e *chrootBuildEnv) Kind() string { return "chroot" }

func (e *chrootBuildEnv) ToolPathPrefix() string { return "" }

func (e *chrootBuildEnv) WorkRootInEnv() string { return "/build" }

func (e *chrootBuildEnv) PrepareBuildDir(name string) (string, error) {
	dir := filepath.Join(e.root, "build", name)
	for _, args := range [][]string{
		{"rm", "-rf", dir},
		{"mkdir", "-p", dir},
		{"chown", "-R", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), dir},
	} {
		cmd := exec.Command("sudo", args...)
		cmd.Stdout = runner.LogWriter()
		cmd.Stderr = runner.LogWriter()
		if err := runner.RunCmd(cmd); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func (e *chrootBuildEnv) InstallPackages(packages []string) error {
	if len(packages) == 0 {
		return nil
	}
	return e.b.installBuildDeps(e.root, packages, e.masterRoot, e.flavor, e.arch)
}

func (e *chrootBuildEnv) Run(argv []string) error {
	// The old path provisioned a resolver before the build script ran; keep
	// that best-effort behavior so scripts that download still work.
	ensureChrootDNS(e.root)
	if e.masterRoot != "" {
		mountPoint := filepath.Join(e.masterRoot, "mnt", "build-execution")
		if err := runner.RunCmd(exec.Command("sudo", "mkdir", "-p", mountPoint)); err != nil {
			return err
		}
		if err := runner.RunCmd(exec.Command("sudo", "mount", "--rbind", e.root, mountPoint)); err != nil {
			return fmt.Errorf("failed to mount target for execution: %w", err)
		}
		defer func() { _ = runner.RunCmd(exec.Command("sudo", "umount", mountPoint)) }()

		nestedArgs := []string{"chroot", e.masterRoot, "chroot", "/mnt/build-execution"}
		nestedArgs = append(nestedArgs, argv...)
		cmd := exec.Command("sudo", nestedArgs...)
		cmd.Stdout = runner.LogWriter()
		cmd.Stderr = runner.LogWriter()
		return runner.RunCmd(cmd)
	}
	return chroot.EnterWithSudo(e.root, argv)
}

func (e *chrootBuildEnv) Close() error {
	if e.closed {
		return nil
	}
	e.closed = true
	return chroot.UnmountWithSudo(e.root)
}
