package pipeline

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWithDefaultTimeout(t *testing.T) {
	parent, cancelParent := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelParent()
	same, cancelSame := withDefaultTimeout(parent, time.Second)
	defer cancelSame()
	parentDeadline, _ := parent.Deadline()
	sameDeadline, ok := same.Deadline()
	if !ok || !sameDeadline.Equal(parentDeadline) {
		t.Fatalf("existing deadline changed: got %v want %v", sameDeadline, parentDeadline)
	}

	fresh, cancelFresh := withDefaultTimeout(context.Background(), 50*time.Millisecond)
	defer cancelFresh()
	freshDeadline, ok := fresh.Deadline()
	if !ok || time.Until(freshDeadline) > time.Second {
		t.Fatalf("default deadline = %v ok=%v", freshDeadline, ok)
	}
	<-fresh.Done()
	if fresh.Err() != context.DeadlineExceeded {
		t.Fatalf("fresh context error = %v, want deadline exceeded", fresh.Err())
	}
}

func processGone(pid int) bool {
	if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
		return true
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return os.IsNotExist(err)
	}
	s := string(data)
	idx := strings.LastIndex(s, ") ")
	return idx >= 0 && len(s) > idx+2 && s[idx+2] == 'Z'
}

func TestConfigureCmdCancelKillsProcessGroup(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("process group cleanup test is linux specific")
	}
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", `sleep 30 & echo $! > "$1"; wait`, "sh", pidFile)
	configureCmdCancel(cmd)

	start := time.Now()
	err := cmd.Run()
	if err == nil {
		t.Fatal("expected command to stop on timeout")
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("cancellation took %v, want bounded completion", elapsed)
	}
	raw, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatalf("reading child pid: %v", rerr)
	}
	pid, perr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if perr != nil || pid <= 0 {
		t.Fatalf("child pid %q: %v", string(raw), perr)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !processGone(pid) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("child process %d survived process-group cancellation", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
