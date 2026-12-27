package prp

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"peacock/internal/builder"
	"peacock/internal/manifest"
	"peacock/internal/portdev"
	"strings"
	"testing"
)

func TestDevelopmentForward(t *testing.T) {
	work := t.TempDir()
	store, err := portdev.Open(work, "example-phone")
	if err != nil {
		t.Fatal(err)
	}
	b, err := builder.NewBuilder(filepath.Join(work, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	for name, deps := range map[string][]string{"device-example-phone": {"linux-example-phone"}, "linux-example-phone": {"remote"}} {
		p := new(manifest.Package)
		p.Package.Name = name
		p.Package.Version = "1"
		p.Package.Depends = deps
		p.ManifestDir = t.TempDir()
		path, err := b.PackageArtifact(t.TempDir(), p, "aarch64")
		if err != nil {
			t.Fatal(err)
		}
		if err = store.Publish(path, "aarch64", name); err != nil {
			t.Fatal(err)
		}
	}
	if err := CheckPortPackages(work, "example-phone", "aarch64", io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := CheckPortPackages(work, "example-phone", "x86_64", io.Discard); err == nil {
		t.Fatal("accepted wrong architecture")
	}
	key := newTestFeatherKey(t, "remote")
	dir, _ := buildTestRepo(t, key, []testPkgSpec{{name: "remote", version: "1", arch: "aarch64"}, {name: "linux-example-phone", version: "9", arch: "aarch64"}})
	f := &PackageFetcher{Key: key.pub, CacheDir: t.TempDir()}
	client := NewClient(ClientOptions{Packages: f})
	pub, err := os.ReadFile(store.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	dev := DeviceInfo{Codename: "example-phone", PortKey: string(pub)}
	req := PackagesRequest{RequestID: "pkg-1", Arch: "aarch64", RepoURL: "file://" + dir, Packages: []PackageRequestItem{{Name: "device-example-phone"}}}
	tr := &fakeTransport{exec: func(ctx context.Context, cmd string, in io.Reader, out, stderr io.Writer) error {
		files := map[string]string{}
		r := tar.NewReader(in)
		for {
			h, err := r.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			data, err := io.ReadAll(r)
			if err != nil {
				return err
			}
			files[h.Name] = string(data)
		}
		if order := strings.TrimSpace(files["order.txt"]); order != "remote-1.feather\nlinux-example-phone.feather\ndevice-example-phone.feather" {
			return fmt.Errorf("wrong upload order: %s", order)
		}
		for _, name := range strings.Fields(files["order.txt"]) {
			if files[name+".sig"] == "" {
				return fmt.Errorf("missing signature for %s", name)
			}
		}
		fmt.Fprintln(out, "/tmp/prpd/pkgs/pkg-1")
		return nil
	}}
	send := func() error { _, err := f.ForwardRequest(t.Context(), tr, req, nil); return err }
	if err = send(); err == nil {
		t.Fatal("local overlay active without opt-in")
	}
	if err = client.EnablePort(work, DeviceInfo{Codename: dev.Codename, PortKey: "wrong"}); err == nil {
		t.Fatal("accepted wrong recovery key")
	}
	if err = client.EnablePort(work, dev); err != nil {
		t.Fatal(err)
	}
	if err = send(); err != nil {
		t.Fatal(err)
	}
	if err = send(); err == nil {
		t.Fatal("reused one-shot permission")
	}
	if err = client.EnablePort(work, dev); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(store.Root, "shared/aarch64/linux-example-phone.feather"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = send(); err == nil || !strings.Contains(err.Error(), "verify linux") {
		t.Fatalf("tampered package: %v", err)
	}
}
