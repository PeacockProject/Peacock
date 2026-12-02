package featherroot

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadDBMissing(t *testing.T) {
	got, err := ReadDB(t.TempDir())
	if err != nil {
		t.Fatalf("ReadDB: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ReadDB = %v, want empty", got)
	}
}

func TestReadDBProvides(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "local", "gcc-15.2.0-1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `[package]
name = "gcc"
version = "15.2.0-1"

[provides]
cc = "*"
"libgcc.so" = "1"
`
	if err := os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := ReadDB(root)
	if err != nil {
		t.Fatalf("ReadDB: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("ReadDB = %+v, want one entry", got)
	}
	if got[0].Name != "gcc" || got[0].Version != "15.2.0-1" {
		t.Fatalf("entry = %+v", got[0])
	}
	want := []string{"cc", "libgcc.so"}
	if len(got[0].Provides) != len(want) {
		t.Fatalf("provides = %v, want %v", got[0].Provides, want)
	}
	for i := range want {
		if got[0].Provides[i] != want[i] {
			t.Fatalf("provides = %v, want %v", got[0].Provides, want)
		}
	}
}
