package native

import (
	"fmt"
	"os/exec"
	"strings"

	"peacock/internal/runner"
)

// chrootEnv is the base environment every command gets inside the native
// root. SYSTEMD_OFFLINE keeps package post-install scripts from trying to
// talk to a systemd that isn't running; DEBIAN_FRONTEND does the same for
// debconf.
const chrootEnv = "export PATH=/usr/sbin:/usr/bin:/sbin:/bin; " +
	"export SYSTEMD_OFFLINE=1 DEBIAN_FRONTEND=noninteractive; " +
	"export HOME=/root; "

func chrootRun(root, script string) error {
	return chrootRunArgv(root, []string{"/bin/sh", "-c", chrootEnv + script})
}

func chrootRunArgv(root string, argv []string) error {
	argv = withChrootPath(argv, "")
	args := append([]string{"chroot", root}, argv...)
	cmd := exec.Command("sudo", args...)
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()
	return runner.RunCmd(cmd)
}

func chrootOutput(root, script string) (string, error) {
	cmd := exec.Command("sudo", "chroot", root, "/bin/sh", "-c", chrootEnv+script)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func chrootIDs(root, user string) (uid, gid string, err error) {
	uid, err = chrootOutput(root, "id -u "+shellQuote(user))
	if err != nil || uid == "" {
		return "", "", fmt.Errorf("chroot %s has no %q user", root, user)
	}
	gid, err = chrootOutput(root, "id -g "+shellQuote(user))
	if err != nil || gid == "" {
		return "", "", fmt.Errorf("chroot %s has no group for %q", root, user)
	}
	return uid, gid, nil
}

func sudoChown(path, uid, gid string) error {
	cmd := exec.Command("sudo", "chown", "-R", uid+":"+gid, path)
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()
	return runner.RunCmd(cmd)
}

func sudoCopy(src, dst string) error {
	cmd := exec.Command("sudo", "cp", "-f", src, dst)
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()
	return runner.RunCmd(cmd)
}

func sudoChownHost(path string) error {
	cmd := exec.Command("sudo", "chown", fmt.Sprintf("%d:%d", currentUID(), currentGID()), path)
	cmd.Stdout = runner.LogWriter()
	cmd.Stderr = runner.LogWriter()
	return runner.RunCmd(cmd)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
