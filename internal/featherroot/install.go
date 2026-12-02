// Package featherroot runs ftr against a target directory tree. It is the
// shared installer used by the rootfs provider and (later) by the image
// assembler, so both install normal signed packages into a tree with the
// same code path.
//
// It deliberately does not use bwrap, chroot, sudo, mount, or a parallel
// tools root: ftr executes on the host with the host's own shell, tar, and
// curl, and writes only below the target tree. Package install hooks run on
// the host with FEATHER_PREFIX=<tree>; the hook contract is therefore part
// of this package's contract.
package featherroot

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"peacock/internal/runner"
)

// DefaultFtrPath is where the feather port installs ftr when it is not on
// PATH.
const DefaultFtrPath = "/usr/bin/ftr"

// Config describes one host-side ftr install target.
type Config struct {
	// Ftr is the ftr binary. Empty resolves PATH first, then
	// DefaultFtrPath.
	Ftr string
	// Root is the target tree. Required; must be a directory by the time
	// Install runs (Prepare creates it).
	Root string
	// DBRoot is the target's feather database. Empty defaults to
	// <Root>/var/lib/feather.
	DBRoot string
	// Keyring is the target's trusted-key directory. Empty defaults to
	// <DBRoot>/keyring.
	Keyring string
	// ConfigPath is the host-side feather.conf used for assembly. Required
	// for Sync and Install.
	ConfigPath string
	// RepoName is the [[repos]] name. Empty defaults to "peacock".
	RepoName string
	// Repo is the repository URL (file://, http://, or https://).
	Repo string
	// PubKey is the host-side minisign public key imported into the target
	// keyring. Required.
	PubKey string
	// Arch restricts resolution to one package architecture. Required for
	// Install.
	Arch string
	// AppsPrefix, CompatPrefix, and DataPrefix map the non-system layouts
	// into the target tree. Empty leaves ftr's host default, which is only
	// correct when the caller really means the host root.
	AppsPrefix   string
	CompatPrefix string
	DataPrefix   string
}

func (c *Config) normalize() error {
	if strings.TrimSpace(c.Root) == "" {
		return fmt.Errorf("featherroot: root is required")
	}
	root, err := filepath.Abs(c.Root)
	if err != nil {
		return err
	}
	c.Root = root
	if c.RepoName == "" {
		c.RepoName = "peacock"
	}
	if c.DBRoot == "" {
		c.DBRoot = filepath.Join(c.Root, "var", "lib", "feather")
	}
	if c.Keyring == "" {
		c.Keyring = filepath.Join(c.DBRoot, "keyring")
	}
	if c.AppsPrefix == "" {
		c.AppsPrefix = filepath.Join(c.Root, "apps")
	}
	if c.CompatPrefix == "" {
		c.CompatPrefix = filepath.Join(c.Root, "compat")
	}
	if c.DataPrefix == "" {
		c.DataPrefix = filepath.Join(c.Root, "data")
	}
	if c.Ftr == "" {
		if p, err := exec.LookPath("ftr"); err == nil {
			c.Ftr = p
		} else if _, statErr := os.Stat(DefaultFtrPath); statErr == nil {
			c.Ftr = DefaultFtrPath
		} else {
			return fmt.Errorf("featherroot: ftr binary not found on PATH or at %s", DefaultFtrPath)
		}
	}
	ftr, err := filepath.Abs(c.Ftr)
	if err != nil {
		return err
	}
	info, err := os.Stat(ftr)
	if err != nil {
		return fmt.Errorf("featherroot: ftr binary: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("featherroot: %s is not an executable regular file", ftr)
	}
	c.Ftr = ftr
	return nil
}

// Validate checks the fields required before the first command runs.
func (c *Config) Validate() error {
	if err := c.normalize(); err != nil {
		return err
	}
	if strings.TrimSpace(c.Repo) == "" {
		return fmt.Errorf("featherroot: repo is required")
	}
	if err := validateRepoURL(c.Repo); err != nil {
		return err
	}
	if strings.TrimSpace(c.PubKey) == "" {
		return fmt.Errorf("featherroot: pubkey is required")
	}
	pk, err := filepath.Abs(c.PubKey)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(pk); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("featherroot: public key %s is not a regular file", pk)
	}
	c.PubKey = pk
	return nil
}

// Prepare creates the target tree, writes the assembly-only feather.conf,
// and imports the repository public key into the target keyring.
func (c *Config) Prepare() error {
	if err := c.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(c.ConfigPath) == "" {
		return fmt.Errorf("featherroot: config path is required")
	}
	for _, dir := range []string{c.Root, c.DBRoot, c.Keyring, filepath.Dir(c.ConfigPath)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("featherroot: create %s: %w", dir, err)
		}
	}
	conf := fmt.Sprintf("[[repos]]\nname = %q\nurl = %q\npubkey = %q\n",
		c.RepoName, strings.TrimRight(c.Repo, "/"), c.PubKey)
	if err := os.WriteFile(c.ConfigPath, []byte(conf), 0o644); err != nil {
		return fmt.Errorf("featherroot: write config: %w", err)
	}
	return c.run("key", "add", c.PubKey)
}

// Sync refreshes the repository index into the target's sync directory.
func (c *Config) Sync() error {
	if err := c.Validate(); err != nil {
		return err
	}
	return c.run("sync")
}

// Install installs packages by name, or local .feather paths, into the
// target root. ftr resolves dependencies, verifies signatures and sha256,
// skips packages already in its DB, and runs hooks with
// FEATHER_PREFIX=<root>.
func (c *Config) Install(packages ...string) error {
	if len(packages) == 0 {
		return fmt.Errorf("featherroot: no packages requested")
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(c.Arch) == "" {
		return fmt.Errorf("featherroot: arch is required to install packages")
	}
	args := []string{
		"install",
		"--root", c.Root,
		"--arch", c.Arch,
		"--apps-prefix", c.AppsPrefix,
		"--compat-prefix", c.CompatPrefix,
		"--data-prefix", c.DataPrefix,
	}
	for _, pkg := range packages {
		if strings.HasPrefix(pkg, "/") {
			if !strings.HasSuffix(pkg, ".feather") {
				return fmt.Errorf("featherroot: local package %q is not a .feather archive", pkg)
			}
			if fi, err := os.Stat(pkg); err != nil || !fi.Mode().IsRegular() {
				return fmt.Errorf("featherroot: archive %s is not a regular file", pkg)
			}
		} else if err := ValidatePackageName(pkg); err != nil {
			return err
		}
		args = append(args, pkg)
	}
	return c.run(args...)
}

// InstallPath installs one local .feather archive. Kept separate from
// Install so callers cannot accidentally pass an option-like name.
func (c *Config) InstallPath(archive string) error {
	if !filepath.IsAbs(archive) {
		return fmt.Errorf("featherroot: archive path must be absolute: %q", archive)
	}
	if fi, err := os.Stat(archive); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("featherroot: archive %s is not a regular file", archive)
	}
	return c.Install(archive)
}

// List returns the installed set as "<name>-<version>" entries, matching
// ftr's DB directory names. ftr prints "<name> <version>"; joining the two
// fields with "-" reconstructs the DB name even when the name or version
// contains dashes.
func (c *Config) List() ([]string, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	out, err := c.output("list")
	if err != nil {
		return nil, err
	}
	var pkgs []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		switch len(fields) {
		case 1:
			pkgs = append(pkgs, fields[0])
		default:
			pkgs = append(pkgs, strings.Join(fields[:2], "-"))
		}
	}
	return pkgs, nil
}

// InstalledPackages reads the target feather DB manifests and returns the
// authoritative name/version pairs. It is used to assert that the requested
// package set is actually present; ftr's DB is the runtime authority.
func (c *Config) InstalledPackages() ([]Installed, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return ReadDB(c.DBRoot)
}

// ReadDB reads every installed package manifest under <dbRoot>/local. A
// missing DB is an empty set: an overlay upper has no packages until
// something is installed. Callers that require a populated DB check that
// separately.
func ReadDB(dbRoot string) ([]Installed, error) {
	local := filepath.Join(dbRoot, "local")
	entries, err := os.ReadDir(local)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("featherroot: read DB %s: %w", local, err)
	}
	var out []Installed
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(local, entry.Name(), "manifest.toml"))
		if err != nil {
			return nil, fmt.Errorf("featherroot: read DB manifest for %s: %w", entry.Name(), err)
		}
		var m dbManifest
		if err := toml.Unmarshal(data, &m); err != nil {
			return nil, fmt.Errorf("featherroot: parse DB manifest for %s: %w", entry.Name(), err)
		}
		if m.Package.Name == "" || m.Package.Version == "" {
			return nil, fmt.Errorf("featherroot: DB entry %s has no package name/version", entry.Name())
		}
		provides := make([]string, 0, len(m.Provides))
		for name := range m.Provides {
			provides = append(provides, name)
		}
		sort.Strings(provides)
		out = append(out, Installed{Name: m.Package.Name, Version: m.Package.Version, Provides: provides})
	}
	return out, nil
}

// Installed is one package recorded in the target feather DB.
type Installed struct {
	Name     string
	Version  string
	Provides []string
}

type dbManifest struct {
	Package struct {
		Name    string `toml:"name"`
		Version string `toml:"version"`
	} `toml:"package"`
	Provides map[string]string `toml:"provides"`
}

func (c *Config) run(args ...string) error {
	cmd := c.command(args...)
	return runner.RunCmd(cmd)
}

func (c *Config) output(args ...string) (string, error) {
	cmd := c.command(args...)
	return runner.RunOutput(cmd)
}

func (c *Config) command(args ...string) *exec.Cmd {
	cmd := exec.Command(c.Ftr, args...)
	cmd.Env = append(os.Environ(),
		"FTR_CONFIG="+c.ConfigPath,
		"FTR_DB_ROOT="+c.DBRoot,
		"FTR_KEYRING="+c.Keyring,
	)
	return cmd
}

func validateRepoURL(repo string) error {
	for _, scheme := range []string{"file://", "http://", "https://"} {
		if strings.HasPrefix(repo, scheme) {
			if strings.TrimSpace(strings.TrimPrefix(repo, scheme)) == "" {
				return fmt.Errorf("featherroot: repo %q has no location", repo)
			}
			return nil
		}
	}
	return fmt.Errorf("featherroot: unsupported repo URL %q (want file://, http://, or https://)", repo)
}

// ValidatePackageName rejects names that ftr would parse as options or
// that cannot name a repository package.
func ValidatePackageName(pkg string) error {
	if strings.TrimSpace(pkg) == "" {
		return fmt.Errorf("featherroot: empty package name")
	}
	if strings.HasPrefix(pkg, "-") {
		return fmt.Errorf("featherroot: package name %q must not start with '-'", pkg)
	}
	if strings.ContainsAny(pkg, " \t\r\n/") {
		return fmt.Errorf("featherroot: invalid package name %q", pkg)
	}
	return nil
}
