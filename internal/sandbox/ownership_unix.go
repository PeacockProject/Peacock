//go:build !windows

package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// checkNormalized rejects root-owned trees early with an actionable error.
// Checking the top-level tree plus the dirs overlayfs must copy up catches
// the common "copied a chroot as root" mistake without walking 3 GB.
func checkNormalized(root string) error {
	uid, gid := os.Getuid(), os.Getgid()
	paths := []string{
		root,
		filepath.Join(root, "etc"),
		filepath.Join(root, "usr"),
		filepath.Join(root, "usr", "bin"),
		filepath.Join(root, "var"),
		filepath.Join(root, "var", "lib"),
	}
	for _, p := range paths {
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			continue
		}
		if int(st.Uid) != uid || int(st.Gid) != gid {
			return fmt.Errorf(
				"sandbox: rootfs %s is not normalized: %s is owned by %d:%d, want %d:%d; "+
					"run `peacock rootfs prepare` (or chown -R the tree to the build user)",
				root, p, st.Uid, st.Gid, uid, gid)
		}
	}
	return nil
}
