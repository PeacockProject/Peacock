package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"peacock/internal/builder"
	"peacock/internal/config"
	"peacock/internal/manifest"
	"peacock/internal/pipeline"
	"peacock/internal/portdev"
	"peacock/internal/ports"
	"peacock/internal/runner"
	"slices"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var (
	buildPackagesDevice       string
	buildPackagesArch         string
	buildPackagesInit         string
	buildPackagesFlavor       string
	buildPackagesUseQemu      string
	buildPackagesCrossCompile string
	buildPackagesFromFlag     []string
	buildPackagesWithDeps     bool
	buildPackagesRebuild      bool
	buildPackagesBisect       string

	buildPackagesSandbox        bool
	buildPackagesSandboxRootfs  string
	buildPackagesSandboxWork    string
	buildPackagesSandboxNetwork bool

	buildPackagesHostBuild bool
	buildPackagesSeedRoot  string
)

// validateHostBuildRequest enforces the operator-only contract for the
// one-time bootstrap publication. The worker and CI must never reach this
// path; it runs recipes directly on the host and only makes sense on the
// maintainer's native bootstrap host.
func validateHostBuildRequest(seedRoot, targetArch string) error {
	if os.Getenv("CI") != "" || os.Getenv("GITHUB_ACTIONS") != "" || os.Getenv("GITLAB_CI") != "" {
		return fmt.Errorf("--host-build is operator-only and is rejected in CI")
	}
	if os.Getenv("PEACOCK_WORKER") != "" || os.Getenv("PEACOCK_BUILD_WORKER") != "" {
		return fmt.Errorf("--host-build is operator-only and is rejected under the worker")
	}
	if strings.TrimSpace(seedRoot) == "" {
		return fmt.Errorf("--host-build requires --seed-root")
	}
	fi, err := os.Stat(seedRoot)
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("--seed-root %s is not a directory", seedRoot)
	}
	if targetArch != "" && targetArch != builder.HostArchString() {
		return fmt.Errorf("--host-build is native only: target %s on host %s (bootstrap on a native %s host)",
			targetArch, builder.HostArchString(), targetArch)
	}
	return nil
}

func normalizeDepName(dep string) string {
	dep = strings.TrimSpace(dep)
	if dep == "" {
		return ""
	}
	if i := strings.IndexAny(dep, "<>="); i >= 0 {
		dep = strings.TrimSpace(dep[:i])
	}
	if i := strings.IndexByte(dep, ' '); i >= 0 {
		dep = strings.TrimSpace(dep[:i])
	}
	return dep
}

func expandLocalPackageBuildOrder(roots []string, initSystem string, includeDeps bool) ([]string, error) {
	order := []string{}
	state := map[string]int{} // 0=unseen, 1=visiting, 2=done

	var dfs func(string) error
	dfs = func(name string) error {
		switch state[name] {
		case 1:
			return fmt.Errorf("dependency cycle detected at %s", name)
		case 2:
			return nil
		}

		manifestPath, ok := pipeline.LocalPackageManifestPath(name)
		if !ok {
			return nil
		}

		state[name] = 1
		pkg, err := manifest.LoadPackage(manifestPath)
		if err != nil {
			return fmt.Errorf("failed loading %s: %w", name, err)
		}

		if includeDeps {
			deps := append([]string{}, pkg.Build.Dependencies...)
			if strings.EqualFold(initSystem, "openrc") {
				deps = append(deps, pkg.Build.DependenciesOpenRC...)
			} else {
				deps = append(deps, pkg.Build.DependenciesSystemd...)
			}
			deps = append(deps, pkg.Package.Depends...)

			for _, dep := range deps {
				depName := normalizeDepName(dep)
				if depName == "" || depName == name {
					continue
				}
				if err := dfs(depName); err != nil {
					return err
				}
			}
		}

		state[name] = 2
		order = append(order, name)
		return nil
	}

	for _, root := range roots {
		if _, ok := pipeline.LocalPackageManifestPath(root); !ok {
			return nil, fmt.Errorf("local package not found: %s", root)
		}
		if err := dfs(root); err != nil {
			return nil, err
		}
	}

	return order, nil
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

var buildPackagesCmd = &cobra.Command{
	Use:   "build-packages [package ...]",
	Short: "Build specific local peacock packages",
	Long:  "Build only the local packages you specify, without assembling a full disk image.",
	RunE:  func(cmd *cobra.Command, args []string) error { return runPackageBuild(args, false) },
}

func runPackageBuild(args []string, developing bool) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner.SetContext(ctx)

	// Resolve (auto-cloning if absent) the ports tree up front so the
	// bisect short-circuit and the local-manifest helpers below see
	// the same root. Primes the pipeline package var the helpers read.
	portsRoot, err := ports.Ensure()
	if err != nil {
		return fmt.Errorf("peacock-ports: %w", err)
	}
	pipeline.SetPortsRoot(portsRoot)

	// --bisect short-circuits the normal flow into the interactive
	// walker. It still expects --device/--arch + --flavor like the
	// regular build so the chroot bring-up matches what the user
	// would otherwise see.
	if strings.TrimSpace(buildPackagesBisect) != "" {
		return runBisect(strings.TrimSpace(buildPackagesBisect))
	}

	workDir := config.WorkDir()
	if workDir == "" {
		return fmt.Errorf("work directory not set; run 'peacock init' first")
	}

	var dev *portdev.Store
	if developing {
		dev, err = portdev.Open(workDir, buildPackagesDevice)
		if err != nil {
			return err
		}
		if buildPackagesSandbox && buildPackagesSandboxRootfs == "" {
			buildPackagesSandboxRootfs = filepath.Join(workDir, "rootfs", builder.HostArchString())
		}
		workDir = filepath.Join(dev.Root, "work")
	}
	flavor := strings.TrimSpace(buildPackagesFlavor)
	if flavor == "" {
		flavor = config.Flavor()
	}
	if !config.IsValidFlavor(flavor) {
		return fmt.Errorf("invalid flavor %q (valid: %v)", flavor, config.ValidFlavors)
	}
	// Make the resolved flavor visible to resolveBuildOptions /
	// config.Flavor() callers further down the call graph. Safe
	// to overwrite here because this RunE is the only writer in
	// the build-packages flow.
	viper.Set(config.KeyFlavor, flavor)

	if buildPackagesHostBuild {
		if buildPackagesSandbox {
			return fmt.Errorf("--host-build and --sandbox are mutually exclusive")
		}
		if flavor != "arch" {
			return fmt.Errorf("--host-build does not use a distro flavor, got %q", flavor)
		}
		if err := validateHostBuildRequest(buildPackagesSeedRoot, buildPackagesArch); err != nil {
			return err
		}
		pipeline.SetSandboxConfig(nil)
		pipeline.SetHostBuildConfig(&pipeline.HostBuildConfig{
			Enabled:  true,
			SeedRoot: buildPackagesSeedRoot,
			WorkDir:  workDir,
		})
		fmt.Printf("Host-build mode (operator bootstrap): seed %s\n", buildPackagesSeedRoot)
	} else {
		pipeline.SetHostBuildConfig(nil)
		if buildPackagesSandbox {
			pipeline.SetSandboxConfig(&pipeline.SandboxConfig{
				Enabled: true,
				Rootfs:  buildPackagesSandboxRootfs,
				WorkDir: buildPackagesSandboxWork,
				Network: buildPackagesSandboxNetwork,
			})
			fmt.Println("Sandbox mode: bwrap + normalized rootfs (no chroot, no sudo)")
		} else {
			pipeline.SetSandboxConfig(nil)
		}
	}

	logDir := filepath.Join(workDir, "logs")
	if err := os.MkdirAll(logDir, 0755); err == nil {
		logPath := filepath.Join(logDir, fmt.Sprintf("build-packages-%s.log", time.Now().Format("20060102-150405")))
		if f, err := os.Create(logPath); err == nil {
			defer f.Close()
			if developing {
				runner.SetLogWriter(io.MultiWriter(os.Stdout, f))
			} else {
				runner.SetLogWriter(f)
			}
			fmt.Printf("Build log: %s\n", logPath)
		}
	}

	targetArch := strings.TrimSpace(buildPackagesArch)
	if targetArch == "" {
		if buildPackagesDevice == "" {
			return fmt.Errorf("specify --device or --arch")
		}
		devPath := filepath.Join(portsRoot, "device", buildPackagesDevice, "device.toml")
		dev, err := manifest.LoadDevice(devPath)
		if err != nil {
			return fmt.Errorf("failed loading device manifest %s: %w", devPath, err)
		}
		targetArch = dev.Device.Architecture
	}
	if buildPackagesHostBuild {
		if err := validateHostBuildRequest(buildPackagesSeedRoot, targetArch); err != nil {
			return err
		}
	}

	if flavor != "arch" {
		// debian: real debootstrap. alpine: real apk add --initdb.
		// Arch is required to pick the dpkg / apk arch so we delay
		// this until after the device manifest / --arch flag has
		// resolved targetArch.
		altRoot := filepath.Join(workDir, "flavor-root", flavor)
		if err := pipeline.BootstrapBaseChroot(ctx, flavor, altRoot, targetArch, nil); err != nil {
			return fmt.Errorf("bootstrap for flavor %q: %w", flavor, err)
		}
	}

	requested := append([]string{}, buildPackagesFromFlag...)
	requested = append(requested, args...)
	requested = dedupeStrings(requested)
	if len(requested) == 0 {
		return fmt.Errorf("no packages specified (use args and/or --package)")
	}

	order, err := expandLocalPackageBuildOrder(requested, buildPackagesInit, buildPackagesWithDeps)
	if err != nil {
		return err
	}
	fmt.Printf("Package build order (%d): %s\n", len(order), strings.Join(order, ", "))

	cacheDir := filepath.Join(workDir, "peacock-cache")
	b, err := builder.NewBuilder(cacheDir)
	if err != nil {
		return fmt.Errorf("failed to initialize builder: %w", err)
	}

	if dev != nil {
		b.IncrementalKernel = true
		b.CleanKernel = portClean
		b.PortPublicKey = dev.PublicKey()
		b.PortPublicKeyDevice = buildPackagesDevice
	}
	artifacts := map[string]string{}

	for _, name := range order {
		manifestPath, ok := pipeline.LocalPackageManifestPath(name)
		if !ok {
			return fmt.Errorf("local package not found: %s", name)
		}
		pkg, err := manifest.LoadPackage(manifestPath)
		if err != nil {
			return fmt.Errorf("failed loading package %s: %w", name, err)
		}

		if !pkg.SupportsFlavor(flavor) {
			fmt.Printf("Skipping %s: not built for flavor %q\n", name, flavor)
			continue
		}

		explicit := dev != nil && slices.Contains(requested, name)
		if dev != nil && (pkg.Package.Name != name || strings.HasPrefix(name, "lk2nd-")) {
			return fmt.Errorf("use explicit package name %q (MinKernel only)", pkg.Package.Name)
		}
		source := ""
		if explicit {
			source = portSource
		}
		if dev != nil {
			if source == "" && (name == "prp-"+buildPackagesDevice || name == "minkernel-"+buildPackagesDevice && pkg.Build.Source == "") {
				tree, err := filepath.EvalSymlinks(portsRoot)
				if err != nil {
					return err
				}
				project := "PRP"
				if strings.HasPrefix(name, "minkernel-") {
					project = "MinKernel"
				}
				source = filepath.Join(filepath.Dir(tree), project)
			}
		}
		b.CheckoutPackage = ""
		if source != "" {
			b.CheckoutPackage = name
			fmt.Printf("Using local checkout %s for %s\n", source, name)
			if err := useCheckout(pkg, source, workDir); err != nil {
				return err
			}
		}
		var kernel *kernelCache
		if dev != nil && name == "linux-"+buildPackagesDevice {
			kernel, err = kernelInputs(portsRoot, b, pkg, targetArch)
			if err != nil {
				return fmt.Errorf("inspect kernel inputs: %w", err)
			}
			if !portClean && !buildPackagesRebuild && kernel != nil && kernel.valid() {
				fmt.Printf("%s inputs and artifacts unchanged, reusing completed build\n", name)
				if err := dev.Publish(kernel.outputs[0], targetArch, name); err != nil {
					return err
				}
				artifacts[name] = kernel.outputs[0]
				continue
			}
		} else if !buildPackagesRebuild && !explicit {
			if artifactPath := pipeline.FindCachedPackageArtifact(b, pkg, targetArch); artifactPath != "" {
				fmt.Printf("Using cached package %s at %s\n", name, artifactPath)
				artifacts[name] = artifactPath
				continue
			}
		}

		fmt.Printf("Building %s...\n", name)
		buildDir, artifactPath, err := pipeline.BuildPackageInChrootStep(b, pkg, targetArch, workDir, buildPackagesUseQemu, buildPackagesCrossCompile)
		if err != nil {
			return fmt.Errorf("failed processing %s: %w", name, err)
		}
		if kernel != nil {
			if err := kernel.record(); err != nil {
				return fmt.Errorf("record completed kernel build: %w", err)
			}
		}
		artifacts[name] = artifactPath
		if dev != nil && (name == "prp-"+buildPackagesDevice || name == "minkernel-"+buildPackagesDevice) {
			images, _ := filepath.Glob(filepath.Join(buildDir, "stage/usr/share/peacock/*/*.img"))
			for _, image := range images {
				fmt.Printf("Image: %s\n", image)
			}
		}
		if dev != nil && name != "prp-"+buildPackagesDevice {
			if err := dev.Publish(artifactPath, targetArch, name); err != nil {
				return err
			}
			fmt.Printf("Signed %s for development recovery %s\n", name, buildPackagesDevice)
		}
		fmt.Printf("Built %s -> %s\n", name, artifactPath)
	}

	keys := make([]string, 0, len(artifacts))
	for k := range artifacts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Println("Build complete. Artifacts:")
	for _, k := range keys {
		fmt.Printf("  %s: %s\n", k, artifacts[k])
	}
	return nil
}

func init() {
	rootCmd.AddCommand(buildPackagesCmd)
	buildPackagesCmd.Flags().StringVar(&buildPackagesDevice, "device", "", "Device codename (used to resolve target architecture)")
	buildPackagesCmd.Flags().StringVar(&buildPackagesArch, "arch", "", "Target architecture (e.g. aarch64, armv7h, x86_64)")
	buildPackagesCmd.Flags().StringVar(&buildPackagesInit, "init", "systemd", "Init flavor for dependency expansion: systemd|openrc")
	buildPackagesCmd.Flags().StringSliceVarP(&buildPackagesFromFlag, "package", "p", nil, "Package(s) to build (can be used multiple times)")
	buildPackagesCmd.Flags().BoolVar(&buildPackagesWithDeps, "with-deps", false, "Recursively include local manifest dependencies")
	buildPackagesCmd.Flags().BoolVar(&buildPackagesRebuild, "rebuild", false, "Force rebuild even if matching cached artifact exists")
	buildPackagesCmd.Flags().StringVar(&buildPackagesUseQemu, "use-qemu", "auto", "Use qemu for foreign arch builds: auto|true|false")
	buildPackagesCmd.Flags().StringVar(&buildPackagesCrossCompile, "cross-compile", "", "Cross compiler prefix (e.g. arm-none-eabi-)")
	buildPackagesCmd.Flags().StringVar(&buildPackagesFlavor, "flavor", "arch", "Base-distro flavor: arch|debian|alpine")
	buildPackagesCmd.Flags().StringVar(&buildPackagesBisect, "bisect", "", "Bisect-mode: walk the named port's local dep tree from leaves up, pausing interactively on the first failure")
	buildPackagesCmd.Flags().BoolVar(&buildPackagesSandbox, "sandbox", false, "Build inside an unprivileged bwrap sandbox using a normalized rootfs (no chroot/sudo)")
	buildPackagesCmd.Flags().StringVar(&buildPackagesSandboxRootfs, "sandbox-rootfs", "", "Rootfs artifact dir or normalized tree (default <work>/rootfs/<arch>)")
	buildPackagesCmd.Flags().StringVar(&buildPackagesSandboxWork, "sandbox-work", "", "Host work dir for sandbox build dirs (default: the Peacock work dir)")
	buildPackagesCmd.Flags().BoolVar(&buildPackagesSandboxNetwork, "sandbox-network", true, "Keep host networking inside the sandbox (needed for dependency downloads)")
	buildPackagesCmd.Flags().BoolVar(&buildPackagesHostBuild, "host-build", false, "Operator-only native bootstrap build against --seed-root (no sandbox, chroot, sudo, or package manager)")
	buildPackagesCmd.Flags().StringVar(&buildPackagesSeedRoot, "seed-root", "", "PeacockOS seed/sysroot tree for --host-build")
}
