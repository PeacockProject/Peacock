package procgroup

import (
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"
)

// Console tools launched by the desktop watcher must not open a window per poll.
func Configure(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}

func Terminate(pid int) error { return taskkill(pid, false) }
func KillGroup(pid int) error { return taskkill(pid, true) }

func taskkill(pid int, force bool) error {
	if pid <= 0 {
		return nil
	}
	args := []string{"/T", "/PID", strconv.Itoa(pid)}
	if force {
		args = append(args, "/F")
	}
	cmd := exec.Command("taskkill.exe", args...)
	Configure(cmd)
	return cmd.Run()
}
