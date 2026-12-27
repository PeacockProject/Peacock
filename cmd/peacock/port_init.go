package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"
	"peacock/internal/manifest"
	"peacock/internal/portdev"
	"peacock/internal/ports"
)

var portFrom string
var portInit = &cobra.Command{
	Use: "init <vendor-codename> --from <same-soc-port>", Short: "Create a draft in sibling peacock-ports, MinKernel and PRP checkouts", Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := ports.Ensure()
		if err != nil {
			return err
		}
		if err := scaffold(root, args[0], portFrom); err != nil {
			return err
		}
		fmt.Printf("Created %s from %s. Review the board settings, replace PORT_TODO values and run peacock port check %s.\n", args[0], portFrom, args[0])
		return nil
	},
}
var portCheck = &cobra.Command{
	Use: "check <vendor-codename>", Short: "Check local device, kernel, MinKernel and PRP inputs", Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, ok := ports.Resolve()
		if !ok {
			return fmt.Errorf("set PEACOCK_PORTS_DIR to a local checkout")
		}
		return checkPort(root, args[0])
	},
}

func boardName(root, id string) string {
	data, _ := os.ReadFile(filepath.Join(root, "device", "minkernel-"+id, "build.sh"))
	m := regexp.MustCompile(`\bDEVICE=([a-z0-9_.+-]+)`).FindSubmatch(data)
	if len(m) == 2 && portdev.Valid(string(m[1])) {
		return string(m[1])
	}
	return id
}

func scaffold(root, id, from string) error {
	if !portdev.Valid(id) || !strings.Contains(id, "-") || !portdev.Valid(from) {
		return fmt.Errorf("expected vendor-codename and a valid reference")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return err
	}
	device := filepath.Join(root, "device")
	reference, err := manifest.LoadDevice(filepath.Join(device, from, "device.toml"))
	if err != nil {
		return err
	}
	soc := reference.Device.SoC
	if reference.Device.Architecture != "aarch64" || !portdev.Valid(soc) {
		return fmt.Errorf("expected an aarch64 MinKernel reference with a SoC")
	}
	parent := filepath.Dir(root)
	board := boardName(root, from)
	rename := strings.NewReplacer(from, id, board, id, strings.ToUpper(board), strings.ToUpper(strings.ReplaceAll(id, "-", "_")))
	files := map[string]string{}
	for _, prefix := range []string{"", "linux-", "prp-", "minkernel-"} {
		dst := filepath.Join(device, prefix+id)
		if _, err := os.Lstat(dst); !os.IsNotExist(err) {
			return fmt.Errorf("refusing to overwrite %s", dst)
		}
	}
	for _, prefix := range []string{"minkernel-", "prp-"} {
		dir := filepath.Join(device, prefix+from)
		pkg, err := manifest.LoadPackage(filepath.Join(dir, "package.toml"))
		if err != nil {
			return err
		}
		script, err := os.ReadFile(filepath.Join(dir, "build.sh"))
		if err != nil {
			return err
		}
		dst := filepath.Join(device, prefix+id)
		// Preserve the integration recipe, never copy flash hooks or pinned
		// archives that predate this board.
		files[filepath.Join(dst, "build.sh")] = rename.Replace(string(script))
		build := map[string]any{"type": pkg.Build.Type, "target_arch": "aarch64", "use_qemu": false, "build_deps": pkg.Build.BuildDeps, "capabilities": pkg.Build.Capabilities, "build_dep_packages": pkg.Build.BuildDepPackages}
		data, err := toml.Marshal(build)
		if err != nil {
			return err
		}
		files[filepath.Join(dst, "package.toml")] = header(prefix+id) + "\n[build]\n" + rename.Replace(string(data))
	}
	mk := filepath.Join(parent, "MinKernel", "devices")
	prp := filepath.Join(parent, "PRP", "configs")
	for _, pair := range [][2]string{
		{filepath.Join(mk, board, "profile.mk"), filepath.Join(mk, id, "profile.mk")},
		{filepath.Join(mk, "layouts", board+".env"), filepath.Join(mk, "layouts", id+".env")},
		{filepath.Join(prp, from+".env"), filepath.Join(prp, id+".env")},
	} {
		src, err := os.ReadFile(pair[0])
		if err != nil {
			return err
		}
		text := rename.Replace(string(src))
		// Require deliberate review before using the reference board's layout.
		if filepath.Ext(pair[1]) == ".env" {
			text = ": \"${PORT_TODO:?Review " + filepath.Base(pair[1]) + " and remove this line}\"\n" + text
		}
		files[pair[1]] = text
	}
	dst := filepath.Join(device, id)
	files[filepath.Join(dst, "device.toml")] = fmt.Sprintf(`[device]
name = %q
architecture = "aarch64"
soc = %q
status = "experimental"
codenames = [%q]
flash_method = "fastboot-bootimg"

[boot]
generate_bootimg = false

[flash]
boot_partition = "PORT_TODO"
require_product = "MinKernel"
partitions = ["recovery"]
`, id, soc, id)
	files[filepath.Join(dst, "package.toml")] = fmt.Sprintf(`[package]
name = "device-%[1]s"
version = "0.1.0"
depends = ["linux-%[1]s", "minkernel-%[1]s"]

[install]
layout = "system"

[build]
type = "raw"
target_arch = "aarch64"
use_qemu = false
dependencies = ["linux-%[1]s"]
`, id)
	files[filepath.Join(dst, "build.sh")] = "package() { mkdir -p \"$pkgdir\"; }\n"
	linux := filepath.Join(device, "linux-"+id)
	ref, err := manifest.LoadPackage(filepath.Join(device, "linux-"+from, "package.toml"))
	if err != nil {
		return err
	}
	files[filepath.Join(linux, "package.toml")] = header("linux-"+id) + fmt.Sprintf(`
[build]
type = "kernel"
source = %q
checksum = %q
target_arch = "aarch64"
use_qemu = false
capabilities = ["c-toolchain"]
build_deps = ["gcc","make","bc","bison","flex","dtc","kmod","cpio","python","perl","openssl","gawk","diffutils","lz4","gzip"]
kernel_config = "config"
`, ref.Build.Source, ref.Build.Checksum)
	files[filepath.Join(linux, "build.sh")] = "kernel_dtb=PORT_TODO\n"
	if ref.Build.PRPKernelConfig != "" {
		files[filepath.Join(linux, "package.toml")] += "prp_kernel_config = \"config-prp\"\n"
		files[filepath.Join(linux, "build.sh")] += "prp_append_dtb=yes\n"
	} else {
		files[filepath.Join(linux, "build.sh")] += "kernel_compress=gzip\n"
	}
	for path := range files {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return fmt.Errorf("refusing to overwrite %s", path)
		}
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		_, err = f.WriteString(body)
		ce := f.Close()
		if err != nil {
			return err
		}
		if ce != nil {
			return ce
		}
	}
	return nil
}
func header(name string) string {
	return fmt.Sprintf("[package]\nname = %q\nversion = \"0.1.0\"\n\n[install]\nlayout = \"system\"\n", name)
}

func checkPort(root, id string) error {
	if !portdev.Valid(id) {
		return fmt.Errorf("invalid device %q", id)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return err
	}
	device := filepath.Join(root, "device")
	var problems []error
	check := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			problems = append(problems, err)
		} else if len(data) == 0 || strings.Contains(string(data), "PORT_TODO") {
			problems = append(problems, fmt.Errorf("unfinished %s", path))
		}
		return string(data)
	}
	path := filepath.Join(device, id, "device.toml")
	check(path)
	dev, err := manifest.LoadDevice(path)
	if err != nil {
		return err
	}
	if dev.Device.SoC == "" || dev.Device.Architecture == "" || dev.Device.Name == "" {
		problems = append(problems, errors.New("missing device identity, architecture or SoC"))
	}
	kernel := "linux-" + id
	for _, prefix := range []string{"", "linux-", "minkernel-", "prp-"} {
		dir := filepath.Join(device, prefix+id)
		pkg, err := manifest.LoadPackage(filepath.Join(dir, "package.toml"))
		if err != nil {
			problems = append(problems, err)
			continue
		}
		name := prefix + id
		if prefix == "" {
			name = "device-" + id
			if !slices.Contains(pkg.Package.Depends, kernel) {
				problems = append(problems, fmt.Errorf("%s needs runtime dependency %s", name, kernel))
			}
		}
		if pkg.Package.Name != name || pkg.Package.Version == "" {
			problems = append(problems, fmt.Errorf("expected package %s with a version", name))
		}
		if a := pkg.Build.TargetArch; a != "" && a != dev.Device.Architecture {
			problems = append(problems, fmt.Errorf("%s targets %s, expected %s", name, a, dev.Device.Architecture))
		}
		if prefix == "minkernel-" && pkg.Build.Type != "bootloader" {
			problems = append(problems, fmt.Errorf("%s needs build type bootloader", name))
		}
		if pkg.Build.Script == "" {
			check(filepath.Join(dir, "build.sh"))
		}
		if prefix == "linux-" {
			for _, cfg := range []string{pkg.Build.KernelConfig, pkg.Build.PRPKernelConfig} {
				if cfg != "" {
					check(filepath.Join(dir, cfg))
				}
			}
			if pkg.Build.PRPKernelConfig != "" {
				kernel += "-prp"
			}
		}
		if prefix == "prp-" && !slices.Contains(pkg.Build.BuildDepPackages, kernel) {
			problems = append(problems, fmt.Errorf("%s needs build_dep_packages entry %s", name, kernel))
		}
	}
	mk := filepath.Join(filepath.Dir(root), "MinKernel", "devices")
	board := boardName(root, id)
	profile := check(filepath.Join(mk, board, "profile.mk"))
	if !regexp.MustCompile(`(?m)^SOC_FAMILY\s*:?=\s*` + regexp.QuoteMeta(dev.Device.SoC) + `\s*$`).MatchString(profile) {
		problems = append(problems, fmt.Errorf("MinKernel profile should select %s", dev.Device.SoC))
	}
	layout := check(filepath.Join(mk, "layouts", board+".env"))
	for _, match := range regexp.MustCompile(`(?m)^DEVICE_(?:APPEND_DTB|DTB_SOURCE|DTB)\s*:?=\s*"?([a-zA-Z0-9_.+/-]+)`).FindAllStringSubmatch(profile+"\n"+layout, -1) {
		if strings.HasPrefix(match[1], "devices/") && filepath.IsLocal(match[1]) {
			check(filepath.Join(filepath.Dir(mk), match[1]))
		}
	}
	cfg := check(filepath.Join(filepath.Dir(root), "PRP", "configs", id+".env"))
	if strings.Contains(cfg, "KERNEL_PACKAGE=") && !strings.Contains(cfg, `KERNEL_PACKAGE="`+kernel+`"`) {
		problems = append(problems, fmt.Errorf("PRP KERNEL_PACKAGE should be %s", kernel))
	}
	if !strings.Contains(cfg, `TARGET_NAME="`+id+`"`) {
		problems = append(problems, fmt.Errorf("check PRP TARGET_NAME for %s", id))
	}
	if len(problems) > 0 {
		return errors.Join(problems...)
	}
	fmt.Printf("%s (%s) local manifests and board inputs checked. Hardware and flash layout remain unverified.\n", id, dev.Device.SoC)
	return nil
}
