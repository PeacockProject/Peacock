// Package rootfs owns the Peacock build-rootfs artifact contract.
//
// A build rootfs is a versioned, digest-addressed directory tree consumed
// by the sandbox runner. It is deliberately separate from the runtime base
// rootfs used by the image assembler: the build rootfs carries a compiler,
// build tools, public keyring material, and a native feather DB; the
// runtime base does not.
//
// Layout on disk:
//
//	<work>/rootfs/<arch>/
//	    rootfs.toml        manifest (arch, version, sha256, package set, packages)
//	    rootfs.toml.sig    optional Ed25519 signature over rootfs.toml
//	    rootfs.pub         optional public key written by `rootfs sign`
//	    tree/              normalized rootfs, owned by the build user
//
// The tree is "normalized" because bwrap maps the invoking user to root
// inside its user namespace. A root-owned tree copied from a chroot cannot
// be used directly: overlayfs exposes unmapped gids as 65534 and fake root
// cannot modify lower files.
package rootfs

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"peacock/internal/featherroot"
	"peacock/internal/runner"
)

const (
	// ManifestName is the manifest file inside a rootfs artifact dir.
	ManifestName = "rootfs.toml"
	// SignatureName is the detached signature of ManifestName.
	SignatureName = "rootfs.toml.sig"
	// PublicKeyName is the optional public key written by Sign.
	PublicKeyName = "rootfs.pub"
	// TreeName is the extracted/normalized tree inside the artifact dir.
	TreeName = "tree"
	// MarkerName records the tree digest inside tree/.
	MarkerName = ".peacock-rootfs"

	// DefaultPackageDB is the native feather database path, relative to
	// the tree root. ftr is the only package authority in a build rootfs.
	DefaultPackageDB = "var/lib/feather"

	FormatDirectory = "directory"
)

// Manifest is the rootfs artifact descriptor.
type Manifest struct {
	Rootfs Info `toml:"rootfs"`
}

// Provenance records how a build rootfs was produced. Every field is
// optional so older manifests still load; normal build rootfs manifests
// carry the toolchain versions that produced the package set.
type Provenance struct {
	BuildRootfs string   `toml:"build_rootfs,omitempty"`
	Toolchain   []string `toml:"toolchain,omitempty"`
	BuiltAt     string   `toml:"built_at,omitempty"`
}

// Info describes one rootfs artifact.
type Info struct {
	Name    string `toml:"name"`
	Arch    string `toml:"arch"`
	Version string `toml:"version"`
	Format  string `toml:"format"`
	SHA256  string `toml:"sha256"`
	Created string `toml:"created"`

	// PackageSet names the packages requested from the repository when the
	// tree was assembled, e.g. ["feather", "bash", "coreutils"]. It is audit
	// metadata, not a dependency resolver.
	PackageSet []string `toml:"package_set,omitempty"`
	// PackageDB is the native feather DB path relative to the tree root.
	// Normal build rootfs artifacts use DefaultPackageDB.
	PackageDB string `toml:"package_db,omitempty"`
	// Repo is the normal per-arch feather repository the packages were
	// installed from.
	Repo string `toml:"repo,omitempty"`
	// Packages is the authoritative installed set for audit. ftr's DB
	// remains the runtime authority.
	Packages   []string    `toml:"packages,omitempty"`
	Provenance *Provenance `toml:"provenance,omitempty"`
}

// DefaultDir returns the conventional artifact dir for an arch.
func DefaultDir(workDir, arch string) string {
	return filepath.Join(workDir, "rootfs", arch)
}

// TreePath returns the normalized tree path inside an artifact dir.
func TreePath(dir string) string { return filepath.Join(dir, TreeName) }

// ManifestPath returns the manifest path inside an artifact dir.
func ManifestPath(dir string) string { return filepath.Join(dir, ManifestName) }

// Load reads <dir>/rootfs.toml.
func Load(dir string) (*Manifest, error) {
	data, err := os.ReadFile(ManifestPath(dir))
	if err != nil {
		return nil, fmt.Errorf("rootfs: read manifest: %w", err)
	}
	var m Manifest
	if err := toml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("rootfs: parse %s: %w", ManifestPath(dir), err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// Save writes <dir>/rootfs.toml.
func (m *Manifest) Save(dir string) error {
	if err := m.Validate(); err != nil {
		return err
	}
	data, err := toml.Marshal(m)
	if err != nil {
		return fmt.Errorf("rootfs: marshal manifest: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(ManifestPath(dir), data, 0o644)
}

// Validate checks the fields the build path relies on.
func (m *Manifest) Validate() error {
	if m == nil {
		return fmt.Errorf("rootfs: nil manifest")
	}
	if m.Rootfs.Name == "" {
		return fmt.Errorf("rootfs: manifest has no rootfs.name")
	}
	if m.Rootfs.Arch == "" {
		return fmt.Errorf("rootfs: manifest has no rootfs.arch")
	}
	if m.Rootfs.Version == "" {
		return fmt.Errorf("rootfs: manifest has no rootfs.version")
	}
	if m.Rootfs.Format == "" {
		m.Rootfs.Format = FormatDirectory
	}
	if m.Rootfs.Format != FormatDirectory {
		return fmt.Errorf("rootfs: unsupported format %q (only %q)", m.Rootfs.Format, FormatDirectory)
	}
	if len(m.Rootfs.SHA256) != 64 {
		return fmt.Errorf("rootfs: manifest sha256 must be 64 hex chars")
	}
	if _, err := hex.DecodeString(m.Rootfs.SHA256); err != nil {
		return fmt.Errorf("rootfs: manifest sha256 is not hex: %w", err)
	}
	if m.Rootfs.PackageDB != "" {
		if err := validateRelativePath(m.Rootfs.PackageDB); err != nil {
			return fmt.Errorf("rootfs: package_db %q: %w", m.Rootfs.PackageDB, err)
		}
	}
	for i, name := range m.Rootfs.PackageSet {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("rootfs: package_set[%d] is empty", i)
		}
	}
	return nil
}

// validateRelativePath accepts a clean non-empty path below the tree
// root. It is used for manifest paths such as package_db.
func validateRelativePath(p string) error {
	if p == "" {
		return fmt.Errorf("path is empty")
	}
	if filepath.IsAbs(p) {
		return fmt.Errorf("must be relative to the tree root")
	}
	clean := filepath.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("must stay inside the tree root")
	}
	return nil
}

// TreeDigest computes a deterministic digest of a normalized rootfs tree.
// It hashes relative path, mode, and for non-directories size and file
// content (or symlink target). Directory sizes are filesystem metadata and
// are excluded so a tree extracted from a published tarball verifies on any
// filesystem. Volatile files that the sandbox replaces or that package
// managers rewrite are excluded so a prepare/verify pair is stable.
//
// Some tree entries are execute-only (setuid helpers such as
// dbus-daemon-launch-helper). Their content cannot be hashed by the
// unprivileged build user, so the digest records an "unreadable" marker
// instead. Tampering with those files is detected only through metadata.
func TreeDigest(root string) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	err = filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			if os.IsPermission(walkErr) {
				rel, relErr := filepath.Rel(root, path)
				if relErr == nil {
					fmt.Fprintf(h, "%s\x00unreadable-dir\x00", filepath.ToSlash(rel))
					return nil
				}
			}
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if excluded(rel) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		fmt.Fprintf(h, "%s\x00%s\x00", rel, info.Mode().String())
		if !info.IsDir() {
			fmt.Fprintf(h, "%d\x00", info.Size())
		}
		switch {
		case info.Mode().IsRegular():
			f, err := os.Open(path)
			if err != nil {
				if os.IsPermission(err) {
					_, _ = io.WriteString(h, "unreadable\x00")
					return nil
				}
				return err
			}
			_, copyErr := io.Copy(h, f)
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			return closeErr
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			_, _ = io.WriteString(h, target)
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("rootfs: digest %s: %w", root, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// within reports whether path is dir or lives inside it.
func within(path, dir string) bool {
	return strings.HasPrefix(path+string(os.PathSeparator), dir+string(os.PathSeparator))
}

func excluded(rel string) bool {
	switch rel {
	case MarkerName, ManifestName, SignatureName, PublicKeyName,
		"etc/resolv.conf", "etc/mtab":
		return true
	}
	for _, prefix := range []string{
		"proc/", "sys/", "dev/", "run/", "tmp/",
		"var/cache/feather/", "var/lib/feather/sync/", "var/log/",
	} {
		if strings.HasPrefix(rel, prefix) {
			return true
		}
	}
	return false
}

// Prepare normalizes a source tree (usually an existing root-owned chroot)
// into <dir>/tree and writes a manifest. It is a transitional import path
// for fixtures and existing trees; the supported provider will assemble the
// tree from ftr packages. It uses sudo only when the source cannot be copied
// as the current user; this is a provisioning command, not part of the build
// core.
func Prepare(src, dir, arch, version string, packages []string) (*Manifest, error) {
	if strings.TrimSpace(src) == "" {
		return nil, fmt.Errorf("rootfs: source is required")
	}
	src, err := filepath.Abs(src)
	if err != nil {
		return nil, err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if src == dir || within(src, dir) || within(dir, src) {
		return nil, fmt.Errorf("rootfs: source and destination overlap: %s -> %s", src, dir)
	}
	if fi, err := os.Stat(src); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("rootfs: source %s is not a directory", src)
	}
	if err := rejectMounts(src); err != nil {
		return nil, err
	}
	if err := rejectMounts(dir); err != nil {
		return nil, err
	}

	if err := removeTree(dir); err != nil {
		return nil, fmt.Errorf("rootfs: clear %s: %w", dir, err)
	}
	tree := TreePath(dir)
	if err := os.MkdirAll(tree, 0o755); err != nil {
		return nil, err
	}

	// Copy with -a to preserve modes/symlinks. Prefer plain cp; fall back to
	// sudo for a root-owned chroot (the normal provisioning case). The plain
	// attempt's diagnostics are expected noise for a root-owned source.
	cp := exec.Command("cp", "-a", src+string(os.PathSeparator)+".", tree)
	cp.Stdout = io.Discard
	cp.Stderr = io.Discard
	if err := runner.RunCmdDirect(cp); err != nil {
		runner.Logln("rootfs: source is not readable by the build user; copying as root")
		if err := runSudo("cp", "-a", src+string(os.PathSeparator)+".", tree); err != nil {
			return nil, fmt.Errorf("rootfs: copy %s: %w", src, err)
		}
	}

	uid, gid := os.Getuid(), os.Getgid()
	if err := runPrivileged("chown", "-R", fmt.Sprintf("%d:%d", uid, gid), tree); err != nil {
		return nil, fmt.Errorf("rootfs: normalize ownership: %w", err)
	}
	// The source root is often mode 0555; the build user needs to create
	// the digest marker and overlay copy-ups.
	if err := runPrivileged("chmod", "u+rwx", tree); err != nil {
		return nil, fmt.Errorf("rootfs: make tree writable: %w", err)
	}
	clearPseudoDirs(tree)

	digest, err := TreeDigest(tree)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tree, MarkerName), []byte(digest+"\n"), 0o644); err != nil {
		return nil, fmt.Errorf("rootfs: write digest marker: %w", err)
	}

	m := &Manifest{Rootfs: Info{
		Name:     "peacock-build-rootfs",
		Arch:     arch,
		Version:  version,
		Format:   FormatDirectory,
		SHA256:   digest,
		Created:  time.Now().UTC().Format(time.RFC3339),
		Packages: packages,
	}}
	if err := m.Save(dir); err != nil {
		return nil, err
	}
	return m, nil
}

// BuildOptions describes a package-set rootfs assembly.
type BuildOptions struct {
	// Arch is the target architecture (x86_64, aarch64, armv7, armv7h).
	Arch string
	// Version is the artifact version. Empty uses the date-based default.
	Version string
	// Name is the rootfs artifact name. Empty uses the first package-set
	// member.
	Name string
	// PackageSet is the requested package list, e.g. ["feather", "bash",
	// "coreutils"]. It is installed as ordinary packages, not a
	// metapackage.
	PackageSet []string
	// Repo is the signed per-arch feather repository URL.
	Repo string
	// RepoName is the repository name in feather.conf. Empty uses
	// "peacock".
	RepoName string
	// PubKey is the host-side repository minisign public key. It is
	// imported into the target keyring and copied into the tree.
	PubKey string
	// Ftr overrides the ftr binary path. Empty resolves PATH first.
	Ftr string
	// BuildRootfs and Toolchain are optional audit provenance from the
	// caller. When Toolchain is empty, gcc/binutils/glibc entries are
	// derived from the installed set.
	BuildRootfs string
	Toolchain   []string
}

// Build assembles a fresh rootfs artifact by installing a signed package set
// into a tree with ftr. It is a generic installer: there is no stage,
// profile, bootstrap branch, or distro package manager, and it never uses
// sudo, chroot, bwrap, or mount.
//
// The tree is assembled in a temporary directory next to dir, normalized,
// digested, and only then moved into place. Signing is a separate step.
func Build(dir string, opts BuildOptions) (*Manifest, error) {
	if strings.TrimSpace(opts.Arch) == "" {
		return nil, fmt.Errorf("rootfs: arch is required")
	}
	switch opts.Arch {
	case "x86_64", "aarch64", "armv7", "armv7h":
	default:
		return nil, fmt.Errorf("rootfs: unsupported arch %q (want x86_64, aarch64, armv7, or armv7h)", opts.Arch)
	}
	if len(opts.PackageSet) == 0 {
		return nil, fmt.Errorf("rootfs: at least one package is required")
	}
	for _, pkg := range opts.PackageSet {
		if err := featherroot.ValidatePackageName(pkg); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(opts.Repo) == "" {
		return nil, fmt.Errorf("rootfs: repo is required")
	}
	if strings.TrimSpace(opts.PubKey) == "" {
		return nil, fmt.Errorf("rootfs: pubkey is required")
	}
	if strings.TrimSpace(opts.RepoName) == "" {
		opts.RepoName = "peacock"
	}

	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(parent, "."+filepath.Base(dir)+".build-")
	if err != nil {
		return nil, fmt.Errorf("rootfs: create assembly dir: %w", err)
	}
	defer os.RemoveAll(tmp)

	tree := filepath.Join(tmp, TreeName)
	if err := os.MkdirAll(tree, 0o755); err != nil {
		return nil, err
	}

	inst := featherroot.Config{
		Ftr:        opts.Ftr,
		Root:       tree,
		ConfigPath: filepath.Join(tmp, "feather.conf"),
		RepoName:   opts.RepoName,
		Repo:       opts.Repo,
		PubKey:     opts.PubKey,
		Arch:       opts.Arch,
	}
	if err := inst.Prepare(); err != nil {
		return nil, err
	}

	fmt.Printf("Syncing %s for %s...\n", opts.Repo, opts.Arch)
	if err := inst.Sync(); err != nil {
		return nil, fmt.Errorf("rootfs: sync repo: %w", err)
	}
	fmt.Printf("Installing %s...\n", strings.Join(opts.PackageSet, ", "))
	if err := inst.Install(opts.PackageSet...); err != nil {
		return nil, fmt.Errorf("rootfs: install package set: %w", err)
	}

	installed, err := inst.InstalledPackages()
	if err != nil {
		return nil, err
	}
	installedNames := make(map[string]bool, len(installed))
	for _, p := range installed {
		installedNames[p.Name] = true
	}
	for _, required := range opts.PackageSet {
		if !installedNames[required] {
			return nil, fmt.Errorf("rootfs: requested package %q is not installed", required)
		}
	}
	packages, err := inst.List()
	if err != nil {
		return nil, err
	}
	if err := rejectDistroState(tree); err != nil {
		return nil, err
	}

	// The in-tree runtime repo config points at the normal per-arch
	// repository and at the public key copied inside the tree. These are
	// public files; the private signing key never enters the tree.
	keyName := opts.RepoName + ".pub"
	runtimeKey := filepath.Join(tree, "etc", "feather", "keys", keyName)
	if err := copyPublicKey(inst.PubKey, runtimeKey); err != nil {
		return nil, err
	}
	runtimeConf := fmt.Sprintf("[[repos]]\nname = %q\nurl = %q\npubkey = %q\n",
		opts.RepoName, strings.TrimRight(inst.Repo, "/"), "/etc/feather/keys/"+keyName)
	if err := os.WriteFile(filepath.Join(tree, "etc", "feather", "feather.conf"), []byte(runtimeConf), 0o644); err != nil {
		return nil, fmt.Errorf("rootfs: write runtime feather.conf: %w", err)
	}

	if err := cleanTree(tree); err != nil {
		return nil, err
	}
	if err := ensureUsrMergeLinks(tree); err != nil {
		return nil, err
	}
	if err := normalizeOwnership(tree); err != nil {
		return nil, err
	}
	digest, err := TreeDigest(tree)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tree, MarkerName), []byte(digest+"\n"), 0o644); err != nil {
		return nil, fmt.Errorf("rootfs: write digest marker: %w", err)
	}

	name := opts.Name
	if name == "" {
		name = opts.PackageSet[0]
	}
	now := time.Now().UTC()
	toolchain := append([]string(nil), opts.Toolchain...)
	if len(toolchain) == 0 {
		for _, p := range installed {
			switch p.Name {
			case "gcc", "binutils", "glibc":
				toolchain = append(toolchain, p.Name+"-"+p.Version)
			}
		}
		sort.Strings(toolchain)
	}
	m := &Manifest{Rootfs: Info{
		Name:       name,
		Arch:       opts.Arch,
		Version:    ParseVersion(opts.Version),
		Format:     FormatDirectory,
		SHA256:     digest,
		Created:    now.Format(time.RFC3339),
		PackageSet: append([]string(nil), opts.PackageSet...),
		PackageDB:  DefaultPackageDB,
		Repo:       strings.TrimRight(inst.Repo, "/"),
		Packages:   SortedPackages(packages),
		Provenance: &Provenance{
			BuildRootfs: opts.BuildRootfs,
			Toolchain:   toolchain,
			BuiltAt:     now.Format(time.RFC3339),
		},
	}}
	if err := m.Save(tmp); err != nil {
		return nil, err
	}

	// Replace the previous artifact only after the new tree is complete.
	if err := os.RemoveAll(dir); err != nil {
		return nil, fmt.Errorf("rootfs: replace %s: %w", dir, err)
	}
	if err := os.Rename(tmp, dir); err != nil {
		return nil, fmt.Errorf("rootfs: publish %s: %w", dir, err)
	}
	return m, nil
}

// cleanTree removes volatile assembly state from an installed tree.
// Package caches and logs are not part of the artifact; the feather sync
// index stays so the sandbox can install dependencies offline.
func cleanTree(tree string) error {
	clearPseudoDirs(tree)
	for _, rel := range []string{"var/cache/feather", "var/log"} {
		p := filepath.Join(tree, filepath.FromSlash(rel))
		fi, err := os.Lstat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("rootfs: inspect %s: %w", rel, err)
		}
		if !fi.IsDir() {
			continue
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return fmt.Errorf("rootfs: read %s: %w", rel, err)
		}
		for _, entry := range entries {
			if err := os.RemoveAll(filepath.Join(p, entry.Name())); err != nil {
				return fmt.Errorf("rootfs: clean %s: %w", rel, err)
			}
		}
	}
	for _, rel := range []string{"etc/resolv.conf", "etc/mtab"} {
		if err := os.Remove(filepath.Join(tree, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("rootfs: remove %s: %w", rel, err)
		}
	}
	return nil
}

// ensureUsrMergeLinks finishes the usr-merge contract for trees assembled
// from packages that install into /usr. The sandbox follows these relative
// links when it seeds its overlay, and scripts with #!/bin/sh need /bin even
// when the payload only populated /usr/bin. Existing real directories (for
// example glibc's x86_64 /lib64) are left alone.
func ensureUsrMergeLinks(tree string) error {
	links := []struct{ name, target string }{
		{"bin", "usr/bin"},
		{"sbin", "usr/sbin"},
		{"lib", "usr/lib"},
	}
	if !isDirPath(filepath.Join(tree, "lib64")) {
		links = append(links, struct{ name, target string }{"lib64", "usr/lib"})
	}
	for _, link := range links {
		if !isDirPath(filepath.Join(tree, filepath.FromSlash(link.target))) {
			continue
		}
		path := filepath.Join(tree, link.name)
		if _, err := os.Lstat(path); err == nil {
			continue
		}
		if err := os.Symlink(link.target, path); err != nil {
			return fmt.Errorf("rootfs: create usr-merge link %s: %w", link.name, err)
		}
	}
	return nil
}

func isDirPath(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func copyPublicKey(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("rootfs: read public key: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return fmt.Errorf("rootfs: write public key: %w", err)
	}
	return nil
}

// Verify checks the manifest marker and optionally recomputes the full tree
// digest. full=false is the fast path used by every build; run full=true
// once after provisioning or before publishing.
func Verify(dir string, full bool) (*Manifest, error) {
	m, err := Load(dir)
	if err != nil {
		return nil, err
	}
	tree := TreePath(dir)
	if fi, err := os.Stat(tree); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("rootfs: tree missing at %s", tree)
	}
	marker, err := os.ReadFile(filepath.Join(tree, MarkerName))
	if err != nil {
		return nil, fmt.Errorf("rootfs: digest marker missing in %s (run rootfs build, or rootfs prepare for fixtures): %w", tree, err)
	}
	got := strings.TrimSpace(string(marker))
	if got != m.Rootfs.SHA256 {
		return nil, fmt.Errorf("rootfs: digest marker %s does not match manifest %s", got, m.Rootfs.SHA256)
	}
	if full {
		actual, err := TreeDigest(tree)
		if err != nil {
			return nil, err
		}
		if actual != m.Rootfs.SHA256 {
			return nil, fmt.Errorf("rootfs: tree digest %s does not match manifest %s", actual, m.Rootfs.SHA256)
		}
	}
	return m, nil
}

// VerifyForBuild is the strict check the sandbox runs before creating an
// overlay from a build rootfs. It verifies the digest marker, optionally
// the manifest signature, the requested arch and package set, the native
// feather DB, ftr's privilege state, and that no distro or guest-flavor
// state leaked into the tree.
//
// This is intentionally stricter than Verify: a generic rootfs artifact
// may load for inspection, but only a PeacockOS build rootfs with a
// populated feather DB is usable for building.
func VerifyForBuild(dir, arch string, requiredPackages []string, requireSignature bool) (*Manifest, error) {
	if strings.TrimSpace(arch) == "" {
		return nil, fmt.Errorf("rootfs: arch is required")
	}
	m, err := Verify(dir, false)
	if err != nil {
		return nil, err
	}
	info := m.Rootfs
	if info.Arch != arch {
		return nil, fmt.Errorf("rootfs: arch %q does not match requested %q", info.Arch, arch)
	}
	if requireSignature {
		if err := VerifySignature(dir, ""); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(info.Repo) == "" {
		return nil, fmt.Errorf("rootfs: manifest has no repo")
	}
	if strings.TrimSpace(info.PackageDB) == "" {
		return nil, fmt.Errorf("rootfs: manifest has no package_db")
	}
	if info.PackageDB != DefaultPackageDB {
		return nil, fmt.Errorf("rootfs: package_db = %q, want %q", info.PackageDB, DefaultPackageDB)
	}
	if len(info.PackageSet) == 0 {
		return nil, fmt.Errorf("rootfs: manifest has no package_set")
	}
	for _, required := range requiredPackages {
		required = strings.TrimSpace(required)
		if required == "" {
			continue
		}
		if !containsString(info.PackageSet, required) {
			return nil, fmt.Errorf("rootfs: package_set %v does not include required %q", info.PackageSet, required)
		}
	}
	if len(info.Packages) == 0 {
		return nil, fmt.Errorf("rootfs: manifest has no installed packages")
	}

	tree := TreePath(dir)
	dbLocal := filepath.Join(tree, filepath.FromSlash(info.PackageDB), "local")
	entries, err := os.ReadDir(dbLocal)
	if err != nil {
		return nil, fmt.Errorf("rootfs: feather DB missing at %s: %w", dbLocal, err)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("rootfs: feather DB %s is empty", dbLocal)
	}

	ftrPath := filepath.Join(tree, "usr", "bin", "ftr")
	fi, err := os.Stat(ftrPath)
	if err != nil {
		return nil, fmt.Errorf("rootfs: ftr missing at %s: %w", ftrPath, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("rootfs: %s is not a regular file", ftrPath)
	}
	perm := fi.Mode().Perm()
	if perm&0o111 == 0 {
		return nil, fmt.Errorf("rootfs: %s is not executable", ftrPath)
	}
	if fi.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		return nil, fmt.Errorf("rootfs: %s must not be setuid/setgid (mode %04o)", ftrPath, perm)
	}
	if perm&0o002 != 0 {
		return nil, fmt.Errorf("rootfs: %s must not be world-writable (mode %04o)", ftrPath, perm)
	}
	caps, err := hasFileCapabilities(ftrPath)
	if err != nil {
		return nil, fmt.Errorf("rootfs: inspect ftr capabilities: %w", err)
	}
	if caps {
		return nil, fmt.Errorf("rootfs: %s must not have file capabilities", ftrPath)
	}

	if err := rejectDistroState(tree); err != nil {
		return nil, err
	}
	return m, nil
}

// rejectDistroState refuses a tree carrying a distro package manager or a
// guest flavor payload. ftr is the only package authority in a PeacockOS
// build rootfs.
func rejectDistroState(tree string) error {
	for _, rel := range forbiddenBuildRootfsPaths {
		path := filepath.Join(tree, filepath.FromSlash(rel))
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("rootfs: build rootfs must not contain %s", rel)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("rootfs: inspect %s: %w", rel, err)
		}
	}
	return nil
}

// forbiddenBuildRootfsPaths are distro package-manager and guest-flavor
// paths that must never appear in a PeacockOS build rootfs. ftr is the
// only package authority.
var forbiddenBuildRootfsPaths = []string{
	"etc/pacman.conf",
	"etc/pacman.d",
	"var/lib/pacman",
	"var/cache/pacman",
	"flavors",
	"etc/apk",
	"var/lib/apk",
	"var/cache/apk",
	"etc/apt",
	"var/lib/dpkg",
	"var/cache/apt",
	"usr/bin/pacman",
	"usr/bin/apk",
	"usr/bin/apt",
	"usr/bin/apt-get",
	"usr/bin/dpkg",
}

func containsString(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

// Sign writes <dir>/rootfs.toml.sig and <dir>/rootfs.pub using an Ed25519
// private key. The key file is base64 of either a 32-byte seed or the
// 64-byte private key.
func Sign(dir, keyPath string) error {
	priv, err := LoadPrivateKey(keyPath)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(ManifestPath(dir))
	if err != nil {
		return fmt.Errorf("rootfs: read manifest: %w", err)
	}
	sig := ed25519.Sign(priv, data)
	if err := os.WriteFile(filepath.Join(dir, SignatureName), []byte(base64.StdEncoding.EncodeToString(sig)+"\n"), 0o644); err != nil {
		return err
	}
	pub := priv.Public().(ed25519.PublicKey)
	return os.WriteFile(filepath.Join(dir, PublicKeyName), []byte(base64.StdEncoding.EncodeToString(pub)+"\n"), 0o644)
}

// VerifySignature checks <dir>/rootfs.toml.sig against pubKeyPath. When
// pubKeyPath is empty, <dir>/rootfs.pub is used.
func VerifySignature(dir, pubKeyPath string) error {
	if pubKeyPath == "" {
		pubKeyPath = filepath.Join(dir, PublicKeyName)
	}
	pub, err := LoadPublicKey(pubKeyPath)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(ManifestPath(dir))
	if err != nil {
		return fmt.Errorf("rootfs: read manifest: %w", err)
	}
	sigData, err := os.ReadFile(filepath.Join(dir, SignatureName))
	if err != nil {
		return fmt.Errorf("rootfs: read signature: %w", err)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigData)))
	if err != nil {
		return fmt.Errorf("rootfs: decode signature: %w", err)
	}
	if !ed25519.Verify(pub, data, sig) {
		return fmt.Errorf("rootfs: signature verification failed")
	}
	return nil
}

// Keygen writes a new Ed25519 keypair. Private is mode 0600.
func Keygen(dir string) (privPath, pubPath string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	privPath = filepath.Join(dir, "rootfs.key")
	pubPath = filepath.Join(dir, "rootfs.pub")
	if err := os.WriteFile(privPath, []byte(base64.StdEncoding.EncodeToString(priv)+"\n"), 0o600); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(pubPath, []byte(base64.StdEncoding.EncodeToString(pub)+"\n"), 0o644); err != nil {
		return "", "", err
	}
	return privPath, pubPath, nil
}

// LoadPrivateKey reads a base64 Ed25519 seed or private key.
func LoadPrivateKey(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("rootfs: read private key: %w", err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, fmt.Errorf("rootfs: decode private key: %w", err)
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, fmt.Errorf("rootfs: private key must be %d-byte seed or %d-byte key, got %d", ed25519.SeedSize, ed25519.PrivateKeySize, len(raw))
	}
}

// LoadPublicKey reads a base64 raw Ed25519 public key.
func LoadPublicKey(path string) (ed25519.PublicKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("rootfs: read public key: %w", err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, fmt.Errorf("rootfs: decode public key: %w", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("rootfs: public key must be %d bytes, got %d", ed25519.PublicKeySize, len(raw))
	}
	return ed25519.PublicKey(raw), nil
}

// SortedPackages returns packages in stable order (for manifests).
func SortedPackages(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func runSudo(args ...string) error {
	cmd := exec.Command("sudo", args...)
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()
	return runner.RunCmdDirect(cmd)
}

// runPrivileged tries a provisioning command as the current user, then with
// sudo. The plain attempt's diagnostics are discarded: a root-owned source
// tree is the normal provisioning case, not an error worth showing.
func runPrivileged(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := runner.RunCmdDirect(cmd); err == nil {
		return nil
	}
	return runSudo(append([]string{name}, args...)...)
}

func clearPseudoDirs(tree string) {
	for _, name := range []string{"proc", "sys", "dev", "run", "tmp"} {
		p := filepath.Join(tree, name)
		if fi, err := os.Lstat(p); err == nil && fi.IsDir() {
			entries, _ := os.ReadDir(p)
			for _, e := range entries {
				_ = os.RemoveAll(filepath.Join(p, e.Name()))
			}
		}
		_ = os.MkdirAll(p, 0o755)
	}
}

// rejectMounts refuses to copy through a mounted pseudo-filesystem. The
// source is normally a chroot; a stale /proc or /sys mount inside it would
// otherwise be copied (or removed through) as ordinary directories.
func rejectMounts(root string) error {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	root = filepath.Clean(root)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		mnt := unescapeMount(fields[4])
		if mnt == root || strings.HasPrefix(mnt, root+string(os.PathSeparator)) {
			return fmt.Errorf("rootfs: %s is mounted; unmount it before preparing a rootfs", mnt)
		}
	}
	return nil
}

func unescapeMount(s string) string {
	repl := strings.NewReplacer(
		`\040`, " ",
		`\011`, "\t",
		`\012`, "\n",
		`\134`, `\`,
	)
	return repl.Replace(s)
}

func removeTree(path string) error {
	if path == "" {
		return nil
	}
	if err := os.RemoveAll(path); err == nil {
		return nil
	}
	// A previous root-owned prepare can leave files the build user cannot
	// remove. Fall back to sudo; this is provisioning, not the build core.
	return runSudo("rm", "-rf", path)
}

// ParseVersion is a small helper for CLI callers that want the conventional
// date-based version when --version is omitted.
func ParseVersion(s string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return time.Now().UTC().Format("20060102")
}

// DigestPrefix shortens a digest for logs.
func DigestPrefix(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[:12]
}

// ParsePackages splits a comma-separated package list, dropping empties.
func ParsePackages(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
