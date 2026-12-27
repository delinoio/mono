// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const (
	jailDir     = "jail"
	firstJailID = 2_000_000_000
	jailIDCount = 16384
)

func jailPolicy() (bool, error) {
	var capabilities [2]unix.CapUserData
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	if err := unix.Capget(&header, &capabilities[0]); err != nil {
		return true, fmt.Errorf("read Linux capabilities: %w", err)
	}
	if os.Geteuid() != 0 {
		if capabilities[0].Permitted == 0 && capabilities[1].Permitted == 0 {
			return false, nil
		}
		return true, errors.New("run the privileged Firecracker agent as root to isolate VM credentials")
	}
	const required = 1<<unix.CAP_SYS_ADMIN | 1<<unix.CAP_SYS_CHROOT | 1<<unix.CAP_MKNOD | 1<<unix.CAP_KILL |
		1<<unix.CAP_SETUID | 1<<unix.CAP_SETGID | 1<<unix.CAP_CHOWN | 1<<unix.CAP_DAC_OVERRIDE | 1<<unix.CAP_FOWNER
	if capabilities[0].Effective&required != required {
		return true, errors.New("Firecracker isolation requires SYS_ADMIN, SYS_CHROOT, MKNOD, KILL, SETUID, SETGID, CHOWN, DAC_OVERRIDE and FOWNER")
	}
	return true, nil
}

func (r *Runtime) register(v *vm) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.jailErr != nil {
		return r.jailErr
	}
	if r.jail {
		var used [jailIDCount]bool
		for _, other := range r.vms {
			if other.uid != 0 {
				used[other.uid-firstJailID] = true
			}
		}
		for offset := range jailIDCount {
			index := (r.nextJailID + offset) % jailIDCount
			if !used[index] {
				v.uid = firstJailID + index
				r.nextJailID = (index + 1) % jailIDCount
				break
			}
		}
		if v.uid == 0 {
			return errors.New("fcrt: no free Firecracker jail identity")
		}
	}
	r.vms[v.id] = v
	return nil
}

func (v *vm) socketName(name string) string {
	if v.uid != 0 {
		return "run/" + name
	}
	return name
}

func (v *vm) stageReadOnly(ctx context.Context, source, name string, mode os.FileMode) error {
	destination := filepath.Join(v.dir, jailDir, name)
	if err := copyDisk(ctx, source, destination); err != nil {
		return err
	}
	return os.Chmod(destination, mode)
}

func (v *vm) prepareJail(ctx context.Context, binary string) error {
	if !filepath.IsAbs(binary) {
		return fmt.Errorf("unresolved Firecracker executable %q", binary)
	}
	root := filepath.Join(v.dir, jailDir)
	if err := os.RemoveAll(root); err != nil {
		return err
	}
	for _, name := range []string{"", "run", "dev", "dev/net"} {
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0o755); err != nil {
			return err
		}
		if err := os.Chmod(path, 0o755); err != nil {
			return err
		}
	}
	if err := os.Chown(filepath.Join(root, "run"), v.uid, v.uid); err != nil {
		return err
	}
	if err := v.stageReadOnly(ctx, binary, "firecracker", 0o555); err != nil {
		return err
	}
	disk := filepath.Join(root, diskFile)
	if err := os.Link(filepath.Join(v.dir, diskFile), disk); err != nil {
		return err
	}
	if err := os.Chown(disk, v.uid, v.uid); err != nil {
		return err
	}
	if err := os.Chmod(disk, 0o600); err != nil {
		return err
	}
	if runtime.GOARCH == "arm64" {
		if err := stageArmCPUInfo(root); err != nil {
			return err
		}
	}
	devices := []string{"dev/kvm", "dev/urandom"}
	if v.network == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		devices = append(devices, "dev/net/tun")
	}
	for _, name := range devices {
		var device unix.Stat_t
		if err := unix.Stat("/"+name, &device); err != nil {
			return err
		}
		if device.Mode&unix.S_IFMT != unix.S_IFCHR {
			return fmt.Errorf("/%s is not a character device", name)
		}
		path := filepath.Join(root, name)
		if err := unix.Mknod(path, unix.S_IFCHR|0o600, int(device.Rdev)); err != nil {
			return err
		}
		if err := os.Chown(path, v.uid, v.uid); err != nil {
			return err
		}
	}
	return nil
}

func (v *vm) jailCommand() *exec.Cmd {
	flags := uintptr(unix.CLONE_NEWNS | unix.CLONE_NEWIPC | unix.CLONE_NEWUTS)
	if v.network != ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		flags |= unix.CLONE_NEWNET
	}
	cmd := exec.Command("/firecracker", "--api-sock", v.socketName(apiSocket), "--id", idPrefix+v.id)
	cmd.Dir = "/"
	cmd.Env = []string{}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true, Chroot: filepath.Join(v.dir, jailDir), Cloneflags: flags,
		Credential: &syscall.Credential{Uid: uint32(v.uid), Gid: uint32(v.uid)},
	}
	return cmd
}

func stageArmCPUInfo(root string) error {
	const cpu = "/sys/devices/system/cpu/cpu0"
	files := []string{cpu + "/regs/identification/midr_el1"}
	indices, err := filepath.Glob(cpu + "/cache/index[0-9]*")
	if err != nil {
		return err
	}
	for _, index := range indices {
		for _, field := range []string{"size", "level", "type", "shared_cpu_map", "coherency_line_size", "number_of_sets"} {
			files = append(files, filepath.Join(index, field))
		}
	}
	for _, source := range files {
		data, err := os.ReadFile(source)
		if errors.Is(err, os.ErrNotExist) && source != files[0] {
			continue
		}
		if err != nil {
			return err
		}
		path := filepath.Join(root, source)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o444); err != nil {
			return err
		}
	}
	return filepath.WalkDir(filepath.Join(root, "sys"), func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.Chmod(path, 0o755)
		}
		return os.Chmod(path, 0o444)
	})
}

// observeRetryDelay is the pause between two failed non-reaping observations
// of a child; observeLogEvery limits how often the repeated failure of one
// launch is logged.
const (
	observeRetryDelay = 500 * time.Millisecond
	observeLogEvery   = 20
)

// launch is the lifecycle of one firecracker child that the agent tracks. Its
// reaper and every group signal share the gate below, so that the agent
// signals the process group of the child only while it still owns the PID.
//
// The invariant is signal-before-reap: once the launch committed its reaping
// transition (reaping) or lost track of the child (uncertain), no group
// signal begins, and a signal that began earlier has finished before the
// destructive wait runs. The kernel keeps the PID of an exited but unreaped
// child reserved, so a signal that wins the gate never reaches a process
// that reused the PID.
//
// A launch belongs to exactly one start: a later launch of the same VM (the
// cold-boot fallback of a failed restore) has its own gate and completion.
type launch struct {
	pid int
	// exited closes after the child was reaped, its output was drained and
	// the console log was closed. An open channel therefore does not prove
	// that the child is still unreaped; reaping is the gate's state.
	exited chan struct{}
	// observe blocks until the child exited without reaping it (Linux waitid
	// with WEXITED and WNOWAIT). wait reaps the child and drains its output
	// (exec.Cmd.Wait); finish closes the console log. Only the reaper calls
	// them, and it calls wait at most once.
	observe func(pid int) error
	wait    func()
	finish  func()

	mu sync.Mutex // the gate; never held across observe, wait or finish
	// reaping: the reaper committed to reap the child, so no further group
	// signal may begin.
	reaping bool
	// uncertain: an observation failed, so the agent cannot tell whether it
	// still owns the PID and must not signal it. The reaper keeps retrying
	// and never falls back to an uncoordinated wait.
	uncertain bool
}

// waitExitNoReap blocks until the child pid exited and leaves it as a
// zombie, so that the PID stays reserved until the reaper's own wait.
func waitExitNoReap(pid int) error {
	var info unix.Siginfo
	return unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
}

// signalState says why signal did not call the callback.
type signalState string

const (
	signalAllowed   signalState = "allowed"
	signalReaping   signalState = "reaping"
	signalUncertain signalState = "ownership_uncertain"
)

// signal calls send under the gate when the launch still owns the PID. It
// returns the callback result and the state that it saw; a state other than
// signalAllowed means that send was not called.
func (l *launch) signal(send func(pid int) error) (signalState, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.reaping:
		return signalReaping, nil
	case l.uncertain:
		return signalUncertain, nil
	}
	return signalAllowed, send(l.pid)
}

// commitReaping ends group signalling. It waits for a signal that is in
// flight, because that signal holds the gate.
func (l *launch) commitReaping() {
	l.mu.Lock()
	l.reaping = true
	l.mu.Unlock()
}

func (l *launch) markUncertain() {
	l.mu.Lock()
	l.uncertain = true
	l.mu.Unlock()
}

// supervise reaps the child exactly once and publishes the completion. It
// first observes the exit without reaping, outside the gate, so that a live
// child never holds the gate while it waits for a stop signal. An
// interrupted observation is retried at once. Any other failure is logged
// and retried after a pause, and until it recovers the launch forbids group
// signals: it never calls the destructive wait without an observed exit and
// never publishes completion.
func (l *launch) supervise(logger *slog.Logger, sandboxID string, retry time.Duration) {
	for failures := 0; ; {
		err := l.observe(l.pid)
		if err == nil {
			break
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		l.markUncertain()
		if failures%observeLogEvery == 0 {
			logger.Error("observe firecracker exit failed; group signals are disabled until the exit is observed",
				"sandbox_id", sandboxID, "pid", l.pid, "error", err, "failures", failures+1)
		}
		failures++
		time.Sleep(retry)
	}
	l.commitReaping()
	l.wait()
	l.finish()
	close(l.exited)
}
