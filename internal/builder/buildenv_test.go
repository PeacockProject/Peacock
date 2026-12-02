package builder

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"peacock/internal/manifest"
	"peacock/internal/toolchain"
)

// setToolchainRoot points capability resolution at a hermetic fixture.
func setToolchainRoot(t *testing.T, root string) {
	t.Helper()
	old := toolchain.Root
	toolchain.Root = root
	t.Cleanup(func() { toolchain.Root = old })
}

func writeToolchainFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	data := `[triples.glibc]
aarch64 = "aarch64-linux-gnu"
armv7h  = "arm-linux-gnueabihf"
x86_64  = "x86_64-pc-linux-gnu"

[triples.musl]
aarch64 = "aarch64-linux-musl"
armv7h  = "arm-linux-musleabihf"
x86_64  = "x86_64-linux-musl"

[libc.glibc.cross.c-toolchain]
packages = ["{triple}-gcc", "{triple}-binutils"]

[libc.glibc.native.c-toolchain]
packages = ["gcc"]

[libc.musl.native.c-toolchain]
packages = ["musl-cross-{arch}"]
`
	if err := os.WriteFile(filepath.Join(dir, "toolchains.toml"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func demoPackage(name string) *manifest.Package {
	pkg := &manifest.Package{}
	pkg.Package.Name = name
	pkg.Package.Version = "1.0"
	pkg.Build.Type = "make"
	return pkg
}

func TestResolveBuildPlanCross(t *testing.T) {
	setToolchainRoot(t, writeToolchainFixture(t))

	target := "aarch64"
	if HostArchString() == "aarch64" {
		target = "x86_64"
	}
	pkg := demoPackage("demo")
	pkg.Build.Capabilities = []string{"c-toolchain"}
	pkg.Build.TargetArch = target
	pkg.Build.BuildDeps = []string{"libbuild-tool"}

	plan, err := resolveBuildPlan(pkg, target, BuildOptions{})
	if err != nil {
		t.Fatalf("resolveBuildPlan: %v", err)
	}
	if !plan.Cross {
		t.Fatal("plan.Cross = false, want true")
	}
	if plan.ChrootArch != HostArchString() {
		t.Fatalf("ChrootArch = %q, want host %q", plan.ChrootArch, HostArchString())
	}
	if plan.CrossCompile == "" || !strings.HasSuffix(plan.CrossCompile, "-") {
		t.Fatalf("CrossCompile = %q", plan.CrossCompile)
	}
	if plan.Libc != manifest.LibcGlibc {
		t.Fatalf("Libc = %q, want %q", plan.Libc, manifest.LibcGlibc)
	}
	if plan.BuildName != "demo-1.0-1-"+target {
		t.Fatalf("BuildName = %q", plan.BuildName)
	}
	if !contains(plan.Deps, "libbuild-tool") || !contains(plan.Deps, plan.CrossCompile+"gcc") {
		t.Fatalf("Deps = %v", plan.Deps)
	}
}

func TestResolveBuildPlanMusl(t *testing.T) {
	setToolchainRoot(t, writeToolchainFixture(t))

	pkg := demoPackage("musl-demo")
	pkg.Package.Libc = manifest.LibcMusl
	pkg.Build.Capabilities = []string{"c-toolchain"}

	plan, err := resolveBuildPlan(pkg, HostArchString(), BuildOptions{})
	if err != nil {
		t.Fatalf("resolveBuildPlan: %v", err)
	}
	if plan.Cross {
		t.Fatal("Cross = true for a host-arch musl build")
	}
	if plan.Libc != manifest.LibcMusl {
		t.Fatalf("Libc = %q, want %q", plan.Libc, manifest.LibcMusl)
	}
	if plan.CrossCompile == "" || !strings.HasSuffix(plan.CrossCompile, "-") {
		t.Fatalf("CrossCompile = %q, want a musl triple prefix", plan.CrossCompile)
	}
	if !contains(plan.Deps, "musl-cross-"+HostArchString()) {
		t.Fatalf("Deps = %v, want musl-cross-%s", plan.Deps, HostArchString())
	}
}

func TestResolveBuildPlanQemu(t *testing.T) {
	qemu := true
	pkg := demoPackage("qemu-demo")

	plan, err := resolveBuildPlan(pkg, "aarch64", BuildOptions{UseQemu: &qemu})
	if err != nil {
		t.Fatalf("resolveBuildPlan: %v", err)
	}
	if !plan.UseQemu {
		t.Fatal("UseQemu = false")
	}
	if plan.Cross {
		t.Fatal("Cross = true for a qemu build")
	}
	if plan.ChrootArch != "aarch64" {
		t.Fatalf("ChrootArch = %q, want aarch64", plan.ChrootArch)
	}
	if plan.CrossCompile != "" {
		t.Fatalf("CrossCompile = %q, want empty", plan.CrossCompile)
	}
}

func TestResolveBuildPlanCrossWithoutToolchain(t *testing.T) {
	setToolchainRoot(t, writeToolchainFixture(t))

	pkg := demoPackage("no-toolchain")
	// riscv64 has no triple in the fixture and no capabilities are declared,
	// so no CROSS_COMPILE can be derived.
	_, err := resolveBuildPlan(pkg, "riscv64", BuildOptions{})
	if err == nil {
		t.Fatal("resolveBuildPlan accepted a cross build without a toolchain")
	}
	if !strings.Contains(err.Error(), "cross toolchain") {
		t.Fatalf("error = %v", err)
	}
}

func TestResolveBuildPlanMissingBuild(t *testing.T) {
	pkg := &manifest.Package{}
	pkg.Package.Name = "empty"
	// Type defaults to raw and there is no build.sh, source, or script.
	_, err := resolveBuildPlan(pkg, HostArchString(), BuildOptions{})
	if err == nil {
		t.Fatal("resolveBuildPlan accepted a package with no build definition")
	}
	if !strings.Contains(err.Error(), "has no build") {
		t.Fatalf("error = %v", err)
	}
}

func TestWriteBuildScriptsArchEnv(t *testing.T) {
	cases := []struct {
		name       string
		pkgTarget  string
		planTarget string
		chroot     string
		want       string
	}{
		{"cross build uses target", "", "aarch64", "x86_64", "export ARCH=arm64"},
		{"qemu build uses target", "", "aarch64", "aarch64", "export ARCH=arm64"},
		{"manifest target wins", "armv7h", "x86_64", "x86_64", "export ARCH=arm"},
		{"host target", "", "x86_64", "x86_64", "export ARCH=x86_64"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			pkg := demoPackage("arch-env")
			pkg.Build.TargetArch = tc.pkgTarget
			plan := &buildPlan{TargetArch: tc.planTarget, ChrootArch: tc.chroot, BuildType: "make"}
			if err := writeBuildScripts(pkg, dir, plan, BuildOptions{}, stubEnv{}); err != nil {
				t.Fatalf("writeBuildScripts: %v", err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "peacock-env.sh"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), tc.want) {
				t.Fatalf("peacock-env.sh = %q, want %q", data, tc.want)
			}
		})
	}
}

func TestWriteBuildScriptsLibcEnv(t *testing.T) {
	dir := t.TempDir()
	pkg := demoPackage("libc-env")
	plan := &buildPlan{
		TargetArch: HostArchString(),
		ChrootArch: HostArchString(),
		BuildType:  "make",
		Libc:       manifest.LibcMusl,
	}
	if err := writeBuildScripts(pkg, dir, plan, BuildOptions{}, stubEnv{}); err != nil {
		t.Fatalf("writeBuildScripts: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "peacock-env.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "export PEACOCK_LIBC=musl") {
		t.Fatalf("peacock-env.sh = %q, want PEACOCK_LIBC=musl", data)
	}
}

func TestShellQuote(t *testing.T) {
	cases := []struct{ in, want string }{
		{"abc", "'abc'"},
		{"a'b", `'a'\''b'`},
		{"", "''"},
	}
	for _, tc := range cases {
		if got := shellQuote(tc.in); got != tc.want {
			t.Fatalf("shellQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

// stubEnv is a BuildEnvironment for script-generation tests that only need
// an environment kind and an optional tool-path prefix.
type stubEnv struct{ prefix string }

func (e stubEnv) Kind() string                           { return "stub" }
func (e stubEnv) WorkRootInEnv() string                  { return "/work" }
func (e stubEnv) ToolPathPrefix() string                 { return e.prefix }
func (e stubEnv) PrepareBuildDir(string) (string, error) { return "", nil }
func (e stubEnv) InstallPackages([]string) error         { return nil }
func (e stubEnv) Run([]string) error                     { return nil }
func (e stubEnv) Close() error                           { return nil }

func TestWriteBuildScriptsSeedPathPrefix(t *testing.T) {
	dir := t.TempDir()
	pkg := demoPackage("seed-path")
	plan := &buildPlan{TargetArch: HostArchString(), ChrootArch: HostArchString(), BuildType: "make"}
	if err := writeBuildScripts(pkg, dir, plan, BuildOptions{ExtraPath: []string{"/extra/bin"}}, stubEnv{prefix: "/seed"}); err != nil {
		t.Fatalf("writeBuildScripts: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "peacock-env.sh"))
	if err != nil {
		t.Fatal(err)
	}
	want := "export PATH=/seed/usr/sbin:/seed/usr/bin:/seed/sbin:/seed/bin:/usr/sbin:/usr/bin:/sbin:/bin:/extra/bin:/usr/local/sbin:/usr/local/bin"
	if !strings.Contains(string(data), want) {
		t.Fatalf("peacock-env.sh = %q, want %q", data, want)
	}
}
