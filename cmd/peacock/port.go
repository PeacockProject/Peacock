package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"peacock/internal/config"
	"peacock/internal/manifest"
	"peacock/internal/portdev"
	"peacock/internal/ports"
	"peacock/internal/prp"
)

var portSource string
var portClean bool
var portCmd = &cobra.Command{Use: "port", Short: "Develop a MinKernel device port"}
var portBuild = &cobra.Command{
	Use: "build <package> [package...]", Short: "Rebuild named packages and sign them for a development recovery",
	Example: "  peacock port build linux-xiaomi-daisy device-xiaomi-daisy\n  peacock port build prp-xiaomi-daisy --source ./PRP",
	Args:    cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := ports.Ensure()
		if err != nil {
			return err
		}
		for _, name := range args {
			if !portdev.Valid(name) || strings.HasPrefix(name, "lk2nd-") {
				return fmt.Errorf("invalid port package %q", name)
			}
			for _, prefix := range []string{"device-", "linux-", "firmware-", "prp-", "minkernel-"} {
				id, ok := strings.CutPrefix(name, prefix)
				if !ok {
					continue
				}
				if _, err := os.Stat(filepath.Join(root, "device", id, "device.toml")); err != nil {
					continue
				}
				if buildPackagesDevice != "" && buildPackagesDevice != id {
					return fmt.Errorf("package %s belongs to %s", name, id)
				}
				buildPackagesDevice = id
			}
		}
		if !portdev.Valid(buildPackagesDevice) {
			return fmt.Errorf("use an explicit device package name or --device <vendor-codename>")
		}
		if portSource != "" && len(args) != 1 {
			return fmt.Errorf("--source requires one package")
		}
		if _, err := os.Stat(filepath.Join(root, "device", "minkernel-"+buildPackagesDevice, "package.toml")); err != nil {
			return fmt.Errorf("port requires minkernel-%s: %w", buildPackagesDevice, err)
		}
		return runPackageBuild(args, true)
	},
}

func init() {
	rootCmd.AddCommand(portCmd)
	portCmd.AddCommand(portBuild, portInit, portCheck, portTest, portLogs)
	f := portBuild.Flags()
	f.StringVar(&buildPackagesDevice, "device", "", "Target port for packages with no device suffix")
	f.BoolVar(&buildPackagesRebuild, "rebuild", false, "Run the recipes even when unchanged, keeping Kbuild objects")
	f.BoolVar(&portClean, "clean", false, "Reset the retained Kbuild tree")
	f.StringVar(&portSource, "source", "", "Use a local source checkout for one package")
	f.BoolVar(&buildPackagesWithDeps, "with-deps", false, "Include local runtime dependencies")
	f.BoolVar(&buildPackagesSandbox, "sandbox", false, "Build in the unprivileged sandbox")
	f.StringVar(&buildPackagesSandboxRootfs, "sandbox-rootfs", "", "Sandbox rootfs path")
	f.StringVar(&buildPackagesCrossCompile, "cross-compile", "", "Override compiler prefix")
	portInit.Flags().StringVar(&portFrom, "from", "", "Existing MinKernel port on the same SoC")
	portInit.MarkFlagRequired("from")
}

// Snapshot the checkout so prepare and patch scripts never mutate it.
func useCheckout(pkg *manifest.Package, dir, work string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return fmt.Errorf("invalid source directory %s", dir)
	}
	work, err = filepath.Abs(work)
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(abs, work); err != nil || rel == "." || !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("source directory must not contain the work directory")
	}
	archive := filepath.Join(work, pkg.Package.Name+".tar")
	cmd := exec.Command("tar", "--exclude=.git", "--exclude=./out", "--hard-dereference", "-cf", archive, "-C", abs, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("snapshot %s: %w: %s", dir, err, out)
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return err
	}
	pkg.Build.Sources = nil
	pkg.Build.Source = "file://" + archive
	pkg.Build.Checksum = fmt.Sprintf("%x", h.Sum(nil))
	return nil
}

var portLogs = &cobra.Command{
	Use: "logs <vendor-codename>", Short: "Show the latest package build log for this port", Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if config.WorkDir() == "" || !portdev.Valid(args[0]) {
			return fmt.Errorf("set up a work directory and specify a valid port")
		}
		logs, err := filepath.Glob(filepath.Join(portdev.Root(config.WorkDir(), args[0]), "work", "logs", "build-packages-*.log"))
		if err != nil {
			return err
		}
		if len(logs) == 0 {
			return fmt.Errorf("no build logs for %s", args[0])
		}
		f, err := os.Open(logs[len(logs)-1])
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(cmd.OutOrStdout(), f)
		return err
	},
}

var portTest = &cobra.Command{
	Use: "test <vendor-codename>", Short: "Verify local package signatures and device/kernel metadata without a phone", Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, ok := ports.Resolve()
		if !ok || !portdev.Valid(args[0]) || config.WorkDir() == "" {
			return fmt.Errorf("select a local port and configured work directory")
		}
		device, err := manifest.LoadDevice(filepath.Join(root, "device", args[0], "device.toml"))
		if err != nil {
			return err
		}
		return prp.CheckPortPackages(config.WorkDir(), args[0], device.Device.Architecture, cmd.OutOrStdout())
	},
}
