// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// hideProcess returns a listing that reports the process with the given PID
// as unreadable, like a restricted /proc mount does, and every other process
// as readable.
func hideProcess(pid int) func(context.Context) ([]process, error) {
	return func(ctx context.Context) ([]process, error) {
		procs, err := listProcesses(ctx)
		if err != nil {
			return nil, err
		}
		for i := range procs {
			if procs[i].pid == pid {
				procs[i] = process{pid: pid, ppid: -1, pgid: -1, unreadable: true}
			}
		}
		return procs, nil
	}
}

// TestProcessPauseUnreadableParentOfWorker runs a real worker whose only
// parent link to the helper is an unreadable process entry. The enumeration
// cannot establish the worker inventory, so Pause must fail and continue the
// helper and the workers instead of reporting a pause with a live worker
// omitted. Delete signals the group behind the unreadable entry, reports the
// incomplete inventory, and a retry with a complete listing succeeds.
func TestProcessPauseUnreadableParentOfWorker(t *testing.T) {
	t.Parallel()
	rt, mgr, logs := newPauseManagerWithLogs(t)
	target := createManagedSandbox(t, rt, mgr)
	shell, child, assertProgress := startProgressWorker(t, target)

	// The shell is a child of the helper and the parent of the worker that
	// does the progress work. Hiding the shell removes the only parent path.
	target.listProcesses = hideProcess(shell)
	_, err := mgr.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: target.id})
	if err == nil {
		t.Fatal("Pause succeeded although the parent of a worker is unreadable; want the incomplete inventory error")
	}
	// The manager logs the runtime error and returns a generic one.
	want := fmt.Sprintf("the parent of worker PID %d", child)
	if logged := logs.stateChangeErrors(t, target.id); len(logged) != 1 || !strings.Contains(logged[0], want) {
		t.Fatalf("sandbox state change failed logs = %q; want exactly one that contains %q", logged, want)
	}
	assertManagedState(t, mgr, target, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	for _, pid := range []int{target.helper.pid, shell, child} {
		waitState(t, "process after the failed Pause", pid, "S", "R")
	}
	assertProgress()

	// With the complete listing the same sandbox pauses and resumes.
	target.listProcesses = nil
	if _, err := mgr.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: target.id}); err != nil {
		t.Fatalf("Pause with a complete listing: %v", err)
	}
	assertManagedState(t, mgr, target, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if _, err := mgr.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: target.id}); err != nil {
		t.Fatal(err)
	}
	assertProgress()
}

// TestDeleteSignalsGroupBehindUnreadableParent checks that a Delete whose
// listing hides the parent of a worker kills the worker group anyway, reports
// the incomplete inventory and keeps the sandbox tracked for a retry.
func TestDeleteSignalsGroupBehindUnreadableParent(t *testing.T) {
	t.Parallel()
	rt := newRuntime(t)
	v := createSandbox(t, rt)
	shell, sleeper := startWorker(t, v)
	h, err := rt.lookup(v.SandboxID())
	if err != nil {
		t.Fatal(err)
	}

	h.listProcesses = hideProcess(shell)
	err = rt.Delete(context.Background(), v.SandboxID())
	h.listProcesses = nil
	if err == nil || !strings.Contains(err.Error(), "inventory is incomplete") {
		t.Fatalf("Delete = %v; want the incomplete inventory error", err)
	}
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "worker after the failed Delete", pid, "")
	}
	if _, err := rt.lookup(v.SandboxID()); err != nil {
		t.Fatalf("sandbox after the failed Delete: %v; want it tracked", err)
	}
	if err := rt.Delete(context.Background(), v.SandboxID()); err != nil {
		t.Fatalf("retried Delete: %v", err)
	}
}

func TestProcessPauseWaitsForAllWorkers(t *testing.T) {
	t.Parallel()
	rt, mgr := newPauseManager(t)
	target := createManagedSandbox(t, rt, mgr)
	other := createManagedSandbox(t, rt, mgr)
	shell, child, assertTargetProgress := startProgressWorker(t, target)
	_, _, assertOtherProgress := startProgressWorker(t, other)

	entered, release := make(chan struct{}), make(chan struct{})
	var enterOnce sync.Once
	observed := make(map[int]bool)
	target.observeWorkerStopped = func(ctx context.Context, pid int) (bool, error) {
		stopped, err := processStopped(ctx, pid)
		if err != nil || !stopped {
			return stopped, err
		}
		observed[pid] = true
		if pid == child {
			enterOnce.Do(func() { close(entered) })
			select {
			case <-release:
			default:
				return false, nil
			}
		}
		return true, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	defer func() {
		cancel()
		awaitPause(t, done, "pause cleanup")
	}()
	var pauseErr error
	go func() {
		defer close(done)
		_, pauseErr = mgr.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: target.id})
	}()
	select {
	case <-entered:
	case <-done:
		t.Fatalf("Pause completed before worker confirmation: %v", pauseErr)
	case <-time.After(8 * time.Second):
		t.Fatal("Pause did not reach the held worker observation")
	}

	assertManagedState(t, mgr, target, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	probeCtx, cancelProbe := context.WithTimeout(t.Context(), psTimeout)
	defer cancelProbe()
	for _, pid := range []int{target.helper.pid, shell, child} {
		state, err := processState(probeCtx, pid)
		if err != nil {
			t.Fatalf("PID %d after stop dispatch: probe failed: %v", pid, err)
		}
		if state == "" || state[0] != 'T' {
			t.Fatalf("PID %d after stop dispatch has state %q, want T", pid, state)
		}
	}
	assertOtherProgress()
	select {
	case <-done:
		t.Fatalf("Pause completed with a worker observation pending: %v", pauseErr)
	default:
	}
	t.Log("Stop signals took effect. The pending child observation held the sandbox in RUNNING while the unrelated worker advanced.")

	close(release)
	awaitPause(t, done, "worker confirmation")
	if pauseErr != nil || !observed[shell] || !observed[child] {
		t.Fatalf("Pause = %v, observed PIDs %v, want confirmation of %d and %d", pauseErr, observed, shell, child)
	}
	assertManagedState(t, mgr, target, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	assertOtherProgress()
	if _, err := mgr.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: target.id}); err != nil {
		t.Fatal(err)
	}
	assertManagedState(t, mgr, target, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	assertTargetProgress()
	t.Log("Confirming both members published PAUSED. Resume returned the target to RUNNING and its worker advanced.")
}

func TestProcessPauseRollsBackFailedWorkerConfirmation(t *testing.T) {
	t.Parallel()
	probeErr := errors.New("worker state probe failed")
	const testWorkerTimeout = 12 * time.Second
	for _, tc := range []struct {
		name          string
		cause         error
		callerTimeout time.Duration
		workerTimeout time.Duration
	}{
		{"worker timeout", context.DeadlineExceeded, 20 * time.Second, 2 * time.Second},
		{"caller deadline", context.DeadlineExceeded, 2 * time.Second, testWorkerTimeout},
		{"cancel", context.Canceled, 20 * time.Second, testWorkerTimeout},
		{"observation error", probeErr, 20 * time.Second, testWorkerTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt, mgr, logs := newPauseManagerWithLogs(t)
			target := createManagedSandbox(t, rt, mgr)
			target.workerStopWait = tc.workerTimeout
			shell, child, assertProgress := startProgressWorker(t, target)

			ctx, cancel := context.WithTimeout(context.Background(), tc.callerTimeout)
			defer cancel()
			callerDeadline, _ := ctx.Deadline()
			var observedErr error
			var observationDeadline time.Time
			// probeReturned records that the injected probe error reached the
			// confirmation loop for the target child. The manager maps every
			// failure to the same internal error and RUNNING state, so without
			// this flag an earlier failure, such as a transient process listing
			// error, would satisfy the observation error case.
			probeReturned := false
			target.observeWorkerStopped = func(ctx context.Context, pid int) (bool, error) {
				if tc.name == "worker timeout" {
					// Simulate a worker that never confirms SIGSTOP. The OS
					// does not let a real test process ignore this signal.
					// Report every other member as stopped without a ps
					// call and hold the child until the worker deadline
					// ends. The confirmation loop names the last worker whose
					// observation it started when the deadline expires. On
					// macOS each observation runs ps, so the 2 s deadline
					// could otherwise end during the shell's observation and
					// the error would name the shell.
					if pid != child {
						return true, nil
					}
					observationDeadline, _ = ctx.Deadline()
					<-ctx.Done()
					return false, nil
				}
				stopped, err := workerStopped(ctx, pid)
				if err != nil || !stopped || pid != child {
					return stopped, err
				}
				observationDeadline, _ = ctx.Deadline()
				if tc.cause == probeErr {
					probeReturned = true
					return false, probeErr
				}
				if tc.cause == context.Canceled {
					cancel()
				}
				<-ctx.Done()
				observedErr = ctx.Err()
				// A probe can complete successfully as its context ends.
				return true, nil
			}

			if tc.name == "worker timeout" {
				// Inspect the runtime error directly because the manager
				// logs it and returns a generic internal error to callers.
				err := rt.Pause(ctx, target)
				if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), fmt.Sprintf("worker PID %d in group %d", child, shell)) {
					t.Fatalf("Pause = %v, want a timeout naming worker PID %d in group %d", err, child, shell)
				}
				if observationDeadline.IsZero() || !observationDeadline.Before(callerDeadline) || time.Now().Before(observationDeadline) {
					t.Fatalf("Pause must expire at worker deadline %v before caller deadline %v", observationDeadline, callerDeadline)
				}
			} else {
				entry, err := mgr.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: target.id})
				var cmdErr *sandboxes.CommandError
				if !errors.As(err, &cmdErr) || cmdErr.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL ||
					entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
					t.Fatalf("failed Pause = %v, %v, want RUNNING and an internal error", entry, err)
				}
				if tc.cause == probeErr {
					if !probeReturned {
						t.Fatalf("failed Pause = %v, but the injected probe error was never returned for worker PID %d, so the failure came from another step", err, child)
					}
					// The manager returns only a generic internal error, so the
					// diagnostic log is the one place that preserves the cause.
					if logged := logs.stateChangeErrors(t, target.id); len(logged) != 1 || !strings.Contains(logged[0], probeErr.Error()) {
						t.Fatalf("sandbox state change failed logs for %s = %q, want exactly one whose error contains %q", target.id, logged, probeErr)
					}
				} else if !errors.Is(observedErr, tc.cause) {
					t.Fatalf("worker observation context ended with %v, want %v", observedErr, tc.cause)
				}
			}
			if tc.name == "caller deadline" && !observationDeadline.Equal(callerDeadline) {
				t.Fatalf("worker confirmation deadline %v, want caller deadline %v", observationDeadline, callerDeadline)
			}
			assertManagedState(t, mgr, target, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
			for _, pid := range []int{target.helper.pid, shell, child} {
				waitState(t, "worker confirmation rollback", pid, "S", "R")
			}
			assertProgress()

			target.observeWorkerStopped = nil
			target.workerStopWait = testWorkerTimeout
			listings := 0
			target.listProcesses = func(ctx context.Context) ([]process, error) {
				listings++
				// The first scan discovers groups and the second one verifies
				// them before the stop. Delay the next scan, which runs
				// inside worker confirmation.
				if listings == 3 {
					select {
					case <-time.After(3 * stopPoll):
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}
				return listProcesses(ctx)
			}
			if _, err := mgr.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: target.id}); err != nil {
				t.Fatalf("retry Pause: %v", err)
			}
			if listings < 4 {
				t.Fatalf("retry Pause completed after %d process listings, want discovery, the group check and at least two confirmation scans", listings)
			}
			assertManagedState(t, mgr, target, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
			if _, err := mgr.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: target.id}); err != nil {
				t.Fatal(err)
			}
			assertProgress()
			t.Log("Failed confirmation kept RUNNING and continued the helper and both workers. Retry paused successfully and resume restored progress.")
		})
	}
}

func TestProcessTransitionRollbackUncertainty(t *testing.T) {
	t.Parallel()
	moveErr := errors.New("injected transition failure")
	rollbackErr := errors.New("injected rollback signal failure")
	for _, transition := range []string{"pause", "resume"} {
		for _, failRollback := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/rollbackFails=%t", transition, failRollback), func(t *testing.T) {
				rt := newRuntime(t)
				target := createSandbox(t, rt).(*vm)
				_, worker, _ := startProgressWorker(t, target)
				ctx := t.Context()
				signalHelper, signalLeader := target.helper.signal, target.helper.signalLeader
				t.Cleanup(func() { target.helper.signal, target.helper.signalLeader = signalHelper, signalLeader })

				move, undo, rollbackSignal := rt.Pause, rt.Resume, sigCont
				if transition == "pause" {
					target.observeWorkerStopped = func(context.Context, int) (bool, error) {
						return false, moveErr
					}
				} else {
					if err := rt.Pause(ctx, target); err != nil {
						t.Fatal(err)
					}
					move, undo, rollbackSignal = rt.Resume, rt.Pause, sigStop
				}
				// inject fails the configured helper signals and forwards the
				// others. SIGSTOP goes through the leader-only path on Linux
				// (see signalHelper), so both paths need the injection.
				inject := func(send func(syscall.Signal) error) func(syscall.Signal) error {
					return func(sig syscall.Signal) error {
						if transition == "resume" && sig == sigCont {
							// Fail the helper signal after the worker groups have continued.
							return moveErr
						}
						if failRollback && sig == rollbackSignal {
							return rollbackErr
						}
						return send(sig)
					}
				}
				target.helper.signal = inject(signalHelper)
				if signalLeader != nil {
					target.helper.signalLeader = inject(signalLeader)
				}

				err := move(ctx, target)
				target.helper.signal, target.helper.signalLeader = signalHelper, signalLeader
				target.observeWorkerStopped = nil
				if !errors.Is(err, moveErr) || errors.Is(err, rollbackErr) != failRollback ||
					errors.Is(err, vmruntime.ErrStateUncertain) != failRollback {
					t.Fatalf("%s = %v, want move failure with rollback failure and uncertainty = %t", transition, err, failRollback)
				}
				if transition == "pause" {
					waitState(t, "worker after pause rollback", worker, "S", "R")
				} else {
					waitState(t, "worker after resume rollback", worker, "T")
				}
				if err := undo(ctx, target); err != nil {
					t.Fatalf("reconcile after %s: %v", transition, err)
				}
			})
		}
	}
}

// TestProcessResumeRollbackConfirmsStop checks that a Resume that fails after
// it continued the workers returns the plain resume error only once the
// rollback observed the helper and the worker groups stopped, within a bounded
// deadline that a canceled caller does not shorten.
func TestProcessResumeRollbackConfirmsStop(t *testing.T) {
	t.Parallel()
	resumeErr := errors.New("injected helper resume failure")
	for _, tc := range []struct {
		name string
		// cancelCaller cancels the caller's context when the helper resume
		// signal fails.
		cancelCaller bool
		// stuck keeps the worker or helper observation from confirming the
		// stop until the rollback deadline ends.
		stuck string
		// uncertain reports whether Resume must mark the state uncertain.
		uncertain bool
	}{
		{name: "confirmed"},
		{name: "confirmed after caller cancellation", cancelCaller: true},
		{name: "worker not confirmed", stuck: "worker", uncertain: true},
		{name: "helper not confirmed", stuck: "helper", uncertain: true},
		{name: "worker not confirmed after caller cancellation", cancelCaller: true, stuck: "worker", uncertain: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newRuntime(t)
			target := createSandbox(t, rt).(*vm)
			shell, child, assertProgress := startProgressWorker(t, target)
			if err := rt.Pause(context.Background(), target); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			signalHelper, signalLeader := target.helper.signal, target.helper.signalLeader
			t.Cleanup(func() { target.helper.signal, target.helper.signalLeader = signalHelper, signalLeader })
			failed := false
			inject := func(send func(syscall.Signal) error) func(syscall.Signal) error {
				return func(sig syscall.Signal) error {
					if sig == sigCont {
						// The worker groups have continued before the helper
						// signal fails.
						failed = true
						if tc.cancelCaller {
							cancel()
						}
						return resumeErr
					}
					return send(sig)
				}
			}
			target.helper.signal = inject(signalHelper)
			if signalLeader != nil {
				target.helper.signalLeader = inject(signalLeader)
			}
			// Only the rollback observes stops here: Resume has no other wait.
			rollbackDeadline := 300 * time.Millisecond
			switch tc.stuck {
			case "worker":
				// The error names a worker only after one full scan. On
				// macOS a scan runs ps, which took longer than 300 ms on a
				// loaded runner, so this deadline is longer.
				rollbackDeadline = 2 * time.Second
				target.workerStopWait = rollbackDeadline
				target.observeWorkerStopped = func(ctx context.Context, pid int) (bool, error) {
					if !failed {
						t.Errorf("worker PID %d observed before the resume failure", pid)
					}
					return false, nil
				}
			case "helper":
				target.stopWait = rollbackDeadline
				target.observeStopped = func(ctx context.Context, pid int) (bool, error) {
					return false, nil
				}
			}

			// A confirmation that completes late must still hold Resume back.
			const confirmDelay = 150 * time.Millisecond
			var firstObservation time.Time
			if tc.stuck == "" {
				target.observeWorkerStopped = func(ctx context.Context, pid int) (bool, error) {
					if firstObservation.IsZero() {
						firstObservation = time.Now()
					}
					if time.Since(firstObservation) < confirmDelay {
						return false, nil
					}
					return processStopped(ctx, pid)
				}
			}

			start := time.Now()
			err := rt.Resume(ctx, target)
			elapsed := time.Since(start)
			target.helper.signal, target.helper.signalLeader = signalHelper, signalLeader
			target.observeStopped, target.observeWorkerStopped = nil, nil
			target.stopWait, target.workerStopWait = 0, 0

			if !errors.Is(err, resumeErr) {
				t.Fatalf("Resume = %v, want the injected resume failure", err)
			}
			if got := errors.Is(err, vmruntime.ErrStateUncertain); got != tc.uncertain {
				t.Fatalf("Resume = %v, ErrStateUncertain = %t, want %t", err, got, tc.uncertain)
			}
			if tc.stuck == "" {
				if elapsed < confirmDelay {
					t.Fatalf("Resume returned after %v, before the stop was observed at %v", elapsed, confirmDelay)
				}
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
					t.Fatalf("confirmed rollback returned %v, want only the resume failure", err)
				}
			} else {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("Resume = %v, want a confirmation deadline error", err)
				}
				if elapsed < rollbackDeadline {
					t.Fatalf("Resume returned after %v, before the %v confirmation deadline", elapsed, rollbackDeadline)
				}
				if tc.stuck == "worker" && !strings.Contains(err.Error(), fmt.Sprintf(" in group %d", shell)) {
					t.Fatalf("Resume = %v, want an unconfirmed worker in group %d", err, shell)
				}
			}
			// The rollback stopped the sandbox, so a retry resumes it.
			for _, pid := range []int{target.helper.pid, shell, child} {
				waitState(t, "worker after resume rollback", pid, "T")
			}
			if err := rt.Resume(context.Background(), target); err != nil {
				t.Fatalf("retry Resume: %v", err)
			}
			assertProgress()
		})
	}
}

func TestProcessPauseAcceptsExitedWorkers(t *testing.T) {
	t.Parallel()
	rt := newRuntime(t)
	target := createSandbox(t, rt).(*vm)
	if err := rt.Pause(context.Background(), target); err != nil {
		t.Fatalf("Pause without workers: %v", err)
	}
	if err := rt.Resume(context.Background(), target); err != nil {
		t.Fatal(err)
	}
	_, child := startWorker(t, target)
	killed := false
	target.observeWorkerStopped = func(ctx context.Context, pid int) (bool, error) {
		if pid == child && !killed {
			killed = true
			if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
				return false, err
			}
			// Poll again after the kernel delivers SIGKILL.
			return false, nil
		}
		return processStopped(ctx, pid)
	}
	if err := rt.Pause(context.Background(), target); err != nil || !killed {
		t.Fatalf("Pause with worker exit = %v, killed = %t", err, killed)
	}
	waitState(t, "worker that exited during confirmation", child, "")
	// A listing with no members of a discovered group satisfies confirmation.
	if _, err := target.waitWorkersStopped(context.Background(), []int{-1}); err != nil {
		t.Fatalf("confirm an empty process group: %v", err)
	}
}

// logCapture collects the manager's structured logs while it also forwards
// them to the test output. Other goroutines log concurrently, so it locks.
type logCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *logCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

// stateChangeErrors returns the error field of every "sandbox state change
// failed" record logged for sandboxID.
func (c *logCapture) stateChangeErrors(t *testing.T, sandboxID string) []string {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	var errs []string
	for _, line := range bytes.Split(c.buf.Bytes(), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec struct {
			Msg       string `json:"msg"`
			SandboxID string `json:"sandbox_id"`
			Error     string `json:"error"`
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatalf("parse manager log line %q: %v", line, err)
		}
		if rec.Msg == "sandbox state change failed" && rec.SandboxID == sandboxID {
			errs = append(errs, rec.Error)
		}
	}
	return errs
}

func newPauseManager(t *testing.T) (*Runtime, *sandboxes.Manager) {
	t.Helper()
	rt, mgr, _ := newPauseManagerWithLogs(t)
	return rt, mgr
}

// newPauseManagerWithLogs also returns the manager's captured JSON logs.
func newPauseManagerWithLogs(t *testing.T) (*Runtime, *sandboxes.Manager, *logCapture) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt := newRuntime(t)
	logs := &logCapture{}
	mgr, err := sandboxes.New(context.Background(), sandboxes.Options{
		Store: st, Runtime: rt, Logger: slog.New(slog.NewJSONHandler(io.MultiWriter(t.Output(), logs), nil)),
		FreeDisk: func() (int64, error) { return 1 << 50, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Close)
	return rt, mgr, logs
}

func createManagedSandbox(t *testing.T, rt *Runtime, mgr *sandboxes.Manager) *vm {
	t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	guestOS, baseImage := HostGuest()
	_, err = mgr.Create(context.Background(), &ownsandv1.CreateSandboxCommand{
		SandboxId: id, GuestOs: guestOS,
		Source:      &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: baseImage},
		Resources:   &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 512, DiskGib: 1},
		NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND,
		IdleTtl:     durationpb.New(time.Hour),
		MaxTtl:      durationpb.New(2 * time.Hour),
		MaxDeadline: timestamppb.New(time.Now().Add(2 * time.Hour)),
		Limits:      &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: 20, VcpuOvercommitPercent: 100},
	})
	if err != nil {
		t.Fatal(err)
	}
	target, err := rt.lookup(id)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func startProgressWorker(t *testing.T, target *vm) (shell, child int, assertProgress func()) {
	t.Helper()
	inputPath := filepath.Join(target.dir, rootDir, "progress-input")
	if err := syscall.Mkfifo(inputPath, 0o600); err != nil {
		t.Fatal(err)
	}
	// Keep both workers alive without forking during pause. A stop signal
	// delivered during vfork can stop the child before it releases the parent.
	shell, child = startWorkerCommand(t, target, `
		(while IFS= read -r line; do printf x >> progress; done) < progress-input &
		echo $! $$
		wait
	`)
	deadline := time.Now().Add(10 * time.Second)
	for {
		input, err := os.OpenFile(inputPath, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			t.Cleanup(func() { _ = input.Close() })
			return shell, child, func() {
				t.Helper()
				assertWorkerProgress(t, target, input)
			}
		}
		if !errors.Is(err, syscall.ENXIO) || time.Now().After(deadline) {
			t.Fatalf("open progress input: %v", err)
		}
		time.Sleep(stopPoll)
	}
}

func assertWorkerProgress(t *testing.T, target *vm, input *os.File) {
	t.Helper()
	path := filepath.Join(target.dir, rootDir, "progress")
	size := func() int64 {
		info, err := os.Stat(path)
		if err == nil {
			return info.Size()
		}
		if errors.Is(err, os.ErrNotExist) {
			return 0
		}
		t.Fatal(err)
		return 0
	}
	initial := size()
	if _, err := input.WriteString("advance\n"); err != nil {
		t.Fatalf("request worker progress: %v", err)
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		if size() > initial {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("worker in sandbox %s made no progress", target.id)
}

func assertManagedState(t *testing.T, mgr *sandboxes.Manager, target *vm, want ownsandv1.SandboxState) {
	t.Helper()
	if got, _ := mgr.State(target.id); got != want {
		t.Fatalf("sandbox %s state = %v, want %v", target.id, got, want)
	}
}

func awaitPause(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatalf("%s did not complete", what)
	}
}

// expiredDeadlineContext reports a deadline that has passed without ever
// publishing a cancellation. It models a context whose timer has not run yet:
// Done is nil and Err stays nil, so only the clock shows the expiry.
type expiredDeadlineContext struct {
	context.Context
	deadline time.Time
}

func (c expiredDeadlineContext) Deadline() (time.Time, bool) { return c.deadline, true }

func TestWaitWorkersStoppedEnforcesAbsoluteDeadline(t *testing.T) {
	t.Parallel()
	for _, withWorker := range []bool{false, true} {
		name := "scan without workers"
		if withWorker {
			name = "scan with an unconfirmed worker"
		}
		t.Run(name, func(t *testing.T) {
			rt := newRuntime(t)
			target := createSandbox(t, rt).(*vm)
			// The group must hold a live process for pendingWorker to
			// keep it, so the unconfirmed case starts a real worker.
			group := -1
			var procs []process
			if withWorker {
				shell, child := startWorker(t, target)
				group = shell
				procs = []process{{pid: child, ppid: shell, pgid: shell}}
			}
			target.listProcesses = func(context.Context) ([]process, error) { return procs, nil }
			target.observeWorkerStopped = func(context.Context, int) (bool, error) { return false, nil }
			// A deadline in the past with no published cancellation.
			expired := expiredDeadlineContext{
				Context:  context.Background(),
				deadline: time.Now().Add(-time.Second),
			}
			_, err := target.waitWorkersStopped(expired, []int{group})
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("waitWorkersStopped after the deadline = %v, want context.DeadlineExceeded", err)
			}
			if withWorker {
				want := fmt.Sprintf("worker PID %d in group %d", procs[0].pid, group)
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("waitWorkersStopped error = %q, want it to name %q", err, want)
				}
			}
		})
	}

	t.Run("scan inside the deadline", func(t *testing.T) {
		rt := newRuntime(t)
		target := createSandbox(t, rt).(*vm)
		target.listProcesses = func(context.Context) ([]process, error) { return nil, nil }
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		if _, err := target.waitWorkersStopped(ctx, []int{-1}); err != nil {
			t.Fatalf("waitWorkersStopped inside the deadline = %v, want nil", err)
		}
	})
}
