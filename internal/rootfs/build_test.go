package rootfs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const stubFtrScript = `#!/bin/sh
set -eu
: "${FTR_DB_ROOT:?}"
: "${FTR_KEYRING:?}"
if [ -n "${FTR_STUB_LOG:-}" ]; then
  printf '%s\n' "$*" >> "$FTR_STUB_LOG"
fi
mkdir -p "$FTR_DB_ROOT" "$FTR_KEYRING"
cmd=${1:?}
shift

install_pkg() {
  pkg=$1
  if [ -n "${FTR_STUB_SKIP:-}" ] && [ "$pkg" = "$FTR_STUB_SKIP" ]; then
    return 0
  fi
  if [ -n "${FTR_STUB_FAIL:-}" ] && [ "$pkg" = "$FTR_STUB_FAIL" ]; then
    echo "stub failure for $pkg" >&2
    return 1
  fi
  mkdir -p "$root/usr/share/stub" "$root/usr/bin" "$root/etc"
  printf 'payload %s\n' "$pkg" > "$root/usr/share/stub/$pkg"
  printf '#!/bin/sh\nexit 0\n' > "$root/usr/bin/ftr"
  chmod 0755 "$root/usr/bin/ftr"
  d="$FTR_DB_ROOT/local/$pkg-1.0-1"
  mkdir -p "$d"
  printf '[package]\nname = "%s"\nversion = "1.0-1"\n' "$pkg" > "$d/manifest.toml"
  printf 'fixed\n' > "$d/installed.txt"
  : > "$d/files"
  if [ -n "${FTR_STUB_FORBID:-}" ]; then
    : > "$root/etc/pacman.conf"
  fi
}

case "$cmd" in
  key)
    sub=${1:-}
    shift || true
    if [ "$sub" = add ]; then
      cp "$1" "$FTR_KEYRING/stub.pub"
    fi
    ;;
  sync)
    mkdir -p "$FTR_DB_ROOT/sync/demo"
    printf '[[package]]\n' > "$FTR_DB_ROOT/sync/demo/index.toml"
    printf 'sig\n' > "$FTR_DB_ROOT/sync/demo/index.toml.sig"
    ;;
  install)
    root=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --root) root=$2; shift 2 ;;
        --arch|--apps-prefix|--compat-prefix|--data-prefix) shift 2 ;;
        *) break ;;
      esac
    done
    for pkg in "$@"; do install_pkg "$pkg"; done
    mkdir -p "$root/var/log" "$root/var/cache/feather" "$root/tmp"
    printf 'log\n' > "$root/var/log/messages"
    printf 'cache\n' > "$root/var/cache/feather/pkg"
    printf 'junk\n' > "$root/tmp/junk"
    printf 'nameserver 127.0.0.1\n' > "$root/etc/resolv.conf"
    ;;
  list)
    for d in "$FTR_DB_ROOT"/local/*; do
      [ -d "$d" ] || continue
      b=$(basename "$d")
      printf '%s %s\n' "${b%-*}" "${b##*-}"
    done
    ;;
  *)
    echo "stub ftr: unknown command $cmd" >&2
    exit 2
    ;;
esac
`

func stubFtr(t *testing.T) (ftr, pubKey, logPath string) {
	t.Helper()
	dir := t.TempDir()
	ftr = filepath.Join(dir, "ftr")
	if err := os.WriteFile(ftr, []byte(stubFtrScript), 0o755); err != nil {
		t.Fatal(err)
	}
	pubKey = filepath.Join(dir, "peacock.pub")
	if err := os.WriteFile(pubKey, []byte("untrusted comment: stub key\nSTUBKEY\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	logPath = filepath.Join(dir, "ftr.log")
	t.Setenv("FTR_STUB_LOG", logPath)
	return ftr, pubKey, logPath
}

func buildOptions(ftr, pubKey string) BuildOptions {
	return BuildOptions{
		Arch:       "x86_64",
		Version:    "20261201",
		Name:       "peacock-build",
		PackageSet: []string{"feather", "zlib"},
		Repo:       "file:///srv/peacock/x86_64",
		RepoName:   "peacock",
		PubKey:     pubKey,
		Ftr:        ftr,
	}
}

func TestBuildPackageSet(t *testing.T) {
	ftr, pubKey, logPath := stubFtr(t)
	out := filepath.Join(t.TempDir(), "artifact")

	m, err := Build(out, buildOptions(ftr, pubKey))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if m.Rootfs.Name != "peacock-build" {
		t.Errorf("name = %q", m.Rootfs.Name)
	}
	if m.Rootfs.Arch != "x86_64" || m.Rootfs.Version != "20261201" {
		t.Errorf("arch/version = %q/%q", m.Rootfs.Arch, m.Rootfs.Version)
	}
	if m.Rootfs.PackageDB != DefaultPackageDB {
		t.Errorf("package_db = %q", m.Rootfs.PackageDB)
	}
	if m.Rootfs.Repo != "file:///srv/peacock/x86_64" {
		t.Errorf("repo = %q", m.Rootfs.Repo)
	}
	if got := strings.Join(m.Rootfs.PackageSet, ","); got != "feather,zlib" {
		t.Errorf("package_set = %q", got)
	}
	wantPkgs := []string{"feather-1.0-1", "zlib-1.0-1"}
	if got := strings.Join(m.Rootfs.Packages, ","); got != strings.Join(wantPkgs, ",") {
		t.Errorf("packages = %v, want %v", m.Rootfs.Packages, wantPkgs)
	}
	if m.Rootfs.Provenance == nil || m.Rootfs.Provenance.BuiltAt == "" {
		t.Errorf("missing provenance: %+v", m.Rootfs.Provenance)
	}
	if _, err := Verify(out, true); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if _, err := VerifyForBuild(out, "x86_64", []string{"feather"}, false); err != nil {
		t.Fatalf("VerifyForBuild: %v", err)
	}

	tree := TreePath(out)
	for _, rel := range []string{
		"usr/share/stub/feather",
		"usr/share/stub/zlib",
		"usr/bin/ftr",
		"etc/feather/feather.conf",
		"etc/feather/keys/peacock.pub",
		"var/lib/feather/local/feather-1.0-1/manifest.toml",
		"var/lib/feather/sync/demo/index.toml",
	} {
		if _, err := os.Stat(filepath.Join(tree, filepath.FromSlash(rel))); err != nil {
			t.Errorf("missing %s: %v", rel, err)
		}
	}
	conf, err := os.ReadFile(filepath.Join(tree, "etc/feather/feather.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(conf), `url = "file:///srv/peacock/x86_64"`) ||
		!strings.Contains(string(conf), `pubkey = "/etc/feather/keys/peacock.pub"`) {
		t.Errorf("runtime feather.conf = %q", conf)
	}
	key, err := os.ReadFile(filepath.Join(tree, "etc/feather/keys/peacock.pub"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(key), "STUBKEY") {
		t.Errorf("runtime pubkey = %q", key)
	}

	// Volatile assembly state is removed; the sync index stays.
	for _, rel := range []string{"var/log/messages", "var/cache/feather/pkg", "tmp/junk", "etc/resolv.conf"} {
		if _, err := os.Stat(filepath.Join(tree, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Errorf("%s was not removed (err=%v)", rel, err)
		}
	}

	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"key add ", "sync", "install --root ", "--arch x86_64", "feather zlib"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("ftr log missing %q:\n%s", want, log)
		}
	}
}

func TestBuildDigestIsDeterministic(t *testing.T) {
	ftr, pubKey, _ := stubFtr(t)
	root := t.TempDir()
	first := filepath.Join(root, "one")
	second := filepath.Join(root, "two")
	m1, err := Build(first, buildOptions(ftr, pubKey))
	if err != nil {
		t.Fatalf("Build one: %v", err)
	}
	m2, err := Build(second, buildOptions(ftr, pubKey))
	if err != nil {
		t.Fatalf("Build two: %v", err)
	}
	if m1.Rootfs.SHA256 != m2.Rootfs.SHA256 {
		t.Errorf("digests differ: %s != %s", m1.Rootfs.SHA256, m2.Rootfs.SHA256)
	}
}

func TestBuildRejectsMissingPackage(t *testing.T) {
	ftr, pubKey, _ := stubFtr(t)
	t.Setenv("FTR_STUB_SKIP", "feather")
	out := filepath.Join(t.TempDir(), "artifact")
	_, err := Build(out, buildOptions(ftr, pubKey))
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("Build error = %v, want missing package", err)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Errorf("failed build left artifact %s", out)
	}
}

func TestBuildCleansUpOnInstallFailure(t *testing.T) {
	ftr, pubKey, _ := stubFtr(t)
	t.Setenv("FTR_STUB_FAIL", "zlib")
	parent := t.TempDir()
	out := filepath.Join(parent, "artifact")
	_, err := Build(out, buildOptions(ftr, pubKey))
	if err == nil || !strings.Contains(err.Error(), "install package set") {
		t.Fatalf("Build error = %v, want install failure", err)
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("failed build left entries in %s: %v", parent, entries)
	}
}

func TestBuildRejectsDistroState(t *testing.T) {
	ftr, pubKey, _ := stubFtr(t)
	t.Setenv("FTR_STUB_FORBID", "1")
	out := filepath.Join(t.TempDir(), "artifact")
	_, err := Build(out, buildOptions(ftr, pubKey))
	if err == nil || !strings.Contains(err.Error(), "must not contain etc/pacman.conf") {
		t.Fatalf("Build error = %v, want distro-state rejection", err)
	}
}

func TestBuildValidation(t *testing.T) {
	ftr, pubKey, _ := stubFtr(t)
	base := buildOptions(ftr, pubKey)
	cases := []struct {
		name string
		opts BuildOptions
		want string
	}{
		{"arch", func() BuildOptions { o := base; o.Arch = ""; return o }(), "arch is required"},
		{"arch unknown", func() BuildOptions { o := base; o.Arch = "riscv64"; return o }(), "unsupported arch"},
		{"packages", func() BuildOptions { o := base; o.PackageSet = nil; return o }(), "at least one package"},
		{"package name", func() BuildOptions { o := base; o.PackageSet = []string{"-e"}; return o }(), "must not start"},
		{"repo", func() BuildOptions { o := base; o.Repo = ""; return o }(), "repo is required"},
		{"scheme", func() BuildOptions { o := base; o.Repo = "ftp://example.test/repo"; return o }(), "unsupported repo URL"},
		{"pubkey", func() BuildOptions { o := base; o.PubKey = ""; return o }(), "pubkey is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Build(filepath.Join(t.TempDir(), "artifact"), tc.opts)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}
