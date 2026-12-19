package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"peacock/internal/catalog"
	"peacock/internal/devicewatch"
	"peacock/internal/pipeline"
)

var daisyRelease = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9]+)?$`)

func daisyUpdateTarget(fb *devicewatch.FastbootInfo, dev *catalog.Device) bool {
	kind, name := bootloaderImageTarget(*dev)
	return dev.Port == "xiaomi-daisy" && dev.Arch == "aarch64" && dev.Flash.BootPartition == "boot_a" && kind == "mk" && name == dev.Port && fb.Serial == "MinKernel-msm8953"
}

func newerDaisyUpdate(installed, latest string) bool {
	target := packageRelease.ReplaceAllString(latest, "")
	return daisyRelease.MatchString(latest) && daisyRelease.MatchString(installed) &&
		catalog.CompareVersions(installed, "0.0.22") >= 0 && catalog.CompareVersions(target, installed) > 0
}

// StartUpdateMinkernel updates only the bootloader. The user's confirmation
// covers a particular installed/target pair.
func (a *App) StartUpdateMinkernel(port, installed, latest string) (string, error) {
	fb, dev, err := a.minkernelTarget(port)
	if err != nil {
		return "", err
	}
	if !daisyUpdateTarget(fb, dev) || !fb.MinkernelVersionChecked || fb.MinkernelVersion != installed || !newerDaisyUpdate(installed, latest) {
		return "", errors.New("MinKernel update unavailable or phone changed. Check again")
	}
	id, err := newBuildID()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err = a.reserveFlashTask(id, cancel); err != nil {
		cancel()
		return "", err
	}
	go func(device catalog.Device, serial string) {
		defer cancel()
		defer a.unregisterFlashTask(id)
		s := a.newFlashSession(ctx, id, device, "minkernel-update")
		defer s.close()
		a.setMinkernelPending(device.Port)
		defer a.setMinkernelPending("")
		progress := func(phase string, percent int, message string) { s.emitPhase(phase, percent, message); s.logf(message) }
		progress("download", 5, "Checking signed MinKernel release")
		client, msg := a.catalogClientOrErr()
		if client == nil {
			s.fail(errors.New(msg))
			return
		}
		idx, source, err := client.RefreshImageIndex(ctx)
		if err != nil || source != "network" {
			s.fail(errors.New("cannot verify the current signed MinKernel release online"))
			return
		}
		img, err := idx.Resolve("mk", device.Port, device.Arch)
		if err != nil || img.Version != latest {
			s.fail(errors.New("signed MinKernel release changed. Check again"))
			return
		}
		path, err := client.EnsureImage(ctx, *img, nil)
		if err != nil {
			s.fail(err)
			return
		}
		progress("verify", 25, fmt.Sprintf("Verified MinKernel %s SHA-256 %s", img.Version, img.SHA256))
		root, err := ensureFlasher()
		if err != nil {
			s.fail(err)
			return
		}
		a.onFlashRootReady(root)
		target := packageRelease.ReplaceAllString(latest, "")
		if err = pipeline.UpdateDaisyMinkernel(ctx, root, serial, path, installed, target, img.SHA256, progress); err != nil {
			s.fail(err)
			return
		}
		a.rememberMinkernelSerial(serial, device.Port)
		s.emitDone("fastboot", path, img.Version, img.SHA256)
	}(*dev, fb.Serial)
	return id, nil
}
