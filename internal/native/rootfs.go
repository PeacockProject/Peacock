package native

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"peacock/internal/pipeline"
	"peacock/internal/runner"
)

// RootfsOptions selects or creates the flavor root used for a native build.
type RootfsOptions struct {
	Flavor    string
	Arch      string
	WorkDir   string
	PortsRoot string

	// Rootfs is an explicit existing directory. When set, the builder uses
	// it in place and never bootstraps or extracts anything.
	Rootfs string
	// RootfsURL/SHA256 override the blueprint archive (useful for x86_64 or
	// a locally mirrored tarball).
	RootfsURL    string
	RootfsSHA256 string
	// Bootstrap is auto, blueprint, distro, or rootfs.
	Bootstrap string
	// Rebuild removes an existing native root before creating it again.
	Rebuild bool
}

const nativeRootMarker = ".peacock-native-root"

// EnsureRootfs returns a flavor root for opts, creating it when needed.
//
// The default (auto) source is the flavor's own install blueprint: its
// [archive] URL + sha256 pin the exact rootfs the device installer uses, so
// native packages are built against the same userland the device runs. For
// arch/debian/alpine the existing distro bootstrap is a fallback when a
// blueprint archive is unavailable.
func EnsureRootfs(ctx context.Context, opts RootfsOptions) (string, error) {
	if opts.Rootfs != "" {
		abs, err := filepath.Abs(opts.Rootfs)
		if err != nil {
			return "", err
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			return "", fmt.Errorf("--rootfs %s is not a directory", abs)
		}
		if !rootLooksValid(abs) {
			return "", fmt.Errorf("--rootfs %s does not look like a distro root (no etc/ + usr/ or bin/)", abs)
		}
		return abs, nil
	}
	if opts.WorkDir == "" {
		return "", fmt.Errorf("native build requires a work directory")
	}

	root := filepath.Join(opts.WorkDir, "native-root", opts.Flavor, opts.Arch)
	if !opts.Rebuild && rootMarkerMatches(root, opts.Flavor, opts.Arch) {
		runner.Logf("Using native root %s\n", root)
		return root, nil
	}
	if opts.Rebuild {
		if err := removeNativeRoot(root); err != nil {
			return "", err
		}
	}

	bootstrap := strings.TrimSpace(opts.Bootstrap)
	if bootstrap == "" {
		bootstrap = "auto"
	}

	url := strings.TrimSpace(opts.RootfsURL)
	sha := strings.TrimSpace(opts.RootfsSHA256)

	if bootstrap == "rootfs" {
		return "", fmt.Errorf("--bootstrap=rootfs requires --rootfs")
	}
	if bootstrap == "distro" {
		return bootstrapDistroRoot(ctx, opts, root)
	}
	if bootstrap != "auto" && bootstrap != "blueprint" {
		return "", fmt.Errorf("invalid --bootstrap %q (auto|blueprint|distro|rootfs)", bootstrap)
	}

	if url == "" {
		u, s, err := blueprintArchive(opts.PortsRoot, opts.Flavor, opts.Arch)
		if err != nil {
			if bootstrap == "blueprint" {
				return "", err
			}
			if canDistroBootstrap(opts.Flavor) {
				runner.Logf("No usable blueprint archive for %s/%s (%v); using the distro bootstrap\n", opts.Flavor, opts.Arch, err)
				return bootstrapDistroRoot(ctx, opts, root)
			}
			return "", fmt.Errorf("%w (pass --rootfs-url/--rootfs-sha256 or --rootfs)", err)
		}
		url, sha = u, s
	}
	if sha == "" {
		runner.Logf("warning: no sha256 for %s; the native root is unverified\n", url)
	}

	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("creating native root %s: %w", root, err)
	}
	archive, err := fetchArchive(ctx, opts.WorkDir, url, sha)
	if err != nil {
		return "", err
	}
	if err := extractRoot(archive, root); err != nil {
		return "", err
	}
	if err := finalizeRoot(root, opts.Flavor, opts.Arch, url, sha); err != nil {
		return "", err
	}
	return root, nil
}

func bootstrapDistroRoot(ctx context.Context, opts RootfsOptions, root string) (string, error) {
	if !canDistroBootstrap(opts.Flavor) {
		return "", fmt.Errorf("flavor %q has no distro bootstrap; use a blueprint archive, --rootfs-url, or --rootfs", opts.Flavor)
	}
	if err := removeNativeRoot(root); err != nil {
		return "", err
	}
	runner.Logf("Bootstrapping %s/%s with the distro's own tooling at %s\n", opts.Flavor, opts.Arch, root)
	if err := pipeline.BootstrapBaseChroot(ctx, opts.Flavor, root, opts.Arch, nil); err != nil {
		return "", fmt.Errorf("bootstrap %s/%s: %w", opts.Flavor, opts.Arch, err)
	}
	if err := finalizeRoot(root, opts.Flavor, opts.Arch, "distro-bootstrap", ""); err != nil {
		return "", err
	}
	return root, nil
}

func canDistroBootstrap(flavor string) bool {
	switch flavor {
	case "arch", "debian", "alpine":
		return true
	default:
		return false
	}
}

// blueprintArchive reads blueprints/<flavor>/install.toml and returns its
// pinned [archive] URL + sha256. The URL is only usable for the arch the
// blueprint was written for (aarch64); other arches need an explicit source.
func blueprintArchive(portsRoot, flavor, arch string) (string, string, error) {
	if portsRoot == "" {
		return "", "", fmt.Errorf("ports root is not set")
	}
	if NormalizeArch(arch) != "aarch64" {
		return "", "", fmt.Errorf("blueprint archives are pinned for aarch64, not %s", arch)
	}
	path := filepath.Join(portsRoot, "blueprints", flavor, "install.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", fmt.Errorf("read %s: %w", path, err)
	}
	var bp struct {
		Archive struct {
			URL    string `toml:"url"`
			SHA256 string `toml:"sha256"`
		} `toml:"archive"`
	}
	if err := toml.Unmarshal(data, &bp); err != nil {
		return "", "", fmt.Errorf("parse %s: %w", path, err)
	}
	url := strings.TrimSpace(bp.Archive.URL)
	sha := strings.TrimSpace(bp.Archive.SHA256)
	if url == "" {
		return "", "", fmt.Errorf("%s has no [archive].url", path)
	}
	return url, sha, nil
}

func fetchArchive(ctx context.Context, workDir, url, sha string) (string, error) {
	cacheDir := filepath.Join(workDir, "native-cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", fmt.Errorf("create native cache: %w", err)
	}
	name := strings.ToLower(strings.TrimSpace(sha))
	if name == "" {
		name = sanitizeFilename(filepath.Base(url))
	}
	dest := filepath.Join(cacheDir, name+archiveExt(url))
	if sha != "" {
		if ok, _ := fileSHA256Matches(dest, sha); ok {
			runner.Logf("Using cached rootfs archive %s\n", dest)
			return dest, nil
		}
	} else if _, err := os.Stat(dest); err == nil {
		return dest, nil
	}

	runner.Logf("Downloading flavor rootfs %s\n", url)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("download %s: HTTP %s", url, resp.Status)
	}

	tmp := dest + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, h), resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		os.Remove(tmp)
		return "", fmt.Errorf("download %s: %w", url, copyErr)
	}
	if closeErr != nil {
		os.Remove(tmp)
		return "", closeErr
	}
	got := hex.EncodeToString(h.Sum(nil))
	if sha != "" && !strings.EqualFold(got, sha) {
		os.Remove(tmp)
		return "", fmt.Errorf("rootfs digest mismatch for %s: got %s, want %s", url, got, sha)
	}
	if err := os.Rename(tmp, dest); err != nil {
		return "", err
	}
	runner.Logf("Verified rootfs archive %s (sha256 %s)\n", dest, got)
	return dest, nil
}

func extractRoot(archive, root string) error {
	runner.Logf("Extracting %s -> %s\n", archive, root)
	cmd := exec.Command("sudo", "tar", "-xpf", archive, "-C", root, "--numeric-owner")
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()
	if err := runner.RunCmd(cmd); err != nil {
		return fmt.Errorf("extract %s: %w", archive, err)
	}
	if !rootLooksValid(root) {
		return fmt.Errorf("extracted root %s is not an FHS root (no etc/ + usr/ or bin/)", root)
	}
	return nil
}

func rootLooksValid(root string) bool {
	if !dirExists(filepath.Join(root, "etc")) {
		return false
	}
	return dirExists(filepath.Join(root, "usr")) || dirExists(filepath.Join(root, "bin"))
}

func finalizeRoot(root, flavor, arch, source, sha string) error {
	for _, d := range []string{"etc", "proc", "sys", "dev", "run", "var/tmp", "usr/sbin"} {
		if err := sudoMkdirAll(filepath.Join(root, d)); err != nil {
			return err
		}
	}
	_ = runner.RunCmd(exec.Command("sudo", "chmod", "1777", filepath.Join(root, "tmp"), filepath.Join(root, "var", "tmp")))

	if err := sudoRemove(filepath.Join(root, "etc", "resolv.conf")); err != nil {
		return err
	}
	if err := writeRootFile(root, "etc/resolv.conf", bestResolvConf(), 0o644); err != nil {
		return err
	}
	if err := writeRootFile(root, "etc/hosts", "127.0.0.1 localhost\n::1 localhost\n", 0o644); err != nil {
		return err
	}
	// Debian policy hook: never try to start services while building in a
	// chroot. apt's invoke-rc.d honors this and exits 101.
	if err := writeRootFile(root, "usr/sbin/policy-rc.d", "#!/bin/sh\nexit 101\n", 0o755); err != nil {
		return err
	}

	marker := fmt.Sprintf("flavor=%s\narch=%s\nsource=%s\nsha256=%s\n", flavor, arch, source, sha)
	if err := writeRootFile(root, nativeRootMarker, marker, 0o644); err != nil {
		return err
	}
	return nil
}

func rootMarkerMatches(root, flavor, arch string) bool {
	data, err := os.ReadFile(filepath.Join(root, nativeRootMarker))
	if err != nil {
		return false
	}
	text := string(data)
	return strings.Contains(text, "flavor="+flavor+"\n") && strings.Contains(text, "arch="+arch+"\n")
}

func removeNativeRoot(root string) error {
	clean := filepath.Clean(root)
	if clean == "/" || !strings.Contains(clean, string(filepath.Separator)+"native-root"+string(filepath.Separator)) {
		return fmt.Errorf("refusing to remove unexpected native root path %q", root)
	}
	if _, err := os.Stat(clean); os.IsNotExist(err) {
		return nil
	}
	cmd := exec.Command("sudo", "rm", "-rf", clean)
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()
	return runner.RunCmd(cmd)
}

func writeRootFile(root, rel, content string, mode os.FileMode) error {
	dst := filepath.Join(root, rel)
	if err := sudoMkdirAll(filepath.Dir(dst)); err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "peacock-native-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	cmd := exec.Command("sudo", "install", "-m", fmt.Sprintf("%04o", mode.Perm()), tmpName, dst)
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()
	return runner.RunCmd(cmd)
}

func sudoMkdirAll(path string) error {
	cmd := exec.Command("sudo", "mkdir", "-p", path)
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()
	return runner.RunCmd(cmd)
}

func sudoRemove(path string) error {
	cmd := exec.Command("sudo", "rm", "-f", path)
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()
	return runner.RunCmd(cmd)
}

func fileSHA256Matches(path, want string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	return strings.EqualFold(hex.EncodeToString(h.Sum(nil)), strings.TrimSpace(want)), nil
}

func archiveExt(url string) string {
	lower := strings.ToLower(url)
	for _, ext := range []string{".tar.gz", ".tgz", ".tar.xz", ".tar.zst", ".tar.bz2", ".tar"} {
		if strings.Contains(lower, ext) {
			return ext
		}
	}
	return ".tar"
}

func sanitizeFilename(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "rootfs"
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		default:
			return '_'
		}
	}, s)
}

// bestResolvConf mirrors the build chroot's resolver provisioning: prefer
// real upstreams, never the 127.0.0.53 stub, and fall back to public DNS.
func bestResolvConf() string {
	for _, src := range []string{"/run/systemd/resolve/resolv.conf", "/etc/resolv.conf"} {
		data, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		if resolvHasRealNameserver(data) {
			return string(data)
		}
	}
	return "nameserver 1.1.1.1\nnameserver 8.8.8.8\n"
}

func resolvHasRealNameserver(data []byte) bool {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "nameserver" {
			ip := fields[1]
			if !strings.HasPrefix(ip, "127.") && ip != "::1" {
				return true
			}
		}
	}
	return false
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
