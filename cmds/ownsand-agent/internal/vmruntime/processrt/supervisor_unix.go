// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"

	"github.com/delinoio/mono/internal/procgroup"
	"golang.org/x/sys/unix"
)

const (
	supervisorArg = "--ownsand-process-runtime-supervisor"
	controlFD     = 3
	replyFD       = 4
)

// The process runtime also runs inside Go test binaries. Dispatch the
// re-exec here so that both those binaries and ownsand-agent use the same
// supervisor.
func init() {
	if len(os.Args) < 3 || os.Args[1] != supervisorArg {
		return
	}
	control := os.NewFile(controlFD, "guest-helper-control")
	replies := os.NewFile(replyFD, "guest-helper-replies")
	for _, pipe := range []*os.File{control, replies} {
		info, err := pipe.Stat()
		if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			fmt.Fprintln(os.Stderr, "processrt: guest supervisor requires inherited pipes")
			os.Exit(1)
		}
	}
	// These inherited descriptors belong only to the supervisor. In
	// particular, the guest must not inherit the supervisor's reply writer.
	unix.CloseOnExec(controlFD)
	unix.CloseOnExec(replyFD)
	if err := superviseGuest(os.Args[2:], control, replies, defaultGuestCleanup()); err != nil {
		_ = json.NewEncoder(replies).Encode(supervisorReply{Error: err.Error()})
		os.Exit(1)
	}
	os.Exit(0)
}

func startHelper(ctx context.Context, cmd *exec.Cmd, _ *slog.Logger) (helperProcess, func(), error) {
	self, err := os.Executable()
	if err != nil {
		return helperProcess{}, nil, err
	}
	controlRead, controlWrite, err := os.Pipe()
	if err != nil {
		return helperProcess{}, nil, err
	}
	defer controlRead.Close()
	replyRead, replyWrite, err := os.Pipe()
	if err != nil {
		controlWrite.Close()
		return helperProcess{}, nil, err
	}
	defer replyWrite.Close()

	supervisor := exec.Command(self, append([]string{supervisorArg}, cmd.Args...)...)
	supervisor.Dir, supervisor.Env = cmd.Dir, cmd.Env
	supervisor.Stdout, supervisor.Stderr = cmd.Stdout, cmd.Stderr
	supervisor.ExtraFiles = []*os.File{controlRead, replyWrite}
	// Keep the supervisor out of both the agent's and helper's process
	// groups. It must survive their signals long enough to reap the helper.
	procgroup.Set(supervisor)
	if err := supervisor.Start(); err != nil {
		controlWrite.Close()
		replyRead.Close()
		return helperProcess{}, nil, err
	}
	// The agent retains only the control writer and reply reader. EOF on
	// the control pipe then reports an agent exit, including SIGKILL.
	controlRead.Close()
	replyWrite.Close()
	// supervisorExited ends when wait has reaped the supervisor.
	supervisorExited := make(chan struct{})
	wait := func() {
		_ = supervisor.Wait()
		controlWrite.Close()
		replyRead.Close()
		close(supervisorExited)
	}

	channel := newSupervisorChannel(controlWrite, replyRead, supervisorSignalTimeout, func() {
		// The supervisor stopped answering signals. Treat it like a supervisor
		// that never answered startup: EOF on the control pipe makes a live
		// supervisor kill the helper, and SIGKILL covers a stuck one. Either
		// way wait reaps it and the runtime sees the helper exit, so Delete
		// only has to remove the sandbox files.
		go reapUnresponsiveSupervisor(func() { controlWrite.Close() }, func() { _ = supervisor.Process.Kill() }, supervisorExited, supervisorReapGrace)
	})
	ready, err := awaitSupervisorReply(ctx, supervisorStartTimeout, func() (supervisorReply, error) {
		var reply supervisorReply
		err := channel.decoder.Decode(&reply)
		return reply, err
	})
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			// The supervisor may never reply. Return now and let a goroutine
			// own its cleanup: EOF on the control pipe makes a live
			// supervisor kill the helper, and SIGKILL covers a stuck one.
			// wait closes replyRead, which also ends the blocked decode.
			go wait()
			go reapUnresponsiveSupervisor(func() { controlWrite.Close() }, func() { _ = supervisor.Process.Kill() }, supervisorExited, supervisorReapGrace)
			return helperProcess{}, nil, err
		}
		controlWrite.Close()
		wait()
		return helperProcess{}, nil, fmt.Errorf("read guest supervisor startup: %w", err)
	}
	if ready.PID <= 0 {
		controlWrite.Close()
		wait()
		if ready.Error == "" {
			return helperProcess{}, nil, errors.New("guest supervisor did not report a helper PID")
		}
		return helperProcess{}, nil, fmt.Errorf("guest supervisor startup: %s", ready.Error)
	}

	helper := helperProcess{pid: ready.PID, signal: channel.signal}
	if runtime.GOOS == "linux" {
		// A Linux pause stops the helper alone before its group; see
		// vm.signalHelper. macOS has no such deadlock.
		helper.signalLeader = channel.signalLeader
	}
	return helper, wait, nil
}

// guestEvent is what a guestWatch reports.
type guestEvent int

const (
	// guestHelperExited reports that the helper exited. It is not reaped yet.
	guestHelperExited guestEvent = iota
	// guestControlReadable reports data or EOF on the control pipe.
	guestControlReadable
	// guestControlClosed reports that the agent closed its end of the control
	// pipe, so the agent exited.
	guestControlClosed
)

// guestWatch waits for the first of the control pipe and the helper exit.
// Reporting the helper exit must not reap the helper, so that no signal can
// reach a reused PID.
type guestWatch interface {
	next() (guestEvent, error)
	close()
}

func superviseGuest(args []string, control, replies *os.File, cleanup guestCleanup) error {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	procgroup.Set(cmd)
	configureGuestHelper(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := false
	defer func() {
		var workerErr error
		if !exited {
			workerErr = cleanup.killWorkers(cmd.Process.Pid)
			// SIGKILL also ends a paused helper. Keep the child PID reserved
			// until all signals to its process group have finished.
			_ = procgroup.Signal(cmd.Process, syscall.SIGKILL)
		}
		waitErr := cmd.Wait()
		if cleanup.reaped != nil {
			cleanup.reaped(cmd.ProcessState, waitErr)
		}
		if workerErr != nil {
			slog.Error("guest supervisor could not clean up exec workers", "helper_pid", cmd.Process.Pid, "error", workerErr)
		}
	}()

	watch, err := watchGuest(control, cmd.Process.Pid)
	if err != nil {
		return fmt.Errorf("watch guest helper %d: %w", cmd.Process.Pid, err)
	}
	defer watch.close()
	encoder := json.NewEncoder(replies)
	if err := encoder.Encode(supervisorReply{PID: cmd.Process.Pid}); err != nil {
		return nil // The agent closed its reply reader.
	}

	// One event loop owns all group signals and the wait. The watch reports
	// the child's exit without reaping it, so no signal can hit a reused PID.
	for {
		event, err := watch.next()
		if err != nil {
			return fmt.Errorf("wait for guest helper %d: %w", cmd.Process.Pid, err)
		}
		switch event {
		case guestHelperExited:
			exited = true
			return nil
		case guestControlClosed:
			return nil
		}
		var request [1]byte
		if _, err := control.Read(request[:]); err != nil {
			return nil
		}
		sig := syscall.Signal(request[0] &^ leaderOnly)
		switch sig {
		case syscall.SIGSTOP, syscall.SIGCONT, syscall.SIGKILL:
		default:
			return fmt.Errorf("unsupported guest helper signal %d", sig)
		}
		var reply supervisorReply
		send := procgroup.Signal
		if request[0]&leaderOnly != 0 {
			send = func(p *os.Process, sig syscall.Signal) error { return p.Signal(sig) }
		}
		if err := send(cmd.Process, sig); err != nil {
			if !errors.As(err, &reply.Errno) {
				reply.Error = err.Error()
			}
		}
		if err := encoder.Encode(reply); err != nil {
			return nil
		}
	}
}

// guestCleanup configures the supervisor's cleanup of the helper's exec
// workers. Production uses defaultGuestCleanup; tests inject slow or failing
// steps to check that the helper is killed whatever happens to the workers.
type guestCleanup struct {
	// budget bounds the stop confirmations and the process listing together.
	// The agent's reaper (supervisorReapGrace) gives the supervisor longer
	// than this budget before it kills the supervisor.
	budget time.Duration
	// observeStopped reports whether the process is stopped (processStopped).
	observeStopped func(ctx context.Context, pid int) (bool, error)
	// list lists the process table (listProcesses).
	list func(context.Context) ([]process, error)
	// reaped, when set, receives the result of the supervisor's one cmd.Wait
	// of the helper. Tests use it to assert how the helper ended without a
	// probe or signal by PID after the reap, when the PID may be reused.
	// Production leaves it nil.
	reaped func(state *os.ProcessState, waitErr error)
}

func defaultGuestCleanup() guestCleanup {
	return guestCleanup{budget: supervisorCleanupBudget, observeStopped: processStopped, list: listProcesses}
}

// killWorkers runs while the supervisor still owns the unreaped helper.
// Stop the helper before listing its descendants so it cannot start an exec
// between the listing and its death. Every step runs under one deadline of
// c.budget, so the cleanup ends within that budget (plus the signals, which
// do not block) and the caller always reaches the helper-group SIGKILL.
func (c guestCleanup) killWorkers(pid int) error {
	ctx, cancel := context.WithTimeout(context.Background(), c.budget)
	defer cancel()
	if runtime.GOOS == "linux" {
		// A group-wide SIGSTOP can deadlock a helper that is inside a
		// vfork-style clone (see vm.signalHelper). Stop the helper alone
		// first. Once it is stopped, no child can be mid-clone, so the group
		// stop that follows is safe.
		if err := syscall.Kill(pid, sigStop); err != nil {
			return fmt.Errorf("stop guest helper: %w", err)
		}
		if stopped, err := pollProcessStopped(ctx, pid, nil, c.observeStopped); !stopped {
			return fmt.Errorf("confirm guest helper stopped: %w", errors.Join(context.DeadlineExceeded, err))
		}
	}
	if err := signalGroupID(pid, sigStop); err != nil {
		return fmt.Errorf("stop guest helper: %w", err)
	}
	if stopped, err := pollProcessStopped(ctx, pid, nil, c.observeStopped); !stopped {
		return fmt.Errorf("confirm guest helper stopped: %w", errors.Join(context.DeadlineExceeded, err))
	}
	groups, err := descendantGroups(ctx, pid, c.list)
	if err != nil {
		return fmt.Errorf("list guest exec process groups: %w", err)
	}
	return signalExecGroups(groups, sigKill)
}
