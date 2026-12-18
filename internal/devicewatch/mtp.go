package devicewatch

// mtp.go — Linux sysfs USB enumeration for MTP-mode phones.
//
// A phone in Android exposes a composite USB device. Strong MTP evidence is
// an interface with class 6 (Still Image), subclass 1, protocol 1 (PTP/MTP).
// Weaker evidence is a known Android OEM vendor id on a device that is not
// already claimed by ADB or fastboot. Manufacturer names come from the USB
// descriptor when present, falling back to a static VID table for the MTP
// walkthrough header.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// AndroidVendorVIDs maps common OEM USB vendor ids to display names.
var AndroidVendorVIDs = map[string]string{
	"2717": "Xiaomi",
	"22d9": "OPPO",
	"2a70": "OnePlus",
	"04e8": "Samsung",
	"18d1": "Google",
	"22b8": "Motorola",
	"0fce": "Sony",
	"12d1": "Huawei",
	"2e04": "Nokia",
	"2ae5": "Fairphone",
	"2d95": "vivo",
	"2a96": "Nothing",
	"0bb4": "HTC",
	"1004": "LG",
	"19d2": "ZTE",
	"29a9": "Motorola",
}

// SysfsMTPProbe reads /sys/bus/usb/devices.
type SysfsMTPProbe struct {
	Root string
}

// NewSysfsMTPProbe returns a probe rooted at the standard sysfs path.
func NewSysfsMTPProbe() *SysfsMTPProbe {
	return &SysfsMTPProbe{Root: "/sys/bus/usb/devices"}
}

type usbDevice struct {
	name         string
	vid          string
	pid          string
	manufacturer string
	product      string
	serial       string
	hasMTP       bool
}

func (p *SysfsMTPProbe) Probe(ctx context.Context) (*MTPInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root := p.Root
	if root == "" {
		root = "/sys/bus/usb/devices"
	}
	return probeMTPRoot(root)
}

func probeMTPRoot(root string) (*MTPInfo, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", root, err)
	}
	// First pass: collect interface classes keyed by device name prefix.
	mtpInterfaces := make(map[string]bool)
	for _, e := range entries {
		name := e.Name()
		base, _, hasColon := strings.Cut(name, ":")
		if !hasColon {
			continue
		}
		dir := filepath.Join(root, name)
		if !isDir(dir) {
			continue
		}
		class := readHexByte(filepath.Join(dir, "bInterfaceClass"))
		sub := readHexByte(filepath.Join(dir, "bInterfaceSubClass"))
		proto := readHexByte(filepath.Join(dir, "bInterfaceProtocol"))
		if class == 0x06 && sub == 0x01 && proto == 0x01 {
			mtpInterfaces[base] = true
		}
	}

	var weak *usbDevice
	for _, e := range entries {
		name := e.Name()
		if strings.Contains(name, ":") {
			continue
		}
		dir := filepath.Join(root, name)
		if !isDir(dir) {
			continue
		}
		vid := strings.ToLower(readTrimmed(filepath.Join(dir, "idVendor")))
		if vid == "" {
			continue
		}
		pid := strings.ToLower(readTrimmed(filepath.Join(dir, "idProduct")))
		dev := &usbDevice{
			name:         name,
			vid:          vid,
			pid:          pid,
			manufacturer: readTrimmed(filepath.Join(dir, "manufacturer")),
			product:      readTrimmed(filepath.Join(dir, "product")),
			serial:       readTrimmed(filepath.Join(dir, "serial")),
		}
		vendorName, knownVendor := AndroidVendorVIDs[vid]
		mtpStrong := mtpInterfaces[name]
		if !mtpStrong && !knownVendor {
			continue
		}
		if dev.manufacturer == "" {
			dev.manufacturer = vendorName
		}
		if dev.product == "" {
			dev.product = dev.manufacturer + " Android device"
		}
		dev.hasMTP = mtpStrong
		if mtpStrong {
			return &MTPInfo{
				VID:          dev.vid,
				PID:          dev.pid,
				Manufacturer: dev.manufacturer,
				Product:      dev.product,
				Serial:       dev.serial,
				MTPInterface: true,
			}, nil
		}
		if weak == nil {
			weak = dev
		}
	}
	if weak != nil {
		return &MTPInfo{
			VID:          weak.vid,
			PID:          weak.pid,
			Manufacturer: weak.manufacturer,
			Product:      weak.product,
			Serial:       weak.serial,
			MTPInterface: false,
		}, nil
	}
	return nil, nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func readTrimmed(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func readHexByte(path string) int {
	v := readTrimmed(path)
	if v == "" {
		return -1
	}
	n, err := strconv.ParseInt(v, 16, 32)
	if err != nil {
		return -1
	}
	return int(n)
}
