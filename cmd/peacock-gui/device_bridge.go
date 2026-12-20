package main

// device_bridge.go — device watcher lifecycle + shared probe helpers.
//
// The watcher polls PRP, ADB, fastboot and MTP transports and emits a
// debounced DeviceState over the `device:state` Wails event. Adapters here
// lazily provision the flash chroot so fastboot/adb probes see the same tools
// and USB binds the flasher uses; failures are tolerated and surfaced in the
// emitted state's Error field.

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"peacock/internal/adb"
	"peacock/internal/catalog"
	"peacock/internal/devicewatch"
	"peacock/internal/pipeline"
	"peacock/internal/prp"
)

// initDeviceServices builds the catalog client, bootstraps the watcher and
// kicks off catalog refresh + flash chroot provisioning in the background.
func (a *App) initDeviceServices() {
	// Catalog client (needs the genmirror trust anchor).
	client, err := catalog.New(catalog.Options{})
	if err != nil {
		a.catalogMu.Lock()
		a.catalogErr = err.Error()
		a.catalogMu.Unlock()
	} else {
		a.catalogMu.Lock()
		a.catalogClient = client
		a.catalogMu.Unlock()
		// Use only verified device metadata for the first match while the
		// network refresh runs independently.
		if cached, err := client.CachedCatalog(); err == nil {
			a.catalogMu.Lock()
			a.catalogData = cached
			a.catalogMu.Unlock()
		}
		go a.RefreshCatalog()
	}

	// Host adb if present; otherwise the flash chroot's adb once provisioned.
	a.ensureADBHost()

	// Provision fastboot/heimdall in the background so the watcher can detect
	// fastboot devices without blocking startup.
	go a.provisionFlasherAsync()

	w := devicewatch.NewWatcher()
	w.ADB = &devicewatch.ADBClientProbe{Get: a.adbProbeClient}
	hostFastboot, lookupErr := exec.LookPath("fastboot")
	if lookupErr != nil {
		hostFastboot = ""
	}
	w.Fastboot = &devicewatch.PipelineFastbootProbe{Root: a.fastbootRootForProbe, HostPath: hostFastboot}
	w.PRP = devicewatch.NewNetProbe()
	w.MTP = devicewatch.NewSysfsMTPProbe()
	w.Catalog = a.currentCatalog
	w.PRPDetails = a.prpDetailsForWatcher
	w.MinkernelHint = a.minkernelHintForWatcher
	w.SkipFastboot = a.flashBusy
	w.OnState = a.onDeviceState
	a.deviceChecks = make(chan chan devicewatch.DeviceState)
	w.Checks = a.deviceChecks
	w.ProbeTimeout = 2 * time.Second
	w.Interval = 500 * time.Millisecond
	w.Debounce = 450 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	a.watcherCancel = cancel
	go w.Run(ctx)
}

// CheckDevice waits for a fresh probe without bypassing the watcher's debounce.
func (a *App) CheckDevice() (devicewatch.DeviceState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	reply := make(chan devicewatch.DeviceState, 1)
	select {
	case a.deviceChecks <- reply:
	case <-ctx.Done():
		return devicewatch.DeviceState{}, fmt.Errorf("device watcher did not respond")
	}
	select {
	case st := <-reply:
		return st, nil
	case <-ctx.Done():
		return devicewatch.DeviceState{}, fmt.Errorf("USB check timed out")
	}
}

// GetDeviceState returns the last watcher state. Wails-bound.
func (a *App) GetDeviceState() devicewatch.DeviceState {
	a.deviceMu.RLock()
	st := a.deviceState
	a.deviceMu.RUnlock()
	if st.State == "" {
		st.State = devicewatch.StateNone
	}
	if st.Unlock == "" {
		st.Unlock = devicewatch.UnlockUnknown
	}
	return st
}

func (a *App) onDeviceState(st devicewatch.DeviceState) {
	if st.State == devicewatch.StateNone && st.Error == "" {
		if msg := a.flashProvisionError(); msg != "" {
			st.Error = "flash tools: " + msg
		}
	}
	a.deviceMu.Lock()
	leftSetup := a.deviceState.State == devicewatch.StateOOBE && st.State != devicewatch.StateOOBE
	a.deviceState = st
	a.deviceMu.Unlock()
	if leftSetup {
		a.OOBEDisconnect()
	}
	if b, err := json.Marshal(st); err == nil {
		a.emit("device:state", string(b))
	}
}

func (a *App) currentCatalog() *catalog.Catalog {
	a.catalogMu.RLock()
	defer a.catalogMu.RUnlock()
	return a.catalogData
}

func (a *App) setMinkernelPending(port string) {
	a.minkernelHints.setPending(port)
}

func (a *App) rememberMinkernelSerial(serial, port string) {
	a.minkernelHints.remember(serial, port)
}

func (a *App) minkernelHintForWatcher(serial string) string {
	return a.minkernelHints.hint(serial)
}

func (a *App) ensureADBHost() {
	a.adbMu.Lock()
	defer a.adbMu.Unlock()
	if a.adbChecked || a.adbClient != nil {
		return
	}
	a.adbChecked = true
	if path, err := exec.LookPath("adb"); err == nil && path != "" {
		a.adbClient = adb.NewHost()
	}
}

func (a *App) adbProbeClient() *adb.Client {
	a.adbMu.Lock()
	defer a.adbMu.Unlock()
	if a.adbClient == nil && !a.adbChecked {
		a.adbChecked = true
		if path, err := exec.LookPath("adb"); err == nil && path != "" {
			a.adbClient = adb.NewHost()
		}
	}
	return a.adbClient
}

// adbClientFor returns a usable adb client, preferring the cached host/chroot
// client and falling back to a chroot client for root.
func (a *App) adbClientFor(root string) *adb.Client {
	if c := a.adbProbeClient(); c != nil {
		return c
	}
	if strings.TrimSpace(root) != "" {
		c := pipeline.ADBClient(root)
		a.adbMu.Lock()
		if a.adbClient == nil {
			a.adbClient = c
		}
		a.adbMu.Unlock()
		return c
	}
	return adb.NewHost()
}

func (a *App) onFlashRootReady(root string) {
	a.adbMu.Lock()
	if a.adbClient == nil && root != "" {
		a.adbClient = pipeline.ADBClient(root)
	}
	a.adbMu.Unlock()
}

func (a *App) provisionFlasherAsync() {
	a.setFlashProvisionError("")
	root, err := ensureFlasher()
	if err != nil {
		a.setFlashProvisionError(err.Error())
		return
	}
	if root != "" {
		a.onFlashRootReady(root)
	}
}

func (a *App) setFlashProvisionError(msg string) {
	a.flashProvMu.Lock()
	a.flashProvErr = msg
	a.flashProvMu.Unlock()
}

func (a *App) flashProvisionError() string {
	a.flashProvMu.Lock()
	defer a.flashProvMu.Unlock()
	return a.flashProvErr
}

// flasherRootIfReady returns the cached flash chroot root without blocking.
func flasherRootIfReady() string {
	if !flashMu.TryLock() {
		return ""
	}
	defer flashMu.Unlock()
	return flashRootCache
}

// fastbootRootForProbe checks readiness without waiting for startup provisioning.
func (a *App) fastbootRootForProbe() (string, error) {
	if root := flasherRootIfReady(); root != "" {
		return root, nil
	}
	return "", fmt.Errorf("flash chroot not provisioned yet")
}

func (a *App) prpDetailsForWatcher() *devicewatch.PRPInfo {
	a.prpMu.Lock()
	snap := a.prpSnapshot
	a.prpMu.Unlock()
	if snap == nil {
		return nil
	}
	addr := prp.DefaultPRPAddr
	if snap.Device.Port == "" && snap.Device.Codename == "" && snap.Device.Name == "" && snap.Device.PRPVersion == "" {
		return nil
	}
	return &devicewatch.PRPInfo{
		Address:    addr,
		Codename:   snap.Device.Codename,
		Port:       snap.Device.Port,
		Name:       snap.Device.Name,
		PRPVersion: snap.Device.PRPVersion,
		Channel:    snap.Device.Channel,
	}
}

// flashLogPath returns where a PRP flash session log is written.
func flashLogPath(port string) string {
	return filepath.Join(defaultWorkDir(), "logs", fmt.Sprintf("flash-prp-%s.log", port))
}
