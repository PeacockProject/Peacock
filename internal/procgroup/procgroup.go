//go:build !windows

// Package procgroup terminates a command's whole process group, including
// children running as root under sudo (for example fastboot inside the flash
// chroot) that an unprivileged GUI process cannot signal directly.
package procgroup

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// KillGroup sends SIGKILL to the process group led by pid. Direct signalling
// is tried first; if the kernel denies it because a child is root, it
// escalates through the cached sudo credentials without prompting.
func KillGroup(pid int) error {
	if pid <= 0 {
		return nil
	}
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if err == nil || err == syscall.ESRCH {
		return nil
	}
	if err != syscall.EPERM {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sudo", "-n", "kill", "-KILL", "--", "-"+strconv.Itoa(pid))
	out, kerr := cmd.CombinedOutput()
	if kerr == nil {
		return nil
	}
	if strings.Contains(strings.ToLower(string(out)), "no such process") {
		return nil
	}
	return err
}

func Configure(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func Terminate(pid int) error { return syscall.Kill(-pid, syscall.SIGTERM) }
