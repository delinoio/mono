// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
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
	var reply supervisorReply
	if err := json.NewDecoder(replyRead).Decode(&reply); err != nil || reply.PID <= 0 {
		t.Fatalf("supervisor startup reply = %+v, err = %v; want a helper PID", reply, err)
	}
	s.helperPID = reply.PID
	return s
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

func (s *supervisedHelper) requireHelperGone(t *testing.T) {
	t.Helper()
	// The supervisor reaped the helper, so its PID no longer exists.
	if err := syscall.Kill(s.helperPID, 0); !errors.Is(err, syscall.ESRCH) {
		_ = syscall.Kill(s.helperPID, syscall.SIGKILL)
		t.Fatalf("helper %d survived the supervisor cleanup: kill(0) = %v", s.helperPID, err)
	}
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
			s.requireHelperGone(t)
		})
	}
}

// TestSuperviseGuestKillsWorkerGroupWithUnreadableMember checks that an
// unreadable member of a discovered worker group does not keep the cleanup
// from killing that group. The stop of the unreadable member cannot be
// confirmed, which is an error for a pause, but the supervisor must still
// signal the discovered group before it kills the helper, or the workers stay
// orphaned with no retry.
func TestSuperviseGuestKillsWorkerGroupWithUnreadableMember(t *testing.T) {
	t.Parallel()
	startWorker := func(pgid int) (*exec.Cmd, chan struct{}) {
		cmd := exec.Command("sleep", "60")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: pgid}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		exited := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(exited)
		}()
		return cmd, exited
	}
	readable, readableExited := startWorker(0)
	workerGroup := readable.Process.Pid
	// The second worker shares the group, and its listing entry is unreadable.
	unreadable, unreadableExited := startWorker(workerGroup)

	const budget = 2 * time.Second
	var helperPID atomic.Int32
	list := func(context.Context) ([]process, error) {
		return []process{
			{pid: readable.Process.Pid, ppid: int(helperPID.Load()), pgid: workerGroup},
			{pid: unreadable.Process.Pid, ppid: -1, pgid: -1, unreadable: true},
		}, nil
	}
	// The listing reports the workers below the helper, so the test enumerates
	// the groups itself to check the inventory that the cleanup uses.
	s := startSupervisedHelper(t, guestCleanup{
		budget:         budget,
		observeStopped: func(context.Context, int) (bool, error) { return true, nil },
		list:           list,
	})
	helperPID.Store(int32(s.helperPID))
	groups, err := descendantGroups(t.Context(), s.helperPID, list)
	if err == nil || !slices.Equal(groups, []int{workerGroup}) {
		t.Fatalf("descendantGroups = %v, %v; want [%d] with an error for the unreadable member", groups, err, workerGroup)
	}

	s.closeAndWait(t, budget+supervisorReapMargin)
	s.requireHelperGone(t)
	for name, exited := range map[string]chan struct{}{"readable": readableExited, "unreadable": unreadableExited} {
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			t.Errorf("the %s worker of the discovered group survived the supervisor cleanup", name)
		}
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
	s.requireHelperGone(t)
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
	s.requireHelperGone(t)
}
