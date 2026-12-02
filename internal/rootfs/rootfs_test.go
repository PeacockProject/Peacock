package rootfs

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureTree(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	for _, d := range []string{"etc", "usr/bin", "var/lib/feather/sync", "var/cache/feather", "var/log", "proc", "tmp"} {
		if err := os.MkdirAll(filepath.Join(src, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "etc/os-release"), []byte("NAME=fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "usr/bin/tool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/usr/bin/tool", filepath.Join(src, "usr/bin/alias")); err != nil {
		t.Fatal(err)
	}
	return src
}

// buildFixtureTree is a minimal but valid PeacockOS build rootfs tree:
// a native feather DB, ftr, and its runtime repo config.
func buildFixtureTree(t *testing.T) string {
	t.Helper()
	src := fixtureTree(t)
	for _, d := range []string{"etc/feather", "var/lib/feather/local/feather-0.2.2-3"} {
		if err := os.MkdirAll(filepath.Join(src, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"usr/bin/ftr": "#!/bin/sh\n",
		"var/lib/feather/local/feather-0.2.2-3/manifest.toml": "[package]\nname = \"feather\"\nversion = \"0.2.2-3\"\n",
		"etc/feather/feather.conf":                            "[[repos]]\nname = \"peacock\"\n",
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(src, rel), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return src
}

// newBuildArtifact prepares a build rootfs artifact with the manifest
// fields a normal build requires. Callers may mutate + Save the manifest
// or alter the tree before verifying.
func newBuildArtifact(t *testing.T) (string, *Manifest) {
	t.Helper()
	src := buildFixtureTree(t)
	art := filepath.Join(t.TempDir(), "artifact")
	m, err := Prepare(src, art, "x86_64", "20261201", []string{"feather-0.2.2-3", "gcc-15.2.0-1"})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	m.Rootfs.Name = "peacock-build"
	m.Rootfs.PackageSet = []string{"feather"}
	m.Rootfs.PackageDB = DefaultPackageDB
	m.Rootfs.Repo = "https://example.test/peacock/x86_64"
	m.Rootfs.Provenance = &Provenance{
		BuildRootfs: "build-rootfs-digest",
		Toolchain:   []string{"gcc-15.2.0-1", "binutils-2.44-1", "glibc-2.42-1"},
		BuiltAt:     "2026-12-01T00:00:00Z",
	}
	if err := m.Save(art); err != nil {
		t.Fatalf("Save: %v", err)
	}
	return art, m
}

func TestPrepareVerifySign(t *testing.T) {
	src := fixtureTree(t)
	art := filepath.Join(t.TempDir(), "artifact")

	m, err := Prepare(src, art, "x86_64", "v1", []string{"feather"})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if m.Rootfs.SHA256 == "" || len(m.Rootfs.SHA256) != 64 {
		t.Fatalf("bad digest %q", m.Rootfs.SHA256)
	}
	if m.Rootfs.Format != FormatDirectory {
		t.Fatalf("format = %q", m.Rootfs.Format)
	}
	if _, err := Verify(art, true); err != nil {
		t.Fatalf("Verify(full): %v", err)
	}

	keys := t.TempDir()
	priv, _, err := Keygen(keys)
	if err != nil {
		t.Fatalf("Keygen: %v", err)
	}
	if err := Sign(art, priv); err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if err := VerifySignature(art, ""); err != nil {
		t.Fatalf("VerifySignature: %v", err)
	}

	// Content tampering is caught by the full digest.
	if err := os.WriteFile(filepath.Join(TreePath(art), "etc/os-release"), []byte("NAME=tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(art, true); err == nil {
		t.Fatal("Verify accepted a tampered tree")
	}

	// Manifest tampering is caught by the signature.
	mp := ManifestPath(art)
	data, err := os.ReadFile(mp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mp, append(data, []byte("\n# tampered\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifySignature(art, ""); err == nil {
		t.Fatal("VerifySignature accepted a tampered manifest")
	}
}

func TestPrepareRejectsOverlap(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "source")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		dir  string
	}{
		{"same directory", src},
		{"destination inside source", filepath.Join(src, "artifact")},
		{"source inside destination", root},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Prepare(src, tc.dir, "x86_64", "v1", nil); err == nil {
				t.Fatal("Prepare accepted overlapping source and destination")
			} else if !strings.Contains(err.Error(), "overlap") {
				t.Fatalf("Prepare error = %q, want overlap", err)
			}
		})
	}
}

func TestVerifyForBuild(t *testing.T) {
	art, _ := newBuildArtifact(t)
	m, err := VerifyForBuild(art, "x86_64", []string{"feather"}, false)
	if err != nil {
		t.Fatalf("VerifyForBuild: %v", err)
	}
	if m.Rootfs.PackageDB != DefaultPackageDB {
		t.Fatalf("package_db = %q, want %q", m.Rootfs.PackageDB, DefaultPackageDB)
	}
	if m.Rootfs.Provenance == nil || m.Rootfs.Provenance.BuiltAt == "" {
		t.Fatalf("provenance did not round-trip: %+v", m.Rootfs.Provenance)
	}

	// A signed artifact passes the strict signature gate.
	keys := t.TempDir()
	priv, _, err := Keygen(keys)
	if err != nil {
		t.Fatalf("Keygen: %v", err)
	}
	if err := Sign(art, priv); err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if _, err := VerifyForBuild(art, "x86_64", []string{"feather"}, true); err != nil {
		t.Fatalf("VerifyForBuild(signed): %v", err)
	}
}

func TestVerifyForBuildRejects(t *testing.T) {
	check := func(t *testing.T, art, arch string, required []string, want string) {
		t.Helper()
		_, err := VerifyForBuild(art, arch, required, false)
		if err == nil {
			t.Fatalf("VerifyForBuild accepted a bad artifact (want %q)", want)
		}
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want %q", err, want)
		}
	}

	t.Run("arch mismatch", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		check(t, art, "aarch64", nil, "does not match")
	})

	t.Run("missing package set", func(t *testing.T) {
		art, m := newBuildArtifact(t)
		m.Rootfs.PackageSet = nil
		if err := m.Save(art); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "package_set")
	})

	t.Run("required package set absent", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		check(t, art, "x86_64", []string{"peacock-live"}, "does not include")
	})

	t.Run("empty installed packages", func(t *testing.T) {
		art, m := newBuildArtifact(t)
		m.Rootfs.Packages = nil
		if err := m.Save(art); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "installed packages")
	})

	t.Run("missing repo", func(t *testing.T) {
		art, m := newBuildArtifact(t)
		m.Rootfs.Repo = ""
		if err := m.Save(art); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "no repo")
	})

	t.Run("missing package db", func(t *testing.T) {
		art, m := newBuildArtifact(t)
		m.Rootfs.PackageDB = ""
		if err := m.Save(art); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "no package_db")
	})

	t.Run("wrong package db", func(t *testing.T) {
		art, m := newBuildArtifact(t)
		m.Rootfs.PackageDB = "var/lib/other"
		if err := m.Save(art); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "want")
	})

	t.Run("missing feather local db", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		if err := os.RemoveAll(filepath.Join(TreePath(art), "var/lib/feather/local")); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "feather DB missing")
	})

	t.Run("empty feather local db", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		local := filepath.Join(TreePath(art), "var/lib/feather/local")
		if err := os.RemoveAll(local); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(local, 0o755); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "is empty")
	})

	t.Run("missing ftr", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		if err := os.Remove(filepath.Join(TreePath(art), "usr/bin/ftr")); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "ftr missing")
	})

	t.Run("ftr not executable", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		if err := os.Chmod(filepath.Join(TreePath(art), "usr/bin/ftr"), 0o644); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "not executable")
	})

	t.Run("ftr setuid", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		if err := os.Chmod(filepath.Join(TreePath(art), "usr/bin/ftr"), os.FileMode(0o755)|os.ModeSetuid); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "setuid")
	})

	t.Run("ftr world writable", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		if err := os.Chmod(filepath.Join(TreePath(art), "usr/bin/ftr"), 0o777); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "world-writable")
	})

	t.Run("pacman config", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		if err := os.WriteFile(filepath.Join(TreePath(art), "etc/pacman.conf"), []byte("[options]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "etc/pacman.conf")
	})

	t.Run("pacman db", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		if err := os.MkdirAll(filepath.Join(TreePath(art), "var/lib/pacman"), 0o755); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "var/lib/pacman")
	})

	t.Run("pacman config dir", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		if err := os.MkdirAll(filepath.Join(TreePath(art), "etc/pacman.d"), 0o755); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "etc/pacman.d")
	})

	t.Run("guest flavor tree", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		if err := os.MkdirAll(filepath.Join(TreePath(art), "flavors/arch"), 0o755); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "flavors")
	})

	t.Run("apt state", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		if err := os.MkdirAll(filepath.Join(TreePath(art), "etc/apt"), 0o755); err != nil {
			t.Fatal(err)
		}
		check(t, art, "x86_64", nil, "etc/apt")
	})

	t.Run("signature required", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		_, err := VerifyForBuild(art, "x86_64", []string{"feather"}, true)
		if err == nil {
			t.Fatal("VerifyForBuild accepted an unsigned artifact")
		}
		if !strings.Contains(err.Error(), "signature") {
			t.Fatalf("error = %q, want signature failure", err)
		}
	})

	t.Run("tampered signed manifest", func(t *testing.T) {
		art, _ := newBuildArtifact(t)
		keys := t.TempDir()
		priv, _, err := Keygen(keys)
		if err != nil {
			t.Fatal(err)
		}
		if err := Sign(art, priv); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(ManifestPath(art))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ManifestPath(art), append(data, []byte("\n# tampered\n")...), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err = VerifyForBuild(art, "x86_64", []string{"feather"}, true)
		if err == nil {
			t.Fatal("VerifyForBuild accepted a tampered signed manifest")
		}
		if !strings.Contains(err.Error(), "signature") {
			t.Fatalf("error = %q, want signature failure", err)
		}
	})
}

func TestTreeDigestExcludesVolatile(t *testing.T) {
	tree := fixtureTree(t)
	// Volatile paths are created before the baseline digest: their contents
	// are excluded, but the directory modes remain part of the tree (a
	// pristine artifact keeps them empty or fixed).
	for _, p := range []string{"var/log/build.log", "tmp/scratch", "var/cache/feather/cache.db", "var/lib/feather/sync/index.toml"} {
		if err := os.WriteFile(filepath.Join(tree, p), []byte("volatile"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	digest1, err := TreeDigest(tree)
	if err != nil {
		t.Fatalf("TreeDigest: %v", err)
	}
	// Changing their contents must not change the digest.
	for _, p := range []string{"var/log/build.log", "tmp/scratch", "var/cache/feather/cache.db", "var/lib/feather/sync/index.toml"} {
		if err := os.WriteFile(filepath.Join(tree, p), []byte("changed"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	digest2, err := TreeDigest(tree)
	if err != nil {
		t.Fatalf("TreeDigest: %v", err)
	}
	if digest1 != digest2 {
		t.Fatalf("volatile file contents changed the digest: %s != %s", digest1, digest2)
	}
	// Real content must change it.
	if err := os.WriteFile(filepath.Join(tree, "etc/os-release"), []byte("NAME=changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	digest3, err := TreeDigest(tree)
	if err != nil {
		t.Fatalf("TreeDigest: %v", err)
	}
	if digest3 == digest2 {
		t.Fatal("content change did not change the digest")
	}
}

func TestTreeDigestIgnoresDirectorySize(t *testing.T) {
	tree := fixtureTree(t)
	before, err := TreeDigest(tree)
	if err != nil {
		t.Fatalf("TreeDigest: %v", err)
	}
	// Grow the excluded tmp directory with many entries. Its st_size is
	// filesystem metadata and must not participate in the digest.
	for i := 0; i < 512; i++ {
		name := fmt.Sprintf("scratch-%04d", i)
		if err := os.WriteFile(filepath.Join(tree, "tmp", name), []byte("volatile"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	after, err := TreeDigest(tree)
	if err != nil {
		t.Fatalf("TreeDigest: %v", err)
	}
	if before != after {
		t.Fatalf("directory size changed the digest: %s != %s", before, after)
	}
}

func TestTreeDigestUnreadableFile(t *testing.T) {
	tree := fixtureTree(t)
	secret := filepath.Join(tree, "usr/bin/execute-only")
	if err := os.WriteFile(secret, []byte("secret"), 0o100); err != nil {
		t.Fatal(err)
	}
	digest, err := TreeDigest(tree)
	if err != nil {
		t.Fatalf("TreeDigest with execute-only file: %v", err)
	}
	if len(digest) != 64 {
		t.Fatalf("digest = %q", digest)
	}
}

func TestManifestValidate(t *testing.T) {
	valid := Manifest{Rootfs: Info{
		Name:       "peacock-build",
		Arch:       "x86_64",
		Version:    "v1",
		SHA256:     strings.Repeat("a", 64),
		PackageSet: []string{"peacock-build"},
		PackageDB:  DefaultPackageDB,
		Repo:       "https://example.test/peacock/x86_64",
		Packages:   []string{"gcc-15.2.0-1"},
		Provenance: &Provenance{Toolchain: []string{"gcc-15.2.0-1"}},
	}}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	if valid.Rootfs.Format != FormatDirectory {
		t.Fatalf("format was not defaulted: %q", valid.Rootfs.Format)
	}

	cases := []struct {
		name string
		edit func(*Manifest)
	}{
		{"no name", func(m *Manifest) { m.Rootfs.Name = "" }},
		{"no arch", func(m *Manifest) { m.Rootfs.Arch = "" }},
		{"no version", func(m *Manifest) { m.Rootfs.Version = "" }},
		{"bad format", func(m *Manifest) { m.Rootfs.Format = "tarball" }},
		{"short digest", func(m *Manifest) { m.Rootfs.SHA256 = "abc" }},
		{"non-hex digest", func(m *Manifest) { m.Rootfs.SHA256 = strings.Repeat("z", 64) }},
		{"absolute package_db", func(m *Manifest) { m.Rootfs.PackageDB = "/var/lib/feather" }},
		{"parent package_db", func(m *Manifest) { m.Rootfs.PackageDB = "../feather" }},
		{"empty package set entry", func(m *Manifest) { m.Rootfs.PackageSet = []string{"peacock-build", " "} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := valid
			tc.edit(&m)
			if err := m.Validate(); err == nil {
				t.Fatalf("Validate accepted %s", tc.name)
			}
		})
	}
}

func TestKeygenAndLoad(t *testing.T) {
	dir := t.TempDir()
	privPath, pubPath, err := Keygen(dir)
	if err != nil {
		t.Fatalf("Keygen: %v", err)
	}
	priv, err := LoadPrivateKey(privPath)
	if err != nil {
		t.Fatalf("LoadPrivateKey: %v", err)
	}
	pub, err := LoadPublicKey(pubPath)
	if err != nil {
		t.Fatalf("LoadPublicKey: %v", err)
	}
	if !pub.Equal(priv.Public()) {
		t.Fatal("public key does not match private key")
	}

	// A 32-byte seed is also accepted.
	seedPath := filepath.Join(dir, "seed.key")
	seed := base64.StdEncoding.EncodeToString(priv.Seed())
	if err := os.WriteFile(seedPath, []byte(seed+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fromSeed, err := LoadPrivateKey(seedPath)
	if err != nil {
		t.Fatalf("LoadPrivateKey(seed): %v", err)
	}
	if string(fromSeed) != string(priv) {
		t.Fatal("seed-derived key differs from generated key")
	}
}

func TestParsePackages(t *testing.T) {
	got := ParsePackages(" a, b ,,c ")
	want := []string{"a", "b", "c"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ParsePackages = %v, want %v", got, want)
	}
}
