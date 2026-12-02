//go:build linux

package rootfs

import (
	"errors"
	"syscall"
)

// hasFileCapabilities reports whether path carries a Linux file
// capability xattr (security.capability). ftr must never gain one.
func hasFileCapabilities(path string) (bool, error) {
	n, err := syscall.Getxattr(path, "security.capability", nil)
	if err != nil {
		if errors.Is(err, syscall.ENODATA) || errors.Is(err, syscall.ENOTSUP) {
			return false, nil
		}
		return false, err
	}
	return n > 0, nil
}
