package pipeline

// Host-build mode selection for the one-time bootstrap publication.
//
// Like the sandbox switch, this is a process-wide setting the CLI installs
// once. The build core takes builder.HostOptions directly, so library
// callers can bypass this switch. The normal worker never sets it.

import "strings"

// HostBuildConfig selects the operator-only native host build path.
type HostBuildConfig struct {
	Enabled bool
	// SeedRoot is the PeacockOS seed/sysroot tree.
	SeedRoot string
	// WorkDir is the host work root for build dirs. Empty uses the build
	// step's workDir.
	WorkDir string
}

var hostBuildConfig *HostBuildConfig

// SetHostBuildConfig installs (or clears, with nil) the process-wide
// host-build selection.
func SetHostBuildConfig(cfg *HostBuildConfig) {
	if cfg == nil {
		hostBuildConfig = nil
		return
	}
	cp := *cfg
	hostBuildConfig = &cp
}

// HostBuild returns a copy of the active host-build config, or nil.
func HostBuild() *HostBuildConfig {
	if hostBuildConfig == nil {
		return nil
	}
	cp := *hostBuildConfig
	return &cp
}

func hostBuildWorkDir(cfg *HostBuildConfig, workDir string) string {
	if cfg != nil && strings.TrimSpace(cfg.WorkDir) != "" {
		return cfg.WorkDir
	}
	return workDir
}
