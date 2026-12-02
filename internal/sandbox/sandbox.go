// Package sandbox runs build commands inside an unprivileged bubblewrap
// (bwrap) sandbox.
//
// The sandbox owns everything that used to be welded into the chroot build
// path: user/PID/IPC/UTS namespaces, the rootfs overlay, /proc, /dev, /sys,
// DNS, and the host work-directory bind. The build core only stages files
// and asks this package to execute argv.
//
// Rootfs contract: Rootfs must be a "normalized" directory tree owned by
// the invoking user. bwrap maps that uid/gid to 0/0 inside the user
// namespace, so the build sees a root-owned Arch tree while the host sees
// ordinary user-owned files. A root-owned tree cannot be used directly:
// overlayfs would expose unmapped gids (65534) and fake root could not
// modify lower files.
package sandbox

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"peacock/internal/runner"
)

// Bind is an extra read-only or read-write mount into the sandbox.
type Bind struct {
	Source   string
	Target   string
	ReadOnly bool
}

// Options configures a sandbox instance. One instance is normally one
// package build; Close removes the per-build overlay upper/work trees.
type Options struct {
	// Rootfs is the normalized, user-owned root filesystem.
	Rootfs string
	// HostWork is the host build root bound at /work. Pass only the
	// directory that holds per-build dirs (normally <work>/build); the rest
	// of the host work tree (rootfs artifact, package store, sandbox state)
	// must stay outside the sandbox.
	HostWork string
	// StateDir holds the overlay upper/work dirs. Empty creates a temp
	// dir that Close removes.
	StateDir string
	// Network keeps the host network namespace (dependency downloads).
	// The default is an isolated network namespace.
	Network bool
	// Env is forwarded into the sandbox with --setenv. PATH/HOME/TMPDIR
	// are set by the sandbox itself; values here override them.
	Env map[string]string
	// ExtraBinds are mounted after the standard binds.
	ExtraBinds []Bind
	// Bwrap overrides the bwrap binary (tests).
	Bwrap string
}

// RunOptions controls a single command execution.
type RunOptions struct {
	// Dir is the working directory inside the sandbox. Defaults to /work.
	Dir string
	// Env is added to the sandbox environment for this command.
	Env map[string]string
	// Stdin is connected to the command. Defaults to os.Stdin.
	Stdin io.Reader
	// Binds are extra mounts for this command only. They are applied after
	// the instance-wide ExtraBinds, so a one-off tool or input file can be
	// made visible without rebuilding the runner.
	Binds []Bind
}

// Runner is a live bwrap sandbox. It is safe to call Run repeatedly; each
// call starts a fresh bwrap process over the same overlay.
type Runner struct {
	opts      Options
	upper     string
	overlayWD string
	tempState bool
	mu        sync.Mutex
	closed    bool
}

// New validates the rootfs and prepares the per-build overlay.
func New(opts Options) (*Runner, error) {
	if strings.TrimSpace(opts.Rootfs) == "" {
		return nil, fmt.Errorf("sandbox: Rootfs is required")
	}
	root, err := filepath.Abs(opts.Rootfs)
	if err != nil {
		return nil, fmt.Errorf("sandbox: resolve rootfs: %w", err)
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("sandbox: rootfs %s: %w", root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("sandbox: rootfs %s is not a directory", root)
	}
	if strings.TrimSpace(opts.HostWork) == "" {
		return nil, fmt.Errorf("sandbox: HostWork is required")
	}
	hostWork, err := filepath.Abs(opts.HostWork)
	if err != nil {
		return nil, fmt.Errorf("sandbox: resolve work dir: %w", err)
	}
	if err := os.MkdirAll(hostWork, 0o755); err != nil {
		return nil, fmt.Errorf("sandbox: create work dir: %w", err)
	}
	if opts.Bwrap == "" {
		opts.Bwrap, err = exec.LookPath("bwrap")
		if err != nil {
			return nil, fmt.Errorf("sandbox: bwrap not found in PATH: %w", err)
		}
	}
	if err := checkNormalized(root); err != nil {
		return nil, err
	}

	state := opts.StateDir
	tempState := state == ""
	if tempState {
		state, err = os.MkdirTemp("", "peacock-sandbox-")
		if err != nil {
			return nil, fmt.Errorf("sandbox: create state dir: %w", err)
		}
		opts.StateDir = state
	} else {
		if err := os.MkdirAll(state, 0o755); err != nil {
			return nil, fmt.Errorf("sandbox: create state dir: %w", err)
		}
	}
	upper := filepath.Join(state, "upper")
	overlayWD := filepath.Join(state, "overlay-work")
	if err := os.MkdirAll(upper, 0o755); err != nil {
		return nil, fmt.Errorf("sandbox: create overlay upper: %w", err)
	}
	if err := os.MkdirAll(overlayWD, 0o755); err != nil {
		return nil, fmt.Errorf("sandbox: create overlay work: %w", err)
	}

	opts.Rootfs = root
	opts.HostWork = hostWork
	return &Runner{
		opts:      opts,
		upper:     upper,
		overlayWD: overlayWD,
		tempState: tempState,
	}, nil
}

// checkNormalized rejects root-owned trees early with an actionable error.
// Checking the top-level tree plus the dirs overlayfs must copy up catches
// the common "copied a chroot as root" mistake without walking 3 GB.
func checkNormalized(root string) error {
	uid, gid := os.Getuid(), os.Getgid()
	paths := []string{
		root,
		filepath.Join(root, "etc"),
		filepath.Join(root, "usr"),
		filepath.Join(root, "usr", "bin"),
		filepath.Join(root, "var"),
		filepath.Join(root, "var", "lib"),
	}
	for _, p := range paths {
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			continue
		}
		if int(st.Uid) != uid || int(st.Gid) != gid {
			return fmt.Errorf(
				"sandbox: rootfs %s is not normalized: %s is owned by %d:%d, want %d:%d; "+
					"run `peacock rootfs prepare` (or chown -R the tree to the build user)",
				root, p, st.Uid, st.Gid, uid, gid)
		}
	}
	return nil
}

// Run executes argv inside the sandbox. Stdout/stderr stream to the
// Peacock log writer; a non-zero exit is returned as an error.
func (r *Runner) Run(argv []string, opts RunOptions) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return fmt.Errorf("sandbox: runner is closed")
	}
	if len(argv) == 0 {
		return fmt.Errorf("sandbox: empty command")
	}
	_, err := r.runWithRetry(argv, opts, false)
	return err
}

// RunOutput executes argv and returns stdout. stderr still streams to the
// log writer. Use it for short probes (version checks, pacman -Q), not for
// build scripts.
func (r *Runner) RunOutput(argv []string, opts RunOptions) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return "", fmt.Errorf("sandbox: runner is closed")
	}
	if len(argv) == 0 {
		return "", fmt.Errorf("sandbox: empty command")
	}
	return r.runWithRetry(argv, opts, true)
}

// runWithRetry starts bwrap and retries only the overlay-mount teardown race:
// after a previous bwrap process exits, its overlay superblock may still be
// releasing a large writable upper (a build-deps install can add hundreds of
// megabytes), so mount(2) returns EBUSY for the same upper dir. The mount
// fails before the command runs, so retrying has no side effects.
func (r *Runner) runWithRetry(argv []string, opts RunOptions, capture bool) (string, error) {
	const attempts = 12
	const maxDelay = 5 * time.Second
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			delay := time.Duration(50*(1<<uint(attempt-1))) * time.Millisecond
			if delay > maxDelay {
				delay = maxDelay
			}
			time.Sleep(delay)
		}
		out, mountBusy, err := r.runOnce(argv, opts, capture)
		if err == nil {
			return out, nil
		}
		lastErr = err
		if !mountBusy {
			return out, err
		}
	}
	return "", lastErr
}

func (r *Runner) runOnce(argv []string, opts RunOptions, capture bool) (string, bool, error) {
	if err := r.resetOverlayWork(); err != nil {
		return "", false, err
	}
	cmd := exec.Command(r.opts.Bwrap, r.args(argv, opts)...)
	prefix := &prefixBuffer{limit: 8192}
	cmd.Stderr = io.MultiWriter(prefix, runner.LockedWriter())
	var stdout bytes.Buffer
	if capture {
		cmd.Stdout = io.MultiWriter(&stdout, runner.LockedWriter())
	} else {
		cmd.Stdout = runner.LockedWriter()
		if opts.Stdin != nil {
			cmd.Stdin = opts.Stdin
		} else {
			cmd.Stdin = os.Stdin
		}
	}
	err := runner.RunCmdDirect(cmd)
	mountBusy := prefix.contains("Can't make overlay mount") && prefix.contains("Device or resource busy")
	return stdout.String(), mountBusy, err
}

// resetOverlayWork clears the overlay work dir before a mount. bwrap's
// mount-namespace teardown leaves <workdir>/work behind with mode 000 (the
// kernel only removes it on an explicit unmount), and a non-empty workdir
// makes the next overlay mount fail with EBUSY. The upper dir is preserved,
// so packages installed by an earlier Run survive into the next one.
func (r *Runner) resetOverlayWork() error {
	work := filepath.Join(r.overlayWD, "work")
	if err := os.Chmod(work, 0o700); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("sandbox: reset overlay work dir: %w", err)
	}
	if err := removeTree(work); err != nil {
		return fmt.Errorf("sandbox: reset overlay work dir: %w", err)
	}
	return nil
}

// prefixBuffer keeps the first limit bytes written to it so callers can
// inspect a command's startup diagnostics without buffering a whole build.
type prefixBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (p *prefixBuffer) Write(b []byte) (int, error) {
	n := len(b)
	p.mu.Lock()
	if room := p.limit - p.buf.Len(); room > 0 {
		if len(b) > room {
			b = b[:room]
		}
		_, _ = p.buf.Write(b)
	}
	p.mu.Unlock()
	return n, nil
}

func (p *prefixBuffer) contains(s string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Contains(p.buf.String(), s)
}

// Close removes the per-build overlay. The rootfs and host work dir are
// never removed.
func (r *Runner) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	var firstErr error
	for _, p := range []string{r.upper, r.overlayWD} {
		if err := removeTree(p); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if r.tempState {
		if err := removeTree(r.opts.StateDir); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// removeTree removes an overlay tree. Overlayfs leaves mode-000 work dirs
// behind when a mount is torn down without an explicit unmount; we own those
// dirs, so chmod them before reading their entries and retry.
func removeTree(path string) error {
	if path == "" {
		return nil
	}
	if err := os.RemoveAll(path); err == nil {
		return nil
	}
	var chmodAll func(string)
	chmodAll = func(p string) {
		fi, err := os.Lstat(p)
		if err != nil || !fi.IsDir() {
			return
		}
		if err := os.Chmod(p, 0o700); err != nil {
			return
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return
		}
		for _, e := range entries {
			chmodAll(filepath.Join(p, e.Name()))
		}
	}
	chmodAll(path)
	return os.RemoveAll(path)
}

func (r *Runner) args(argv []string, run RunOptions) []string {
	args := []string{
		"--die-with-parent",
		"--new-session",
		"--unshare-all",
	}
	if r.opts.Network {
		args = append(args, "--share-net")
	}
	args = append(args,
		"--uid", "0",
		"--gid", "0",
		"--hostname", "peacock-build",
		"--clearenv",
		"--setenv", "PATH", "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"--setenv", "HOME", "/root",
		"--setenv", "TMPDIR", "/tmp",
		"--setenv", "LANG", "C.UTF-8",
		"--setenv", "LC_ALL", "C.UTF-8",
		// Source tarballs often carry a maintainer uid (e.g. 1000) that is
		// not mapped inside the user namespace. Extracting as fake root
		// would fail with EINVAL; normalize ownership to the sandbox root.
		"--setenv", "TAR_OPTIONS", "--no-same-owner",
		"--setenv", "PEACOCK_SANDBOX", "1",
		// bwrap maps the invoking user to uid 0 in an unprivileged user
		// namespace. Autoconf packages such as coreutils refuse to
		// configure when uid is 0 unless this is set; the build is not
		// actually privileged, so the check is a false positive.
		"--setenv", "FORCE_UNSAFE_CONFIGURE", "1",
		"--overlay-src", r.opts.Rootfs,
		"--overlay", r.upper, r.overlayWD, "/",
		"--proc", "/proc",
		"--dev", "/dev",
		"--ro-bind", "/sys", "/sys",
		"--tmpfs", "/tmp",
		"--tmpfs", "/run",
		"--bind", r.opts.HostWork, "/work",
	)
	// DNS and host resolution are host policy, not rootfs content. Bind to
	// the rootfs symlink target when the path is a symlink: bwrap refuses
	// to mount over a symlink destination.
	for _, f := range []string{"/etc/resolv.conf", "/etc/hosts"} {
		args = append(args, fileBindArgs(f, r.opts.Rootfs)...)
	}
	// The rootfs is expected to carry ca-certificates (the rootfs provider
	// installs them). Do not bind the host bundle: on Arch the destination
	// is a symlink, and a minimal future rootfs should make this explicit.

	for _, b := range r.opts.ExtraBinds {
		args = append(args, bindArg(b)...)
	}
	for _, b := range run.Binds {
		args = append(args, bindArg(b)...)
	}

	args = append(args, envArgs(r.opts.Env)...)
	args = append(args, envArgs(run.Env)...)

	dir := run.Dir
	if dir == "" {
		dir = "/work"
	}
	args = append(args, "--chdir", dir, "--")
	args = append(args, argv...)
	return args
}

// fileBindArgs returns bwrap arguments that bind a host file at the same
// absolute path inside the sandbox. When the rootfs carries that path as a
// symlink, the bind targets the symlink's resolved path instead: bwrap
// refuses to mount over a symlink destination, and the symlink still points
// there inside the sandbox.
func fileBindArgs(hostPath, rootfs string) []string {
	info, err := os.Stat(hostPath)
	if err != nil || info.IsDir() {
		return nil
	}
	target := sandboxPathTarget(hostPath, rootfs)
	return []string{"--ro-bind", hostPath, target}
}

// sandboxPathTarget resolves symlinks for a sandbox path against the rootfs
// lower tree, following absolute links as sandbox paths.
func sandboxPathTarget(path, rootfs string) string {
	dest := path
	for i := 0; i < 8; i++ {
		rootPath := filepath.Join(rootfs, strings.TrimPrefix(dest, "/"))
		fi, err := os.Lstat(rootPath)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			return dest
		}
		link, err := os.Readlink(rootPath)
		if err != nil {
			return dest
		}
		if filepath.IsAbs(link) {
			dest = link
		} else {
			dest = filepath.Join(filepath.Dir(dest), link)
		}
		dest = filepath.Clean(dest)
	}
	return dest
}

func bindArg(b Bind) []string {
	src, err := filepath.Abs(b.Source)
	if err != nil {
		return nil
	}
	if _, err := os.Stat(src); err != nil {
		return nil
	}
	if b.ReadOnly {
		return []string{"--ro-bind", src, b.Target}
	}
	return []string{"--bind", src, b.Target}
}

func envArgs(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		if k == "" || strings.ContainsAny(k, "=\x00") {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		v := env[k]
		if strings.ContainsRune(v, 0) {
			continue
		}
		out = append(out, "--setenv", k, v)
	}
	return out
}

// Rootfs is the absolute rootfs path in use.
func (r *Runner) Rootfs() string { return r.opts.Rootfs }

// HostWork is the absolute host work path bound at /work.
func (r *Runner) HostWork() string { return r.opts.HostWork }

// UpperDir is the host path of the writable overlay upper. Callers may stage
// files there before Run; they appear over the rootfs inside the sandbox.
func (r *Runner) UpperDir() string { return r.upper }
