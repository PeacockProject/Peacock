package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"peacock/internal/builder"
	"peacock/internal/manifest"
)

// Kbuild tracks individual objects. This additional check avoids switching a
// completed tree from the recovery config back to the OS config and back again.
// The stamp is outside the sandbox and also covers both output archives.
type kernelCache struct {
	inputs  string
	stamp   string
	outputs []string
}

func kernelInputs(root string, b *builder.Builder, pkg *manifest.Package, arch string) (*kernelCache, error) {
	source, checksum := pkg.SourceFor(arch)
	if source == "" || checksum == "" || len(pkg.Build.BuildDepPackages) > 0 || len(pkg.Build.BuildDepSysroot) > 0 {
		return nil, nil
	}
	h := sha256.New()
	fmt.Fprintf(h, "port-kernel-v1\n%q %q %q %q %t %q %q\n", source, checksum, arch, buildPackagesCrossCompile, buildPackagesSandbox, buildPackagesSandboxRootfs, os.Getenv("PEACOCK_JOBS"))
	for _, dir := range []string{pkg.ManifestDir, filepath.Join(root, "lib", "build"), filepath.Join(root, "toolchains.toml")} {
		if err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%q %x\n", path, sha256.Sum256(data))
			return nil
		}); err != nil {
			return nil, err
		}
	}
	name := pkg.Package.Name
	output := func(name string) string {
		return filepath.Join(b.PackagesDir(), arch, fmt.Sprintf("%s-%s-%s.feather", name, pkg.FullVersionFor(arch), arch))
	}
	cache := &kernelCache{inputs: fmt.Sprintf("%x", h.Sum(nil)), stamp: filepath.Join(b.CacheDir, name+"-"+arch+".built"), outputs: []string{output(name)}}
	if pkg.Build.PRPKernelConfig != "" {
		cache.outputs = append(cache.outputs, output(name+"-prp"))
	}
	return cache, nil
}

func (c *kernelCache) fingerprint() (string, error) {
	h := sha256.New()
	io.WriteString(h, c.inputs)
	for _, path := range c.outputs {
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return "", err
		}
		fmt.Fprintf(h, "%d\n", info.Size())
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x\n", h.Sum(nil)), nil
}
func (c *kernelCache) valid() bool {
	stamp, err := os.ReadFile(c.stamp)
	if err != nil {
		return false
	}
	got, err := c.fingerprint()
	return err == nil && string(stamp) == got
}
func (c *kernelCache) record() error {
	stamp, err := c.fingerprint()
	if err != nil {
		return err
	}
	return os.WriteFile(c.stamp, []byte(stamp), 0600)
}
