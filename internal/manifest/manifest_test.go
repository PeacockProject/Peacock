package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestResolvedLayout pins the layout-defaulting contract used by every
// downstream Resolved* accessor: explicit values pass through verbatim
// and an empty Install table maps onto "system" so the 51 legacy ports
// keep working without an [install] section.
func TestResolvedLayout(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		layout string
		want   string
	}{
		{"explicit app", "app", "app"},
		{"explicit compat", "compat", "compat"},
		{"explicit system", "system", "system"},
		{"empty defaults to system", "", "system"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := &Package{}
			p.Install.Layout = tc.layout
			got := p.ResolvedLayout()
			if got != tc.want {
				t.Fatalf("ResolvedLayout(layout=%q) = %q, want %q", tc.layout, got, tc.want)
			}
		})
	}
}

// TestResolvedLayoutNilReceiver guards the nil-safety branch: legacy
// call sites pass *Package values they haven't validated, and the
// accessor must not panic on nil.
func TestResolvedLayoutNilReceiver(t *testing.T) {
	t.Parallel()
	var p *Package
	if got := p.ResolvedLayout(); got != "system" {
		t.Fatalf("nil.ResolvedLayout() = %q, want %q", got, "system")
	}
}

// TestResolvedPrefix tables every layout against both the explicit
// override path and the layout-default path. Per the meta-distro plan:
//
//	system  -> /usr  (dependency-search prefix; the install root is /)
//	app     -> /apps/<name>
//	compat  -> /compat/<runtime>
func TestResolvedPrefix(t *testing.T) {
	t.Parallel()

	type pkg struct {
		layout  string
		prefix  string
		name    string
		runtime string
	}

	cases := []struct {
		name string
		in   pkg
		want string
	}{
		// Default-prefix paths.
		{"system layout default prefix", pkg{layout: "system", name: "x"}, "/usr"},
		{"empty layout default prefix", pkg{name: "x"}, "/usr"},
		{"app layout default prefix uses name", pkg{layout: "app", name: "settings"}, "/apps/settings"},
		{"compat layout with runtime", pkg{layout: "compat", name: "x", runtime: "glibc"}, "/compat/glibc"},
		{"compat layout without runtime falls back to unknown", pkg{layout: "compat", name: "x"}, "/compat/unknown"},
		// Explicit-prefix paths — every layout should honor the override.
		{"system layout explicit prefix", pkg{layout: "system", name: "x", prefix: "/opt"}, "/opt"},
		{"app layout explicit prefix", pkg{layout: "app", name: "x", prefix: "/apps/custom"}, "/apps/custom"},
		{"compat layout explicit prefix", pkg{layout: "compat", name: "x", prefix: "/compat/musl"}, "/compat/musl"},
		{"empty layout explicit prefix", pkg{name: "x", prefix: "/srv"}, "/srv"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := &Package{}
			p.Package.Name = tc.in.name
			p.Package.Runtime = tc.in.runtime
			p.Install.Layout = tc.in.layout
			p.Install.Prefix = tc.in.prefix
			got := p.ResolvedPrefix()
			if got != tc.want {
				t.Fatalf("ResolvedPrefix(%+v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestResolvedPrefixNilReceiver(t *testing.T) {
	t.Parallel()
	var p *Package
	if got := p.ResolvedPrefix(); got != "/usr" {
		t.Fatalf("nil.ResolvedPrefix() = %q, want %q", got, "/usr")
	}
}

// TestSupportsFlavor covers the four shape-of-input cases the build
// driver actually hits when expanding a manifest list against a
// configured flavor.
func TestSupportsFlavor(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		flavors []string
		query   string
		want    bool
	}{
		{"empty slice supports all (arch)", nil, "arch", true},
		{"empty slice supports all (debian)", nil, "debian", true},
		{"empty slice supports all (alpine)", []string{}, "alpine", true},
		{"single match", []string{"arch"}, "arch", true},
		{"single no match", []string{"arch"}, "debian", false},
		{"multi match first", []string{"arch", "debian"}, "arch", true},
		{"multi match last", []string{"arch", "debian", "alpine"}, "alpine", true},
		{"multi no match", []string{"arch", "debian"}, "alpine", false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := &Package{}
			p.Package.Flavor = tc.flavors
			got := p.SupportsFlavor(tc.query)
			if got != tc.want {
				t.Fatalf("SupportsFlavor(%v, %q) = %v, want %v",
					tc.flavors, tc.query, got, tc.want)
			}
		})
	}
}

func TestSupportsFlavorNilReceiver(t *testing.T) {
	t.Parallel()
	var p *Package
	if !p.SupportsFlavor("arch") {
		t.Fatalf("nil.SupportsFlavor(arch) = false, want true")
	}
}

// TestResolvedLibc pins the libc defaulting contract: absent means glibc
// so every pre-libc manifest keeps building natively.
func TestResolvedLibc(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		libc string
		want string
	}{
		{"empty defaults to glibc", "", LibcGlibc},
		{"explicit glibc", LibcGlibc, LibcGlibc},
		{"explicit musl", LibcMusl, LibcMusl},
		{"whitespace is trimmed", " musl ", LibcMusl},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := &Package{}
			p.Package.Libc = tc.libc
			if got := p.ResolvedLibc(); got != tc.want {
				t.Fatalf("ResolvedLibc(%q) = %q, want %q", tc.libc, got, tc.want)
			}
		})
	}
}

func TestResolvedLibcNilReceiver(t *testing.T) {
	t.Parallel()
	var p *Package
	if got := p.ResolvedLibc(); got != LibcGlibc {
		t.Fatalf("nil.ResolvedLibc() = %q, want %q", got, LibcGlibc)
	}
}

func TestLoadPackageLibc(t *testing.T) {
	t.Parallel()

	write := func(body string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "package.toml")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}

	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{
			name: "default",
			body: "[package]\nname = \"demo\"\nversion = \"1\"\n",
			want: LibcGlibc,
		},
		{
			name: "musl",
			body: "[package]\nname = \"demo\"\nversion = \"1\"\nlibc = \"musl\"\n",
			want: LibcMusl,
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pkg, err := LoadPackage(write(tc.body))
			if err != nil {
				t.Fatalf("LoadPackage: %v", err)
			}
			if got := pkg.ResolvedLibc(); got != tc.want {
				t.Fatalf("ResolvedLibc() = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("invalid", func(t *testing.T) {
		t.Parallel()
		_, err := LoadPackage(write("[package]\nname = \"demo\"\nversion = \"1\"\nlibc = \"uclibc\"\n"))
		if err == nil {
			t.Fatal("LoadPackage accepted libc = \"uclibc\"")
		}
		if !strings.Contains(err.Error(), "libc") || !strings.Contains(err.Error(), "glibc") || !strings.Contains(err.Error(), "musl") {
			t.Fatalf("error = %q, want libc + valid values", err)
		}
	})
}

// TestLoadPackageGoldenFixtures parses every TOML under testdata/ and
// verifies the Resolved* accessors yield the expected shape. This is
// the round-trip safety net: schema accessors landed in 219dca7 will
// stay correct as long as these tiny fixtures keep parsing into the
// same Package values.
func TestLoadPackageGoldenFixtures(t *testing.T) {
	t.Parallel()

	cases := []struct {
		file        string
		wantLayout  string
		wantPrefix  string
		wantFlavors []string
	}{
		{
			file:       "system_default.toml",
			wantLayout: "system",
			wantPrefix: "/usr",
		},
		{
			file:        "layout_app_compat_runtime.toml",
			wantLayout:  "compat",
			wantPrefix:  "/compat/glibc",
			wantFlavors: nil,
		},
		{
			file:        "flavors_arch_debian.toml",
			wantLayout:  "system",
			wantPrefix:  "/usr",
			wantFlavors: []string{"arch", "debian"},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join("testdata", tc.file)
			pkg, err := LoadPackage(path)
			if err != nil {
				t.Fatalf("LoadPackage(%s): %v", path, err)
			}
			if got := pkg.ResolvedLayout(); got != tc.wantLayout {
				t.Errorf("layout = %q, want %q", got, tc.wantLayout)
			}
			if got := pkg.ResolvedPrefix(); got != tc.wantPrefix {
				t.Errorf("prefix = %q, want %q", got, tc.wantPrefix)
			}
			if len(tc.wantFlavors) > 0 {
				for _, f := range tc.wantFlavors {
					if !pkg.SupportsFlavor(f) {
						t.Errorf("SupportsFlavor(%q) = false, want true", f)
					}
				}
			}
		})
	}
}

// TestLoadPackageRejectsPeacockLayout guards the retired overlay layout:
// old manifests must fail loudly instead of silently landing at /usr.
func TestLoadPackageRejectsPeacockLayout(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "package.toml")
	body := `[package]
name = "legacy"
version = "0.1.0"

[install]
layout = "peacock"
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadPackage(path)
	if err == nil {
		t.Fatal("LoadPackage() accepted layout = \"peacock\", want error")
	}
	if !strings.Contains(err.Error(), `layout = "peacock" was removed`) ||
		!strings.Contains(err.Error(), `use layout = "system"`) {
		t.Fatalf("error = %q, want a pointer to layout = \"system\"", err)
	}
}
