// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-guest/guestlisten"
)

// envInitChild marks the guest helper process that the init process
// started.
const envInitChild = "OWNSAND_GUEST_INIT_CHILD"

// ExtraFiles maps its entries to descriptors starting at 3.
const (
	initRPCFD = 3 + iota
	initTunnelFD
	initTapFD
)

// isInit reports whether the helper runs as PID 1 of a Linux guest (the
// Linux base image boots it as /sbin/init).
func isInit() bool {
	return os.Getpid() == 1
}

// takeInitChildConfig consumes the descriptor handoff for this process. Match
// the creating parent's PID and clear the marker before the helper can pass
// its environment to a sandbox command.
func takeInitChildConfig() initChildConfig {
	parent, portText, ok := strings.Cut(os.Getenv(envInitChild), ":")
	if !ok || parent != strconv.Itoa(os.Getppid()) {
		return initChildConfig{}
	}
	port, err := strconv.ParseUint(portText, 10, 32)
	if err != nil || port == unix.VMADDR_PORT_ANY {
		return initChildConfig{}
	}
	os.Unsetenv(envInitChild)
	return initChildConfig{started: true, tunnelPort: uint32(port)}
}

func defaultLinuxGuestHome(home string) string {
	if home == "" || home == "/" {
		return "/root"
	}
	return home
}

// runInit is the init process of the Linux base image: it mounts the
// kernel file systems, grows the root file system to its disk, brings up
// the loopback interface, writes /etc/resolv.conf from the kernel's IP
// autoconfiguration, starts the guest helper as its child (restarting it
// when it exits) and reaps orphaned processes, also while the helper cannot start. The helper runs as a child
// so that the reaper never takes the exit status of an exec.
func runInit(args []string) int {
	for _, m := range []struct {
		source, target, fstype string
		flags                  uintptr
		data                   string
	}{
		{"proc", "/proc", "proc", unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC, ""},
		{"sysfs", "/sys", "sysfs", unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC, ""},
		{"devtmpfs", "/dev", "devtmpfs", unix.MS_NOSUID, "mode=0755"},
		{"devpts", "/dev/pts", "devpts", unix.MS_NOSUID | unix.MS_NOEXEC, "gid=5,mode=0620"},
		{"tmpfs", "/dev/shm", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=1777"},
		{"tmpfs", "/tmp", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=1777"},
		{"tmpfs", "/run", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=0755"},
	} {
		_ = os.MkdirAll(m.target, 0o755)
		if err := unix.Mount(m.source, m.target, m.fstype, m.flags, m.data); err != nil && !errors.Is(err, unix.EBUSY) {
			fmt.Fprintf(os.Stderr, "ownsand-guest init: mount %s: %v\n", m.target, err)
		}
	}
	_ = unix.Sethostname([]byte("sandbox"))
	if err := growRoot(); err != nil {
		fmt.Fprintf(os.Stderr, "ownsand-guest init: grow the root file system: %v\n", err)
	}
	if err := upLoopback(); err != nil {
		fmt.Fprintf(os.Stderr, "ownsand-guest init: bring up lo: %v\n", err)
	}
	if pnp, err := os.ReadFile("/proc/net/pnp"); err == nil {
		writeResolvConf(pnp, os.WriteFile, os.Stderr)
	}
	if cmdline, err := os.ReadFile("/proc/cmdline"); err == nil {
		if err := startGuestDiskServer(string(cmdline)); err != nil {
			slog.Error("guest disk control listener failed", "error", err)
		}
	}
	if os.Getenv("PATH") == "" {
		os.Setenv("PATH", "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	}
	os.Setenv("HOME", defaultLinuxGuestHome(os.Getenv("HOME")))
	tunnel, err := readTunnelSpec(os.ReadFile)
	if err != nil {
		slog.Error("network tunnel failed", "error", err)
	}
	superviseInitHelper(args, initRPCPort(args), tunnel, systemTunnelDeps(), initRestartDelay, func() bool { return true })
	return 0
}

// initRPCPort uses the same flag and environment precedence as the helper.
// A zero result leaves argument diagnostics and non-vsock binds to the child.
func initRPCPort(args []string) uint32 {
	fs, opts := guestFlags()
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil || opts.showVersion {
		return 0
	}
	spec, err := guestlisten.Parse(opts.listen)
	if err != nil || spec.Scheme != guestlisten.SchemeVsock {
		return 0
	}
	return spec.Port
}

// superviseInitHelper holds successful binds across helper starts and exits.
// A failed RPC bind prevents starting a helper. A failed tunnel setup allows a
// helper to serve RPC, and init retries the setup at the next start.
func superviseInitHelper(args []string, rpcPort uint32, spec tunnelSpec, deps tunnelDeps, delay time.Duration, again func() bool) {
	var rpc *os.File
	var tunnel initTunnel
	defer func() {
		if rpc != nil {
			rpc.Close()
		}
		tunnel.close()
	}()
	superviseHelper(func() (*os.Process, error) {
		if rpcPort != 0 && rpc == nil {
			var err error
			rpc, err = guestlisten.ListenVsockFile(rpcPort, nil)
			if err != nil {
				return nil, fmt.Errorf("listen for RPC: %w", err)
			}
		}
		if tunnel.tap != nil {
			if err := deps.checkTap(tunnel.tap); err != nil {
				slog.Warn("network tunnel TAP unavailable; replacing tunnel", "error", err)
				tunnel.close()
				tunnel = initTunnel{}
			}
		}
		if spec.port != 0 && tunnel.tap == nil {
			var err error
			tunnel, err = openInitTunnel(spec, deps)
			if err != nil {
				slog.Error("network tunnel failed", "error", err)
			}
		}
		cmd := initChildCommand(args, rpc, tunnel)
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd.Process, nil
	}, delay, again)
}

func listenGuest(address string, startedByInit bool) (net.Listener, error) {
	if startedByInit {
		spec, err := guestlisten.Parse(address)
		if err != nil {
			return nil, err
		}
		if spec.Scheme == guestlisten.SchemeVsock {
			return guestlisten.InheritVsock(initRPCFD, spec.Port)
		}
	}
	return guestlisten.Listen(address)
}

// initRestartDelay is the pause before the init process starts the helper
// again, after the helper exited or failed to start.
const initRestartDelay = time.Second

// initReapTick is the polling interval of reapOrphansFor.
const initReapTick = 25 * time.Millisecond

// superviseHelper starts the helper with start and restarts it when it
// exits, while again(), checked before each start, returns true. The init
// process passes an again that is always true; tests stop the loop with it.
// A failed start is reported and retried after delay. The init process keeps
// reaping orphaned processes during every delay, so an orphan that exits while
// the helper cannot start does not stay a zombie.
func superviseHelper(start func() (*os.Process, error), delay time.Duration, again func() bool) {
	for again() {
		helper, err := start()
		if err != nil {
			fmt.Fprintf(os.Stderr, "ownsand-guest init: start helper: %v\n", err)
			reapOrphansFor(delay)
			continue
		}
		waitInitHelper(helper)
		fmt.Fprintln(os.Stderr, "ownsand-guest init: helper exited; restarting")
		reapOrphansFor(delay)
	}
}

// reapOrphansFor reaps every child that has exited, including the orphans
// that the kernel reparented to the init process, until d has elapsed. It
// never blocks past the deadline, and it ends the wait early only by timing out.
// A child that exits after the deadline stays for the next wait of the init
// process, which reaps every child.
func reapOrphansFor(d time.Duration) {
	reapOrphansUntil(time.Now().Add(d), func() (int, error) {
		var ws syscall.WaitStatus
		return syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
	}, time.Now, time.Sleep)
}

// reapOrphansUntil is the loop of reapOrphansFor with its operating system
// calls as parameters, so that tests can drive it with a fake wait and a fake
// clock. wait is a non-blocking wait for any child; it returns the pid of a
// reaped child, 0 when no child has exited, or an error such as EINTR or
// ECHILD. The loop calls wait at least once and checks the deadline after
// every call, also after an interrupted call and after a reaped child, so a
// backlog of exited children or repeated interruptions cannot hold the loop
// past the deadline.
func reapOrphansUntil(deadline time.Time, wait func() (int, error), now func() time.Time, sleep func(time.Duration)) {
	for {
		pid, err := wait()
		remaining := deadline.Sub(now())
		if remaining <= 0 {
			return
		}
		if errors.Is(err, syscall.EINTR) || (err == nil && pid > 0) {
			// Retry at once: look for further exited children before sleeping.
			continue
		}
		// No exited child (pid 0) or no child at all (ECHILD): wait a tick.
		sleep(min(remaining, initReapTick))
	}
}

// selfExecutable names the running executable image. The kernel resolves it
// to the image that PID 1 runs, even after the file at its original path was
// moved, replaced or deleted, so every restart starts the same helper.
const selfExecutable = "/proc/self/exe"

// initChildCommand builds the command that starts the guest helper child. It
// launches the helper through selfExecutable and not through the path that
// os.Executable resolved once, because that path can be stale when the
// restart loop runs again.
func initChildCommand(args []string, rpc *os.File, tunnel initTunnel) *exec.Cmd {
	cmd := exec.Command(selfExecutable, args...)
	if len(os.Args) > 0 {
		cmd.Args[0] = os.Args[0]
	}
	if tunnel.listener != nil {
		// A nil RPC entry keeps the tunnel at initTunnelFD even when RPC
		// uses a non-vsock test listener.
		cmd.ExtraFiles = []*os.File{rpc, tunnel.listener, tunnel.tap}
	} else if rpc != nil {
		cmd.ExtraFiles = []*os.File{rpc}
	}
	cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%d:%d", envInitChild, os.Getpid(), tunnel.port))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd
}

// writeResolvConf writes the nameserver entries of the kernel's IP
// autoconfiguration (/proc/net/pnp) to /etc/resolv.conf. It is best-effort:
// a write failure is reported to diag and the init process still starts the
// helper. Nothing is written or reported when pnp has no nameserver entry.
func writeResolvConf(pnp []byte, write func(name string, data []byte, perm os.FileMode) error, diag io.Writer) {
	var lines []string
	for _, l := range strings.Split(string(pnp), "\n") {
		if strings.HasPrefix(l, "nameserver ") {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return
	}
	if err := write("/etc/resolv.conf", []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		fmt.Fprintf(diag, "ownsand-guest init: write /etc/resolv.conf: %v\n", err)
	}
}

func waitInitHelper(helper *os.Process) {
	for {
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &ws, 0, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil || pid == helper.Pid {
			break
		}
	}
	// Wait4 reaps the child. Release closes the process handle opened by Start.
	_ = helper.Release()
}
