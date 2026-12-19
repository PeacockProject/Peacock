package main

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"peacock/internal/catalog"
	"peacock/internal/devicewatch"
	"peacock/internal/pipeline"
)

type PRPRecoveryInfo struct {
	LatestMinkernel   string `json:"latestMinkernel"`
	UpdateAvailable   bool   `json:"updateAvailable"`
	Port              string `json:"port"`
	Serial            string `json:"serial"`
	Installed         bool   `json:"installed"`
	InstalledVersion  string `json:"installedVersion"`
	VersionUnreadable bool   `json:"versionUnreadable"`
	PRPChecked        bool   `json:"prpChecked"`
	LatestVersion     string `json:"latestVersion"`
	Cached            bool   `json:"cached"`
	Status            string `json:"status"`
	Error             string `json:"error"`
}

// PRP writes its upstream VERSION to the marker. The signed catalog
// appends a numeric package release that older markers cannot report.
var packageRelease = regexp.MustCompile(`-[0-9]+$`)

func (info PRPRecoveryInfo) classify() string {
	switch {
	case !info.PRPChecked:
		return "unknown"
	case !info.Installed:
		return "not_installed"
	case info.VersionUnreadable || info.InstalledVersion == "":
		return "unreadable"
	case info.LatestVersion == "":
		return "unavailable"
	case info.InstalledVersion == packageRelease.ReplaceAllString(info.LatestVersion, ""):
		return "current"
	case catalog.CompareVersions(info.InstalledVersion, info.LatestVersion) < 0:
		return "outdated"
	default:
		return "current"
	}
}

func (a *App) minkernelTarget(port string) (*devicewatch.FastbootInfo, *catalog.Device, error) {
	st := a.GetDeviceState()
	fb := st.Fastboot
	switch {
	case st.State == devicewatch.StateMTP && st.MTP != nil && st.MTP.Minkernel:
		if fb == nil {
			fb = &devicewatch.FastbootInfo{Serial: st.MTP.Serial, Minkernel: true}
		}
		if fb.Serial != st.MTP.Serial {
			return nil, nil, errors.New("MinKernel USB serial changed")
		}
	case st.State == devicewatch.StateFastboot && fb != nil && fb.Minkernel:
	default:
		return nil, nil, errors.New("phone is not in MinKernel fastboot")
	}
	if strings.TrimSpace(fb.Serial) == "" || (st.Serial != "" && fb.Serial != st.Serial) {
		return nil, nil, errors.New("cannot confirm MinKernel serial, reconnect and retry")
	}
	cat := a.currentCatalog()
	if cat == nil || st.MatchedPort == "" || (port != "" && !strings.EqualFold(port, st.MatchedPort)) {
		return nil, nil, errors.New("MinKernel phone does not match the selected catalog port")
	}
	dev := cat.FindByPort(st.MatchedPort)
	if dev == nil || !strings.EqualFold(dev.Bootloader.Kind, "minkernel") || (dev.FlashMethod != "fastboot-bootimg" && dev.FlashMethod != "fastboot") {
		return nil, nil, errors.New("no signed MinKernel fastboot recipe for this phone")
	}
	return fb, dev, nil
}

func (a *App) GetPRPRecoveryInfo(port string) (info PRPRecoveryInfo) {
	defer func() { info.Status = info.classify() }()
	fb, dev, err := a.minkernelTarget(port)
	if err != nil {
		info.Error = err.Error()
		return
	}
	info.Port, info.Serial = dev.Port, fb.Serial
	info.Installed, info.InstalledVersion, info.VersionUnreadable, info.PRPChecked = fb.PRPInstalled, strings.TrimSpace(fb.PRPVersion), fb.PRPVersionUnreadable, fb.PRPChecked
	client, msg := a.catalogClientOrErr()
	if client == nil {
		info.Error = msg
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	idx, source, err := client.RefreshImageIndex(ctx)
	if err != nil {
		info.Error = err.Error()
		return
	}
	info.Cached = source == "cache"
	if daisyUpdateTarget(fb, dev) {
		if mk, e := idx.Resolve("mk", dev.Port, dev.Arch); e == nil {
			info.LatestMinkernel = mk.Version
			info.UpdateAvailable = !info.Cached && fb.MinkernelVersionChecked && newerDaisyUpdate(fb.MinkernelVersion, mk.Version)
		}
	}
	img, err := idx.Resolve("prp", dev.Port, dev.Arch)
	if err != nil {
		info.Error = err.Error()
		return
	}
	info.LatestVersion = img.Version
	return
}

func (a *App) RebootPRPRecovery(port string) error     { return a.bootMinkernel(port, true) }
func (a *App) ContinueMinkernelBoot(port string) error { return a.bootMinkernel(port, false) }

func (a *App) bootMinkernel(port string, recovery bool) error {
	id, err := newBuildID()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := a.reserveFlashTask(id, cancel); err != nil {
		return err
	}
	defer a.unregisterFlashTask(id)
	fb, _, err := a.minkernelTarget(port)
	if err != nil {
		return err
	}
	if !recovery && fb.OSChecked && !fb.OSInstalled {
		return errors.New("no bootable PeacockOS entry is installed")
	}
	root, err := ensureFlasher()
	if err != nil {
		return err
	}
	a.onFlashRootReady(root)
	return pipeline.MinKernelBoot(ctx, root, fb.Serial, recovery)
}
