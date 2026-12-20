package main

// flash_prp.go — Wails bindings for the device-centric flash flow.
//
// MinKernel devices use two persistent stages driven by the signed catalog:
//
//  1. StartFlashMinkernel flashes the catalog mk/<port> image to the recipe's
//     boot_partition, reboots normally, and waits for MinKernel fastboot.
//  2. StartFlashPRP sees the catalog bootloader.kind == "minkernel", confirms
//     MinKernel fastboot, flashes the PRP recovery recipe partitions, and boots
//     PRP with an explicit recovery reboot (no plain-reboot fallback).
//
// Legacy lk2nd split-boot, adb-dd and heimdall recipes keep using the
// single-stage StartFlashPRP path. All state comes from the signed genmirror
// catalog; no per-device recipes live here.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"peacock/internal/catalog"
	"peacock/internal/devicewatch"
	"peacock/internal/minkernel"
	"peacock/internal/pipeline"
)

type flashPhasePayload struct {
	Stage        string `json:"stage,omitempty"`
	Phase        string `json:"phase"`
	Percent      int    `json:"percent"`
	Message      string `json:"message,omitempty"`
	Unlock       string `json:"unlock,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
	Model        string `json:"model,omitempty"`
	Codename     string `json:"codename,omitempty"`
	Port         string `json:"port,omitempty"`
}

// flashSession owns the log file, event accumulator and phase emitters shared
// by the Minkernel and PRP flash stages.
type flashSession struct {
	app     *App
	ctx     context.Context
	taskID  string
	dev     catalog.Device
	stage   string
	logPath string
	logFile *os.File
	logMu   sync.Mutex
}

func (a *App) newFlashSession(ctx context.Context, taskID string, dev catalog.Device, stage string) *flashSession {
	label := "flash-prp-" + dev.Port
	if stage == "minkernel" || stage == "minkernel-update" {
		label = "flash-minkernel-" + dev.Port
	}
	appLog.clear("flash:log")
	a.setFlashLog()
	logPath, logFile, _ := openSessionLog(defaultWorkDir(), label)
	return &flashSession{
		app:     a,
		ctx:     ctx,
		taskID:  taskID,
		dev:     dev,
		stage:   stage,
		logPath: logPath,
		logFile: logFile,
	}
}

func (s *flashSession) close() {
	if s.logFile != nil {
		_ = s.logFile.Close()
	}
}

func (s *flashSession) logf(line string) {
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return
	}
	text := line + "\n"
	s.logMu.Lock()
	if s.logFile != nil {
		_, _ = io.WriteString(s.logFile, text)
	}
	s.logMu.Unlock()
	appLog.append("flash:log", []byte(text))
	s.app.emit("flash:log", text)
}

func (s *flashSession) emitPhase(phase string, percent int, message string, extras ...*flashPhasePayload) {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	p := flashPhasePayload{Phase: phase, Percent: percent, Message: message, Stage: s.stage}
	if len(extras) > 0 && extras[0] != nil {
		extra := extras[0]
		if extra.Unlock != "" {
			p.Unlock = extra.Unlock
		}
		if extra.Manufacturer != "" {
			p.Manufacturer = extra.Manufacturer
		}
		if extra.Model != "" {
			p.Model = extra.Model
		}
		if extra.Codename != "" {
			p.Codename = extra.Codename
		}
		if extra.Port != "" {
			p.Port = extra.Port
		}
	}
	if b, err := json.Marshal(p); err == nil {
		s.app.emit("flash:phase", string(b))
	}
}

func (s *flashSession) fail(err error) {
	msg := err.Error()
	if s.ctx.Err() == context.Canceled {
		msg = "cancelled by user"
	}
	s.logf("ERROR: " + msg)
	s.app.emit("flash:error", msg)
}

func (s *flashSession) unlockRequired(unlock, manufacturer, model, codename string) {
	s.emitPhase("unlock_required", 0, "Bootloader is locked", &flashPhasePayload{
		Unlock:       unlock,
		Manufacturer: manufacturer,
		Model:        model,
		Codename:     codename,
		Port:         s.dev.Port,
	})
	s.fail(errors.New("bootloader is locked; unlock it first, then retry"))
}

// flashMethodLabel turns a catalog flash_method recipe name into wording
// that makes sense in user-visible flash progress logs.
func flashMethodLabel(method string) string {
	m := strings.ToLower(strings.TrimSpace(method))
	switch {
	case m == "fastboot-bootimg", m == "fastboot":
		return "fastboot"
	case m == "adb-dd":
		return "ADB"
	case strings.HasPrefix(m, "heimdall"):
		return "Download Mode"
	default:
		return method
	}
}

type flashDonePayload struct {
	TaskID  string `json:"taskId"`
	Port    string `json:"port"`
	Method  string `json:"method"`
	Stage   string `json:"stage"`
	Image   string `json:"image"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Log     string `json:"log,omitempty"`
}

func (s *flashSession) emitDone(method, imagePath, version, sha256 string) {
	payload, _ := json.Marshal(flashDonePayload{
		TaskID:  s.taskID,
		Port:    s.dev.Port,
		Method:  method,
		Stage:   s.stage,
		Image:   imagePath,
		Version: version,
		SHA256:  sha256,
		Log:     s.logPath,
	})
	s.app.emit("flash:done", string(payload))
}

// flashBusy reports whether a flash task currently owns the USB flasher.
func (a *App) flashBusy() bool {
	a.flashTaskMu.Lock()
	defer a.flashTaskMu.Unlock()
	return len(a.flashTasks) > 0
}

func (a *App) markMinkernelFlashed(port string) {
	if strings.TrimSpace(port) == "" {
		return
	}
	a.flashTaskMu.Lock()
	if a.minkernelFlashed == nil {
		a.minkernelFlashed = make(map[string]bool)
	}
	a.minkernelFlashed[port] = true
	a.flashTaskMu.Unlock()
}

func (a *App) minkernelAlreadyFlashed(port string) bool {
	a.flashTaskMu.Lock()
	defer a.flashTaskMu.Unlock()
	return a.minkernelFlashed[port]
}

// reserveFlashTask registers a task id unless another flash is already in
// flight. It returns the busy error when a task is active.
func (a *App) reserveFlashTask(id string, cancel context.CancelFunc) error {
	a.flashTaskMu.Lock()
	defer a.flashTaskMu.Unlock()
	if len(a.flashTasks) > 0 {
		cancel()
		return errors.New("a flash is already running on this phone; wait for it to finish or cancel it")
	}
	a.flashTasks[id] = cancel
	return nil
}

// StartFlashMinkernel starts the continuous MinKernel workflow: flash the
// signed mk/<port> image to the catalog boot partition, reboot into MinKernel,
// keep it in MinKernel fastboot while preparing PRP recovery, flash PRP from
// MinKernel fastboot, and boot PRP recovery. It returns a task id immediately;
// progress arrives via flash:* events. Wails-bound.
func (a *App) StartFlashMinkernel(port string) (string, error) {
	port = strings.TrimSpace(port)
	if port == "" {
		return "", errors.New("port is required")
	}
	if a.flashBusy() {
		return "", errors.New("a flash is already running on this phone; wait for it to finish or cancel it")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	cat, err := a.ensureCatalog(ctx)
	cancel()
	if err != nil {
		return "", err
	}
	dev := cat.FindByPort(port)
	if dev == nil {
		return "", fmt.Errorf("device %q is not in the signed catalog", port)
	}
	if !strings.EqualFold(strings.TrimSpace(dev.Bootloader.Kind), "minkernel") {
		return "", fmt.Errorf("device %s does not use MinKernel", port)
	}
	method := strings.ToLower(strings.TrimSpace(dev.FlashMethod))
	if method != "fastboot-bootimg" && method != "fastboot" {
		return "", fmt.Errorf("device %s does not use fastboot (flash_method %q)", port, dev.FlashMethod)
	}
	if strings.TrimSpace(dev.Flash.BootPartition) == "" {
		return "", fmt.Errorf("device %s has no boot_partition in the signed catalog", port)
	}
	if a.minkernelAlreadyFlashed(port) {
		return "", errors.New("MinKernel was already flashed on this phone; install PRP recovery instead")
	}
	st := a.GetDeviceState()
	if st.State == devicewatch.StatePRP {
		return "", errors.New("the phone is already in PRP recovery; install PeacockOS from the PRP dashboard")
	}
	if st.State == devicewatch.StateMTP && st.MTP != nil && st.MTP.Minkernel {
		return "", errors.New("MinKernel is already running, use the PRP recovery options on the device screen")
	}
	if st.State == devicewatch.StateFastboot && st.Fastboot != nil &&
		(st.Fastboot.Minkernel || minkernel.IsProduct(st.Fastboot.Product) || minkernel.IsSerial(st.Fastboot.Serial)) {
		return "", errors.New("MinKernel is already running on this phone; install PRP recovery instead")
	}

	id, err := newBuildID()
	if err != nil {
		return "", err
	}
	taskCtx, cancelTask := context.WithCancel(context.Background())
	if err := a.reserveFlashTask(id, cancelTask); err != nil {
		return "", err
	}
	// Re-check under the task lock: a concurrent StartFlashMinkernel for the
	// same port may have marked the stage done while we were validating.
	if a.minkernelAlreadyFlashed(port) {
		a.unregisterFlashTask(id)
		cancelTask()
		return "", errors.New("MinKernel was already flashed on this phone; install PRP recovery instead")
	}
	devCopy := *dev
	go func() {
		defer a.unregisterFlashTask(id)
		defer cancelTask()
		// The watcher suspends fastboot probes while this task owns USB.
		a.runFlashMinkernel(taskCtx, id, devCopy, st)
	}()
	return id, nil
}

// StartFlashPRP starts the PRP recovery stage for MinKernel devices (from
// MinKernel fastboot) or the legacy single-stage PRP flash for lk2nd/adb-dd/
// heimdall recipes. It returns a task id immediately; progress arrives via
// flash:* events. Wails-bound.
func (a *App) StartFlashPRP(port, method string) (string, error) {
	port = strings.TrimSpace(port)
	if port == "" {
		return "", errors.New("port is required")
	}
	if a.flashBusy() {
		return "", errors.New("a flash is already running on this phone; wait for it to finish or cancel it")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	cat, err := a.ensureCatalog(ctx)
	cancel()
	if err != nil {
		return "", err
	}
	dev := cat.FindByPort(port)
	if dev == nil {
		return "", fmt.Errorf("device %q is not in the signed catalog", port)
	}
	if dev.FlashMethod == "" {
		return "", fmt.Errorf("device %s has no flash_method", port)
	}
	if strings.EqualFold(dev.FlashMethod, "qemu") {
		return "", errors.New("qemu targets cannot be flashed over USB")
	}
	method = strings.ToLower(strings.TrimSpace(method))
	if method == "" {
		method = strings.ToLower(strings.TrimSpace(dev.FlashMethod))
	}
	isMinkernel := strings.EqualFold(strings.TrimSpace(dev.Bootloader.Kind), "minkernel")
	if isMinkernel {
		if method != "fastboot-bootimg" && method != "fastboot" {
			return "", fmt.Errorf("device %s installs PRP from MinKernel fastboot, not %q", port, method)
		}
	} else {
		switch {
		case method == "fastboot-bootimg", method == "fastboot", method == "adb-dd",
			strings.HasPrefix(method, "heimdall"):
		default:
			return "", fmt.Errorf("unsupported flash method %q", method)
		}
	}
	if st := a.GetDeviceState(); st.State == devicewatch.StatePRP {
		return "", errors.New("the phone is already in PRP recovery; install PeacockOS from the PRP dashboard")
	}

	id, err := newBuildID()
	if err != nil {
		return "", err
	}
	taskCtx, cancelTask := context.WithCancel(context.Background())
	if err := a.reserveFlashTask(id, cancelTask); err != nil {
		return "", err
	}
	devCopy := *dev
	go func() {
		defer a.unregisterFlashTask(id)
		defer cancelTask()
		a.runFlashPRP(taskCtx, id, devCopy, method)
	}()
	return id, nil
}

func (a *App) registerFlashTask(id string, cancel context.CancelFunc) {
	a.flashTaskMu.Lock()
	a.flashTasks[id] = cancel
	a.flashTaskMu.Unlock()
}

func (a *App) unregisterFlashTask(id string) {
	a.flashTaskMu.Lock()
	delete(a.flashTasks, id)
	a.flashTaskMu.Unlock()
}

// CancelTask cancels an in-flight flash task by id. If the id matches an
// active PRP install/flavor task instead, it asks prpd to cancel it. Wails-bound.
func (a *App) CancelTask(id string) bool {
	a.flashTaskMu.Lock()
	cancel, ok := a.flashTasks[id]
	a.flashTaskMu.Unlock()
	if ok {
		cancel()
		return true
	}
	if client, err := a.getPRPClient(); err == nil {
		ctx, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		if _, err := client.Call(ctx, "install.cancel", map[string]any{"taskId": id}); err == nil {
			return true
		}
	}
	return false
}

func (a *App) runFlashMinkernel(ctx context.Context, taskID string, dev catalog.Device, state devicewatch.DeviceState) {
	s := a.newFlashSession(ctx, taskID, dev, "minkernel")
	defer s.close()
	logf := s.logf
	emitPhase := s.emitPhase
	fail := s.fail

	logf(fmt.Sprintf("[peacock-gui] MinKernel flash %s (%s)", dev.Name, dev.Port))
	if s.logPath != "" {
		logf("[peacock-gui] log: " + s.logPath)
	}
	emitPhase("download", 1, "Preparing flash tools")
	a.setMinkernelPending(dev.Port)
	defer a.setMinkernelPending("")

	root, err := ensureFlasher()
	if err != nil {
		fail(fmt.Errorf("flash tools unavailable: %w", err))
		return
	}
	a.onFlashRootReady(root)
	a.setFlashLog()

	client, errMsg := a.catalogClientOrErr()
	if client == nil {
		fail(errors.New(errMsg))
		return
	}

	// 1. Resolve + download + verify the signed MinKernel image.
	emitPhase("download", 5, "Resolving MinKernel image")
	kind, name := bootloaderImageTarget(dev)
	if kind == "" || name == "" {
		fail(errors.New("device has no MinKernel image in the signed catalog"))
		return
	}
	// An earlier recovery check may have cached an older bootloader.
	idx, _, err := client.RefreshImageIndex(ctx)
	if err != nil {
		fail(err)
		return
	}
	img, err := idx.Resolve(kind, name, dev.Arch)
	if err != nil {
		fail(err)
		return
	}
	mkPath, err := client.EnsureImage(ctx, *img, func(done, total int64) {
		pct := 5
		if total > 0 {
			pct = 5 + int(done*28/total)
			if pct > 33 {
				pct = 33
			}
		}
		emitPhase("download", pct, "Downloading MinKernel image")
	})
	if err != nil {
		fail(fmt.Errorf("download MinKernel image: %w", err))
		return
	}
	emitPhase("verify", 38, "Verified MinKernel signature and sha256")
	logf(fmt.Sprintf("verified %s version=%s sha256=%s", filepath.Base(mkPath), img.Version, img.SHA256))

	// 2. Find the fastboot transport and confirm the bootloader is unlocked.
	var serial string
	adbC := a.adbClientFor(root)
	switch {
	case state.State == devicewatch.StateADB && state.Serial != "":
		emitPhase("unlock-check", 40, "Checking bootloader lock state")
		unlock := state.Unlock
		if props, perr := adbC.Props(ctx, state.Serial); perr == nil {
			unlock = unlockFromProps(props)
		}
		if unlock == devicewatch.UnlockLocked {
			s.unlockRequired(unlock,
				firstNonEmptyStr(state.Manufacturer, dev.Manufacturer),
				firstNonEmptyStr(state.Model, dev.Name),
				firstNonEmptyStr(state.MatchedPort, state.Codename, dev.Port))
			return
		}
		if unlock != devicewatch.UnlockUnlocked {
			logf("warning: could not confirm unlock state over ADB; continuing")
		}
		emitPhase("unlock-check", 42, "Rebooting into bootloader")
		if adbC != nil {
			if rerr := adbC.Reboot(ctx, state.Serial, "bootloader"); rerr != nil {
				logf("warning: adb reboot bootloader: " + rerr.Error())
			}
		}
		if fbs, ok := waitFastbootSerial(ctx, root, 30*time.Second); ok {
			serial = fbs
		} else {
			fail(errors.New("device did not appear in fastboot mode after rebooting"))
			return
		}
	case state.State == devicewatch.StateFastboot && state.Fastboot != nil && state.Fastboot.Serial != "":
		serial = state.Fastboot.Serial
	case state.State == devicewatch.StateADBUnauthorized:
		fail(errors.New("approve the USB debugging prompt on the phone, then retry"))
		return
	case state.State == devicewatch.StateMTP:
		if state.MTP != nil && state.MTP.Minkernel {
			fail(errors.New("MinKernel is already running, use the PRP recovery options on the device screen"))
			return
		}
		fail(errors.New("turn on USB debugging in Developer options so Peacock can restart the phone into fastboot, then retry"))
		return
	case state.State == devicewatch.StatePRP:
		fail(errors.New("the phone is running PRP recovery; MinKernel does not need to be flashed from PRP"))
		return
	}
	if serial == "" {
		if fbs, ok := waitFastbootSerial(ctx, root, 10*time.Second); ok {
			serial = fbs
		}
	}
	if serial == "" {
		fail(errors.New("no fastboot device found; connect the phone in Android with USB debugging or in fastboot mode and retry"))
		return
	}
	ids, err := pipeline.FastbootDevices(ctx, root)
	if err != nil || len(ids) != 1 || ids[0] != serial {
		fail(errors.New("could not confirm the selected fastboot device. Connect only that phone and retry"))
		return
	}
	if dev.Port == "xiaomi-daisy" {
		out, err := pipeline.FastbootGetVar(ctx, root, serial, "product")
		if err != nil || minkernel.ParseFastbootProduct(out) != "daisy" {
			fail(errors.New("could not confirm daisy in Xiaomi fastboot. Check the phone and retry"))
			return
		}
		logf("confirmed Xiaomi fastboot product daisy")
	}
	emitPhase("unlock-check", 44, "Checking bootloader lock state")
	unlockOut, uerr := pipeline.FastbootGetVar(ctx, root, serial, "unlocked")
	if uerr != nil {
		logf("warning: fastboot getvar unlocked: " + uerr.Error())
	}
	unlock := devicewatch.ParseFastbootUnlocked(unlockOut)
	if unlock == devicewatch.UnlockLocked {
		s.unlockRequired(unlock,
			firstNonEmptyStr(state.Manufacturer, dev.Manufacturer),
			firstNonEmptyStr(state.Model, dev.Name),
			firstNonEmptyStr(state.MatchedPort, state.Codename, dev.Port))
		return
	}
	if unlock != devicewatch.UnlockUnlocked {
		logf("warning: fastboot did not report unlocked=yes; continuing")
	}

	// 3. Flash MinKernel persistently to the catalog boot partition and reboot.
	plan := pipeline.FlashPlan{
		Method:          "fastboot-bootimg",
		Recipe:          dev.Flash,
		Stage:           pipeline.StageMinkernelBoot,
		BootloaderImage: mkPath,
		Reboot:          "system",
	}
	err = pipeline.FlashPRP(ctx, root, serial, plan, func(phase string, percent int, message string) {
		if phase == "done" {
			return
		}
		emitPhase(phase, 45+(percent*30)/100, message)
	}, logf)
	if err != nil {
		fail(err)
		return
	}

	// 4. The phone restarts into MinKernel. Mark stage 1 done and continue
	// directly into PRP recovery: no second user action.
	a.markMinkernelFlashed(dev.Port)
	emitPhase("wait", 80, "Waiting for MinKernel")
	logf("waiting for the phone to restart in MinKernel fastboot")
	mkSerial, ok := waitFastbootMinkernel(ctx, root, 60*time.Second)
	if !ok {
		fail(errors.New("phone did not restart in MinKernel fastboot; keep the phone connected and retry"))
		return
	}
	a.rememberMinkernelSerial(mkSerial, dev.Port)
	s.stage = "prp"
	logf("MinKernel fastboot detected (" + mkSerial + "); continuing with PRP recovery install")
	method := strings.ToLower(strings.TrimSpace(dev.FlashMethod))
	if method == "" {
		method = "fastboot-bootimg"
	}
	a.runFlashPRPStage(ctx, dev, method, s)
}

func (a *App) runFlashPRP(ctx context.Context, taskID string, dev catalog.Device, method string) {
	s := a.newFlashSession(ctx, taskID, dev, "prp")
	defer s.close()
	a.runFlashPRPStage(ctx, dev, method, s)
}

func (a *App) runFlashPRPStage(ctx context.Context, dev catalog.Device, method string, s *flashSession) {
	logf := s.logf
	emitPhase := s.emitPhase
	fail := s.fail
	isMinkernel := strings.EqualFold(strings.TrimSpace(dev.Bootloader.Kind), "minkernel")
	if isMinkernel {
		a.setMinkernelPending(dev.Port)
		defer a.setMinkernelPending("")
	}

	logf(fmt.Sprintf("[peacock-gui] PRP flash %s (%s) via %s", dev.Name, dev.Port, flashMethodLabel(method)))
	if s.logPath != "" {
		logf("[peacock-gui] log: " + s.logPath)
	}
	emitPhase("download", 1, "Preparing flash tools")

	// The flash chroot carries fastboot/heimdall/adb; provision on demand.
	root, err := ensureFlasher()
	if err != nil {
		fail(fmt.Errorf("flash tools unavailable: %w", err))
		return
	}
	a.onFlashRootReady(root)
	a.setFlashLog()

	client, errMsg := a.catalogClientOrErr()
	if client == nil {
		fail(errors.New(errMsg))
		return
	}

	// 1. Legacy flows download/verify PRP before transport checks, matching
	// the original single-stage order. MinKernel waits until its fastboot
	// serial is confirmed so the keepalive can hold its menu open while the
	// image is fetched.
	var img *catalog.Image
	var imagePath string
	downloadPRP := func() bool {
		emitPhase("download", 5, "Resolving PRP recovery image")
		var derr error
		img, imagePath, derr = client.EnsureDeviceImage(ctx, "prp", dev.Port, dev.Arch, func(done, total int64) {
			pct := 5
			if total > 0 {
				pct = 5 + int(done*30/total)
				if pct > 35 {
					pct = 35
				}
			}
			emitPhase("download", pct, "Downloading PRP recovery image")
		})
		if derr != nil {
			fail(fmt.Errorf("download PRP recovery image: %w", derr))
			return false
		}
		emitPhase("verify", 38, "Verified signature and sha256")
		logf(fmt.Sprintf("verified %s version=%s sha256=%s", filepath.Base(imagePath), img.Version, img.SHA256))
		return true
	}
	if !isMinkernel {
		if !downloadPRP() {
			return
		}
	}

	// 2. Determine transport + serial and check unlock state.
	var serial string
	state := a.GetDeviceState()
	adbC := a.adbClientFor(root)

	switch {
	case method == "adb-dd":
		if state.State == devicewatch.StateADB && state.Serial != "" {
			serial = state.Serial
		}
		if serial == "" {
			devs, derr := adbC.Devices(ctx)
			if derr != nil {
				fail(fmt.Errorf("adb devices: %w", derr))
				return
			}
			for _, d := range devs {
				if d.State == "device" {
					serial = d.Serial
					break
				}
			}
		}
		if serial == "" {
			fail(errors.New("no authorized ADB device found; enable USB debugging and approve this computer"))
			return
		}
		emitPhase("unlock-check", 40, "Checking bootloader lock state")
		unlock := state.Unlock
		if props, perr := adbC.Props(ctx, serial); perr == nil {
			unlock = unlockFromProps(props)
		}
		if unlock == devicewatch.UnlockLocked {
			s.unlockRequired(unlock,
				firstNonEmptyStr(state.Manufacturer, dev.Manufacturer),
				firstNonEmptyStr(state.Model, dev.Name),
				firstNonEmptyStr(state.MatchedPort, state.Codename, dev.Port))
			return
		}
		if unlock != devicewatch.UnlockUnlocked {
			logf("warning: could not confirm unlock state over ADB; continuing")
		}

	case strings.HasPrefix(method, "heimdall"):
		serial = "download-mode"
		emitPhase("unlock-check", 40, "Confirming Download Mode")
		detected, derr := pipeline.FlashDetect(ctx, root, "heimdall")
		if derr != nil {
			fail(fmt.Errorf("detect download mode: %w", derr))
			return
		}
		if len(detected) == 0 {
			fail(errors.New("no Samsung device in Download Mode detected; put the phone into Download Mode and retry"))
			return
		}
		logf("heimdall device detected in Download Mode")

	default: // fastboot-bootimg / fastboot
		if isMinkernel {
			var ok bool
			serial, ok = waitFastbootMinkernel(ctx, root, 5*time.Second)
			if !ok {
				if a.minkernelAlreadyFlashed(dev.Port) {
					fail(errors.New("phone is not in MinKernel fastboot; keep it connected so it can restart into MinKernel, then retry"))
				} else {
					fail(errors.New("phone is not in MinKernel fastboot; start Flash MinKernel for this phone in Peacock GUI so it can continue to PRP recovery"))
				}
				return
			}
			a.rememberMinkernelSerial(serial, dev.Port)
			a.markMinkernelFlashed(dev.Port)
			emitPhase("unlock-check", 40, "Checking bootloader lock state")
			unlockOut, uerr := pipeline.FastbootGetVar(ctx, root, serial, "unlocked")
			if uerr != nil {
				logf("warning: fastboot getvar unlocked: " + uerr.Error())
			}
			unlock := devicewatch.ParseFastbootUnlocked(unlockOut)
			if unlock == devicewatch.UnlockLocked {
				s.unlockRequired(unlock,
					firstNonEmptyStr(state.Manufacturer, dev.Manufacturer),
					firstNonEmptyStr(state.Model, dev.Name),
					firstNonEmptyStr(state.MatchedPort, state.Codename, dev.Port))
				return
			}
			if unlock != devicewatch.UnlockUnlocked {
				logf("warning: fastboot did not report unlocked=yes; continuing")
			}
			emitPhase("unlock-check", 44, "Confirming MinKernel fastboot")
			out, perr := pipeline.FastbootGetVar(ctx, root, serial, "product")
			if perr != nil {
				fail(fmt.Errorf("fastboot getvar product: %w", perr))
				return
			}
			product := minkernel.ParseFastbootProduct(out)
			if !minkernel.IsProduct(product) && !minkernel.IsSerial(serial) {
				if a.minkernelAlreadyFlashed(dev.Port) {
					fail(fmt.Errorf("fastboot reports product %q, not MinKernel; keep the phone connected so it can restart into MinKernel, then retry", product))
				} else {
					fail(fmt.Errorf("fastboot reports product %q, not MinKernel; start Flash MinKernel for this phone in Peacock GUI so it can continue to PRP recovery", product))
				}
				return
			}
			logf("MinKernel fastboot confirmed")
			// Keep sending fastboot commands while the image downloads so
			// MinKernel sees activity and suspends its auto-boot countdown.
			stopPause := startFastbootPause(ctx, root, serial)
			downloaded := downloadPRP()
			stopPause()
			if !downloaded {
				return
			}
		} else {
			if state.State == devicewatch.StateADB {
				if state.Unlock == devicewatch.UnlockLocked {
					s.unlockRequired(state.Unlock,
						firstNonEmptyStr(state.Manufacturer, dev.Manufacturer),
						firstNonEmptyStr(state.Model, dev.Name),
						firstNonEmptyStr(state.MatchedPort, state.Codename, dev.Port))
					return
				}
				emitPhase("unlock-check", 40, "Rebooting into bootloader")
				if adbC != nil && state.Serial != "" {
					if rerr := adbC.Reboot(ctx, state.Serial, "bootloader"); rerr != nil {
						logf("warning: adb reboot bootloader: " + rerr.Error())
					}
				}
				if fbs, ok := waitFastbootSerial(ctx, root, 30*time.Second); ok {
					serial = fbs
				} else {
					fail(errors.New("device did not appear in fastboot mode after rebooting"))
					return
				}
			} else if state.State == devicewatch.StateFastboot && state.Fastboot != nil && state.Fastboot.Serial != "" {
				serial = state.Fastboot.Serial
			}
			if serial == "" {
				if fbs, ok := waitFastbootSerial(ctx, root, 5*time.Second); ok {
					serial = fbs
				}
			}
			if serial == "" {
				fail(errors.New("no fastboot device found; connect the phone in fastboot mode"))
				return
			}
			emitPhase("unlock-check", 40, "Checking bootloader lock state")
			unlockOut, uerr := pipeline.FastbootGetVar(ctx, root, serial, "unlocked")
			if uerr != nil {
				logf("warning: fastboot getvar unlocked: " + uerr.Error())
			}
			unlock := devicewatch.ParseFastbootUnlocked(unlockOut)
			if unlock == devicewatch.UnlockLocked {
				s.unlockRequired(unlock,
					firstNonEmptyStr(state.Manufacturer, dev.Manufacturer),
					firstNonEmptyStr(state.Model, dev.Name),
					firstNonEmptyStr(state.MatchedPort, state.Codename, dev.Port))
				return
			}
			if unlock != devicewatch.UnlockUnlocked {
				logf("warning: fastboot did not report unlocked=yes; continuing")
			}
		}
	}

	// 3. Optional bootloader image for legacy lk2nd split-boot recipes.
	var bootloaderPath string
	if !isMinkernel && strings.HasPrefix(method, "fastboot") && dev.Flash.LK2NDSplitBoot {
		emitPhase("bootloader", 58, "Downloading bootloader image")
		blPath, berr := a.ensureBootloaderImage(ctx, dev, logf, func(done, total int64) {
			pct := 58
			if total > 0 {
				pct = 58 + int(done*7/total)
			}
			emitPhase("bootloader", pct, "Downloading bootloader image")
		})
		if berr != nil {
			fail(fmt.Errorf("bootloader image: %w", berr))
			return
		}
		bootloaderPath = blPath
	}

	// 4. Run the recipe.
	reboot := "recovery"
	if strings.HasPrefix(method, "heimdall") {
		reboot = ""
	}
	stage := pipeline.StageDefault
	if isMinkernel {
		stage = pipeline.StageMinkernelPRP
	}
	plan := pipeline.FlashPlan{
		Method:          method,
		Recipe:          dev.Flash,
		Stage:           stage,
		Image:           imagePath,
		BootloaderImage: bootloaderPath,
		Reboot:          reboot,
	}
	logf(fmt.Sprintf("flashing %s via %s (serial=%s)", filepath.Base(imagePath), flashMethodLabel(method), serial))
	err = pipeline.FlashPRP(ctx, root, serial, plan, func(phase string, percent int, message string) {
		if phase == "done" {
			// flash:done is emitted after we record the result below.
			return
		}
		emitPhase(phase, 65+(percent*30)/100, message)
	}, logf)
	if err != nil {
		fail(err)
		return
	}

	emitPhase("done", 100, "PRP recovery flashed")
	if isMinkernel {
		logf("PRP recovery flashed from MinKernel; phone is rebooting into PRP recovery")
	} else {
		logf("PRP recovery flashed successfully; waiting for the device to boot PRP")
	}
	s.emitDone(method, imagePath, img.Version, img.SHA256)
}

// ensureBootloaderImage downloads the signed bootloader (mk) image for dev,
// falling back to a local peacock-ports build for lk2nd ports without a
// published image.
func (a *App) ensureBootloaderImage(ctx context.Context, dev catalog.Device, logf func(string), progress func(done, total int64)) (string, error) {
	client, errMsg := a.catalogClientOrErr()
	if client == nil {
		return "", errors.New(errMsg)
	}
	kind, name := bootloaderImageTarget(dev)
	if kind != "" && name != "" {
		_, path, err := client.EnsureDeviceImage(ctx, kind, name, dev.Arch, progress)
		if err == nil {
			return path, nil
		}
		if dev.Bootloader.Kind != "lk2nd" {
			return "", err
		}
		if logf != nil {
			logf("catalog bootloader image unavailable: " + err.Error())
		}
	}
	if dev.Bootloader.Package == "" {
		return "", errors.New("device has no bootloader image in the catalog")
	}
	if logf != nil {
		logf("building bootloader " + dev.Bootloader.Package + " locally from peacock-ports")
	}
	arts, err := pipeline.BuildFlashSet(dev.Port, defaultWorkDir(), "auto", "", func(phase string, pct int) {
		if logf != nil {
			logf(fmt.Sprintf("bootloader build: %s (%d%%)", phase, pct))
		}
	})
	if err != nil {
		return "", fmt.Errorf("local bootloader build: %w", err)
	}
	if arts.Bootloader == "" {
		return "", errors.New("local bootloader build produced no image")
	}
	return arts.Bootloader, nil
}

func bootloaderImageTarget(dev catalog.Device) (string, string) {
	img := strings.TrimSpace(dev.Bootloader.Image)
	if img != "" {
		if parts := strings.SplitN(img, "/", 2); len(parts) == 2 {
			return parts[0], parts[1]
		}
		return "mk", img
	}
	if dev.Bootloader.Kind == "minkernel" {
		return "mk", dev.Port
	}
	return "", ""
}

const fastbootPollCallTimeout = 2 * time.Second

// waitFastbootSerial polls fastboot devices until one appears or timeout.
func waitFastbootSerial(ctx context.Context, root string, timeout time.Duration) (string, bool) {
	deadline := time.Now().Add(timeout)
	for {
		callCtx, cancel := context.WithTimeout(ctx, fastbootPollCallTimeout)
		serials, err := pipeline.FastbootDevices(callCtx, root)
		cancel()
		if err == nil && len(serials) > 0 {
			return serials[0], true
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return "", false
		}
		select {
		case <-ctx.Done():
			return "", false
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// waitFastbootMinkernel polls until a fastboot device identifies as MinKernel
// (QCOM "MinKernel", MTK "MimKermel23"/"OKAYMimKermel23", or a MinKernel serial).
// One fastboot getvar is sent per poll so MinKernel's auto-boot countdown stays
// suspended even when the serial alone identifies it.
func waitFastbootMinkernel(ctx context.Context, root string, timeout time.Duration) (string, bool) {
	return waitFastbootMinkernelWith(ctx, timeout,
		func(callCtx context.Context) ([]string, error) {
			return pipeline.FastbootDevices(callCtx, root)
		},
		func(callCtx context.Context, serial, key string) (string, error) {
			return pipeline.FastbootGetVar(callCtx, root, serial, key)
		},
	)
}

func waitFastbootMinkernelWith(
	ctx context.Context,
	timeout time.Duration,
	devices func(context.Context) ([]string, error),
	getvar func(context.Context, string, string) (string, error),
) (string, bool) {
	deadline := time.Now().Add(timeout)
	for {
		callCtx, cancel := context.WithTimeout(ctx, fastbootPollCallTimeout)
		serials, err := devices(callCtx)
		cancel()
		if err == nil {
			for _, s := range serials {
				callCtx, cancel := context.WithTimeout(ctx, fastbootPollCallTimeout)
				out, gerr := getvar(callCtx, s, "product")
				cancel()
				if gerr != nil {
					continue
				}
				prod := minkernel.ParseFastbootProduct(out)
				if minkernel.IsProduct(prod) || minkernel.IsSerial(s) {
					return s, true
				}
			}
		}
		remaining := time.Until(deadline)
		if ctx.Err() != nil || remaining <= 0 {
			return "", false
		}
		wait := 500 * time.Millisecond
		if remaining < wait {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", false
		case <-timer.C:
		}
	}
}

const minkernelPauseDelay = 300 * time.Millisecond

// startFastbootPause keeps issuing a fastboot getvar while a long operation
// (the PRP image download) runs. MinKernel suspends its auto-boot countdown
// whenever it sees fastboot command activity on the menu's USB poll loop.
func startFastbootPause(ctx context.Context, root, serial string) func() {
	pingCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		wait := time.NewTimer(minkernelPauseDelay)
		defer wait.Stop()
		for {
			select {
			case <-pingCtx.Done():
				return
			case <-wait.C:
			}
			callCtx, callCancel := context.WithTimeout(pingCtx, fastbootPollCallTimeout)
			_, _ = pipeline.FastbootGetVar(callCtx, root, serial, "product")
			callCancel()
			wait.Reset(minkernelPauseDelay)
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func unlockFromProps(props map[string]string) string {
	if props == nil {
		return devicewatch.UnlockUnknown
	}
	locked := strings.ToLower(strings.TrimSpace(props["ro.boot.flash.locked"]))
	vb := strings.ToLower(strings.TrimSpace(props["ro.boot.verifiedbootstate"]))
	if locked == "0" {
		return devicewatch.UnlockUnlocked
	}
	if locked == "1" {
		return devicewatch.UnlockLocked
	}
	if vb == "orange" || vb == "yellow" {
		return devicewatch.UnlockUnlocked
	}
	if vb == "green" {
		return devicewatch.UnlockLocked
	}
	return devicewatch.UnlockUnknown
}

func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
