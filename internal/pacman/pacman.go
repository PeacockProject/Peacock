package pacman

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"peacock/internal/runner"
	"strings"
)

// GenerateConfig generates a basic pacman.conf for the target
func GenerateConfigContent(arch string) string {
	// Simple pacman.conf template
	// We use standard Arch Linux ARM mirrors for ARM builds
	if arch == "armv7" {
		arch = "armv7h"
	}

	// Arch Linux ARM has no geo-CDN like mainline Arch's
	// geo.mirror.pkgbuild.com — the canonical mirror.archlinuxarm.org is a
	// redirector that load-balances to regional mirrors, several of which
	// are dead or <1 byte/sec (it sent us to nj.us, which stalls builds).
	// So we list a curated failover set, fastest-first (measured): pacman
	// tries each Server top-down per repo and moves to the next when one
	// errors or stalls past libcurl's low-speed timeout. The redirector
	// stays last as a catch-all. Refresh this list if mirrors rot.
	armServers := `Server = https://de3.mirror.archlinuxarm.org/$arch/$repo
Server = https://ca.us.mirror.archlinuxarm.org/$arch/$repo
Server = http://mirror.archlinuxarm.org/$arch/$repo`

	conf := `
[options]
HoldPkg     = pacman glibc
Architecture = %s
CheckSpace
SigLevel    = Never

[core]
` + armServers + `

[extra]
` + armServers + `

[alarm]
` + armServers + `

[aur]
` + armServers + `
`
	// Adjust for x86_64
	if arch == "x86_64" {
		conf = `
[options]
HoldPkg     = pacman glibc
Architecture = auto
CheckSpace
SigLevel    = DatabaseOptional
LocalFileSigLevel = Never

[core]
Include = /etc/pacman.d/mirrorlist

[extra]
Include = /etc/pacman.d/mirrorlist
`
	}

	if arch != "x86_64" {
		conf = fmt.Sprintf(conf, arch)
	}
	return conf
}

func GenerateConfig(target string, arch string) error {
	conf := GenerateConfigContent(arch)

	confPath := filepath.Join(target, "etc", "pacman.conf")
	if err := os.MkdirAll(filepath.Dir(confPath), 0755); err != nil {
		return err
	}

	return os.WriteFile(confPath, []byte(conf), 0644)
}

// Install installs packages into the target root
// Install installs packages into the target root
// If execRoot is non-empty, the command is executed inside that chroot.
// NOTE: When using execRoot, verify that target and configFile paths are valid INSIDE that chroot.
func Install(target string, configFile string, packages []string, cacheDir string, skipScripts bool, execRoot string) error {
	if len(packages) == 0 {
		return nil
	}

	// Ensure target exists (on host, so we can mount into it if needed)
	if execRoot == "" {
		if err := os.MkdirAll(target, 0755); err != nil {
			return err
		}
	}

	// Create Pacman DB and Cache directories (on host)
	// If execRoot is used, these paths refer to host paths that must be mapped or exist inside.
	// For now, we assume simple host usage or caller-managed mounts.
	// But actually, if we are running INSIDE execRoot, we can't easily mkdir from host unless paths match.
	// We'll skip mkdirs if execRoot is set, assuming the environment is prepared or pacman handles it.
	if execRoot == "" {
		dbPath := filepath.Join(target, "var", "lib", "pacman")
		cachePath := filepath.Join(target, "var", "cache", "pacman", "pkg")
		if err := os.MkdirAll(dbPath, 0755); err != nil {
			return err
		}
		if err := os.MkdirAll(cachePath, 0755); err != nil {
			return err
		}
	}

	baseArgs := []string{
		"-r", target,
		"--noconfirm",
		"--config", configFile,
		"--overwrite", "*",
	}
	if skipScripts {
		baseArgs = append(baseArgs, "--noscriptlet")
	}
	if cacheDir != "" {
		baseArgs = append(baseArgs, "--cachedir", cacheDir)
	}

	run := func(extraArgs []string) error {
		args := append(append([]string{}, baseArgs...), extraArgs...)
		var cmd *exec.Cmd
		if execRoot != "" {
			// Run inside chroot
			// sudo chroot execRoot pacman ...
			chrootArgs := append([]string{"chroot", execRoot, "pacman"}, args...)
			cmd = exec.Command("sudo", chrootArgs...)
		} else {
			cmd = exec.Command("sudo", append([]string{"pacman"}, args...)...)
		}
		cmd.Stdin = os.Stdin
		cmd.Stdout = runner.LogWriter()
		cmd.Stderr = runner.LogWriter()
		return runner.RunCmd(cmd)
	}

	// Keep the chroot updated before package install. This prevents mirror 404s
	// caused by stale dependency resolution in long-lived build roots.
	if err := run([]string{"-Syyu"}); err != nil {
		fmt.Fprintf(runner.LogWriter(), "pacman sync-upgrade failed, retrying once...\n")
		if err2 := run([]string{"-Syyu"}); err2 != nil {
			return err2
		}
	}

	installArgs := append([]string{"-Syy"}, packages...)
	if err := run(installArgs); err != nil {
		// Mirrors can race while metadata/package files rotate; retry once with fresh sync.
		fmt.Fprintf(runner.LogWriter(), "pacman install failed, retrying once...\n")
		return run(installArgs)
	}
	return nil
}

// InstallLocal installs local package files (pacman -U)
func InstallLocal(target string, configFile string, packageFiles []string, cacheDir string, skipScripts bool, execRoot string) error {
	if len(packageFiles) == 0 {
		return nil
	}

	args := []string{
		"-r", target,
		"--noconfirm",
		"--config", configFile,
		"-U",
	}
	if skipScripts {
		args = append(args, "--noscriptlet")
	}
	if cacheDir != "" {
		args = append(args, "--cachedir", cacheDir)
	}
	args = append(args, packageFiles...)

	var cmd *exec.Cmd
	if execRoot != "" {
		chrootArgs := append([]string{"chroot", execRoot, "pacman"}, args...)
		cmd = exec.Command("sudo", chrootArgs...)
	} else {
		cmd = exec.Command("sudo", append([]string{"pacman"}, args...)...)
	}

	cmd.Stdin = os.Stdin
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()

	return runner.RunCmd(cmd)
}

// SanitizeForSandbox prepares a rootfs pacman.conf for use inside a user
// namespace. It comments out DownloadUser (the named user is not mapped in
// the sandbox) but leaves Include paths untouched: unlike the legacy chroot
// path, those paths are valid inside the sandbox as written.
func SanitizeForSandbox(data []byte) []byte {
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "DownloadUser") {
			out = append(out, "#"+line)
			continue
		}
		out = append(out, line)
	}
	return []byte(strings.Join(out, "\n"))
}

// SanitizeConfig reads a config, filters DownloadUser, and rewrites Include paths to be absolute
// if they are inside the chroot.
func SanitizeConfig(confPath string) (string, func(), error) {
	confData, err := os.ReadFile(confPath)
	if err != nil {
		return "", nil, fmt.Errorf("failed to read pacman.conf: %w", err)
	}

	rootDir := filepath.Dir(filepath.Dir(confPath)) // assuming conf is in .../etc/pacman.conf

	var confLines []string
	for _, line := range strings.Split(string(confData), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "DownloadUser") {
			confLines = append(confLines, "#"+line)
			continue
		}
		if strings.HasPrefix(trimmed, "Include") {
			parts := strings.SplitN(trimmed, "=", 2)
			if len(parts) == 2 {
				path := strings.TrimSpace(parts[1])
				// If path starts with /etc, prepend rootDir to verify if it exists there
				if strings.HasPrefix(path, "/etc") {
					absPath := filepath.Join(rootDir, strings.TrimPrefix(path, "/"))
					if _, err := os.Stat(absPath); err == nil {
						confLines = append(confLines, fmt.Sprintf("Include = %s", absPath))
						continue
					}
				}
			}
		}
		confLines = append(confLines, line)
	}

	f, err := os.CreateTemp("", "peacock-pacman-*.conf")
	if err != nil {
		return "", nil, fmt.Errorf("failed to create temp config: %w", err)
	}
	tmpConf := f.Name()
	cleanup := func() {
		os.Remove(tmpConf)
	}

	if _, err := f.WriteString(strings.Join(confLines, "\n")); err != nil {
		f.Close()
		cleanup()
		return "", nil, err
	}
	f.Close()
	return tmpConf, cleanup, nil
}

// Bootstrap initializes pacman in the root (keys, config, sync) and installs packages
func Bootstrap(root string, packages []string) error {
	confPath := filepath.Join(root, "etc", "pacman.conf")
	startConf, cleanup, err := SanitizeConfig(confPath)
	if err != nil {
		return err
	}
	defer cleanup()

	// Create cache dirs
	if err := os.MkdirAll(filepath.Join(root, "var", "cache", "pacman", "pkg"), 0755); err != nil {
		return err
	}

	// We ignore key errors (e.g. archlinuxarm keyring missing on x86) since simple bootstrap might not need it
	// or user can fix keyrings manually.
	runner.RunCmd(exec.Command("sudo", "pacman-key", "--gpgdir", filepath.Join(root, "etc", "pacman.d", "gnupg"), "--init"))
	runner.RunCmd(exec.Command("sudo", "pacman-key", "--gpgdir", filepath.Join(root, "etc", "pacman.d", "gnupg"), "--populate", "archlinux", "archlinuxarm"))

	// Install using temp config
	return Install(root, startConf, packages, "", false, "")
}
