package native

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"peacock/internal/builder"
	"peacock/internal/manifest"
)

func testPackage(t *testing.T) *manifest.Package {
	t.Helper()
	pkg := &manifest.Package{}
	pkg.Package.Name = "peacock-test"
	pkg.Package.Version = "1.2.3"
	pkg.Package.Description = "A test package"
	pkg.Package.Depends = []string{"foo>=1.0"}
	pkg.Build.Type = "raw"
	pkg.Build.BuildDeps = []string{"base-devel"}
	pkg.ManifestDir = t.TempDir()
	return pkg
}

func testOptions(t *testing.T) Options {
	t.Helper()
	return Options{
		PortsRoot: t.TempDir(),
		WorkDir:   t.TempDir(),
		Flavor:    "arch",
		Arch:      "aarch64",
		License:   "MIT",
	}
}

func TestConventionsFor(t *testing.T) {
	cases := []struct {
		flavor     string
		libdir     string
		unitdir    string
		packager   string
		ext        string
		nativeArch string
	}{
		{"arch", "/usr/lib", "/usr/lib/systemd/system", "makepkg", ".pkg.tar.zst", "aarch64"},
		{"alpine", "/usr/lib", "/usr/lib/systemd/system", "abuild", ".apk", "aarch64"},
		{"debian", "/usr/lib/aarch64-linux-gnu", "/lib/systemd/system", "dpkg-deb", ".deb", "arm64"},
		{"kali", "/usr/lib/aarch64-linux-gnu", "/lib/systemd/system", "dpkg-deb", ".deb", "arm64"},
		{"opensuse", "/usr/lib64", "/usr/lib/systemd/system", "rpmbuild", ".rpm", "aarch64"},
		{"fedora", "/usr/lib64", "/usr/lib/systemd/system", "rpmbuild", ".rpm", "aarch64"},
		{"void", "/usr/lib", "/usr/lib/systemd/system", "xbps-create", ".xbps", "aarch64"},
	}
	for _, tc := range cases {
		t.Run(tc.flavor, func(t *testing.T) {
			c, err := ConventionsFor(tc.flavor, "aarch64")
			if err != nil {
				t.Fatal(err)
			}
			if c.Libdir != tc.libdir {
				t.Errorf("libdir = %q, want %q", c.Libdir, tc.libdir)
			}
			if c.SystemdUnitDir != tc.unitdir {
				t.Errorf("unitdir = %q, want %q", c.SystemdUnitDir, tc.unitdir)
			}
			if c.Packager != tc.packager {
				t.Errorf("packager = %q, want %q", c.Packager, tc.packager)
			}
			if c.PackageExt != tc.ext {
				t.Errorf("ext = %q, want %q", c.PackageExt, tc.ext)
			}
			if c.NativeArch != tc.nativeArch {
				t.Errorf("native arch = %q, want %q", c.NativeArch, tc.nativeArch)
			}
		})
	}
	if _, err := ConventionsFor("gentoo", "aarch64"); err == nil {
		t.Error("expected an error for an unknown flavor")
	}
	if _, err := ConventionsFor("arch", ""); err == nil {
		t.Error("expected an error for an empty arch")
	}
}

func TestNormalizeArch(t *testing.T) {
	cases := map[string]string{
		"arm64": "aarch64", "aarch64": "aarch64",
		"armhf": "armv7h", "armv7l": "armv7h", "armv7": "armv7h",
		"amd64": "x86_64", "x86-64": "x86_64", "x86_64": "x86_64",
		"": "", "auto": "",
	}
	for in, want := range cases {
		if got := NormalizeArch(in); got != want {
			t.Errorf("NormalizeArch(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEnvContract(t *testing.T) {
	c, err := ConventionsFor("debian", "aarch64")
	if err != nil {
		t.Fatal(err)
	}
	env := c.Env()
	want := map[string]string{
		"FLAVOR":                 "debian",
		"FLAVOR_BINDIR":          "/usr/bin",
		"FLAVOR_LIBDIR":          "/usr/lib/aarch64-linux-gnu",
		"FLAVOR_SYSTEMD_UNITDIR": "/lib/systemd/system",
		"FLAVOR_INITDIR":         "/etc/init.d",
		"FLAVOR_SYSCONFDIR":      "/etc",
		"PEACOCK_PACKAGER":       "dpkg-deb",
		"PEACOCK_LIBC":           "glibc",
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("env[%s] = %q, want %q", k, env[k], v)
		}
	}
	if c.PackageArch(nil) != "arm64" {
		t.Errorf("PackageArch(nil) = %q", c.PackageArch(nil))
	}
	if c.PackageArch([]string{"noarch"}) != "all" {
		t.Errorf("Debian noarch = %q, want all", c.PackageArch([]string{"noarch"}))
	}
}

func TestFormatDep(t *testing.T) {
	cases := []struct{ dep, flavor, want string }{
		{"foo>=1.0", "arch", "foo>=1.0"},
		{"foo>=1.0", "alpine", "foo>=1.0"},
		{"foo>=1.0", "debian", "foo (>= 1.0)"},
		{"foo>1.0", "debian", "foo (>> 1.0)"},
		{"foo<1.0", "debian", "foo (<< 1.0)"},
		{"foo>=1.0", "fedora", "foo >= 1.0"},
		{"foo", "debian", "foo"},
		{"foo", "void", "foo>=0"},
	}
	for _, tc := range cases {
		if got := formatDep(tc.dep, tc.flavor); got != tc.want {
			t.Errorf("formatDep(%q, %q) = %q, want %q", tc.dep, tc.flavor, got, tc.want)
		}
	}
}

func TestResolveBuildDepsExpandsBaseDevel(t *testing.T) {
	root := t.TempDir()
	aliasDir := filepath.Join(root, "flavors", "debian")
	if err := os.MkdirAll(aliasDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(aliasDir, "aliases.toml"),
		[]byte("[aliases]\nlibssl = \"libssl-dev\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := builder.FlavorAliasesRoot
	builder.FlavorAliasesRoot = root
	builder.ResetAliasCache()
	t.Cleanup(func() {
		builder.FlavorAliasesRoot = old
		builder.ResetAliasCache()
	})

	pkg := testPackage(t)
	pkg.Build.BuildDeps = []string{"base-devel", "libssl"}
	pkg.Native.Makedepends = []string{"libssl"}
	c, _ := ConventionsFor("debian", "aarch64")
	deps := resolveBuildDeps(pkg, c)
	joined := strings.Join(deps, " ")
	if !strings.Contains(joined, "build-essential") {
		t.Errorf("base-devel was not expanded: %v", deps)
	}
	if !strings.Contains(joined, "libssl-dev") {
		t.Errorf("libssl was not aliased: %v", deps)
	}
	count := 0
	for _, d := range deps {
		if d == "libssl-dev" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("expected libssl-dev once, got %d in %v", count, deps)
	}
}

func TestGenerateArchRecipe(t *testing.T) {
	pkg := testPackage(t)
	opts := testOptions(t)
	buildDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(buildDir, "stage", "usr", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(buildDir, "stage", "usr", "bin", "hello"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	c, _ := ConventionsFor("arch", "aarch64")
	in := newRecipeInput(pkg, c, buildDir, "/peacock-build/test", opts)
	plan, err := generateArch(in)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(buildDir, "PKGBUILD"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"pkgname='peacock-test'",
		"pkgver='1.2.3'",
		"arch=('aarch64')",
		"depends=('foo>=1.0')",
		"cp -a '/peacock-build/test/stage'/. \"$pkgdir\"/",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("PKGBUILD missing %q:\n%s", want, text)
		}
	}
	if !plan.RunAsBuild {
		t.Error("makepkg must run as the build user")
	}
	if len(plan.RecipeFiles) != 1 {
		t.Errorf("recipe files = %v", plan.RecipeFiles)
	}
}

func TestGenerateAlpineRecipe(t *testing.T) {
	pkg := testPackage(t)
	opts := testOptions(t)
	buildDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(buildDir, "stage"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(buildDir, "stage", "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, _ := ConventionsFor("alpine", "aarch64")
	in := newRecipeInput(pkg, c, buildDir, "/peacock-build/test", opts)
	plan, err := generateAlpine(in)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(buildDir, "APKBUILD"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"pkgname='peacock-test'",
		"arch='aarch64'",
		"source='peacock-recipe'",
		"sha512sums='",
		"cp -a '/peacock-build/test/stage'/. \"$pkgdir\"/",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("APKBUILD missing %q:\n%s", want, text)
		}
	}
	if !plan.RunAsBuild {
		t.Error("abuild must run as the build user")
	}

	// The recursive glob must find a package nested under repo/<repo>/<arch>.
	nested := filepath.Join(buildDir, "repo", "alpine", "aarch64")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(nested, "peacock-test-1.2.3-r1.apk")
	if err := os.WriteFile(want, []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := findArtifact(plan.ArtifactGlob)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("findArtifact = %q, want %q", got, want)
	}
}

func TestGenerateDebianControl(t *testing.T) {
	pkg := testPackage(t)
	opts := testOptions(t)
	buildDir := t.TempDir()
	stage := filepath.Join(buildDir, "stage")
	if err := os.MkdirAll(filepath.Join(stage, "usr", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "usr", "bin", "hello"), []byte("hello"), 0o755); err != nil {
		t.Fatal(err)
	}
	c, _ := ConventionsFor("debian", "aarch64")
	in := newRecipeInput(pkg, c, buildDir, "/peacock-build/test", opts)
	plan, err := generateDebian(in)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(stage, "DEBIAN", "control"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"Package: peacock-test",
		"Version: 1.2.3-1",
		"Architecture: arm64",
		"Depends: foo (>= 1.0)",
		"Installed-Size: 1",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("control missing %q:\n%s", want, text)
		}
	}
	if plan.RunAsBuild {
		t.Error("dpkg-deb must run as root")
	}
	if !strings.HasSuffix(plan.ArtifactGlob, "peacock-test_1.2.3-1_arm64.deb") {
		t.Errorf("artifact glob = %q", plan.ArtifactGlob)
	}
}

func TestGenerateRPMAndVoid(t *testing.T) {
	for _, flavor := range []string{"fedora", "void"} {
		t.Run(flavor, func(t *testing.T) {
			pkg := testPackage(t)
			opts := testOptions(t)
			buildDir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(buildDir, "stage", "usr", "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(buildDir, "stage", "usr", "bin", "hello"), []byte("x"), 0o755); err != nil {
				t.Fatal(err)
			}
			c, _ := ConventionsFor(flavor, "aarch64")
			in := newRecipeInput(pkg, c, buildDir, "/peacock-build/test", opts)
			plan, err := generateRecipe(in)
			if err != nil {
				t.Fatal(err)
			}
			if plan.RunAsBuild {
				t.Error("root packagers must not switch users")
			}
			if len(plan.Commands) == 0 {
				t.Error("no packager command generated")
			}
		})
	}
}

func TestVoidDependenciesAreBlankSeparated(t *testing.T) {
	pkg := testPackage(t)
	pkg.Package.Depends = []string{"foo>=1.0", "bar<2.1"}
	opts := testOptions(t)
	buildDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(buildDir, "stage", "usr", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	c, _ := ConventionsFor("void", "aarch64")
	in := newRecipeInput(pkg, c, buildDir, "/peacock-build/test", opts)
	plan, err := generateVoid(in)
	if err != nil {
		t.Fatal(err)
	}
	cmd := strings.Join(plan.Commands[0], " ")
	if !strings.Contains(cmd, "-D 'foo>=1.0 bar<2.1'") {
		t.Errorf("xbps-create -D must be blank-separated, got: %s", cmd)
	}
	if strings.Contains(cmd, "foo>=1.0,bar<2.1") {
		t.Errorf("xbps-create -D must not be comma-separated: %s", cmd)
	}
}

func TestWriteNativeDriver(t *testing.T) {
	pkg := testPackage(t)
	buildDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(buildDir, "build.sh"), []byte("package() { :; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, _ := ConventionsFor("alpine", "aarch64")
	if err := writeNativeDriver(pkg, c, buildDir, 7); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(buildDir, "peacock-native-build.sh"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"pkgdir=\"$PWD/stage\"",
		"jobs='7'",
		"export FLAVOR_BINDIR='/usr/bin'",
		"export FLAVOR_INITDIR='/etc/init.d'",
		"export PEACOCK_PACKAGER='abuild'",
		"export ARCH='arm64'",
		". ./.peacock-buildlib/default.sh",
		". ./.peacock-buildlib/raw.sh",
		". ./build.sh",
		"run_phases",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("driver missing %q:\n%s", want, text)
		}
	}
}

func TestBlueprintArchive(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "blueprints", "arch")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	toml := "[archive]\nurl = \"https://example.invalid/base.tar.gz\"\nsha256 = \"abc\"\n"
	if err := os.WriteFile(filepath.Join(dir, "install.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	url, sha, err := blueprintArchive(root, "arch", "aarch64")
	if err != nil {
		t.Fatal(err)
	}
	if url != "https://example.invalid/base.tar.gz" || sha != "abc" {
		t.Errorf("archive = %q %q", url, sha)
	}
	if _, _, err := blueprintArchive(root, "arch", "x86_64"); err == nil {
		t.Error("expected an error for a non-aarch64 blueprint archive")
	}
}

func TestRootHelpers(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if rootLooksValid(root) {
		t.Error("root with only etc/ should not look valid")
	}
	if err := os.MkdirAll(filepath.Join(root, "usr"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !rootLooksValid(root) {
		t.Error("root with etc/ + usr/ should look valid")
	}
	marker := "flavor=alpine\narch=aarch64\nsource=x\nsha256=y\n"
	if err := os.WriteFile(filepath.Join(root, nativeRootMarker), []byte(marker), 0o644); err != nil {
		t.Fatal(err)
	}
	if !rootMarkerMatches(root, "alpine", "aarch64") {
		t.Error("marker should match")
	}
	if rootMarkerMatches(root, "debian", "aarch64") {
		t.Error("marker should not match another flavor")
	}
}

func TestNativeArchiveBasename(t *testing.T) {
	cases := []struct{ url, cached, want string }{
		{"https://example/foo-1.0.tar.gz", "/tmp/bar.tar.xz", "foo-1.0.tar.gz"},
		{"https://example/download", "/tmp/bar-2.0.tar.xz", "bar-2.0.tar.xz"},
		{"https://example/download", "/tmp/bar", "source.tar.gz"},
	}
	for _, tc := range cases {
		if got := nativeArchiveBasename(tc.url, tc.cached); got != tc.want {
			t.Errorf("nativeArchiveBasename(%q, %q) = %q, want %q", tc.url, tc.cached, got, tc.want)
		}
	}
}
