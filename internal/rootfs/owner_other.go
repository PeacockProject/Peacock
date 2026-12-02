//go:build !linux

package rootfs

// normalizeOwnership is a no-op outside Linux. Peacock's build rootfs is a
// Linux artifact; this keeps the package buildable on developer hosts while
// the real provisioning path runs on Linux.
func normalizeOwnership(string) error { return nil }
