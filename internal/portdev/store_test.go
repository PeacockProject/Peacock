package portdev

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"peacock/internal/builder"
	"peacock/internal/catalog"
	"peacock/internal/manifest"
)

func TestSignedPortPackage(t *testing.T) {
	work := t.TempDir()
	s, err := Open(work, "demo-phone")
	if err != nil {
		t.Fatal(err)
	}
	b, err := builder.NewBuilder(filepath.Join(work, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	pkg := new(manifest.Package)
	pkg.Package.Name = "device-demo-phone"
	pkg.Package.Version = "1.0"
	pkg.ManifestDir = t.TempDir()
	stage := t.TempDir()
	if err = os.WriteFile(filepath.Join(stage, "example"), []byte("sample"), 0644); err != nil {
		t.Fatal(err)
	}
	path, err := b.PackageArtifact(stage, pkg, "aarch64")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Publish(path, "aarch64", pkg.Package.Name); err != nil {
		t.Fatal(err)
	}
	signed := filepath.Join(s.Root, "shared/aarch64/device-demo-phone.feather")
	reopened, err := Open(work, "demo-phone")
	if err != nil {
		t.Fatal(err)
	}
	key, err := catalog.LoadPublicKey(reopened.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	if err = key.VerifyFile(signed, signed+".sig"); err != nil {
		t.Fatal(err)
	}
	if ftr := os.Getenv("PEACOCK_TEST_FTR"); ftr != "" {
		run := func(args ...string) {
			cmd := exec.Command(ftr, args...)
			cmd.Env = append(os.Environ(), "FTR_PUBKEY=", "FTR_DB_ROOT="+work+"/db", "FTR_KEYRING="+work+"/keys", "FTR_CONFIG="+work+"/feather.conf")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s %v", out, err)
			}
		}
		run("key", "add", s.PublicKey())
		run("install", "--arch", "aarch64", "--root", work+"/target", signed)
		if _, err = os.Stat(work + "/target/example"); err != nil {
			t.Fatal(err)
		}
	}
}
