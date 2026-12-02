//go:build !linux

package rootfs

import "fmt"

// hasFileCapabilities is unsupported on non-Linux hosts. Failing closed
// keeps a build rootfs from being accepted without the privilege check.
func hasFileCapabilities(string) (bool, error) {
	return false, fmt.Errorf("file capability checks require Linux")
}
