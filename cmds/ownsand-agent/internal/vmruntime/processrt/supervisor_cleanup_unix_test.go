// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// supervisedHelper runs superviseGuest in this process around a real
// `sleep 60` helper. closeControl makes the supervisor see EOF on its control
// pipe, like an abandoned start.
type supervisedHelper struct {
	helperPID    int
	closeControl func()
	// done receives the result of superviseGuest and closes after it returns.
	done    chan struct{}
	elapsed atomic.Int64
	err     atomic.Value
	// wait is the result of the supervisor's cmd.Wait of the helper. The
	// supervisor writes it before superviseGuest returns, so a read after
	// done is closed is ordered after the write.
	wait helperWaitResult
}

// helperWaitResult is what the supervisor's cmd.Wait reported for the helper.
// reaped is false when the supervisor never reported a wait.
type helperWaitResult struct {
	reaped bool
	state  *os.ProcessState
	err    error
}

// checkKilled reports why the wait result does not show a helper that the
// supervisor ended with SIGKILL. A missing wait result or any other status is
// an error, so that a cleanup that skipped the kill (or ended the helper in
// another way) cannot pass.
func (r helperWaitResult) checkKilled() error {
	if !r.reaped {
		return errors.New("the supervisor reported no wait result for the helper")
	}
	if r.state == nil {
		return fmt.Errorf("the helper wait result has no process state (wait error: %v)", r.err)
	}
	status, ok := r.state.Sys().(syscall.WaitStatus)
	if !ok {
		return fmt.Errorf("the helper process state has no wait status: %T", r.state.Sys())
	}
	if !status.Signaled() || status.Signal() != syscall.SIGKILL {
		return fmt.Errorf("helper ended with %q; want it killed by SIGKILL", r.state)
	}
	return nil
}

func startSupervisedHelper(t *testing.T, cleanup guestCleanup) *supervisedHelper {
	t.Helper()
	controlRead, controlWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	replyRead, replyWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	s := &supervisedHelper{done: make(chan struct{})}
	cleanup.reaped = func(state *os.ProcessState, waitErr error) {
		s.wait = helperWaitResult{reaped: true, state: state, err: waitErr}
	}
	var closed atomic.Bool
	s.closeControl = func() {
		if closed.CompareAndSwap(false, true) {
			controlWrite.Close()
		}
	}
	go func() {
		defer close(s.done)
		start := time.Now()
		err := superviseGuest([]string{"sleep", "60"}, controlRead, replyWrite, cleanup)
		s.elapsed.Store(int64(time.Since(start)))
		if err != nil {
			s.err.Store(err)
		}
		controlRead.Close()
		replyWrite.Close()
	}()
	t.Cleanup(func() {
		s.closeControl()
		<-s.done
		replyRead.Close()
	})
	reply, err := readFixtureStartupReply(replyRead, s.done, &s.err, fixtureStartupErrorWait)
	if err != nil {
		t.Fatal(err)
	}
	s.helperPID = reply.PID
	return s
}

// fixtureStartupErrorWait bounds how long the fixture waits for the
// supervisor to return after the reply pipe ended without a reply, so that
// the supervisor's own error can be reported. The supervisor returns right
// after it fails to start the helper, so the wait is short in practice; it
// only caps a supervisor that is stuck.
const fixtureStartupErrorWait = 5 * time.Second

// readFixtureStartupReply decodes the supervisor's first reply from replyRead
// and returns it when it carries a helper PID. When the pipe ends without any
// reply (io.EOF), the supervisor failed before it replied (for example the
// helper or the watcher did not start), and the decode error alone only says
// "EOF". In that case it waits up to wait for done, the supervisor's return,
// and reports the error that supervisorErr holds. Any other decode error, and
// a reply without a positive PID, are reported at once without waiting:
// the writer may still be alive and the supervisor has no error to report.
func readFixtureStartupReply(replyRead io.Reader, done <-chan struct{}, supervisorErr *atomic.Value, wait time.Duration) (supervisorReply, error) {
	var reply supervisorReply
	err := json.NewDecoder(replyRead).Decode(&reply)
	if err == nil && reply.PID > 0 {
		return reply, nil
	}
	if errors.Is(err, io.EOF) {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
		if supErr, ok := supervisorErr.Load().(error); ok && supErr != nil {
			return reply, fmt.Errorf("supervisor failed before it replied (reply pipe: %v): %w", err, supErr)
		}
	}
	return reply, fmt.Errorf("supervisor startup reply = %+v, err = %v; want a helper PID", reply, err)
}

// closeAndWait closes the control pipe and returns how long the supervisor
// took to return, or fails when it stays blocked past limit.
func (s *supervisedHelper) closeAndWait(t *testing.T, limit time.Duration) time.Duration {
	t.Helper()
	// The helper must run until the supervisor cleans up, so that its death
	// below is the supervisor's doing.
	if err := syscall.Kill(s.helperPID, 0); err != nil {
		t.Fatalf("helper %d is not running before the cleanup: %v", s.helperPID, err)
	}
	start := time.Now()
	s.closeControl()
	select {
	case <-s.done:
	case <-time.After(limit):
		t.Fatalf("the supervisor did not exit within %v of the control pipe closing", limit)
	}
	return time.Since(start)
}

// requireHelperKilled asserts, from the original wait result of the
// supervisor, that the supervisor reaped the helper after SIGKILL. It does not
// probe or signal the helper's PID: once the supervisor has reaped the helper,
// the PID may belong to another process.
func (s *supervisedHelper) requireHelperKilled(t *testing.T) {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(fixtureStartupErrorWait):
		t.Fatalf("the supervisor did not return, so helper %d has no wait result", s.helperPID)
	}
	if err := s.wait.checkKilled(); err != nil {
		t.Fatalf("helper %d: %v", s.helperPID, err)
	}
}

// TestHelperWaitResultCheckKilled covers the wait results that must fail the
// cleanup assertion. The states come from short-lived real processes.
func TestHelperWaitResultCheckKilled(t *testing.T) {
	t.Parallel()
	run := func(t *testing.T, script string) helperWaitResult {
		t.Helper()
		cmd := exec.Command("sh", "-c", script)
		err := cmd.Run()
		return helperWaitResult{reaped: true, state: cmd.ProcessState, err: err}
	}
	t.Run("SIGKILL passes", func(t *testing.T) {
		t.Parallel()
		if err := run(t, "kill -KILL $$").checkKilled(); err != nil {
			t.Fatalf("checkKilled() = %v; want nil", err)
		}
	})
	t.Run("missing wait result fails", func(t *testing.T) {
		t.Parallel()
		if err := (helperWaitResult{}).checkKilled(); err == nil {
			t.Fatal("checkKilled() = nil; want an error for a missing wait result")
		}
	})
	t.Run("missing process state fails", func(t *testing.T) {
		t.Parallel()
		if err := (helperWaitResult{reaped: true, err: errors.New("wait failed")}).checkKilled(); err == nil {
			t.Fatal("checkKilled() = nil; want an error for a missing process state")
		}
	})
	t.Run("other signal fails", func(t *testing.T) {
		t.Parallel()
		if err := run(t, "kill -TERM $$").checkKilled(); err == nil {
			t.Fatal("checkKilled() = nil; want an error for SIGTERM")
		}
	})
	t.Run("zero exit fails", func(t *testing.T) {
		t.Parallel()
		if err := run(t, "exit 0").checkKilled(); err == nil {
			t.Fatal("checkKilled() = nil; want an error for a clean exit")
		}
	})
	t.Run("non-zero exit fails", func(t *testing.T) {
		t.Parallel()
		if err := run(t, "exit 7").checkKilled(); err == nil {
			t.Fatal("checkKilled() = nil; want an error for exit status 7")
		}
	})
}

// TestSuperviseGuestKillsHelperWhenCleanupStepFails covers an abandoned start:
// whatever happens to the worker cleanup (a stop confirmation or the process
// listing that is slow or fails), the supervisor must reach the kill of the
// helper's group, and must do so within its cleanup budget.
func TestSuperviseGuestKillsHelperWhenCleanupStepFails(t *testing.T) {
	t.Parallel()
	const budget = 400 * time.Millisecond
	blockUntilDone := func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}
	stopped := func(context.Context, int) (bool, error) { return true, nil }
	cases := []struct {
		name  string
		clean guestCleanup
		// minElapsed is the least time that the cleanup takes: a step that
		// never succeeds must use the whole budget.
		minElapsed time.Duration
	}{
		{
			name: "stop confirmation reports an error",
			clean: guestCleanup{budget: budget, list: func(context.Context) ([]process, error) { return nil, nil },
				observeStopped: func(context.Context, int) (bool, error) { return false, errors.New("ps failed") }},
			minElapsed: budget,
		},
		{
			name: "stop confirmation is slow",
			clean: guestCleanup{budget: budget, list: func(context.Context) ([]process, error) { return nil, nil },
				observeStopped: func(ctx context.Context, _ int) (bool, error) { return false, blockUntilDone(ctx) }},
			minElapsed: budget,
		},
		{
			name: "process listing reports an error",
			clean: guestCleanup{budget: budget, observeStopped: stopped,
				list: func(context.Context) ([]process, error) { return nil, errors.New("list failed") }},
		},
		{
			name: "process listing is slow",
			clean: guestCleanup{budget: budget, observeStopped: stopped,
				list: func(ctx context.Context) ([]process, error) { return nil, blockUntilDone(ctx) }},
			minElapsed: budget,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := startSupervisedHelper(t, tc.clean)
			elapsed := s.closeAndWait(t, budget+supervisorReapMargin)
			if elapsed < tc.minElapsed-50*time.Millisecond {
				t.Fatalf("cleanup ended after %v; want at least the %v budget for a step that never succeeds", elapsed, tc.minElapsed)
			}
			s.requireHelperKilled(t)
		})
	}
}

// TestSuperviseGuestSharesOneBudgetAcrossCleanupSteps checks that a slow stop
// confirmation followed by a slow listing does not add up beyond the budget.
func TestSuperviseGuestSharesOneBudgetAcrossCleanupSteps(t *testing.T) {
	t.Parallel()
	const budget = 400 * time.Millisecond
	var calls atomic.Int32
	s := startSupervisedHelper(t, guestCleanup{
		budget: budget,
		// Succeeds after most of the budget has passed, so that the listing
		// is left with little time.
		observeStopped: func(context.Context, int) (bool, error) {
			calls.Add(1)
			time.Sleep(300 * time.Millisecond)
			return true, nil
		},
		list: func(ctx context.Context) ([]process, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	elapsed := s.closeAndWait(t, budget+supervisorReapMargin)
	if calls.Load() == 0 {
		t.Fatal("the stop confirmation never ran")
	}
	if limit := budget + 500*time.Millisecond; elapsed > limit {
		t.Fatalf("cleanup took %v; want at most the shared %v budget plus one probe", elapsed, budget)
	}
	s.requireHelperKilled(t)
}

// TestReapGraceCoversSupervisorCleanup checks that the agent's reaper does not
// kill a supervisor that is still inside its bounded cleanup. A kill there
// would skip the SIGKILL of the helper's group, which the supervisor sends
// last. The stop confirmation never succeeds, so the supervisor uses its whole
// production budget.
func TestReapGraceCoversSupervisorCleanup(t *testing.T) {
	t.Parallel()
	if supervisorReapGrace <= supervisorCleanupBudget {
		t.Fatalf("supervisorReapGrace = %v; want more than supervisorCleanupBudget = %v", supervisorReapGrace, supervisorCleanupBudget)
	}
	if supervisorReapGrace >= stopTimeout {
		t.Fatalf("supervisorReapGrace = %v; want less than stopTimeout = %v, the wait of Delete for the exit", supervisorReapGrace, stopTimeout)
	}
	clean := defaultGuestCleanup()
	clean.observeStopped = func(context.Context, int) (bool, error) { return false, errors.New("ps is slow") }
	s := startSupervisedHelper(t, clean)

	var killed atomic.Bool
	reapDone := make(chan struct{})
	go func() {
		defer close(reapDone)
		reapUnresponsiveSupervisor(s.closeControl, func() { killed.Store(true) }, s.done, supervisorReapGrace)
	}()
	// A real supervisor that stays stuck must still be killed within the
	// grace: the reaper waits for exited after it kills, so a kill that the
	// fixture ignores would block here. Release the fixture then.
	select {
	case <-reapDone:
	case <-time.After(supervisorReapGrace + 5*time.Second):
		t.Fatal("the reaper stayed blocked after the supervisor's cleanup budget ended")
	}
	if killed.Load() {
		t.Fatal("the reaper killed the supervisor during its bounded cleanup")
	}
	s.requireHelperKilled(t)
}
