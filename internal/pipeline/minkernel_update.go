package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Daisy keeps PRP in boot_a starting at 8 MiB. Only a signed daisy
// boot image with the self-update record can be written.
func validateDaisyUpdate(b []byte, version, digest string) error {
	if len(b) < 6144 || len(b) > 8<<20 || len(b)%2048 != 0 || fmt.Sprintf("%x", sha256.Sum256(b)) != digest {
		return errors.New("invalid MinKernel image size or SHA-256")
	}
	u32 := func(off int) int { return int(binary.LittleEndian.Uint32(b[off:])) }
	kernel, dtb := u32(8), u32(2048+44)
	if string(b[:8]) != "ANDROID!" || u32(12) != 0x80008000 || u32(16) != 1 || u32(24) != 0 || u32(36) != 2048 || u32(40) != 0 ||
		kernel <= len(b)-6144 || kernel > len(b)-4096 || dtb < 96 || dtb > kernel-40 || u32(2048+dtb) != 0xedfe0dd0 ||
		string(b[2104:2108]) != "ARM\x64" || !bytes.HasPrefix(b[2112:2136], []byte("MKDSYv1:"+version+"\x00")) {
		return errors.New("expected a matching daisy MinKernel update image")
	}
	sum := crc32.NewIEEE()
	sum.Write(b[:2044])
	sum.Write([]byte{0, 0, 0, 0})
	sum.Write(b[2048:])
	if sum.Sum32() != uint32(u32(2044)) {
		return errors.New("MinKernel image checksum mismatch")
	}
	return nil
}

type usbLocation struct{ port, number string }

func locateUSB(serial string) (usbLocation, error) {
	paths, err := filepath.Glob("/sys/bus/usb/devices/*/serial")
	if err != nil {
		return usbLocation{}, err
	}
	var found usbLocation
	for _, path := range paths {
		data, e := os.ReadFile(path)
		if e != nil || strings.TrimSpace(string(data)) != serial {
			continue
		}
		port := filepath.Dir(path)
		n, e := os.ReadFile(filepath.Join(port, "devnum"))
		if e != nil || found.port != "" {
			return usbLocation{}, errors.New("cannot uniquely identify the USB device")
		}
		found = usbLocation{port, strings.TrimSpace(string(n))}
	}
	if found.port == "" {
		return found, errors.New("USB device disappeared")
	}
	return found, nil
}

type daisyUpdater struct {
	r        toolRunner
	locate   func(string) (usbLocation, error)
	progress FlashProgress
}

func (d daisyUpdater) command(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	c, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, stderr, err := d.r.Run(c, "fastboot", args...)
	text := strings.TrimSpace(combinedOut(out, stderr))
	if err != nil || strings.Contains(text, "FAILED") || strings.Contains(text, "fastboot: error:") {
		return "", fmt.Errorf("fastboot %s failed (%v) %s", strings.Join(args, " "), err, text)
	}
	return text, nil
}
func (d daisyUpdater) variable(ctx context.Context, serial, key string) (string, error) {
	text, err := d.command(ctx, fastbootProbeTimeout, "-s", serial, "getvar", key)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "(bootloader)"))
		if v, ok := strings.CutPrefix(line, key+":"); ok {
			return strings.TrimSpace(v), nil
		}
	}
	return "", fmt.Errorf("missing fastboot response for %s", key)
}

// Require a new enumeration on the same physical port, even when MinKernel
// comes back with the same generic SoC serial.
func (d daisyUpdater) wait(ctx context.Context, old usbLocation) (string, error) {
	const product = "MinKernel"
	ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	for {
		text, err := d.command(ctx, fastbootProbeTimeout, "devices")
		if err == nil {
			ids := ParseFastbootDevices([]byte(text))
			if len(ids) > 1 {
				return "", errors.New("disconnect other fastboot devices before updating")
			}
			if len(ids) == 1 {
				id := ids[0]
				if loc, e := d.locate(id); e == nil && loc.port == old.port && loc.number != old.number {
					if value, e := d.variable(ctx, id, "product"); e == nil {
						if value != product {
							return "", fmt.Errorf("expected %s after reboot, found %s", product, value)
						}
						return id, nil
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("waiting for %s on the original USB port: %w", product, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (d daisyUpdater) run(ctx context.Context, serial, image, installed, target string) error {
	loc, err := d.locate(serial)
	if err != nil {
		return err
	}
	devices, err := d.command(ctx, fastbootProbeTimeout, "devices")
	ids := ParseFastbootDevices([]byte(devices))
	if err != nil || len(ids) != 1 || ids[0] != serial || serial != "MinKernel-msm8953" {
		return errors.New("connect only the selected daisy in MinKernel")
	}
	if p, e := d.variable(ctx, serial, "product"); e != nil || p != "MinKernel" {
		return errors.New("MinKernel identity check failed")
	}
	v, err := d.variable(ctx, serial, "minkernel-version")
	if err != nil {
		return err
	}
	if installed == "" || v != installed {
		return errors.New("MinKernel version changed, check again before updating")
	}
	model, e := d.variable(ctx, serial, "minkernel-device")
	if e != nil || model != "daisy" {
		return errors.New("self-update requires daisy firmware")
	}
	size, e := d.variable(ctx, serial, "partition-size:minkernel")
	if e != nil || size != "0x00800000" {
		return errors.New("MinKernel did not confirm the 8 MiB update region")
	}
	if current, e := d.locate(serial); e != nil || current != loc {
		return errors.New("USB device changed before write")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.progress("flash", 55, "Writing MinKernel")
	if _, err = d.command(context.WithoutCancel(ctx), fastbootWriteTimeout, "-s", serial, "flash", "minkernel", image); err != nil {
		return err
	}
	d.progress("reboot", 80, "Restarting to verify MinKernel "+target)
	if _, err = d.command(ctx, fastbootRebootTimeout, "-s", serial, "reboot"); err != nil {
		return err
	}
	serial, err = d.wait(ctx, loc)
	if err != nil {
		return fmt.Errorf("image written, restart unverified: %w", err)
	}
	for _, key := range []string{"minkernel-version", "version-bootloader"} {
		if value, e := d.variable(ctx, serial, key); e != nil || value != target {
			return fmt.Errorf("image written but could not confirm %s %s after reboot", key, target)
		}
	}
	return nil
}

func UpdateDaisyMinkernel(ctx context.Context, root, serial, path, installed, target, digest string, progress FlashProgress) error {
	if root == "" {
		return fmt.Errorf("MinKernel updates require Linux USB port tracking")
	}
	staged, cleanup, err := stageChrootFiles(root, FlashPlan{BootloaderImage: path})
	if err != nil {
		return err
	}
	defer cleanup()
	b, err := os.ReadFile(filepath.Join(root, staged.BootloaderImage))
	if err != nil {
		return err
	}
	if err = validateDaisyUpdate(b, target, digest); err != nil {
		return err
	}
	unmount, err := mountUSB(root)
	if err != nil {
		return err
	}
	defer unmount()
	return (daisyUpdater{&chrootToolRunner{root: root}, locateUSB, progress}).run(ctx, serial, staged.BootloaderImage, installed, target)
}
