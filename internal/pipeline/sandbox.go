package pipeline

// Sandbox-mode selection for the package build pipeline.
//
// This is intentionally a small package-level switch: the CLI / worker sets
// it once per process, and BuildPackageInChrootStep consults it. The build
// core itself takes a builder.SandboxOptions value, so library callers can
// bypass this switch and call Builder.BuildPackageInSandbox directly.

import (
	"fmt"
	"os"
	"path/filepath"

	"peacock/internal/builder"
	"peacock/internal/rootfs"
)

// SandboxConfig selects the bwrap-backed build path.
type SandboxConfig struct {
	// Enabled switches BuildPackageInChrootStep to the sandbox path.
	Enabled bool
	// Rootfs is a rootfs artifact dir or normalized tree. Empty resolves
	// <WorkDir>/rootfs/<chrootArch>.
	Rootfs string
	// WorkDir is the host work dir. Empty uses the build step's workDir.
	WorkDir string
	// Network keeps host networking for dependency downloads.
	Network bool
	// Env is forwarded into the sandbox.
	Env map[string]string
}

var sandboxConfig *SandboxConfig

// SetSandboxConfig installs (or clears, with nil) the process-wide sandbox
// selection. The value is copied so callers can reuse their struct.
func SetSandboxConfig(cfg *SandboxConfig) {
	if cfg == nil {
		sandboxConfig = nil
		return
	}
	cp := *cfg
	if cfg.Env != nil {
		cp.Env = make(map[string]string, len(cfg.Env))
		for k, v := range cfg.Env {
			cp.Env[k] = v
		}
	}
	sandboxConfig = &cp
}

// Sandbox returns a copy of the active sandbox config, or nil.
func Sandbox() *SandboxConfig {
	if sandboxConfig == nil {
		return nil
	}
	cp := *sandboxConfig
	return &cp
}

func sandboxOptions(cfg *SandboxConfig, workDir, rootfsPath string) builder.SandboxOptions {
	opts := builder.SandboxOptions{
		Rootfs:  rootfsPath,
		WorkDir: cfg.WorkDir,
		Network: cfg.Network,
		Env:     cfg.Env,
	}
	if opts.WorkDir == "" {
		opts.WorkDir = workDir
	}
	return opts
}

// sandboxWorkDir returns the host work dir sandbox builds and artifacts use.
func sandboxWorkDir(cfg *SandboxConfig, workDir string) string {
	if cfg.WorkDir != "" {
		return cfg.WorkDir
	}
	return workDir
}

// sandboxRootfsFor resolves the rootfs artifact for a chroot arch. An empty
// config uses the conventional <work>/rootfs/<arch> layout. An explicit
// artifact is reused only when it declares the requested arch; otherwise the
// sibling <artifact-parent>/<arch> artifact is used. That sibling rule is what
// lets a cross build stage a target dependency (aarch64) while the consumer
// executes in the host chroot (x86_64), or vice versa.
func sandboxRootfsFor(cfg *SandboxConfig, workDir, chrootArch string) (string, error) {
	if cfg.Rootfs == "" {
		return rootfs.DefaultDir(workDir, chrootArch), nil
	}
	arch, err := rootfsArtifactArch(cfg.Rootfs)
	if err != nil {
		return "", err
	}
	// A bare normalized tree has no manifest to name its arch. Use it as
	// given; a mismatched tree fails loudly when the first binary executes.
	if arch == "" || arch == chrootArch {
		return cfg.Rootfs, nil
	}
	sibling := filepath.Join(filepath.Dir(cfg.Rootfs), chrootArch)
	sibArch, err := rootfsArtifactArch(sibling)
	if err != nil {
		return "", err
	}
	if sibArch != chrootArch {
		return "", fmt.Errorf(
			"sandbox: rootfs %s targets %s, but a dependency build needs %s; "+
				"expected a %s artifact at %s",
			cfg.Rootfs, arch, chrootArch, chrootArch, sibling)
	}
	return sibling, nil
}

// rootfsArtifactArch returns the arch declared by <dir>/rootfs.toml, or ""
// when dir is a bare normalized tree without a manifest.
func rootfsArtifactArch(dir string) (string, error) {
	if _, err := os.Stat(rootfs.ManifestPath(dir)); err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	m, err := rootfs.Load(dir)
	if err != nil {
		return "", err
	}
	return m.Rootfs.Arch, nil
}
