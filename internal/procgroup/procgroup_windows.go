package procgroup

import (
	"os/exec"
	"strconv"
)

// taskkill /T includes descendants without requiring a POSIX process group.
func Configure(cmd *exec.Cmd) {}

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
	return exec.Command("taskkill.exe", args...).Run()
}
