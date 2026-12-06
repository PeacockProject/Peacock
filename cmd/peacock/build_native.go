package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"peacock/internal/builder"
	"peacock/internal/config"
	"peacock/internal/manifest"
	"peacock/internal/native"
	"peacock/internal/pipeline"
	"peacock/internal/ports"
	"peacock/internal/runner"

	"github.com/spf13/cobra"
)

var (
	buildNativeDevice     string
	buildNativeArch       string
	buildNativeFlavor     string
	buildNativeOut        string
	buildNativePortsRoot  string
	buildNativeRootfs     string
	buildNativeRootfsURL  string
	buildNativeRootfsSHA  string
	buildNativeBootstrap  string
	buildNativeRebuild    bool
	buildNativeKeepBuild  bool
	buildNativeKeepRecipe bool
	buildNativeRecipeOnly bool
	buildNativeLicense    string
	buildNativeDepends    []string
	buildNativeSignKey    string
	buildNativeJobs       int
)

var buildNativeCmd = &cobra.Command{
	Use:   "build-native <package|package.toml> ...",
	Short: "Build distro-native packages from peacock ports",
	Long: `Build packages for the target flavor's own package manager.

The port's package.toml + build.sh remain the source of truth. Peacock runs
the port's build phases inside a chroot made from the flavor's pinned rootfs
(the same tarball the device installer uses), then generates that distro's
recipe and runs its packager:

  arch            makepkg        -> .pkg.tar.zst
  alpine          abuild         -> .apk
  debian / kali   dpkg-deb       -> .deb
  opensuse/fedora rpmbuild       -> .rpm
  void            xbps-create    -> .xbps

Ports can place files with the flavor layout contract exported to build.sh:
FLAVOR_BINDIR, FLAVOR_LIBDIR, FLAVOR_SYSTEMD_UNITDIR, FLAVOR_INITDIR, and
friends. The resulting package is copied to
<work>/native-packages/<flavor>/<arch>/ by default.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		runner.SetContext(ctx)

		portsRoot, err := resolveNativePortsRoot(buildNativePortsRoot)
		if err != nil {
			return err
		}
		pipeline.SetPortsRoot(portsRoot)
		// The alias tables live in the same checkout; pinning this avoids a
		// stale <work>/peacock-ports clone when both exist.
		builder.FlavorAliasesRoot = portsRoot

		workDir := config.WorkDir()
		if workDir == "" {
			return fmt.Errorf("work directory not set; run 'peacock init' first")
		}

		flavor := strings.TrimSpace(buildNativeFlavor)
		if flavor == "" {
			flavor = config.Flavor()
		}
		if !native.IsValidFlavor(flavor) {
			return fmt.Errorf("invalid native flavor %q (valid: %v)", flavor, native.ValidFlavors)
		}

		arch := strings.TrimSpace(buildNativeArch)
		if arch == "" && strings.TrimSpace(buildNativeDevice) != "" {
			devPath := filepath.Join(portsRoot, "device", buildNativeDevice, "device.toml")
			dev, err := manifest.LoadDevice(devPath)
			if err != nil {
				return fmt.Errorf("failed loading device manifest %s: %w", devPath, err)
			}
			arch = dev.Device.Architecture
		}
		if arch == "" {
			arch = builder.HostArchString()
		}
		arch = native.NormalizeArch(arch)
		if arch == "" {
			return fmt.Errorf("could not resolve target architecture; pass --arch or --device")
		}

		logDir := filepath.Join(workDir, "logs")
		if err := os.MkdirAll(logDir, 0o755); err == nil {
			logPath := filepath.Join(logDir, fmt.Sprintf("build-native-%s.log", time.Now().Format("20060102-150405")))
			if f, err := os.Create(logPath); err == nil {
				defer f.Close()
				runner.SetLogWriter(f)
				fmt.Printf("Build log: %s\n", logPath)
			}
		}

		requested := append([]string{}, args...)
		if len(requested) == 0 {
			return fmt.Errorf("no packages specified")
		}

		outDir := strings.TrimSpace(buildNativeOut)
		if outDir == "" {
			outDir = filepath.Join(workDir, "native-packages", flavor, arch)
		}

		fmt.Printf("Native build: flavor=%s arch=%s out=%s\n", flavor, arch, outDir)
		built := 0
		for _, arg := range requested {
			manifestPath, err := resolveNativeManifestPath(portsRoot, arg)
			if err != nil {
				return err
			}
			pkg, err := manifest.LoadPackage(manifestPath)
			if err != nil {
				return fmt.Errorf("failed loading package %s: %w", arg, err)
			}
			if !pkg.SupportsFlavor(flavor) {
				fmt.Printf("Skipping %s: manifest does not list flavor %q\n", pkg.Package.Name, flavor)
				continue
			}
			// Catch constraint typos before the rootfs download and package
			// installs. The version check itself runs inside the root once
			// its repository metadata is current.
			if err := native.ValidateConstraints(pkg, flavor); err != nil {
				return fmt.Errorf("invalid constraints in %s: %w", arg, err)
			}
			if cons := pkg.ConstraintsFor(flavor); len(cons) > 0 {
				fmt.Printf("Constraints (%s): %s\n", flavor, native.FormatConstraints(cons))
			}

			fmt.Printf("Building %s %s for %s/%s...\n", pkg.Package.Name, pkg.Package.Version, flavor, arch)
			res, err := native.Build(ctx, pkg, native.Options{
				PortsRoot:  portsRoot,
				WorkDir:    workDir,
				Flavor:     flavor,
				Arch:       arch,
				OutDir:     outDir,
				License:    buildNativeLicense,
				Depends:    buildNativeDepends,
				SignKey:    buildNativeSignKey,
				Jobs:       buildNativeJobs,
				RecipeOnly: buildNativeRecipeOnly,
				KeepBuild:  buildNativeKeepBuild,
				KeepRecipe: buildNativeKeepRecipe,
				Rootfs: native.RootfsOptions{
					Rootfs:       buildNativeRootfs,
					RootfsURL:    buildNativeRootfsURL,
					RootfsSHA256: buildNativeRootfsSHA,
					Bootstrap:    buildNativeBootstrap,
					Rebuild:      buildNativeRebuild,
				},
			})
			if err != nil {
				return fmt.Errorf("failed building %s: %w", pkg.Package.Name, err)
			}
			built++
			if res.Artifact != "" {
				fmt.Printf("Built %s -> %s\n", pkg.Package.Name, res.Artifact)
			} else if res.RecipeDir != "" {
				fmt.Printf("Recipe for %s -> %s\n", pkg.Package.Name, res.RecipeDir)
			}
			if res.RecipeDir != "" && res.Artifact != "" {
				fmt.Printf("Recipe: %s\n", res.RecipeDir)
			}
			if res.BuildDir != "" {
				fmt.Printf("Build dir kept: %s\n", res.BuildDir)
			}
		}
		if built == 0 {
			return fmt.Errorf("nothing was built")
		}
		return nil
	},
}

// resolveNativePortsRoot prefers an explicit flag, then $PEACOCK_PORTS_DIR,
// then a sibling peacock-ports checkout (the dev layout), and only then the
// shared ports.Ensure() resolution. The sibling check keeps a stale
// <work>/peacock-ports clone from shadowing the maintainer's checkout.
func resolveNativePortsRoot(flag string) (string, error) {
	var candidates []string
	if v := strings.TrimSpace(flag); v != "" {
		candidates = append(candidates, v)
	}
	if v := strings.TrimSpace(os.Getenv("PEACOCK_PORTS_DIR")); v != "" {
		candidates = append(candidates, v)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(wd, "peacock-ports"),
			filepath.Join(wd, "..", "peacock-ports"),
		)
	}
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if info, err := os.Stat(filepath.Join(abs, "device")); err == nil && info.IsDir() {
			return abs, nil
		}
	}
	return ports.Ensure()
}

// resolveNativeManifestPath accepts a package name or a direct path to a
// package.toml.
func resolveNativeManifestPath(portsRoot, arg string) (string, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return "", fmt.Errorf("empty package argument")
	}
	if strings.ContainsRune(arg, filepath.Separator) || strings.HasSuffix(arg, ".toml") {
		abs, err := filepath.Abs(arg)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(abs); err != nil {
			return "", fmt.Errorf("package manifest %s: %w", abs, err)
		}
		return abs, nil
	}
	if p, ok := pipeline.LocalPackageManifestPath(arg); ok {
		return p, nil
	}
	return "", fmt.Errorf("local package not found: %s", arg)
}

func init() {
	rootCmd.AddCommand(buildNativeCmd)
	buildNativeCmd.Flags().StringVar(&buildNativeDevice, "device", "", "Device codename (resolves --arch from device.toml)")
	buildNativeCmd.Flags().StringVar(&buildNativeArch, "arch", "", "Target architecture (aarch64, armv7h, x86_64; default: host)")
	buildNativeCmd.Flags().StringVar(&buildNativeFlavor, "flavor", "", "Target distro flavor (default: config flavor)")
	buildNativeCmd.Flags().StringVar(&buildNativeOut, "out", "", "Output directory (default <work>/native-packages/<flavor>/<arch>)")
	buildNativeCmd.Flags().StringVar(&buildNativePortsRoot, "ports-root", "", "peacock-ports checkout (default: sibling checkout or $PEACOCK_PORTS_DIR)")
	buildNativeCmd.Flags().StringVar(&buildNativeRootfs, "rootfs", "", "Use an existing rootfs directory instead of creating one")
	buildNativeCmd.Flags().StringVar(&buildNativeRootfsURL, "rootfs-url", "", "Rootfs tarball URL (default: the flavor blueprint's [archive])")
	buildNativeCmd.Flags().StringVar(&buildNativeRootfsSHA, "rootfs-sha256", "", "Rootfs tarball sha256")
	buildNativeCmd.Flags().StringVar(&buildNativeBootstrap, "bootstrap", "auto", "Rootfs source: auto|blueprint|distro|rootfs")
	buildNativeCmd.Flags().BoolVar(&buildNativeRebuild, "rebuild-root", false, "Discard and recreate the native root")
	buildNativeCmd.Flags().BoolVar(&buildNativeKeepBuild, "keep-build", false, "Keep the chroot build directory")
	buildNativeCmd.Flags().BoolVar(&buildNativeKeepRecipe, "keep-recipe", false, "Copy the generated recipe next to the package")
	buildNativeCmd.Flags().BoolVar(&buildNativeRecipeOnly, "recipe-only", false, "Generate the recipe without running the packager")
	buildNativeCmd.Flags().StringVar(&buildNativeLicense, "license", "", "Package license (overrides [native].license)")
	buildNativeCmd.Flags().StringSliceVar(&buildNativeDepends, "depends", nil, "Runtime dependencies (overrides derived list)")
	buildNativeCmd.Flags().StringVar(&buildNativeSignKey, "sign-key", "", "Private signing key (Alpine: abuild key; <key>.pub required)")
	buildNativeCmd.Flags().IntVar(&buildNativeJobs, "jobs", 0, "Parallel build jobs (default: CPU count)")
}
