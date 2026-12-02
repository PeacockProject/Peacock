package builder

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"peacock/internal/manifest"
	"peacock/internal/runner"
)

const (
	archBootstrapURL = "https://geo.mirror.pkgbuild.com/iso/latest/archlinux-bootstrap-x86_64.tar.zst"
	archArmRootfsURL = "https://archlinuxarm.org/os"
)

type BuildOptions struct {
	UseQemu      *bool
	CrossCompile string
	ExtraPath    []string
	ExtraInclude []string
	ExtraLib     []string
	ExtraLdLib   []string
	// Flavor selects the legacy chroot distro cache and package-manager
	// flavor. It no longer selects a build_deps alias table or a
	// toolchain: base packages resolve those from [package].libc.
	// Empty string means "arch" for back-compat.
	Flavor string
}

func archRootfsURL(targetArch string) (string, error) {
	switch targetArch {
	case "x86_64":
		return archBootstrapURL, nil
	case "armv7", "armv7h":
		return fmt.Sprintf("%s/ArchLinuxARM-armv7-latest.tar.gz", archArmRootfsURL), nil
	case "aarch64":
		return fmt.Sprintf("%s/ArchLinuxARM-aarch64-latest.tar.gz", archArmRootfsURL), nil
	default:
		return "", fmt.Errorf("unsupported target arch for arch rootfs: %s", targetArch)
	}
}

func qemuStaticName(targetArch string) string {
	switch targetArch {
	case "armv7", "armv7h":
		return "qemu-arm-static"
	case "aarch64":
		return "qemu-aarch64-static"
	default:
		return ""
	}
}

// HostArchString returns the pacman-style architecture name for the host
// (e.g. x86_64, aarch64).
func HostArchString() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	case "arm":
		return "armv7"
	default:
		return runtime.GOARCH
	}
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return os.Chmod(dst, mode)
}

func copyFileWithSudo(src, dst string) error {
	mkCmd := exec.Command("sudo", "mkdir", "-p", filepath.Dir(dst))
	mkCmd.Stdout = runner.LogWriter()
	mkCmd.Stderr = runner.LogWriter()
	if err := runner.RunCmd(mkCmd); err != nil {
		return err
	}
	cpCmd := exec.Command("sudo", "cp", "-f", src, dst)
	cpCmd.Stdout = runner.LogWriter()
	cpCmd.Stderr = runner.LogWriter()
	return runner.RunCmd(cpCmd)
}

// ensureChrootDNS provisions /etc/resolv.conf inside a build chroot so build
// scripts that download can resolve hosts. The chroot shares the host network
// namespace but is bootstrapped without a resolver, so curl reports "Could not
// resolve host". Best-effort: a failure here must not abort the build (the
// script may not need network at all).
func ensureChrootDNS(root string) {
	tmp, err := os.CreateTemp("", "peacock-resolv-*.conf")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(bestResolvConf()); err != nil {
		tmp.Close()
		return
	}
	tmp.Close()
	dst := filepath.Join(root, "etc", "resolv.conf")
	if err := copyFileWithSudo(tmp.Name(), dst); err != nil {
		runner.Logf("Warning: could not provision chroot DNS at %s: %v\n", dst, err)
		return
	}
	_ = runner.RunCmd(exec.Command("sudo", "chmod", "0644", dst))
}

// bestResolvConf returns resolv.conf content with usable nameservers: prefer the
// host's real upstreams (systemd-resolved publishes them at
// /run/systemd/resolve/resolv.conf; a plain host has them in /etc/resolv.conf),
// else fall back to public resolvers so a build is never blocked by missing DNS.
// A loopback-only host resolv.conf (the systemd-resolved 127.0.0.53 stub) is
// skipped in favor of the real-upstream file or the public fallback.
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

// resolvHasRealNameserver reports whether data has at least one non-loopback
// nameserver (a 127.x / ::1 stub is only useful if its resolver is reachable
// from the chroot, which we can't assume — prefer real upstreams).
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

// BuildPackageInChroot downloads and builds a package inside the given
// chroot. It is the legacy entry point: it constructs a chrootBuildEnv
// (which owns EnsureBuildChroot, sudo mounts, and the qemu master-root
// convention) and delegates the actual build to the shared build core.
func (b *Builder) BuildPackageInChroot(pkg *manifest.Package, targetArch string, root string, opts BuildOptions) (string, error) {
	plan, err := resolveBuildPlan(pkg, targetArch, opts)
	if err != nil {
		return "", err
	}
	env, err := newChrootBuildEnv(b, root, plan.ChrootArch, plan.UseQemu, opts.Flavor)
	if err != nil {
		return "", err
	}
	defer func() {
		if err := env.Close(); err != nil {
			fmt.Fprintf(runner.LogWriter(), "warning: closing chroot environment: %v\n", err)
		}
	}()
	return b.buildPackageInEnv(pkg, targetArch, env, opts, plan)
}
