package builder

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"peacock/internal/manifest"
	"peacock/internal/sandbox"
)

func writeFeatherDB(t *testing.T, root, name, version string, provides map[string]string) {
	t.Helper()
	dir := filepath.Join(root, "var", "lib", "feather", "local", name+"-"+version)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "[package]\nname = \"" + name + "\"\nversion = \"" + version + "\"\n"
	if len(provides) > 0 {
		body += "\n[provides]\n"
		for cap, ver := range provides {
			body += "\"" + cap + "\" = \"" + ver + "\"\n"
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeFeatherConf(t *testing.T, root string, repos ...string) {
	t.Helper()
	dir := filepath.Join(root, "etc", "feather")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i, url := range repos {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("[[repos]]\nname = \"peacock\"\nurl = \"" + url + "\"\npubkey = \"/etc/feather/keys/peacock.pub\"\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "feather.conf"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func testSandboxRunner(t *testing.T, rootfs string) *sandbox.Runner {
	t.Helper()
	r, err := sandbox.New(sandbox.Options{
		Rootfs:   rootfs,
		HostWork: t.TempDir(),
		Bwrap:    "/bin/true",
	})
	if err != nil {
		t.Fatalf("sandbox.New: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestSandboxInstallPackagesFiltersRootfs(t *testing.T) {
	root := t.TempDir()
	writeFeatherDB(t, root, "gcc", "16.2.1-1", map[string]string{"cc": "*"})
	writeFeatherConf(t, root, "https://example.test/peacock/x86_64")

	env := &sandboxBuildEnv{rootfsTree: root, runner: testSandboxRunner(t, root)}
	if err := env.InstallPackages([]string{"gcc>=16", "cc", "meson"}); err != nil {
		t.Fatalf("InstallPackages: %v", err)
	}
	if len(env.pendingDeps) != 1 || env.pendingDeps[0] != "meson" {
		t.Fatalf("pendingDeps = %v, want [meson]", env.pendingDeps)
	}

	noConf := &sandboxBuildEnv{rootfsTree: t.TempDir(), runner: testSandboxRunner(t, root)}
	err := noConf.InstallPackages([]string{"meson"})
	if err == nil || !strings.Contains(err.Error(), "meson") {
		t.Fatalf("missing-dep error = %v, want one naming meson", err)
	}
}

func TestSandboxInstallPackagesAllRootfsProvided(t *testing.T) {
	root := t.TempDir()
	writeFeatherDB(t, root, "gcc", "16.2.1-1", map[string]string{"cc": "*"})

	env := &sandboxBuildEnv{rootfsTree: root, runner: testSandboxRunner(t, root)}
	if err := env.InstallPackages([]string{"gcc", "cc"}); err != nil {
		t.Fatalf("InstallPackages: %v", err)
	}
	if len(env.pendingDeps) != 0 {
		t.Fatalf("pendingDeps = %v, want none", env.pendingDeps)
	}
}

type testTarEntry struct {
	name     string
	typeflag byte
	mode     int64
	body     string
	linkname string
}

func writeTestFeather(t *testing.T, path string, entries []testTarEntry) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(file)
	tw := tar.NewWriter(gw)
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.name,
			Typeflag: e.typeflag,
			Mode:     e.mode,
			Linkname: e.linkname,
			Size:     int64(len(e.body)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestMergeFeatherIntoDir(t *testing.T) {
	artifact := filepath.Join(t.TempDir(), "libfoo.feather")
	writeTestFeather(t, artifact, []testTarEntry{
		{name: "manifest.toml", typeflag: tar.TypeReg, mode: 0o644, body: "[package]\nname = \"libfoo\"\n"},
		{name: "files/usr/include/foo.h", typeflag: tar.TypeReg, mode: 0o644, body: "#define FOO 1\n"},
		{name: "files/usr/lib/libfoo.so.1", typeflag: tar.TypeReg, mode: 0o755, body: "ELF"},
		{name: "files/usr/lib/libfoo.so", typeflag: tar.TypeSymlink, mode: 0o777, linkname: "libfoo.so.1"},
		{name: "files/usr/lib/pkgconfig/foo.pc", typeflag: tar.TypeReg, mode: 0o644, body: "Name: foo\n"},
		{name: "files/usr/bin/foo", typeflag: tar.TypeReg, mode: 0o755, body: "ELF"},
	})

	root := t.TempDir()
	if err := mergeFeatherIntoDir(artifact, root, "usr/aarch64-linux-gnu"); err != nil {
		t.Fatalf("mergeFeatherIntoDir: %v", err)
	}
	sysroot := filepath.Join(root, "usr", "aarch64-linux-gnu")

	data, err := os.ReadFile(filepath.Join(sysroot, "usr", "include", "foo.h"))
	if err != nil || string(data) != "#define FOO 1\n" {
		t.Fatalf("include/foo.h = %q, %v", data, err)
	}
	link, err := os.Readlink(filepath.Join(sysroot, "usr", "lib", "libfoo.so"))
	if err != nil || link != "libfoo.so.1" {
		t.Fatalf("libfoo.so -> %q, %v", link, err)
	}
	if _, err := os.Stat(filepath.Join(sysroot, "usr", "bin", "foo")); err != nil {
		t.Fatalf("usr/bin/foo missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "usr", "include", "foo.h")); !os.IsNotExist(err) {
		t.Fatalf("payload leaked outside sysroot: %v", err)
	}
}

func TestMergeFeatherIntoDirRejectsTraversal(t *testing.T) {
	artifact := filepath.Join(t.TempDir(), "evil.feather")
	writeTestFeather(t, artifact, []testTarEntry{
		{name: "files/../../escape", typeflag: tar.TypeReg, mode: 0o644, body: "x"},
	})
	if err := mergeFeatherIntoDir(artifact, t.TempDir(), "usr/aarch64-linux-gnu"); err == nil {
		t.Fatal("mergeFeatherIntoDir = nil error, want traversal rejection")
	}
}

func TestLocalRepoBinds(t *testing.T) {
	root := t.TempDir()
	repo := t.TempDir()
	writeFeatherConf(t, root, "https://example.test/peacock/x86_64", "file://"+repo)

	binds, err := localRepoBinds(root)
	if err != nil {
		t.Fatalf("localRepoBinds: %v", err)
	}
	if len(binds) != 1 {
		t.Fatalf("binds = %+v, want one local repo bind", binds)
	}
	if binds[0].Source != repo || binds[0].Target != repo || !binds[0].ReadOnly {
		t.Fatalf("bind = %+v, want ro bind %s -> %s", binds[0], repo, repo)
	}
}

func TestLocalRepoBindsRejectsRelativePath(t *testing.T) {
	root := t.TempDir()
	writeFeatherConf(t, root, "file://relative/repo")

	if _, err := localRepoBinds(root); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("error = %v, want absolute-path rejection", err)
	}
}

func TestLocalRepoBindsMissingRepo(t *testing.T) {
	root := t.TempDir()
	writeFeatherConf(t, root, "file:///nonexistent/peacock/repo")

	if _, err := localRepoBinds(root); err == nil || !strings.Contains(err.Error(), "local repo") {
		t.Fatalf("error = %v, want missing-repo error", err)
	}
}

func TestFullVersionForPerArchPkgrel(t *testing.T) {
	pkg := &manifest.Package{}
	pkg.Package.Name = "clang"
	pkg.Package.Version = "23.1.5"
	pkg.Package.Pkgrel = "1.2"
	pkg.Build.Sources = map[string]manifest.BuildSource{
		"x86_64": {Pkgrel: "1"},
	}
	if got := pkg.FullVersion(); got != "23.1.5-1.2" {
		t.Fatalf("FullVersion = %q", got)
	}
	if got := pkg.FullVersionFor("x86_64"); got != "23.1.5-1" {
		t.Fatalf("FullVersionFor(x86_64) = %q", got)
	}
	if got := pkg.FullVersionFor("aarch64"); got != "23.1.5-1.2" {
		t.Fatalf("FullVersionFor(aarch64) = %q", got)
	}
}

func TestPortMirrorConfig(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	path := filepath.Join(root, "etc/feather/feather.conf")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	original := `[[repos]]
url = "https://genmirror.peacockos.org/peacock/x86_64"
pubkey = "/etc/feather/keys/peacock.pub"
[[repos]]
url = "https://example.org/peacock/x86_64"
`
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	bind, err := portMirrorConfig(root, state, "x86_64")
	if err != nil || bind == nil || !bind.ReadOnly || bind.Target != "/etc/feather/feather.conf" {
		t.Fatalf("bind %v: %v", bind, err)
	}
	data, err := os.ReadFile(bind.Source)
	if err != nil || string(data) != strings.Replace(original, "/peacock/x86_64", "/edge/x86_64", 1) {
		t.Fatalf("overlay %s: %v", data, err)
	}
	data, err = os.ReadFile(path)
	if err != nil || string(data) != original {
		t.Fatal("modified original config")
	}
	if b, err := portMirrorConfig(root, state, "aarch64"); err != nil || b != nil {
		t.Fatal("unexpected override")
	}
}
