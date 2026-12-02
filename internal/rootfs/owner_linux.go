//go:build linux

package rootfs

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// normalizeOwnership makes every tree entry owned by the invoking build
// user. bwrap maps that user to root inside its user namespace, so a tree
// left owned by another user (or root) cannot be modified through the
// overlay. Directories also get u+rwx so the build user can create copy-ups.
func normalizeOwnership(root string) error {
	uid, gid := os.Getuid(), os.Getgid()
	return filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			if int(st.Uid) != uid || int(st.Gid) != gid {
				if err := os.Lchown(path, uid, gid); err != nil {
					return fmt.Errorf("rootfs: normalize ownership of %s: %w", path, err)
				}
			}
		}
		if info.IsDir() && info.Mode().Perm()&0o700 != 0o700 {
			if err := os.Chmod(path, info.Mode().Perm()|0o700); err != nil {
				return fmt.Errorf("rootfs: make %s writable: %w", path, err)
			}
		}
		return nil
	})
}
