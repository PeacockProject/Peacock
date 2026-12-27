package prp

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"peacock/internal/catalog"
	"peacock/internal/portdev"
)

type developmentSet struct {
	device, root string
	key          *catalog.PublicKey
}

// Enable a single development recovery on the current SSH session. The
// recovery must have been built with this workstation's port key.
func (c *Client) EnablePort(work string, dev DeviceInfo) error {
	f := c.opts.Packages
	if f == nil {
		return fmt.Errorf("package forwarding unavailable")
	}
	if !portdev.Valid(dev.Codename) || dev.PortKey == "" {
		return fmt.Errorf("recovery has no development key")
	}
	root := portdev.Root(work, dev.Codename)
	data, err := os.ReadFile(filepath.Join(root, "port.pub"))
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(data)) != strings.TrimSpace(dev.PortKey) {
		return fmt.Errorf("PRP key does not match local port %s", dev.Codename)
	}
	pk, err := catalog.ParsePublicKey(string(data))
	if err != nil {
		return err
	}
	f.development.Store(&developmentSet{dev.Codename, root, pk})
	return nil
}

func (d *developmentSet) overlay(idx *featherIndex, req PackagesRequest) error {
	if !portdev.Valid(req.Arch) {
		return fmt.Errorf("invalid PRP architecture %q", req.Arch)
	}
	target := "device-" + d.device
	matched := false
	for _, p := range req.Packages {
		if strings.HasPrefix(p.Name, "device-") && p.Name != target {
			return fmt.Errorf("unexpected device package %q", p.Name)
		}
		if p.Name == target {
			matched = true
		}
	}
	if !matched {
		return fmt.Errorf("expected %s in PRP package request", target)
	}
	dir := filepath.Join(d.root, "shared", req.Arch)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	local := map[string]bool{}
	var merged []featherPackage
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".feather")
		if !ok {
			continue
		}
		if !portdev.Valid(name) || !e.Type().IsRegular() {
			return fmt.Errorf("invalid development package %s", e.Name())
		}
		path := filepath.Join(dir, e.Name())
		if err := d.key.VerifyFile(path, path+".sig"); err != nil {
			return fmt.Errorf("verify %s: %w", name, err)
		}
		pkg, err := readLocalManifest(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		if pkg.Name != name || pkg.Version == "" {
			return fmt.Errorf("unexpected package identity in %s", path)
		}
		pkg.Arch = req.Arch
		pkg.Archive = e.Name()
		pkg.localPath = path
		local[name] = true
		merged = append(merged, pkg)
	}
	if !local[target] {
		return fmt.Errorf("build %s for %s with peacock port build first", target, req.Arch)
	}
	for _, p := range idx.Packages {
		if !local[p.Name] {
			merged = append(merged, p)
		}
	}
	idx.Packages = merged
	return nil
}

func readLocalManifest(path string) (featherPackage, error) {
	var meta struct {
		Package  featherPackage    `toml:"package"`
		Provides map[string]string `toml:"provides"`
	}
	f, err := os.Open(path)
	if err != nil {
		return meta.Package, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return meta.Package, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	hdr, err := tr.Next()
	if err != nil {
		return meta.Package, err
	}
	if hdr.Name != "manifest.toml" || hdr.Size > 1<<20 {
		return meta.Package, fmt.Errorf("expected manifest.toml as first entry")
	}
	if err = toml.NewDecoder(io.LimitReader(tr, 1<<20)).Decode(&meta); err != nil {
		return meta.Package, err
	}
	for name := range meta.Provides {
		meta.Package.Provides = append(meta.Package.Provides, name)
	}
	return meta.Package, nil
}

// CheckPortPackages runs the same archive checks as a desktop upload without
// consulting the mirror or opening a connection to a phone.
func CheckPortPackages(work, device, arch string, out io.Writer) error {
	if !portdev.Valid(device) {
		return fmt.Errorf("invalid port name %q", device)
	}
	root := portdev.Root(work, device)
	key, err := catalog.LoadPublicKey(filepath.Join(root, "port.pub"))
	if err != nil {
		return err
	}
	set := developmentSet{device, root, key}
	var idx featherIndex
	target := "device-" + device
	req := PackagesRequest{Arch: arch, Packages: []PackageRequestItem{{Name: target}}}
	if err = set.overlay(&idx, req); err != nil {
		return err
	}
	haveKernel, needsKernel := false, false
	for _, p := range idx.Packages {
		fmt.Fprintf(out, "Verified %s %s (%s)\n", p.Name, p.Version, p.Arch)
		if p.Name == "linux-"+device {
			haveKernel = true
		}
		if p.Name == target {
			for _, dep := range p.Depends {
				if bareDepName(dep) == "linux-"+device {
					needsKernel = true
				}
			}
		}
	}
	if !needsKernel {
		return fmt.Errorf("%s does not depend on linux-%s", target, device)
	}
	if !haveKernel {
		return fmt.Errorf("missing local linux-%s package", device)
	}
	return nil
}
