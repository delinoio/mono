// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// devNull opens the null device for writing and closes it when the test ends.
// The supervisor holds its own copy after startHelper returns.
func devNull(t *testing.T) *os.File {
	t.Helper()
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// exitStatus runs a shell that exits with code, or kills itself with signal
// when signal is not zero, and returns its process state.
func exitStatus(t *testing.T, code int, signal syscall.Signal) *os.ProcessState {
	t.Helper()
	script := "exit " + strconv.Itoa(code)
	if signal != 0 {
		script = "kill -" + strconv.Itoa(int(signal)) + " $$"
	}
	cmd := exec.Command("sh", "-c", script)
	_ = cmd.Run()
	return cmd.ProcessState
}

func TestSupervisorCleanedUpOnlyForItsOwnExit(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		state *os.ProcessState
		want  bool
	}{
		"exit 0 after the helper ended":          {exitStatus(t, 0, 0), true},
		"exit 1 after a reported startup error":  {exitStatus(t, 1, 0), true},
		"exit 2 of a runtime failure":            {exitStatus(t, 2, 0), false},
		"another exit status":                    {exitStatus(t, 7, 0), false},
		"killed by the agent's fallback SIGKILL": {exitStatus(t, 0, syscall.SIGKILL), false},
		"terminated by a signal":                 {exitStatus(t, 0, syscall.SIGTERM), false},
		"no process state":                       {nil, false},
	} {
		if got := supervisorCleanedUp(tc.state); got != tc.want {
			t.Errorf("%s: supervisorCleanedUp = %v; want %v", name, got, tc.want)
		}
	}
}

func TestVerifyHelperExitWithoutIdentity(t *testing.T) {
	t.Parallel()
	probes := atomic.Int32{}
	check := helperExitCheck{probe: func(context.Context, int) (processProbe, error) {
		probes.Add(1)
		return processProbe{}, nil
	}, kill: func(context.Context, int) error { return nil }}
	got := verifyHelperExit(context.Background(), identifiedProcess{}, check)
	// Only a kernel backstop (Linux parent-death signal) proves the exit when
	// the helper PID was never reported; macOS proves nothing.
	want := helperExitUnconfirmed
	if supervisorDeathKillsHelper {
		want = helperExitVerified
	}
	if got != want {
		t.Errorf("verdict = %v; want %v", got, want)
	}
	if probes.Load() != 0 {
		t.Errorf("probes = %d; want none without an identity", probes.Load())
	}
}

func TestVerifyHelperExitWithMissingStartIsUnconfirmed(t *testing.T) {
	t.Parallel()
	check := helperExitCheck{kill: func(context.Context, int) error {
		t.Error("cleanup signaled a PID without a reported identity")
		return nil
	}}
	if got := verifyHelperExit(t.Context(), identifiedProcess{pid: 4242}, check); got != helperExitUnconfirmed {
		t.Errorf("verdict = %v; want unconfirmed when the reported PID has no start time", got)
	}
}

func TestProbeProcessIdentifiesAProcessIncarnation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	first, err := probeProcess(ctx, os.Getpid())
	if err != nil || !first.exists || first.dead || first.start == "" {
		t.Fatalf("probe of this process = %+v, %v; want a live process with a start time", first, err)
	}
	second, err := probeProcess(ctx, os.Getpid())
	if err != nil || second.start != first.start {
		t.Fatalf("second probe = %+v, %v; want the same start time %q", second, err, first.start)
	}
	// A process that ended and was reaped is gone from the table.
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	gone, err := probeProcess(ctx, cmd.ProcessState.Pid())
	if err != nil || gone.exists {
		t.Errorf("probe of a reaped process = %+v, %v; want it absent", gone, err)
	}
}

func TestParsePSProbe(t *testing.T) {
	t.Parallel()
	live, err := parsePSProbe([]byte("Ss   Mon Dec 22 10:00:00 2026\n"), nil, nil)
	if err != nil || !live.exists || live.dead || live.start != "Mon Dec 22 10:00:00 2026" {
		t.Errorf("live probe = %+v, %v", live, err)
	}
	zombie, err := parsePSProbe([]byte("Z    Mon Dec 22 10:00:00 2026\n"), nil, nil)
	if err != nil || !zombie.exists || !zombie.dead {
		t.Errorf("zombie probe = %+v, %v; want a dead process", zombie, err)
	}
	if _, err := parsePSProbe([]byte("Ss\n"), nil, nil); err == nil {
		t.Error("probe without a start time succeeded; want an error")
	}
	if _, err := parsePSProbe(nil, errors.New("boom"), nil); err == nil {
		t.Error("probe with a failed ps succeeded; want an error")
	}
	if _, err := parsePSProbe(nil, nil, context.DeadlineExceeded); err == nil {
		t.Error("probe that the deadline ended succeeded; want an error")
	}
	missing := exec.Command("sh", "-c", "exit 1")
	missingErr := missing.Run()
	absent, err := parsePSProbe(nil, missingErr, nil)
	if err != nil || absent.exists {
		t.Errorf("probe of a missing process = %+v, %v; want it absent", absent, err)
	}
}

// abandonedStart is a fake supervisor completion for Create: the supervisor
// results that startHelper would deliver, controlled by the test.
type abandonedStart struct {
	done      chan helperExit
	reconfirm atomic.Int32
	next      atomic.Int32
}

func newAbandonedStart() *abandonedStart {
	return &abandonedStart{done: make(chan helperExit, 1)}
}

// setReconfirm sets the verdict that the next identity check reports.
func (a *abandonedStart) setReconfirm(v helperExit) { a.next.Store(int32(v)) }

func (a *abandonedStart) launch(context.Context, *exec.Cmd, *slog.Logger) (helperProcess, helperEnd, error) {
	return helperProcess{}, helperEnd{done: a.done, reconfirm: func(context.Context) helperExit {
		a.reconfirm.Add(1)
		return helperExit(a.next.Load())
	}}, context.DeadlineExceeded
}

func abandonTestRuntime(t *testing.T, launch func(context.Context, *exec.Cmd, *slog.Logger) (helperProcess, helperEnd, error)) (*Runtime, vmruntime.Spec) {
	t.Helper()
	// A private, short TMPDIR receives the socket directory. It is restored
	// when the test or subtest that called this helper ends, so call it once
	// per (sub)test.
	privateShortTMPDIR(t)
	rt, err := New(guestBinary, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	rt.launchHelper = launch
	return rt, vmruntime.Spec{
		SandboxID: "sandbox-6406",
		Dir:       filepath.Join(t.TempDir(), "sb"),
		GuestOS:   hostGuestOS,
		BaseImage: hostBaseImage,
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func dirExists(dir string) bool {
	_, err := os.Stat(dir)
	return err == nil
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// A reaped supervisor with an unconfirmed helper must return the start error
// at once and keep the sandbox, its directories and its tracking, the exit
// notifier open and the removal pending; Delete reports the incomplete cleanup
// until the exit is confirmed.
func TestCreateAbandonedStartKeepsOwnershipUntilHelperExitIsConfirmed(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: abandonTestRuntime sets TMPDIR.
	start := newAbandonedStart()
	rt, spec := abandonTestRuntime(t, start.launch)
	startedAt := time.Now()
	_, err := rt.Create(context.Background(), spec)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Create error = %v; want the original start error", err)
	}
	if elapsed := time.Since(startedAt); elapsed > 2*time.Second {
		t.Errorf("Create took %v with its supervisor still ending; want it prompt", elapsed)
	}
	v, lookupErr := rt.lookup(spec.SandboxID)
	if lookupErr != nil {
		t.Fatalf("sandbox is not tracked while the supervisor ends: %v", lookupErr)
	}
	if !dirExists(spec.Dir) {
		t.Fatal("Create removed the sandbox directory while the helper exit was unproven")
	}

	// The supervisor is reaped, but nothing proves that the helper exited.
	start.done <- helperExitUnconfirmed
	eventually(t, "the unconfirmed verdict", func() bool { return closed(v.completion()) })
	if closed(v.Exited()) {
		t.Error("the exit notifier closed for an unconfirmed helper")
	}
	if _, err := rt.lookup(spec.SandboxID); err != nil {
		t.Errorf("sandbox tracking dropped for an unconfirmed helper: %v", err)
	}
	if !dirExists(spec.Dir) {
		t.Fatal("sandbox directory removed for an unconfirmed helper")
	}
	err = rt.Delete(context.Background(), spec.SandboxID)
	if !errors.Is(err, errHelperExitUnconfirmed) {
		t.Fatalf("Delete = %v; want the incomplete cleanup error", err)
	}
	if !dirExists(spec.Dir) || closed(v.Exited()) {
		t.Fatal("an incomplete Delete removed files or closed the exit notifier")
	}
	if _, err := rt.lookup(spec.SandboxID); err != nil {
		t.Fatalf("an incomplete Delete dropped the tracking: %v", err)
	}
	if err := v.signalHelper(sigKill); !errors.Is(err, errHelperExitUnconfirmed) {
		t.Errorf("signal to an unconfirmed helper = %v; want no signal to its PID", err)
	}

	// A retry succeeds once the identity check proves the exit.
	start.setReconfirm(helperExitVerified)
	if err := rt.Delete(context.Background(), spec.SandboxID); err != nil {
		t.Fatalf("Delete after the exit was verified: %v", err)
	}
	if !closed(v.Exited()) {
		t.Error("the exit notifier stayed open after the verified exit")
	}
	if dirExists(spec.Dir) {
		t.Error("sandbox directory stayed after the verified exit")
	}
	if _, err := rt.lookup(spec.SandboxID); err == nil {
		t.Error("sandbox stayed tracked after the verified exit")
	}
}

// A verified exit of the original helper after an abandoned start ends the
// background cleanup: the notifier closes and the files go.
func TestCreateAbandonedStartRemovesFilesAfterVerifiedExit(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: abandonTestRuntime sets TMPDIR.
	start := newAbandonedStart()
	rt, spec := abandonTestRuntime(t, start.launch)
	if _, err := rt.Create(context.Background(), spec); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Create error = %v; want the original start error", err)
	}
	v, err := rt.lookup(spec.SandboxID)
	if err != nil {
		t.Fatalf("sandbox is not tracked while the supervisor ends: %v", err)
	}
	if !dirExists(spec.Dir) {
		t.Fatal("Create removed the sandbox directory before the proof")
	}
	start.done <- helperExitVerified
	eventually(t, "the background removal", func() bool { return !dirExists(spec.Dir) })
	eventually(t, "the tracking to end", func() bool { _, err := rt.lookup(spec.SandboxID); return err != nil })
	if !closed(v.Exited()) {
		t.Error("the exit notifier stayed open after the verified exit")
	}
}

// A startup result that proves no helper started lets the cleanup remove the
// files, also in the background.
func TestCreateAbandonedStartRemovesFilesWhenNoHelperStarted(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: abandonTestRuntime sets TMPDIR.
	start := newAbandonedStart()
	rt, spec := abandonTestRuntime(t, start.launch)
	if _, err := rt.Create(context.Background(), spec); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Create error = %v; want the original start error", err)
	}
	start.done <- helperNeverStarted
	eventually(t, "the background removal", func() bool { return !dirExists(spec.Dir) })
	eventually(t, "the tracking to end", func() bool { _, err := rt.lookup(spec.SandboxID); return err != nil })
}

// A start that failed with proof available at once is cleaned up before
// Create returns, as before.
func TestCreateStartFailureWithProofRemovesFilesBeforeReturning(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: abandonTestRuntime sets TMPDIR.
	for _, verdict := range []helperExit{helperNeverStarted, helperExitVerified} {
		// A subtest per verdict restores TMPDIR, so that the second pass does not
		// create its private directory inside the one of the first pass.
		t.Run(verdict.String(), func(t *testing.T) {
			rt, spec := abandonTestRuntime(t, func(context.Context, *exec.Cmd, *slog.Logger) (helperProcess, helperEnd, error) {
				return helperProcess{}, settledEnd(verdict), errors.New("start failed")
			})
			if _, err := rt.Create(context.Background(), spec); err == nil || !strings.Contains(err.Error(), "start failed") {
				t.Fatalf("Create error = %v; want the start error", err)
			}
			if dirExists(spec.Dir) {
				t.Error("sandbox directory stayed after a start failure with proof")
			}
			if _, err := rt.lookup(spec.SandboxID); err == nil {
				t.Error("sandbox stayed tracked after a start failure with proof")
			}
		})
	}
}

// A start failure whose supervisor ended without proof keeps the sandbox.
func TestCreateStartFailureWithoutProofKeepsSandbox(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: abandonTestRuntime sets TMPDIR.
	rt, spec := abandonTestRuntime(t, func(context.Context, *exec.Cmd, *slog.Logger) (helperProcess, helperEnd, error) {
		return helperProcess{}, settledEnd(helperExitUnconfirmed), errors.New("start failed")
	})
	if _, err := rt.Create(context.Background(), spec); err == nil || !strings.Contains(err.Error(), "start failed") {
		t.Fatalf("Create error = %v; want the start error", err)
	}
	v, err := rt.lookup(spec.SandboxID)
	if err != nil {
		t.Fatalf("sandbox is not tracked: %v", err)
	}
	if !dirExists(spec.Dir) || closed(v.Exited()) {
		t.Error("an unproven start failure removed files or closed the exit notifier")
	}
	if err := rt.Delete(context.Background(), spec.SandboxID); !errors.Is(err, errHelperExitUnconfirmed) {
		t.Errorf("Delete = %v; want the incomplete cleanup error", err)
	}
}

// A tracked sandbox whose supervisor was reaped alone: Exited stays open, the
// removal stays pending and Delete reports incomplete cleanup. A verified exit
// then closes the notifier and removes the files.
func TestDeleteOfTrackedSandboxWithUnconfirmedHelperExit(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: abandonTestRuntime sets TMPDIR.
	rt, spec := abandonTestRuntime(t, nil)
	if err := os.MkdirAll(filepath.Join(spec.Dir, rootDir), 0o700); err != nil {
		t.Fatal(err)
	}
	v := &vm{id: spec.SandboxID, dir: spec.Dir, exited: make(chan struct{}), completed: make(chan struct{}), helper: helperProcess{pid: os.Getpid()}}
	rt.vms[v.id] = v
	var verdict atomic.Int32
	var checks atomic.Int32
	v.settle(helperExitUnconfirmed, func(context.Context) helperExit {
		checks.Add(1)
		return helperExit(verdict.Load())
	})
	if closed(v.Exited()) {
		t.Fatal("the exit notifier closed for a supervisor reaped alone")
	}
	if names, _ := rt.Running(context.Background()); len(names) != 1 {
		t.Errorf("Running = %v; want the sandbox to stay listed", names)
	}
	// Neither the signal path nor the process-tree path may touch the helper
	// PID: it may belong to another process now (here: this test process).
	if err := v.signalHelper(sigStop); !errors.Is(err, errHelperExitUnconfirmed) {
		t.Errorf("signalHelper = %v; want no signal", err)
	}
	if _, err := rt.execGroups(context.Background(), v); !errors.Is(err, errHelperExitUnconfirmed) {
		t.Errorf("execGroups = %v; want no process tree walk", err)
	}
	if err := rt.Delete(context.Background(), spec.SandboxID); !errors.Is(err, errHelperExitUnconfirmed) {
		t.Fatalf("Delete = %v; want the incomplete cleanup error", err)
	}
	if checks.Load() != 1 || !dirExists(spec.Dir) || closed(v.Exited()) {
		t.Fatalf("after an incomplete Delete: checks = %d, dir exists = %v, notifier closed = %v", checks.Load(), dirExists(spec.Dir), closed(v.Exited()))
	}
	if _, err := rt.lookup(spec.SandboxID); err != nil {
		t.Fatalf("an incomplete Delete dropped the tracking: %v", err)
	}
	verdict.Store(int32(helperExitVerified))
	if err := rt.Delete(context.Background(), spec.SandboxID); err != nil {
		t.Fatalf("Delete after the verified exit: %v", err)
	}
	if !closed(v.Exited()) || dirExists(spec.Dir) {
		t.Errorf("after the verified exit: notifier closed = %v, dir exists = %v", closed(v.Exited()), dirExists(spec.Dir))
	}
	if _, err := rt.lookup(spec.SandboxID); err == nil {
		t.Error("sandbox stayed tracked after the verified exit")
	}
}

// A verified exit that arrives for a tracked sandbox is the normal path: the
// notifier closes without any further check.
func TestSettleVerifiedExitClosesNotifier(t *testing.T) {
	t.Parallel()
	v := &vm{id: "x", exited: make(chan struct{}), completed: make(chan struct{})}
	v.settle(helperExitVerified, nil)
	if !closed(v.Exited()) || !closed(v.completion()) {
		t.Errorf("notifier closed = %v, completion closed = %v; want both", closed(v.Exited()), closed(v.completion()))
	}
	if v.exitUnconfirmed() {
		t.Error("a verified exit is reported as unconfirmed")
	}
}

// startHelper integration: a supervisor that SIGKILL ends skips its cleanup.
// The runtime must then verify the helper by its recorded identity, killing it
// when it survived (macOS has no parent-death signal), before it reports the
// exit as verified.
func TestStartHelperVerifiesHelperExitAfterSupervisorKill(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("sleep", "60")
	// An *os.File makes os/exec hand the descriptor over directly. An io.Discard
	// writer would make it copy the output through pipes that the surviving
	// helper holds open on macOS, so the reap would depend on WaitDelay.
	cmd.Stdout, cmd.Stderr = devNull(t), devNull(t)
	helper, end, err := startHelper(context.Background(), cmd, slog.New(slog.NewTextHandler(t.Output(), nil)))
	if err != nil {
		t.Fatalf("startHelper: %v", err)
	}
	id, err := probeProcess(context.Background(), helper.pid)
	if err != nil || !id.exists || id.start == "" {
		t.Fatalf("probe helper %d = %+v, %v", helper.pid, id, err)
	}
	// The supervisor reports the identity, so that the exit can be verified
	// without it.
	if helper.identity != (identifiedProcess{pid: helper.pid, start: id.start}) {
		t.Errorf("reported identity = %+v; want PID %d with start time %q", helper.identity, helper.pid, id.start)
	}
	t.Cleanup(func() {
		// Never leave the helper behind, but only kill the recorded identity.
		if now, err := probeProcess(context.Background(), helper.pid); err == nil && now.exists && now.start == id.start {
			_ = syscall.Kill(-helper.pid, syscall.SIGKILL)
		}
	})
	ppid := func() int {
		out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(helper.pid)).Output()
		if err != nil {
			t.Fatalf("find the supervisor of helper %d: %v", helper.pid, err)
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}()
	if err := syscall.Kill(ppid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill the supervisor %d: %v", ppid, err)
	}
	select {
	case verdict := <-end.done:
		if verdict != helperExitVerified {
			t.Fatalf("verdict after the supervisor kill = %v; want verified after the identity check", verdict)
		}
	case <-time.After(supervisorCleanupBudget + 10*time.Second):
		t.Fatal("no verdict after the supervisor was killed")
	}
	now, err := probeProcess(context.Background(), helper.pid)
	if err != nil {
		t.Fatal(err)
	}
	if now.exists && !now.dead && now.start == id.start {
		t.Errorf("helper %d (%s) still runs after its exit was reported as verified", helper.pid, id.start)
	}
}

// A supervisor that cleans up and exits by itself proves the helper exit.
func TestStartHelperVerifiesHelperExitAfterSupervisorCleanup(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("sleep", "60")
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	helper, end, err := startHelper(context.Background(), cmd, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("startHelper: %v", err)
	}
	if err := helper.signal(sigKill); err != nil {
		t.Fatalf("signal the helper: %v", err)
	}
	select {
	case verdict := <-end.done:
		if verdict != helperExitVerified {
			t.Fatalf("verdict after a helper kill = %v; want verified", verdict)
		}
	case <-time.After(supervisorReapGrace + 10*time.Second):
		t.Fatal("no verdict after the helper was killed")
	}
}
