package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"peacock/internal/config"
	"peacock/internal/rootfs"

	"github.com/spf13/cobra"
)

var (
	rootfsArch        string
	rootfsDir         string
	rootfsFrom        string
	rootfsVersion     string
	rootfsOut         string
	rootfsPackages    string
	rootfsSignKey     string
	rootfsPubKey      string
	rootfsFullVerify  bool
	rootfsRequireSig  bool
	rootfsBuildCheck  bool
	rootfsRequirePkgs []string
	rootfsKeyDir      string

	rootfsBuildOut      string
	rootfsBuildPkgs     []string
	rootfsBuildRepo     string
	rootfsBuildRepoName string
	rootfsBuildName     string
	rootfsBuildPubKey   string
	rootfsBuildFtr      string
	rootfsSignFile      string
)

var rootfsCmd = &cobra.Command{
	Use:   "rootfs",
	Short: "Prepare and verify Peacock build rootfs artifacts",
	Long: `Manage the normalized build rootfs consumed by the bwrap sandbox.

A rootfs artifact is a directory tree plus a versioned manifest:

  <dir>/rootfs.toml     arch, version, sha256, package set, packages
  <dir>/rootfs.toml.sig optional Ed25519 signature
  <dir>/tree/           normalized rootfs (owned by the build user)

The build core never bootstraps or owns a rootfs. A published build rootfs
manifest records its package set, repo, native feather DB, installed
packages, and provenance. 'build' is the rootfs provider: it installs a
signed package set from a normal feather repository with ftr, normalizes the
tree, and records the digest. 'prepare' remains a transitional import path
for test fixtures and existing trees. Signing is a separate 'sign' step.`,
}

var rootfsPrepareCmd = &cobra.Command{
	Use:   "prepare",
	Short: "Normalize a source tree/chroot into a build rootfs artifact",
	RunE: func(cmd *cobra.Command, args []string) error {
		workDir := config.WorkDir()
		arch := rootfsArch
		if arch == "" {
			return fmt.Errorf("--arch is required")
		}
		out := rootfsOut
		if out == "" {
			if workDir == "" {
				return fmt.Errorf("work directory not set; run 'peacock init' or pass --out")
			}
			out = rootfs.DefaultDir(workDir, arch)
		}
		src := rootfsFrom
		if src == "" && workDir != "" {
			src = filepath.Join(workDir, "build-chroot", arch)
		}
		if src == "" {
			return fmt.Errorf("--from is required (or run 'peacock init' so <work>/build-chroot/<arch> exists)")
		}
		version := rootfs.ParseVersion(rootfsVersion)
		pkgs := rootfs.ParsePackages(rootfsPackages)

		fmt.Printf("Preparing rootfs %s from %s...\n", arch, src)
		m, err := rootfs.Prepare(src, out, arch, version, pkgs)
		if err != nil {
			return err
		}
		if rootfsSignKey != "" {
			if err := rootfs.Sign(out, rootfsSignKey); err != nil {
				return fmt.Errorf("signing rootfs manifest: %w", err)
			}
			fmt.Printf("Signed manifest with %s\n", rootfsSignKey)
		}
		fmt.Printf("Rootfs ready: %s\n", out)
		fmt.Printf("  version: %s\n  digest:  %s\n  tree:    %s\n", m.Rootfs.Version, m.Rootfs.SHA256, rootfs.TreePath(out))
		return nil
	},
}

var rootfsBuildCmd = &cobra.Command{
	Use:   "build",
	Short: "Assemble a rootfs from a signed package set with ftr",
	Long: `Assemble a fresh PeacockOS build rootfs from normal signed packages.

The package set is installed into an empty tree with ftr, using the
repository public key and arch given on the command line. The provider does
not compile package sources, does not invoke a distro package manager, and
never uses sudo, chroot, or mount. The finished tree has a native feather DB
and runtime repo config, and the manifest records the exact installed set.

Signing is a separate step:

  peacock rootfs sign --dir <artifact> --key <rootfs.key>`,
	RunE: func(cmd *cobra.Command, args []string) error {
		arch := strings.TrimSpace(rootfsArch)
		if arch == "" {
			return fmt.Errorf("--arch is required")
		}
		if len(rootfsBuildPkgs) == 0 {
			return fmt.Errorf("--package is required")
		}
		if strings.TrimSpace(rootfsBuildRepo) == "" {
			return fmt.Errorf("--repo is required")
		}
		if strings.TrimSpace(rootfsBuildPubKey) == "" {
			return fmt.Errorf("--pubkey is required")
		}
		out := rootfsBuildOut
		if out == "" {
			workDir := config.WorkDir()
			if workDir == "" {
				return fmt.Errorf("work directory not set; pass --out")
			}
			out = rootfs.DefaultDir(workDir, arch)
		}

		m, err := rootfs.Build(out, rootfs.BuildOptions{
			Arch:       arch,
			Version:    rootfsVersion,
			Name:       rootfsBuildName,
			PackageSet: rootfsBuildPkgs,
			Repo:       rootfsBuildRepo,
			RepoName:   rootfsBuildRepoName,
			PubKey:     rootfsBuildPubKey,
			Ftr:        rootfsBuildFtr,
		})
		if err != nil {
			return err
		}
		fmt.Printf("Rootfs ready: %s\n", out)
		fmt.Printf("  name:    %s\n  version: %s\n  digest:  %s\n  packages: %d\n  tree:    %s\n",
			m.Rootfs.Name, m.Rootfs.Version, m.Rootfs.SHA256, len(m.Rootfs.Packages), rootfs.TreePath(out))
		fmt.Println("Sign it on the signer host with 'peacock rootfs sign'.")
		return nil
	},
}

var rootfsSignCmd = &cobra.Command{
	Use:   "sign",
	Short: "Sign a rootfs manifest with an Ed25519 key",
	RunE: func(cmd *cobra.Command, args []string) error {
		dir := rootfsDir
		if dir == "" {
			return fmt.Errorf("--dir is required")
		}
		key := rootfsSignFile
		if key == "" {
			return fmt.Errorf("--key is required")
		}
		if err := rootfs.Sign(dir, key); err != nil {
			return err
		}
		fmt.Printf("Signed %s with %s\n", rootfs.ManifestPath(dir), key)
		return nil
	},
}

var rootfsVerifyCmd = &cobra.Command{
	Use:   "verify",
	Short: "Verify a rootfs manifest, digest, and optional signature",
	RunE: func(cmd *cobra.Command, args []string) error {
		dir := rootfsDir
		if dir == "" {
			if rootfsArch == "" {
				return fmt.Errorf("pass --dir or --arch")
			}
			workDir := config.WorkDir()
			if workDir == "" {
				return fmt.Errorf("work directory not set; pass --dir")
			}
			dir = rootfs.DefaultDir(workDir, rootfsArch)
		}
		m, err := rootfs.Verify(dir, rootfsFullVerify)
		if err != nil {
			return err
		}
		if rootfsBuildCheck {
			arch := rootfsArch
			if arch == "" {
				arch = m.Rootfs.Arch
			}
			if _, err := rootfs.VerifyForBuild(dir, arch, rootfsRequirePkgs, false); err != nil {
				return err
			}
		}
		if rootfsRequireSig || rootfsPubKey != "" {
			if err := rootfs.VerifySignature(dir, rootfsPubKey); err != nil {
				return err
			}
			fmt.Println("Signature: OK")
		}
		fmt.Printf("Rootfs:      %s\nName:        %s\nArch:        %s\nVersion:     %s\nDigest:      %s\n",
			dir, m.Rootfs.Name, m.Rootfs.Arch, m.Rootfs.Version, m.Rootfs.SHA256)
		if len(m.Rootfs.PackageSet) > 0 {
			fmt.Printf("Package set: %v\n", m.Rootfs.PackageSet)
		}
		if m.Rootfs.PackageDB != "" {
			fmt.Printf("Package DB:  %s\n", m.Rootfs.PackageDB)
		}
		if m.Rootfs.Repo != "" {
			fmt.Printf("Repo:        %s\n", m.Rootfs.Repo)
		}
		if len(m.Rootfs.Packages) > 0 {
			fmt.Printf("Packages:    %d installed\n", len(m.Rootfs.Packages))
		}
		if rootfsBuildCheck {
			fmt.Println("Build rootfs: OK")
		}
		if !rootfsFullVerify {
			fmt.Println("(marker check only; pass --full to recompute the tree digest)")
		}
		return nil
	},
}

var rootfsKeygenCmd = &cobra.Command{
	Use:   "keygen",
	Short: "Generate an Ed25519 keypair for rootfs manifests",
	RunE: func(cmd *cobra.Command, args []string) error {
		dir := rootfsKeyDir
		if dir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			dir = filepath.Join(home, ".config", "peacock", "rootfs-keys")
		}
		priv, pub, err := rootfs.Keygen(dir)
		if err != nil {
			return err
		}
		fmt.Printf("Private key: %s\nPublic key:  %s\n", priv, pub)
		return nil
	},
}

var rootfsShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Print a rootfs manifest",
	RunE: func(cmd *cobra.Command, args []string) error {
		dir := rootfsDir
		if dir == "" {
			if rootfsArch == "" {
				return fmt.Errorf("pass --dir or --arch")
			}
			workDir := config.WorkDir()
			if workDir == "" {
				return fmt.Errorf("work directory not set; pass --dir")
			}
			dir = rootfs.DefaultDir(workDir, rootfsArch)
		}
		m, err := rootfs.Load(dir)
		if err != nil {
			return err
		}
		fmt.Printf("name:        %s\narch:        %s\nversion:     %s\nformat:      %s\nsha256:      %s\ncreated:     %s\n",
			m.Rootfs.Name, m.Rootfs.Arch, m.Rootfs.Version, m.Rootfs.Format, m.Rootfs.SHA256, m.Rootfs.Created)
		if len(m.Rootfs.PackageSet) > 0 {
			fmt.Printf("package_set: %v\n", m.Rootfs.PackageSet)
		}
		if m.Rootfs.PackageDB != "" {
			fmt.Printf("package_db:  %s\n", m.Rootfs.PackageDB)
		}
		if m.Rootfs.Repo != "" {
			fmt.Printf("repo:        %s\n", m.Rootfs.Repo)
		}
		if p := m.Rootfs.Provenance; p != nil {
			if p.BuildRootfs != "" {
				fmt.Printf("build_rootfs: %s\n", p.BuildRootfs)
			}
			if p.BuiltAt != "" {
				fmt.Printf("built_at:     %s\n", p.BuiltAt)
			}
			if len(p.Toolchain) > 0 {
				fmt.Printf("toolchain:    %v\n", p.Toolchain)
			}
		}
		if len(m.Rootfs.Packages) > 0 {
			fmt.Printf("packages:    %v\n", m.Rootfs.Packages)
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(rootfsCmd)
	rootfsCmd.AddCommand(rootfsBuildCmd, rootfsPrepareCmd, rootfsSignCmd, rootfsVerifyCmd, rootfsKeygenCmd, rootfsShowCmd)

	rootfsCmd.PersistentFlags().StringVar(&rootfsArch, "arch", "", "Target arch (aarch64, x86_64, armv7h)")
	rootfsCmd.PersistentFlags().StringVar(&rootfsDir, "dir", "", "Rootfs artifact directory")

	rootfsBuildCmd.Flags().StringVar(&rootfsBuildOut, "out", "", "Destination artifact dir (default <work>/rootfs/<arch>)")
	rootfsBuildCmd.Flags().StringSliceVar(&rootfsBuildPkgs, "package", nil, "Package set member to install (repeatable)")
	rootfsBuildCmd.Flags().StringVar(&rootfsBuildRepo, "repo", "", "Signed feather repository URL (file://, http://, https://)")
	rootfsBuildCmd.Flags().StringVar(&rootfsBuildRepoName, "repo-name", "peacock", "Repository name written to feather.conf")
	rootfsBuildCmd.Flags().StringVar(&rootfsBuildName, "name", "", "Rootfs artifact name (default: first package)")
	rootfsBuildCmd.Flags().StringVar(&rootfsBuildPubKey, "pubkey", "", "Repository minisign public key")
	rootfsBuildCmd.Flags().StringVar(&rootfsVersion, "version", "", "Rootfs version (default YYYYMMDD)")
	rootfsBuildCmd.Flags().StringVar(&rootfsBuildFtr, "ftr", "", "ftr binary (default: PATH, then /usr/bin/ftr)")

	rootfsSignCmd.Flags().StringVar(&rootfsSignFile, "key", "", "Ed25519 private key file")

	rootfsPrepareCmd.Flags().StringVar(&rootfsFrom, "from", "", "Source tree/chroot (default <work>/build-chroot/<arch>)")
	rootfsPrepareCmd.Flags().StringVar(&rootfsOut, "out", "", "Destination artifact dir (default <work>/rootfs/<arch>)")
	rootfsPrepareCmd.Flags().StringVar(&rootfsVersion, "version", "", "Rootfs version (default YYYYMMDD)")
	rootfsPrepareCmd.Flags().StringVar(&rootfsPackages, "packages", "", "Comma-separated package list recorded in the manifest")
	rootfsPrepareCmd.Flags().StringVar(&rootfsSignKey, "sign-key", "", "Ed25519 private key file; signs rootfs.toml")

	rootfsVerifyCmd.Flags().BoolVar(&rootfsFullVerify, "full", false, "Recompute the full tree digest (slow)")
	rootfsVerifyCmd.Flags().StringVar(&rootfsPubKey, "pubkey", "", "Public key file (default <dir>/rootfs.pub)")
	rootfsVerifyCmd.Flags().BoolVar(&rootfsRequireSig, "require-signature", false, "Fail if the manifest signature is missing or invalid")
	rootfsVerifyCmd.Flags().BoolVar(&rootfsBuildCheck, "build", false, "Require a valid PeacockOS build rootfs: package set, native feather DB, ftr, no distro state")
	rootfsVerifyCmd.Flags().StringSliceVar(&rootfsRequirePkgs, "require-package", nil, "Package set name that must be present in the manifest (repeatable)")

	rootfsKeygenCmd.Flags().StringVar(&rootfsKeyDir, "out", "", "Key directory (default ~/.config/peacock/rootfs-keys)")
}
