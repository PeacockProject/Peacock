package pipeline

// flash_recipe.go — data-driven PRP flashing recipes.
//
// The catalog's [device.flash] table drives the same semantics as
// PRP/scripts/flash-recovery.sh:
//
//   - fastboot-bootimg: optional product assertion, optional lk2nd split-boot
//     (partition-size probe, lk2nd image, boot partition), partition loops,
//     best-effort set_active.
//   - adb-dd: push + dd to recovery_block, read back the written blocks and
//     compare sha256.
//   - heimdall-*: stage-1 bootstrap via `heimdall flash --<PARTITION>`.
//
// All commands accept an injectable toolRunner so the tests can assert the
// exact argv without needing root or real hardware.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"peacock/internal/catalog"
	"peacock/internal/minkernel"
	"peacock/internal/procgroup"
	"peacock/internal/runner"
)

// FlashStage selects one of the two MinKernel stages. The zero stage keeps
// the legacy single-recipe flows (lk2nd split-boot, adb-dd, heimdall).
type FlashStage string

const (
	StageDefault       FlashStage = ""
	StageMinkernelBoot FlashStage = "minkernel-boot" // flash MinKernel to boot_partition, reboot into it
	StageMinkernelPRP  FlashStage = "minkernel-prp"  // flash PRP from MinKernel fastboot, boot recovery strictly
)

// FlashPlan is one flashing operation built from a catalog device recipe.
type FlashPlan struct {
	Method          string
	Recipe          catalog.FlashRecipe
	Stage           FlashStage
	Image           string // local PRP recovery image (host path)
	BootloaderImage string // optional lk2nd/minkernel image for split-boot/stage 1
	Reboot          string // "", "system", "recovery", "bootloader"

	// imageArg/bootloaderArg are the in-chroot paths after FlashPRP stages the
	// files into the flash chroot. Empty means use the host path directly
	// (unit tests drive runFlashPlan with fake runners).
	imageArg      string
	bootloaderArg string
}

// FlashProgress reports phase transitions during a flash.
type FlashProgress func(phase string, percent int, message string)

type toolRunner interface {
	Run(ctx context.Context, tool string, args ...string) (stdout, stderr []byte, err error)
}

const (
	fastbootProbeTimeout  = 5 * time.Second
	fastbootWriteTimeout  = 2 * time.Minute
	fastbootRebootTimeout = 15 * time.Second
)

// withDefaultTimeout bounds a fastboot operation when the caller did not set a
// shorter deadline. A vanished USB device otherwise leaves fastboot waiting
// forever and wedges whichever goroutine (watcher or flash task) issued it.
func withDefaultTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

// configureCmdCancel puts the command in its own process group and kills the
// whole group on context cancellation. `sudo chroot ... fastboot` leaves the
// real fastboot child alive if only sudo is killed, holding the USB device.
// procgroup escalates via sudo because the child runs as root.
func configureCmdCancel(cmd *exec.Cmd) {
	procgroup.Configure(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return procgroup.KillGroup(cmd.Process.Pid)
	}
	cmd.WaitDelay = 2 * time.Second
}

type chrootToolRunner struct {
	root string
}

func isFastbootProbe(args []string) bool {
	if len(args) != 4 || args[0] != "-s" {
		return false
	}
	return args[2] == "getvar" || (args[2] == "oem" && (args[3] == "installedprp" || args[3] == "installedos"))
}

func flashCommand(ctx context.Context, root, tool string, args ...string) *exec.Cmd {
	if root == "" {
		return exec.CommandContext(ctx, tool, args...)
	}
	argv := []string{"chroot", root}
	// sudo may put its privileged child in a different process group.
	// Give read-only probes their own deadline inside Alpine so a missing
	// device cannot leave fastboot waiting after the watcher times out.
	if tool == "fastboot" && isFastbootProbe(args) {
		if deadline, ok := ctx.Deadline(); ok {
			seconds := max(1, (time.Until(deadline)+time.Second-1)/time.Second)
			argv = append(argv, "/bin/busybox", "timeout", "-s", "KILL", fmt.Sprint(int64(seconds)))
		}
	}
	argv = append(argv, "/usr/bin/"+tool)
	argv = append(argv, args...)
	return exec.CommandContext(ctx, "sudo", argv...)
}

func (r *chrootToolRunner) Run(ctx context.Context, tool string, args ...string) ([]byte, []byte, error) {
	cmd := flashCommand(ctx, r.root, tool, args...)
	configureCmdCancel(cmd)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return out.Bytes(), errBuf.Bytes(), err
}

// FastbootDevices lists fastboot serials inside the flash chroot.
func FastbootDevices(ctx context.Context, root string) ([]string, error) {
	ctx, cancel := withDefaultTimeout(ctx, fastbootProbeTimeout)
	defer cancel()
	cleanup, err := mountUSB(root)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	r := &chrootToolRunner{root: root}
	out, errb, err := r.Run(ctx, "fastboot", "devices")
	if err != nil {
		return nil, fmt.Errorf("fastboot devices: %w (%s)", err, strings.TrimSpace(string(append(out, errb...))))
	}
	return ParseFastbootDevices(out), nil
}

// ParseFastbootDevices returns serials from fastboot devices output.
func ParseFastbootDevices(out []byte) []string {
	var serials []string
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 && fields[1] == "fastboot" && fields[0] != "" {
			serials = append(serials, fields[0])
		}
	}
	return serials
}

// FastbootGetVar runs `fastboot getvar <key>` and returns the combined output.
// fastboot prints getvar results to stderr and historically exits non-zero
// even on success, so output with a non-zero status is still returned.
func FastbootGetVar(ctx context.Context, root, serial, key string) (string, error) {
	ctx, cancel := withDefaultTimeout(ctx, fastbootProbeTimeout)
	defer cancel()
	cleanup, err := mountUSB(root)
	if err != nil {
		return "", err
	}
	defer cleanup()
	r := &chrootToolRunner{root: root}
	return fastbootGetVar(ctx, r, serial, key)
}

func fastbootGetVar(ctx context.Context, r toolRunner, serial, key string) (string, error) {
	args := append(serialArgs(serial), "getvar", key)
	out, errb, err := r.Run(ctx, "fastboot", args...)
	combined := string(append(append([]byte{}, out...), errb...))
	if ctx.Err() != nil {
		return combined, ctx.Err()
	}
	if err != nil && strings.TrimSpace(combined) == "" {
		return combined, fmt.Errorf("fastboot getvar %s: %w", key, err)
	}
	return combined, nil
}

// FastbootOEM runs `fastboot oem <command>` inside the flash chroot and
// returns the combined output. Like getvar, fastboot exits non-zero when the
// device answers FAIL, and the output still carries the reason, so output with
// a non-zero status is returned rather than discarded.
func FastbootOEM(ctx context.Context, root, serial, command string) (string, error) {
	ctx, cancel := withDefaultTimeout(ctx, fastbootProbeTimeout)
	defer cancel()
	cleanup, err := mountUSB(root)
	if err != nil {
		return "", err
	}
	defer cleanup()
	r := &chrootToolRunner{root: root}
	return fastbootOEM(ctx, r, serial, command)
}

func fastbootOEM(ctx context.Context, r toolRunner, serial, command string) (string, error) {
	args := append(serialArgs(serial), "oem", command)
	out, errb, err := r.Run(ctx, "fastboot", args...)
	combined := string(append(append([]byte{}, out...), errb...))
	if ctx.Err() != nil {
		return combined, ctx.Err()
	}
	if err != nil && strings.TrimSpace(combined) == "" {
		return combined, fmt.Errorf("fastboot oem %s: %w", command, err)
	}
	return combined, nil
}

// FastbootFlash flashes one partition inside the flash chroot.
func FastbootFlash(ctx context.Context, root, serial, partition, image string) error {
	ctx, cancel := withDefaultTimeout(ctx, fastbootWriteTimeout)
	defer cancel()
	cleanup, err := mountUSB(root)
	if err != nil {
		return err
	}
	defer cleanup()
	r := &chrootToolRunner{root: root}
	return fastbootFlash(ctx, r, serial, partition, image)
}

func fastbootFlash(ctx context.Context, r toolRunner, serial, partition, image string) error {
	args := append(serialArgs(serial), "flash", partition, image)
	out, errb, err := r.Run(ctx, "fastboot", args...)
	if err != nil {
		return fmt.Errorf("fastboot flash %s: %w (%s)", partition, err, strings.TrimSpace(combinedOut(out, errb)))
	}
	return nil
}

// FastbootSetActive sets the active slot.
func FastbootSetActive(ctx context.Context, root, serial, slot string) error {
	ctx, cancel := withDefaultTimeout(ctx, fastbootRebootTimeout)
	defer cancel()
	cleanup, err := mountUSB(root)
	if err != nil {
		return err
	}
	defer cleanup()
	r := &chrootToolRunner{root: root}
	return fastbootSetActive(ctx, r, serial, slot)
}

func fastbootSetActive(ctx context.Context, r toolRunner, serial, slot string) error {
	args := append(serialArgs(serial), "set_active", slot)
	out, errb, err := r.Run(ctx, "fastboot", args...)
	if err != nil {
		return fmt.Errorf("fastboot set_active %s: %w (%s)", slot, err, strings.TrimSpace(combinedOut(out, errb)))
	}
	return nil
}

// FastbootReboot reboots the device. Target "system" (or "") is a plain
// `fastboot reboot`; other targets are passed through. Flashing recovery on a
// device whose bootloader ignores `reboot recovery` falls back to a plain
// reboot and reports it in the log.
func FastbootReboot(ctx context.Context, root, serial, target string, logf func(string)) error {
	ctx, cancel := withDefaultTimeout(ctx, fastbootRebootTimeout)
	defer cancel()
	cleanup, err := mountUSB(root)
	if err != nil {
		return err
	}
	defer cleanup()
	r := &chrootToolRunner{root: root}
	return fastbootReboot(ctx, r, serial, target, logf)
}

func fastbootReboot(ctx context.Context, r toolRunner, serial, target string, logf func(string)) error {
	args := serialArgs(serial)
	args = append(args, "reboot")
	t := strings.ToLower(strings.TrimSpace(target))
	if t != "" && t != "system" {
		args = append(args, t)
	}
	out, errb, err := r.Run(ctx, "fastboot", args...)
	if err == nil {
		return nil
	}
	if t != "" && t != "system" {
		if logf != nil {
			logf(fmt.Sprintf("warning: fastboot reboot %s failed (%v); trying plain reboot", t, err))
		}
		plain := append(serialArgs(serial), "reboot")
		out2, errb2, err2 := r.Run(ctx, "fastboot", plain...)
		if err2 == nil {
			return nil
		}
		return fmt.Errorf("fastboot reboot: %w (%s)", err2, strings.TrimSpace(combinedOut(out2, errb2)))
	}
	return fmt.Errorf("fastboot reboot: %w (%s)", err, strings.TrimSpace(combinedOut(out, errb)))
}

// FlashPRP mounts USB into the flash chroot and executes the plan.
func FlashPRP(ctx context.Context, root, serial string, plan FlashPlan, progress FlashProgress, logf func(string)) error {
	if plan.Stage != StageMinkernelBoot && plan.Stage != StageMinkernelPRP {
		return errors.New("flash: select a MinKernel boot or recovery stage")
	}
	if plan.Stage == StageMinkernelBoot {
		if plan.BootloaderImage == "" {
			return errors.New("flash: no MinKernel bootloader image specified")
		}
	} else if plan.Image == "" {
		return errors.New("flash: no image specified")
	}
	if plan.Image != "" {
		if info, err := os.Stat(plan.Image); err != nil || info.IsDir() {
			if err == nil {
				err = errors.New("is a directory")
			}
			return fmt.Errorf("flash: recovery image not found: %s (%v)", plan.Image, err)
		}
	}
	if plan.BootloaderImage != "" {
		if info, err := os.Stat(plan.BootloaderImage); err != nil || info.IsDir() {
			if err == nil {
				err = errors.New("is a directory")
			}
			return fmt.Errorf("flash: bootloader image not found: %s (%v)", plan.BootloaderImage, err)
		}
	}
	cleanup, err := mountUSB(root)
	if err != nil {
		return err
	}
	defer cleanup()

	// The flash tools run inside the chroot, so host image paths do not
	// resolve there. Copy the artifacts into /tmp inside the chroot and
	// rewrite only the command arguments; plan.Image stays the host path so
	// adb-dd can hash it locally.
	method := strings.ToLower(strings.TrimSpace(plan.Method))
	if root != "" && method != "qemu" {
		staged, stageCleanup, err := stageChrootFiles(root, plan)
		if err != nil {
			return err
		}
		defer stageCleanup()
		if staged.Image != "" {
			plan.imageArg = staged.Image
		}
		if staged.BootloaderImage != "" {
			plan.bootloaderArg = staged.BootloaderImage
		}
	}
	return runFlashPlan(ctx, &chrootToolRunner{root: root}, serial, plan, progress, logf)
}

// stageChrootFiles copies the plan's host artifacts into <root>/tmp/peacock-flash-*
// and returns the chroot-relative paths plus a cleanup function.
func stageChrootFiles(root string, plan FlashPlan) (FlashPlan, func(), error) {
	staged := FlashPlan{}
	dirName := fmt.Sprintf("peacock-flash-%d", os.Getpid())
	hostDir := filepath.Join(root, "tmp", dirName)
	if err := runner.RunCmd(exec.Command("sudo", "mkdir", "-p", hostDir)); err != nil {
		return staged, func() {}, fmt.Errorf("creating chroot stage dir: %w", err)
	}
	cleanup := func() {
		_ = runner.RunCmd(exec.Command("sudo", "rm", "-rf", hostDir))
	}
	copyOne := func(src, prefix string) (string, error) {
		if src == "" {
			return "", nil
		}
		base := prefix + filepath.Base(src)
		if err := runner.RunCmd(exec.Command("sudo", "cp", src, filepath.Join(hostDir, base))); err != nil {
			return "", fmt.Errorf("staging %s in flash chroot: %w", filepath.Base(src), err)
		}
		return path.Join("/tmp", dirName, base), nil
	}
	var err error
	if staged.Image, err = copyOne(plan.Image, "img-"); err != nil {
		cleanup()
		return FlashPlan{}, func() {}, err
	}
	if staged.BootloaderImage, err = copyOne(plan.BootloaderImage, "boot-"); err != nil {
		cleanup()
		return FlashPlan{}, func() {}, err
	}
	return staged, cleanup, nil
}

func (e *recipeExec) imagePath() string {
	if e.plan.imageArg != "" {
		return e.plan.imageArg
	}
	return e.plan.Image
}

func (e *recipeExec) bootloaderPath() string {
	if e.plan.bootloaderArg != "" {
		return e.plan.bootloaderArg
	}
	return e.plan.BootloaderImage
}

func runFlashPlan(ctx context.Context, r toolRunner, serial string, plan FlashPlan, progress FlashProgress, logf func(string)) error {
	e := &recipeExec{ctx: ctx, r: r, serial: serial, plan: plan, progress: progress, logf: logf}
	method := strings.ToLower(strings.TrimSpace(plan.Method))
	fastbootMethod := method == "fastboot-bootimg" || method == "fastboot"
	switch plan.Stage {
	case StageMinkernelBoot:
		if !fastbootMethod {
			return fmt.Errorf("flash: MinKernel boot stage requires fastboot, got %q", plan.Method)
		}
		return e.flashMinkernelBoot()
	case StageMinkernelPRP:
		if !fastbootMethod {
			return fmt.Errorf("flash: MinKernel PRP stage requires fastboot, got %q", plan.Method)
		}
		return e.flashMinkernelPRP()
	case StageDefault:
	default:
		return fmt.Errorf("flash: unsupported stage %q", plan.Stage)
	}
	switch {
	case fastbootMethod:
		return e.flashFastboot()
	case method == "adb-dd":
		return e.flashAdbDD()
	case strings.HasPrefix(method, "heimdall"):
		return e.flashHeimdall()
	case method == "qemu":
		return errors.New("flash: qemu targets do not flash over USB")
	case method == "":
		return errors.New("flash: device has no flash_method")
	default:
		return fmt.Errorf("flash: unsupported flash_method %q", plan.Method)
	}
}

type recipeExec struct {
	ctx      context.Context
	r        toolRunner
	serial   string
	plan     FlashPlan
	progress FlashProgress
	logf     func(string)
}

func (e *recipeExec) log(line string) {
	if e.logf != nil {
		e.logf(line)
	}
}

func (e *recipeExec) phase(phase string, percent int, message string) {
	if e.progress != nil {
		e.progress(phase, percent, message)
	}
}

func (e *recipeExec) flashMinkernelBoot() error {
	recipe := e.plan.Recipe
	bootPart := strings.TrimSpace(recipe.BootPartition)
	if bootPart == "" {
		return errors.New("flash: catalog recipe has no boot_partition for MinKernel")
	}
	if e.plan.BootloaderImage == "" {
		return errors.New("flash: no MinKernel bootloader image specified")
	}
	e.phase("bootloader", 10, "Checking current boot mode")
	if minkernel.IsSerial(e.serial) {
		return errors.New("MinKernel is already running on this phone; continue with PRP recovery")
	}
	if out, err := fastbootGetVar(e.ctx, e.r, e.serial, "product"); err != nil {
		e.log("warning: fastboot getvar product: " + err.Error())
	} else {
		product := minkernel.ParseFastbootProduct(out)
		if minkernel.IsProduct(product) {
			return errors.New("MinKernel is already running on this phone; continue with PRP recovery")
		}
	}
	e.phase("bootloader", 20, "Flashing MinKernel")
	e.log(fmt.Sprintf("flashing %s -> %s", e.bootloaderPath(), bootPart))
	if err := fastbootFlash(e.ctx, e.r, e.serial, bootPart, e.bootloaderPath()); err != nil {
		return err
	}
	e.phase("bootloader", 75, "MinKernel flashed")
	e.phase("reboot", 88, "Rebooting into MinKernel")
	e.log("fastboot reboot")
	if err := fastbootReboot(e.ctx, e.r, e.serial, "", e.log); err != nil {
		return err
	}
	e.phase("done", 100, "MinKernel flashed")
	return nil
}

func (e *recipeExec) flashMinkernelPRP() error {
	recipe := e.plan.Recipe
	e.phase("recovery", 5, "Checking MinKernel fastboot")
	out, err := fastbootGetVar(e.ctx, e.r, e.serial, "product")
	if err != nil {
		return err
	}
	product := minkernel.ParseFastbootProduct(out)
	isMinkernel := minkernel.IsProduct(product) || minkernel.IsSerial(e.serial)
	if !isMinkernel {
		e.log(strings.TrimSpace(out))
		return fmt.Errorf("fastboot product %q is not MinKernel; let the phone restart into MinKernel fastboot and retry", product)
	}
	if product == "" {
		product = minkernel.CanonicalProduct
	}
	if !minkernel.ProductMatches(recipe.RequireProduct, product) {
		e.log(strings.TrimSpace(out))
		return fmt.Errorf("fastboot product is not %s", recipe.RequireProduct)
	}
	if recipe.LK2NDSplitBoot {
		return errors.New("flash: MinKernel recipe cannot use lk2nd split-boot")
	}

	parts := recipe.Partitions
	if len(parts) == 0 {
		parts = []string{"recovery"}
	}
	for i, part := range parts {
		pct := 15 + (i*65)/len(parts)
		e.phase("recovery", pct, "Flashing "+part)
		e.log(fmt.Sprintf("flashing %s -> %s", e.imagePath(), part))
		if err := fastbootFlash(e.ctx, e.r, e.serial, part, e.imagePath()); err != nil {
			return err
		}
	}
	if recipe.SetActive != "" {
		e.log("set active slot: " + recipe.SetActive)
		if err := fastbootSetActive(e.ctx, e.r, e.serial, recipe.SetActive); err != nil {
			e.log(fmt.Sprintf("warning: fastboot set_active %s failed; continuing", recipe.SetActive))
		}
	}

	e.phase("boot", 90, "Booting PRP recovery")
	if err := fastbootBootRecovery(e.ctx, e.r, e.serial, product, e.log); err != nil {
		return err
	}
	e.phase("done", 100, "PRP recovery flashed")
	return nil
}

// fastbootBootRecovery explicitly boots recovery from MinKernel fastboot. It
// never falls back to a plain reboot: on QCOM a failed `reboot recovery` may
// retry with `oem recovery`; MTK only accepts the reboot recovery command.
func fastbootBootRecovery(ctx context.Context, r toolRunner, serial, product string, logf func(string)) error {
	rebootArgs := append(serialArgs(serial), "reboot", "recovery")
	if logf != nil {
		logf("fastboot reboot recovery")
	}
	out, errb, err := r.Run(ctx, "fastboot", rebootArgs...)
	if err == nil {
		return nil
	}
	firstErr := fmt.Errorf("fastboot reboot recovery: %w (%s)", err, strings.TrimSpace(combinedOut(out, errb)))
	if minkernel.IsMTKProduct(product) {
		return fmt.Errorf("fastboot could not boot recovery: %w", firstErr)
	}
	if logf != nil {
		logf(fmt.Sprintf("warning: fastboot reboot recovery failed (%v); trying oem recovery", err))
		logf("fastboot oem recovery")
	}
	oemArgs := append(serialArgs(serial), "oem", "recovery")
	out2, errb2, err2 := r.Run(ctx, "fastboot", oemArgs...)
	if err2 == nil {
		return nil
	}
	return fmt.Errorf("fastboot could not boot recovery: %w; oem recovery: %v (%s)", firstErr, err2, strings.TrimSpace(combinedOut(out2, errb2)))
}

func (e *recipeExec) flashFastboot() error {
	recipe := e.plan.Recipe
	e.phase("recovery", 5, "Preparing fastboot")
	e.log("fastboot devices")
	if out, errb, err := e.r.Run(e.ctx, "fastboot", "devices"); err != nil {
		e.log(strings.TrimSpace(combinedOut(out, errb)))
	}
	if recipe.RequireProduct != "" {
		out, err := fastbootGetVar(e.ctx, e.r, e.serial, "product")
		if err != nil {
			return err
		}
		product := minkernel.ParseFastbootProduct(out)
		if !minkernel.ProductMatches(recipe.RequireProduct, product) {
			e.log(strings.TrimSpace(out))
			return fmt.Errorf("fastboot product is not %s; start the required bootloader mode and retry", recipe.RequireProduct)
		}
	}

	if recipe.LK2NDSplitBoot {
		bootPart := recipe.BootPartition
		if bootPart == "" {
			bootPart = "boot"
		}
		lkPart := recipe.LK2NDPartition
		if lkPart == "" {
			lkPart = "lk2nd"
		}
		e.log(fmt.Sprintf("A/B lk2nd split-boot mode enabled (boot=%s lk2nd=%s)", bootPart, lkPart))

		info, err := fastbootGetVar(e.ctx, e.r, e.serial, "partition-size:"+lkPart)
		if err != nil {
			return err
		}
		re := regexp.MustCompile(`(?i)partition-size:` + regexp.QuoteMeta(lkPart) + `:\s*0x`)
		if !re.MatchString(info) {
			e.log(strings.TrimSpace(info))
			return fmt.Errorf("lk2nd partition not visible via fastboot (need lk2nd fastboot for split-boot mode)")
		}
		if recipe.SetActive != "" {
			e.log("set active slot (pre-flash): " + recipe.SetActive)
			if err := fastbootSetActive(e.ctx, e.r, e.serial, recipe.SetActive); err != nil {
				e.log(fmt.Sprintf("warning: set_active %s unsupported (lk2nd); continuing", recipe.SetActive))
			}
		}
		if e.plan.BootloaderImage != "" {
			e.phase("bootloader", 25, "Flashing bootloader")
			e.log(fmt.Sprintf("flashing %s -> %s", e.bootloaderPath(), lkPart))
			if err := fastbootFlash(e.ctx, e.r, e.serial, lkPart, e.bootloaderPath()); err != nil {
				return err
			}
		}
		e.phase("recovery", 55, "Flashing PRP recovery")
		e.log(fmt.Sprintf("flashing %s -> %s", e.imagePath(), bootPart))
		if err := fastbootFlash(e.ctx, e.r, e.serial, bootPart, e.imagePath()); err != nil {
			return err
		}
		if recipe.SetActive != "" {
			e.log("set active slot (post-flash): " + recipe.SetActive)
			if err := fastbootSetActive(e.ctx, e.r, e.serial, recipe.SetActive); err != nil {
				e.log(fmt.Sprintf("warning: set_active %s unsupported (lk2nd); continuing", recipe.SetActive))
			}
		}
	} else {
		parts := recipe.Partitions
		if len(parts) == 0 {
			parts = []string{"recovery"}
		}
		for i, part := range parts {
			pct := 20 + (i*60)/len(parts)
			e.phase("recovery", pct, "Flashing "+part)
			e.log(fmt.Sprintf("flashing %s -> %s", e.imagePath(), part))
			if err := fastbootFlash(e.ctx, e.r, e.serial, part, e.imagePath()); err != nil {
				return err
			}
		}
		if recipe.SetActive != "" {
			e.log("set active slot: " + recipe.SetActive)
			if err := fastbootSetActive(e.ctx, e.r, e.serial, recipe.SetActive); err != nil {
				e.log(fmt.Sprintf("warning: fastboot set_active %s failed; continuing", recipe.SetActive))
			}
		}
	}

	if e.plan.Reboot != "" {
		e.phase("reboot", 90, "Rebooting device")
		e.log("fastboot reboot " + strings.TrimSpace(e.plan.Reboot))
		if err := fastbootReboot(e.ctx, e.r, e.serial, e.plan.Reboot, e.log); err != nil {
			return err
		}
	}
	e.phase("done", 100, "PRP recovery flashed")
	return nil
}

func (e *recipeExec) flashAdbDD() error {
	block := e.plan.Recipe.RecoveryBlock
	if block == "" {
		block = "/dev/block/by-name/recovery"
	}
	e.log(fmt.Sprintf("flashing %s -> %s", e.imagePath(), block))
	e.phase("recovery", 10, "Pushing image via ADB")

	if out, errb, err := e.r.Run(e.ctx, "adb", "devices", "-l"); err == nil {
		text := strings.TrimSpace(combinedOut(out, errb))
		if text != "" {
			e.log(text)
		}
	}
	if err := e.adb("push", e.imagePath(), "/tmp/prp-recovery.img"); err != nil {
		return err
	}
	shellCmd := fmt.Sprintf("dd if=/tmp/prp-recovery.img of=%s bs=4M conv=fsync && sync && rm -f /tmp/prp-recovery.img", block)
	e.phase("recovery", 45, "Writing recovery partition")
	if err := e.adb("shell", shellCmd); err != nil {
		return err
	}

	imgData, err := os.ReadFile(e.plan.Image)
	if err != nil {
		return fmt.Errorf("reading recovery image: %w", err)
	}
	size := int64(len(imgData))
	blocks := (size + 4095) / 4096
	e.phase("verify", 75, "Verifying recovery partition")
	readCmd := fmt.Sprintf("dd if=%s bs=4096 count=%d 2>/dev/null", block, blocks)
	out, errb, err := e.r.Run(e.ctx, "adb", append(adbSerialArgs(e.serial), "exec-out", readCmd)...)
	if err != nil {
		return fmt.Errorf("adb exec-out readback: %w (%s)", err, strings.TrimSpace(string(errb)))
	}
	if int64(len(out)) > size {
		out = out[:size]
	}
	localSum := sha256.Sum256(imgData)
	readSum := sha256.Sum256(out)
	localHex := hex.EncodeToString(localSum[:])
	readHex := hex.EncodeToString(readSum[:])
	e.log("sha256:")
	e.log(localHex + "  " + e.plan.Image)
	e.log(readHex + "  readback")
	if int64(len(out)) != size || !strings.EqualFold(localHex, readHex) {
		return fmt.Errorf("verify failed: readback sha256 %s does not match image %s", readHex, localHex)
	}
	e.log("verify: OK")

	if e.plan.Reboot != "" {
		e.phase("reboot", 92, "Rebooting device")
		target := strings.ToLower(strings.TrimSpace(e.plan.Reboot))
		if target == "recovery" {
			e.log("adb reboot recovery")
			if err := e.adb("reboot", "recovery"); err != nil {
				return err
			}
		} else if target == "" || target == "system" {
			e.log("adb reboot")
			if err := e.adb("reboot"); err != nil {
				return err
			}
		} else {
			e.log("adb reboot " + target)
			if err := e.adb("reboot", target); err != nil {
				return err
			}
		}
	}
	e.phase("done", 100, "PRP recovery flashed")
	return nil
}

func (e *recipeExec) adb(args ...string) error {
	full := append(adbSerialArgs(e.serial), args...)
	out, errb, err := e.r.Run(e.ctx, "adb", full...)
	if err != nil {
		return fmt.Errorf("adb %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(combinedOut(out, errb)))
	}
	return nil
}

func (e *recipeExec) flashHeimdall() error {
	part := "recovery"
	if len(e.plan.Recipe.Partitions) > 0 && e.plan.Recipe.Partitions[0] != "" {
		part = e.plan.Recipe.Partitions[0]
	}
	flag := "--" + strings.ToUpper(part)
	e.phase("recovery", 20, "Flashing via Heimdall")
	e.log(fmt.Sprintf("heimdall flash %s %s", flag, e.imagePath()))
	if _, err := os.Stat(e.plan.Image); err != nil {
		return fmt.Errorf("recovery image not found: %s", e.plan.Image)
	}
	out, errb, err := e.r.Run(e.ctx, "heimdall", "flash", flag, e.imagePath())
	if err != nil {
		return fmt.Errorf("heimdall flash %s: %w (%s)", flag, err, strings.TrimSpace(combinedOut(out, errb)))
	}
	if e.plan.Reboot != "" {
		e.phase("reboot", 90, "Device reboots after Heimdall flash")
		e.log("heimdall: device reboots automatically after flashing")
	}
	e.phase("done", 100, "PRP recovery flashed")
	return nil
}

func serialArgs(serial string) []string {
	if serial == "" || serial == "download-mode" {
		return nil
	}
	return []string{"-s", serial}
}

func adbSerialArgs(serial string) []string {
	if serial == "" {
		return nil
	}
	return []string{"-s", serial}
}

func combinedOut(out, errb []byte) string {
	if len(errb) == 0 {
		return string(out)
	}
	if len(out) == 0 {
		return string(errb)
	}
	return string(out) + "\n" + string(errb)
}

// MinKernelBoot verifies the selected USB target and sends one explicit boot
// request. Never retry a failed recovery request as a system reboot.
func MinKernelBoot(ctx context.Context, root, serial string, recovery bool) error {
	if strings.TrimSpace(serial) == "" {
		return errors.New("missing MinKernel serial")
	}
	cleanup, err := mountUSB(root)
	if err != nil {
		return err
	}
	defer cleanup()
	return minKernelBoot(ctx, &chrootToolRunner{root: root}, serial, recovery)
}

var fastbootFailure = regexp.MustCompile(`(?i)\b(fail(ed|ure)?|bad|not allowed)\b`)

func minKernelBoot(ctx context.Context, r toolRunner, serial string, recovery bool) error {
	run := func(timeout time.Duration, args ...string) (string, error) {
		call, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		out, stderr, err := r.Run(call, "fastboot", append([]string{"-s", serial}, args...)...)
		reply := strings.TrimSpace(combinedOut(out, stderr))
		if call.Err() != nil {
			err = call.Err()
		}
		if err == nil && fastbootFailure.MatchString(reply) {
			err = errors.New("command rejected")
		}
		if err != nil {
			return "", fmt.Errorf("fastboot %s: %w (%s)", strings.Join(args, " "), err, reply)
		}
		return reply, nil
	}
	reply, err := run(fastbootProbeTimeout, "getvar", "product")
	if err != nil {
		return fmt.Errorf("cannot verify MinKernel, reconnect and retry: %w", err)
	}
	product := minkernel.ParseFastbootProduct(reply)
	if !minkernel.IsProduct(product) {
		return errors.New("cannot confirm MinKernel fastboot product, reconnect and retry")
	}
	switch {
	case recovery:
		_, err = run(fastbootRebootTimeout, "reboot", "recovery")
	case minkernel.IsMTKProduct(product):
		_, err = run(fastbootRebootTimeout, "continue")
	default:
		_, err = run(fastbootRebootTimeout, "oem", "boot")
	}
	return err
}
