package toolchain

import (
	"os"
	"path/filepath"
	"testing"
)

// writeFixture drops a toolchains.toml into a temp dir and points Root at
// it for the duration of the test.
func writeFixture(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	const toml = `
[triples.glibc]
aarch64 = "aarch64-linux-gnu"
armv7h  = "arm-linux-gnueabihf"

[triples.musl]
aarch64 = "aarch64-linux-musl"
armv7h  = "arm-linux-musleabihf"

[libc.glibc.native.c-toolchain]
packages = ["gcc"]
[libc.glibc.native.cxx-toolchain]
packages = ["gcc"]

[libc.glibc.cross.c-toolchain]
packages = ["cross-gcc-{arch}"]
[libc.glibc.cross.unsupported-cap]
unsupported = "no glibc cross variant for this capability"

[libc.musl.native.c-toolchain]
packages = ["musl-cross-{arch}"]
[libc.musl.cross.c-toolchain]
packages = ["musl-cross-{arch}"]
`
	if err := os.WriteFile(filepath.Join(dir, "toolchains.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	old := Root
	Root = dir
	t.Cleanup(func() { Root = old })
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestResolveCrossGlibc(t *testing.T) {
	writeFixture(t)
	res, err := Resolve([]string{"c-toolchain"}, "aarch64", "", "glibc", true)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"cross-gcc-aarch64"}
	if !eq(res.Packages, want) {
		t.Fatalf("packages = %v, want %v", res.Packages, want)
	}
	if res.CrossCompile != "aarch64-linux-gnu-" {
		t.Fatalf("CrossCompile = %q, want aarch64-linux-gnu-", res.CrossCompile)
	}
}

func TestResolveNativeGlibc(t *testing.T) {
	writeFixture(t)
	res, err := Resolve([]string{"c-toolchain"}, "aarch64", "", "glibc", false)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(res.Packages, []string{"gcc"}) {
		t.Fatalf("packages = %v, want [gcc]", res.Packages)
	}
	if res.CrossCompile != "" {
		t.Fatalf("native CrossCompile = %q, want empty", res.CrossCompile)
	}
}

func TestResolveEmptyLibcDefaultsToGlibc(t *testing.T) {
	writeFixture(t)
	res, err := Resolve([]string{"c-toolchain"}, "aarch64", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(res.Packages, []string{"gcc"}) {
		t.Fatalf("packages = %v, want [gcc]", res.Packages)
	}
}

func TestResolveMuslUsesCrossCompilerEvenWhenNative(t *testing.T) {
	writeFixture(t)
	res, err := Resolve([]string{"c-toolchain"}, "aarch64", "", "musl", false)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(res.Packages, []string{"musl-cross-aarch64"}) {
		t.Fatalf("packages = %v, want [musl-cross-aarch64]", res.Packages)
	}
	if res.CrossCompile != "aarch64-linux-musl-" {
		t.Fatalf("CrossCompile = %q, want aarch64-linux-musl-", res.CrossCompile)
	}
}

func TestResolveMuslArmv7hUsesArmv7Package(t *testing.T) {
	writeFixture(t)
	res, err := Resolve([]string{"c-toolchain"}, "armv7h", "", "musl", false)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(res.Packages, []string{"musl-cross-armv7"}) {
		t.Fatalf("packages = %v, want [musl-cross-armv7]", res.Packages)
	}
	if res.CrossCompile != "arm-linux-musleabihf-" {
		t.Fatalf("CrossCompile = %q, want arm-linux-musleabihf-", res.CrossCompile)
	}
}

func TestResolveTripleOverride(t *testing.T) {
	writeFixture(t)
	res, err := Resolve([]string{"c-toolchain"}, "armv7h", "arm-eabi", "glibc", true)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(res.Packages, []string{"cross-gcc-armv7"}) {
		t.Fatalf("packages = %v, want [cross-gcc-armv7]", res.Packages)
	}
	if res.CrossCompile != "arm-eabi-" {
		t.Fatalf("CrossCompile = %q, want arm-eabi-", res.CrossCompile)
	}
}

func TestResolveUnsupportedFailsFast(t *testing.T) {
	writeFixture(t)
	_, err := Resolve([]string{"unsupported-cap"}, "aarch64", "", "glibc", true)
	if err == nil {
		t.Fatal("expected unsupported error, got nil")
	}
}

func TestResolveUnknownCapability(t *testing.T) {
	writeFixture(t)
	_, err := Resolve([]string{"nonexistent"}, "aarch64", "", "glibc", true)
	if err == nil {
		t.Fatal("expected error for unknown capability, got nil")
	}
}

func TestResolveInvalidLibcFailsFast(t *testing.T) {
	writeFixture(t)
	_, err := Resolve([]string{"c-toolchain"}, "aarch64", "", "uclibc", true)
	if err == nil {
		t.Fatal("expected invalid-libc error, got nil")
	}
}

func TestResolveCrossGlibcMissingTripleLeavesCCEmpty(t *testing.T) {
	writeFixture(t)
	// x86_64 has no [triples.glibc] entry in the fixture. The cross
	// package still resolves from {arch}; the build plan rejects the
	// empty CROSS_COMPILE later.
	res, err := Resolve([]string{"c-toolchain"}, "x86_64", "", "glibc", true)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if res.CrossCompile != "" {
		t.Fatalf("CrossCompile = %q, want empty without a triple", res.CrossCompile)
	}
}

func TestResolveMuslMissingTripleFailsFast(t *testing.T) {
	writeFixture(t)
	// x86_64 has no [triples.musl] entry in the fixture.
	_, err := Resolve([]string{"c-toolchain"}, "x86_64", "", "musl", false)
	if err == nil {
		t.Fatal("expected missing musl-triple error, got nil")
	}
}

func TestResolveNoCapabilitiesDerivesGlibcCC(t *testing.T) {
	writeFixture(t)
	res, err := Resolve(nil, "aarch64", "", "glibc", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Packages) != 0 {
		t.Fatalf("packages = %v, want none", res.Packages)
	}
	if res.CrossCompile != "aarch64-linux-gnu-" {
		t.Fatalf("CrossCompile = %q, want aarch64-linux-gnu-", res.CrossCompile)
	}
}

func TestResolveNoCapabilitiesDerivesMuslCC(t *testing.T) {
	writeFixture(t)
	res, err := Resolve(nil, "aarch64", "", "musl", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Packages) != 0 {
		t.Fatalf("packages = %v, want none", res.Packages)
	}
	if res.CrossCompile != "aarch64-linux-musl-" {
		t.Fatalf("CrossCompile = %q, want aarch64-linux-musl-", res.CrossCompile)
	}
}
