package manifest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConstraintsFor(t *testing.T) {
	t.Parallel()

	pkg := &Package{}
	pkg.Native.Constraints = map[string]map[string]string{
		"*": {
			"glibc": ">=2.34",
			"mesa":  "<25",
		},
		"void": {
			"gnome-shell": ">=48,<49",
			"mesa":        ">=24",
		},
	}

	void := pkg.ConstraintsFor("void")
	if got := void["gnome-shell"]; got != ">=48,<49" {
		t.Fatalf("void gnome-shell = %q, want >=48,<49", got)
	}
	if got := void["glibc"]; got != ">=2.34" {
		t.Fatalf("void glibc = %q, want the wildcard entry", got)
	}
	if got := void["mesa"]; got != ">=24" {
		t.Fatalf("void mesa = %q, want the flavor override", got)
	}

	arch := pkg.ConstraintsFor("arch")
	if got := arch["glibc"]; got != ">=2.34" {
		t.Fatalf("arch glibc = %q, want the wildcard entry", got)
	}
	if got := arch["mesa"]; got != "<25" {
		t.Fatalf("arch mesa = %q, want the wildcard entry", got)
	}
	if _, ok := arch["gnome-shell"]; ok {
		t.Fatal("arch inherited a void-only constraint")
	}
}

func TestConstraintsForNilReceiver(t *testing.T) {
	t.Parallel()

	var pkg *Package
	if got := pkg.ConstraintsFor("void"); got != nil {
		t.Fatalf("nil.ConstraintsFor() = %v, want nil", got)
	}
	if got := (&Package{}).ConstraintsFor("void"); got != nil {
		t.Fatalf("empty.ConstraintsFor() = %v, want nil", got)
	}
}

func TestLoadPackageConstraints(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "package.toml")
	body := `[package]
name = "demo"
version = "1.0"

[native.constraints."*"]
glibc = ">=2.34"
mesa = "<25"

[native.constraints.void]
gnome-shell = ">=48,<49"
mesa = ">=24"
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	pkg, err := LoadPackage(path)
	if err != nil {
		t.Fatal(err)
	}
	cons := pkg.ConstraintsFor("void")
	if len(cons) != 3 {
		t.Fatalf("void constraints = %v, want 3 merged entries", cons)
	}
	if cons["gnome-shell"] != ">=48,<49" || cons["mesa"] != ">=24" || cons["glibc"] != ">=2.34" {
		t.Fatalf("void constraints = %v", cons)
	}
	arch := pkg.ConstraintsFor("arch")
	if len(arch) != 2 || arch["mesa"] != "<25" || arch["glibc"] != ">=2.34" {
		t.Fatalf("arch constraints = %v", arch)
	}
}
