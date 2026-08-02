package installer

// esp.go — locating an EXISTING EFI System Partition.
//
// Only PartMode="partition" needs this. PartMode="erase" creates its own ESP as
// part of the fresh layout; the partition path must instead adopt whatever the
// disk already has, because that ESP is shared with the operating system the
// user is installing alongside. Two rules follow from that and are enforced
// here and in the pipeline:
//
//   1. NEVER format the discovered ESP. Reformatting it destroys the other
//      OS's bootloader — the single most destructive thing a dual-boot install
//      can do, and the failure is silent until the machine won't boot.
//   2. Search only the SAME disk as the target partition. Writing our boot
//      files to a different disk's ESP produces a system that boots only while
//      that other disk is attached.

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// espPartTypeGUID is the GPT type GUID for an EFI System Partition. This is the
// authoritative marker — a vfat partition is not necessarily an ESP, and an ESP
// is not always mounted, so type is what we match on.
const espPartTypeGUID = "c12a7328-f81f-11d2-ba4b-00a0c93ec93b"

type rawESPDevice struct {
	Name     string         `json:"name"`
	Path     *string        `json:"path"`
	Type     string         `json:"type"`
	Fstype   *string        `json:"fstype"`
	Parttype *string        `json:"parttype"`
	Children []rawESPDevice `json:"children"`
}

type rawESPOutput struct {
	Blockdevices []rawESPDevice `json:"blockdevices"`
}

// FindESP returns the EFI System Partition on disk (e.g. "/dev/sda"), or an
// error naming what to do about it if there is none. Callers must treat the
// result as read-mostly: mount it, write our own EFI/PeacockOS directory, and
// leave every other file alone.
func FindESP(ctx context.Context, disk string) (string, error) {
	if !strings.HasPrefix(disk, "/dev/") {
		return "", fmt.Errorf("installer: FindESP: %q must be a /dev/ path", disk)
	}
	out, err := exec.CommandContext(ctx, "lsblk", "-J", "-o", "NAME,PATH,TYPE,FSTYPE,PARTTYPE", disk).Output()
	if err != nil {
		return "", fmt.Errorf("installer: lsblk %s: %w", disk, err)
	}
	var parsed rawESPOutput
	if err := json.Unmarshal(out, &parsed); err != nil {
		return "", fmt.Errorf("installer: parsing lsblk output for %s: %w", disk, err)
	}

	for _, d := range parsed.Blockdevices {
		for _, c := range d.Children {
			if c.Type != "part" {
				continue
			}
			if !strings.EqualFold(deref(c.Parttype), espPartTypeGUID) {
				continue
			}
			node := deref(c.Path)
			if node == "" {
				node = filepath.Join("/dev", c.Name)
			}
			// An ESP that isn't FAT is a broken/hostile disk; refuse rather
			// than mkfs it, since that would be the destructive act we exist
			// to avoid.
			if fs := deref(c.Fstype); fs != "" && !strings.HasPrefix(fs, "vfat") && !strings.HasPrefix(fs, "fat") {
				return "", fmt.Errorf(
					"installer: the EFI System Partition %s is %q, not FAT — refusing to reformat it; fix or choose another disk",
					node, fs)
			}
			return node, nil
		}
	}
	return "", fmt.Errorf(
		"installer: no EFI System Partition found on %s — create one (a small FAT32 partition flagged 'esp'), or install with PartMode=erase to have one made for you",
		disk)
}
