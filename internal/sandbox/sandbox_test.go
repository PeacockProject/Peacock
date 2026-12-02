package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testRootfs builds a minimal user-owned rootfs tree.
func testRootfs(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"etc", "usr/bin", "usr/lib", "var/lib", "proc", "sys", "dev", "run", "tmp"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func testRunner(t *testing.T, opts Options) *Runner {
	t.Helper()
	if opts.Rootfs == "" {
		opts.Rootfs = testRootfs(t)
	}
	if opts.HostWork == "" {
		opts.HostWork = t.TempDir()
	}
	if opts.Bwrap == "" {
		opts.Bwrap = "/bin/true"
	}
	r, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func containsSeq(args []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(args); i++ {
		match := true
		for j := range seq {
			if args[i+j] != seq[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func TestArgsCore(t *testing.T) {
	root := testRootfs(t)
	work := t.TempDir()
	r := testRunner(t, Options{
		Rootfs:   root,
		HostWork: work,
		Network:  true,
		Env:      map[string]string{"FOO": "bar"},
	})

	args := r.args([]string{"true"}, RunOptions{})
	checks := [][]string{
		{"--die-with-parent"},
		{"--new-session"},
		{"--unshare-all"},
		{"--share-net"},
		{"--uid", "0"},
		{"--gid", "0"},
		{"--hostname", "peacock-build"},
		{"--clearenv"},
		{"--overlay-src", root},
		{"--overlay", r.upper, r.overlayWD, "/"},
		{"--proc", "/proc"},
		{"--dev", "/dev"},
		{"--ro-bind", "/sys", "/sys"},
		{"--tmpfs", "/tmp"},
		{"--tmpfs", "/run"},
		{"--bind", work, "/work"},
		{"--setenv", "FOO", "bar"},
		{"--chdir", "/work"},
		{"--", "true"},
	}
	for _, seq := range checks {
		if !containsSeq(args, seq...) {
			t.Errorf("args missing %q\nargs: %v", seq, args)
		}
	}
}

func TestArgsNoNetwork(t *testing.T) {
	r := testRunner(t, Options{Network: false})
	args := r.args([]string{"true"}, RunOptions{})
	if containsSeq(args, "--share-net") {
		t.Fatalf("isolated sandbox must not pass --share-net: %v", args)
	}
	if !containsSeq(args, "--unshare-all") {
		t.Fatalf("isolated sandbox must unshare all namespaces: %v", args)
	}
}

func TestArgsRunDir(t *testing.T) {
	r := testRunner(t, Options{})
	args := r.args([]string{"true"}, RunOptions{Dir: "/work/build/x"})
	if !containsSeq(args, "--chdir", "/work/build/x", "--") {
		t.Fatalf("args missing custom chdir: %v", args)
	}
}

func TestArgsExtraBinds(t *testing.T) {
	roDir := t.TempDir()
	rwDir := t.TempDir()
	r := testRunner(t, Options{
		ExtraBinds: []Bind{
			{Source: roDir, Target: "/ro", ReadOnly: true},
			{Source: rwDir, Target: "/rw"},
		},
	})
	args := r.args([]string{"true"}, RunOptions{})
	if !containsSeq(args, "--ro-bind", roDir, "/ro") {
		t.Fatalf("missing read-only bind: %v", args)
	}
	if !containsSeq(args, "--bind", rwDir, "/rw") {
		t.Fatalf("missing read-write bind: %v", args)
	}
}

func TestArgsRunBinds(t *testing.T) {
	roFile := filepath.Join(t.TempDir(), "dep.feather")
	if err := os.WriteFile(roFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := testRunner(t, Options{})
	args := r.args([]string{"true"}, RunOptions{
		Binds: []Bind{{Source: roFile, Target: "/run/dep.feather", ReadOnly: true}},
	})
	if !containsSeq(args, "--ro-bind", roFile, "/run/dep.feather") {
		t.Fatalf("missing per-run bind: %v", args)
	}
}

func TestEnvArgsSortedAndFiltered(t *testing.T) {
	got := envArgs(map[string]string{
		"B": "2",
		"A": "1",
		"":  "skip",
		"C": "bad\x00value",
	})
	want := []string{"--setenv", "A", "1", "--setenv", "B", "2"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("envArgs = %q, want %q", got, want)
	}
}

func TestSandboxPathTargetSymlinks(t *testing.T) {
	root := testRootfs(t)
	if err := os.MkdirAll(filepath.Join(root, "run/systemd/resolve"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/run/systemd/resolve/stub-resolv.conf", filepath.Join(root, "etc/resolv.conf")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../proc/self/mounts", filepath.Join(root, "etc/mtab")); err != nil {
		t.Fatal(err)
	}

	if got, want := sandboxPathTarget("/etc/resolv.conf", root), "/run/systemd/resolve/stub-resolv.conf"; got != want {
		t.Fatalf("absolute symlink target = %q, want %q", got, want)
	}
	if got, want := sandboxPathTarget("/etc/mtab", root), "/proc/self/mounts"; got != want {
		t.Fatalf("relative symlink target = %q, want %q", got, want)
	}
	if got, want := sandboxPathTarget("/etc/hosts", root), "/etc/hosts"; got != want {
		t.Fatalf("regular path = %q, want %q", got, want)
	}
}

func TestRemoveTreeMode000(t *testing.T) {
	state := t.TempDir()
	work := filepath.Join(state, "work")
	nested := filepath.Join(work, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// overlayfs creates these mode-000; cleanup must chmod before reading.
	if err := os.Chmod(nested, 0o000); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(work, 0o000); err != nil {
		t.Fatal(err)
	}
	if err := removeTree(work); err != nil {
		t.Fatalf("removeTree: %v", err)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Fatalf("work dir still exists: %v", err)
	}
}

func TestPrefixBuffer(t *testing.T) {
	p := &prefixBuffer{limit: 8}
	n, err := p.Write([]byte("0123456789"))
	if err != nil || n != 10 {
		t.Fatalf("Write = %d, %v; want 10, nil", n, err)
	}
	if !p.contains("01234567") {
		t.Fatalf("prefix missing first 8 bytes")
	}
	if p.contains("89") {
		t.Fatalf("prefix kept bytes beyond limit")
	}
}

func TestNewValidation(t *testing.T) {
	if _, err := New(Options{HostWork: t.TempDir(), Bwrap: "/bin/true"}); err == nil {
		t.Fatal("New accepted an empty rootfs")
	}
	if _, err := New(Options{Rootfs: filepath.Join(t.TempDir(), "missing"), HostWork: t.TempDir(), Bwrap: "/bin/true"}); err == nil {
		t.Fatal("New accepted a missing rootfs")
	}
	if _, err := New(Options{Rootfs: testRootfs(t), Bwrap: "/bin/true"}); err == nil {
		t.Fatal("New accepted an empty work dir")
	}
}
