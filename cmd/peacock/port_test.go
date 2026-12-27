package main

import (
	"os"
	"path/filepath"
	"peacock/internal/builder"
	"peacock/internal/manifest"
	"peacock/internal/pipeline"
	"strings"
	"testing"
)

func TestPortDraft(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "peacock-ports")
	for path, contents := range map[string]string{
		"peacock-ports/device/demo-old/device.toml": `[device]
name="Reference"
soc="sm1234"
architecture="aarch64"`,
		"peacock-ports/device/linux-demo-old/package.toml":     header("linux-demo-old") + "[build]\nprp_kernel_config='config-prp'\n",
		"peacock-ports/device/prp-demo-old/package.toml":       header("prp-demo-old") + "[build]\ntype='raw'\nbuild_dep_packages=['linux-demo-old-prp']\n",
		"peacock-ports/device/prp-demo-old/build.sh":           "make TARGET=demo-old",
		"peacock-ports/device/minkernel-demo-old/package.toml": header("minkernel-demo-old") + "[build]\ntype='bootloader'\n",
		"peacock-ports/device/minkernel-demo-old/build.sh":     "make DEVICE=old",
		"MinKernel/devices/old/profile.mk":                     "SOC_FAMILY := sm1234\n",
		"MinKernel/devices/layouts/old.env":                    "DEVICE_BASE=0\n",
		"PRP/configs/demo-old.env":                             "TARGET_NAME=\"demo-old\"\nKERNEL_PACKAGE=\"linux-demo-old-prp\"\n",
	} {
		file := filepath.Join(parent, path)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := scaffold(root, "../bad", "demo-old"); err == nil {
		t.Fatal("accepted traversal")
	}
	if err := scaffold(root, "demo-new", "demo-old"); err != nil {
		t.Fatal(err)
	}
	if err := scaffold(root, "demo-new", "demo-old"); err == nil {
		t.Fatal("overwrote draft")
	}
	if err := checkPort(root, "demo-new"); err == nil || !strings.Contains(err.Error(), "config-prp") {
		t.Fatalf("draft unexpectedly ready: %v", err)
	}
	old := pipeline.PortsRoot()
	defer pipeline.SetPortsRoot(old)
	pipeline.SetPortsRoot(root)
	for _, prefix := range []string{"device-", "linux-", "prp-", "minkernel-"} {
		name := prefix + "demo-new"
		path, ok := pipeline.LocalPackageManifestPath(name)
		if !ok {
			t.Fatal(name)
		}
		pkg, err := manifest.LoadPackage(path)
		if err != nil || pkg.Package.Name != name {
			t.Fatalf("bad manifest %s: %v", name, err)
		}
	}
	for path, contents := range map[string]string{
		"peacock-ports/device/linux-demo-new/config":     "CONFIG_FOO=y",
		"peacock-ports/device/linux-demo-new/config-prp": "CONFIG_BAR=y",
		"peacock-ports/device/linux-demo-new/build.sh":   "kernel_dtb=qcom/demo-new",
		"MinKernel/devices/layouts/demo-new.env":         "DEVICE_BASE=0",
		"PRP/configs/demo-new.env":                       "TARGET_NAME=\"demo-new\"\nKERNEL_PACKAGE=\"linux-demo-new-prp\"",
	} {
		if err := os.WriteFile(filepath.Join(parent, path), []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(root, "device/demo-new/device.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte(strings.ReplaceAll(string(data), "PORT_TODO", "boot")), 0644); err != nil {
		t.Fatal(err)
	}
	if err := checkPort(root, "demo-new"); err != nil {
		t.Fatal(err)
	}
}

func TestCompletedKernelCache(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "device/linux-demo")
	for _, path := range []string{"device/linux-demo/config", "lib/build/kernel.sh", "toolchains.toml"} {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("original"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	pkg := new(manifest.Package)
	pkg.ManifestDir = dir
	pkg.Package.Name = "linux-demo"
	pkg.Package.Version = "1"
	pkg.Build.Source = "snapshot"
	pkg.Build.Checksum = "v1"
	pkg.Build.PRPKernelConfig = "config-prp"
	b, err := builder.NewBuilder(filepath.Join(root, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	load := func() *kernelCache {
		c, err := kernelInputs(root, b, pkg, "aarch64")
		if err != nil || c == nil {
			t.Fatalf("kernel inputs: %v", err)
		}
		return c
	}
	c := load()
	if c.valid() || len(c.outputs) != 2 {
		t.Fatal("expected a cold two-output cache")
	}
	for _, path := range c.outputs {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("image"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.record(); err != nil {
		t.Fatal(err)
	}
	if !load().valid() {
		t.Fatal("missed completed kernel")
	}
	pkg.Build.Checksum = "v2"
	if load().valid() {
		t.Fatal("reused after checkout edit")
	}
	pkg.Build.Checksum = "v1"
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte("updated"), 0644); err != nil {
		t.Fatal(err)
	}
	if load().valid() {
		t.Fatal("reused after config edit")
	}
	if err := os.WriteFile(c.outputs[1], []byte("other"), 0644); err != nil {
		t.Fatal(err)
	}
	if c.valid() {
		t.Fatal("accepted modified PRP kernel")
	}
}
