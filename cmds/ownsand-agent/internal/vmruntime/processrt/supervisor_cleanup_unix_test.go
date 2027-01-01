// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/procgroup"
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
	// waitState is the supervisor's Wait result for the original helper
	// child. The supervisor writes it before done closes.
	waitState *os.ProcessState
}

func startSupervisedHelper(t *testing.T, cleanup guestCleanup) *supervisedHelper {
	t.Helper()
	return startSupervisedCommand(t, []string{"sleep", "60"}, cleanup)
}

// startSupervisedCommand is startSupervisedHelper with the helper args.
func startSupervisedCommand(t *testing.T, args []string, cleanup guestCleanup) *supervisedHelper {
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
		state, err := superviseGuest(args, controlRead, replyWrite, cleanup)
		s.waitState = state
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
	pid, err := decodeSupervisorStartupReply(replyRead, s.done, s.startupErr)
	if err != nil {
		t.Fatal(err)
	}
	s.helperPID = pid
	return s
}

// startupErr returns the error that superviseGuest returned, if any. Read it
// only after done is closed.
func (s *supervisedHelper) startupErr() error {
	if stored := s.err.Load(); stored != nil {
		return stored.(error)
	}
	return nil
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

// helperWaitError checks the supervisor's Wait result for the original helper
// child. The supervisor kills the helper with SIGKILL during cleanup, so the
// result must report that signal. After the Wait the helper PID no longer
// identifies the child, so the fixture never probes or signals it again.
func (s *supervisedHelper) helperWaitError() error {
	if s.waitState == nil {
		return errors.New("the supervisor returned no helper wait result")
	}
	status, ok := s.waitState.Sys().(syscall.WaitStatus)
	if !ok {
		return fmt.Errorf("helper wait result has status %T; want syscall.WaitStatus", s.waitState.Sys())
	}
	if !status.Signaled() || status.Signal() != syscall.SIGKILL {
		return fmt.Errorf("helper wait result = %v; want signal %v", s.waitState, syscall.SIGKILL)
	}
	return nil
}

// requireHelperKilled asserts the supervisor's Wait result for the original
// helper child. It performs no process action based on the numeric PID.
func (s *supervisedHelper) requireHelperKilled(t *testing.T) {
	t.Helper()
	if err := s.helperWaitError(); err != nil {
		t.Fatalf("helper %d: %v", s.helperPID, err)
	}
}

// TestHelperWaitErrorRejectsUnexpectedWaitResults checks the fixture assertion
// with synthetic wait data: a missing result and processes that exited or
// ended by another signal must fail, while the supervisor's SIGKILL passes.
func TestHelperWaitErrorRejectsUnexpectedWaitResults(t *testing.T) {
	t.Parallel()
	signalState := func(sig syscall.Signal) *os.ProcessState {
		cmd := exec.Command("sleep", "60")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		})
		if err := cmd.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
		if cmd.ProcessState == nil {
			t.Fatal("helper process has no wait state")
		}
		return cmd.ProcessState
	}
	exited := exec.Command("true")
	if err := exited.Run(); err != nil {
		t.Fatal(err)
	}
	if exited.ProcessState == nil {
		t.Fatal("exited process has no wait state")
	}
	for _, tc := range []struct {
		name    string
		state   *os.ProcessState
		wantErr bool
	}{
		{"missing wait result", nil, true},
		{"helper exited normally", exited.ProcessState, true},
		{"helper ended by another signal", signalState(syscall.SIGTERM), true},
		{"helper killed by supervisor", signalState(syscall.SIGKILL), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := &supervisedHelper{waitState: tc.state}
			err := s.helperWaitError()
			if (err != nil) != tc.wantErr {
				t.Fatalf("helperWaitError() = %v; want error = %v", err, tc.wantErr)
			}
		})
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
			s.requireHelperKilled(t)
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
	s.requireHelperKilled(t)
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
	if longest := supervisorCleanupBudget + supervisorSessionKillReserve; supervisorReapGrace <= longest {
		t.Fatalf("supervisorReapGrace = %v; want more than the cleanup budget with the session kill reserve = %v", supervisorReapGrace, longest)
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

// workerHelperArg re-executes the test binary as a controlled guest helper
// that owns synthetic workers; see runWorkerHelper.
const workerHelperArg = "--processrt-test-worker-helper"

func init() {
	if len(os.Args) == 4 && os.Args[1] == workerHelperArg {
		if err := runWorkerHelper(os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, "worker helper fixture:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}

// fixtureWorkers are the PIDs of the processes that the controlled helper
// started. Each one runs `sleep <duration>` with the fixture's duration.
type fixtureWorkers struct {
	// Exec leads its own process group, like an exec worker of the guest.
	Exec int
	// Member stays in the helper's process group.
	Member int
	// Reparented lost its parent, so it is not below the helper in the
	// process tree, but it did not leave the helper's session.
	Reparented int
	// Detached lost its parent and is in another session than the helper.
	Detached int
}

// runWorkerHelper starts the synthetic workers, publishes their PIDs in
// pidFile and waits to be killed.
func runWorkerHelper(duration, pidFile string) error {
	start := func(attr *syscall.SysProcAttr) (int, error) {
		cmd := exec.Command("sleep", duration)
		cmd.SysProcAttr = attr
		if err := cmd.Start(); err != nil {
			return 0, err
		}
		return cmd.Process.Pid, nil
	}
	var w fixtureWorkers
	var err error
	if w.Exec, err = start(&syscall.SysProcAttr{Setpgid: true}); err != nil {
		return err
	}
	if w.Member, err = start(nil); err != nil {
		return err
	}
	// orphan starts a sleeper through a shell that exits at once, so that the
	// sleeper is no longer below the helper.
	orphan := func(attr *syscall.SysProcAttr) (int, error) {
		shell := exec.Command("sh", "-c", `sleep "$0" >/dev/null 2>&1 & echo $!`, duration)
		shell.SysProcAttr = attr
		out, err := shell.Output()
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(strings.TrimSpace(string(out)))
	}
	if w.Reparented, err = orphan(&syscall.SysProcAttr{Setpgid: true}); err != nil {
		return err
	}
	if w.Detached, err = orphan(&syscall.SysProcAttr{Setsid: true}); err != nil {
		return err
	}
	data, err := json.Marshal(w)
	if err != nil {
		return err
	}
	if err := os.WriteFile(pidFile+".tmp", data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(pidFile+".tmp", pidFile); err != nil {
		return err
	}
	// Bounds the life of a helper that no test cleans up.
	time.Sleep(time.Minute)
	return nil
}

func startWorkerHelper(t *testing.T, cleanup guestCleanup) (*supervisedHelper, fixtureWorkers, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// A unique duration marks the processes of this fixture, so that the
	// cleanup below never kills an unrelated process with a reused PID.
	duration := strconv.Itoa(200000 + int(time.Now().UnixNano()%700000))
	pidFile := filepath.Join(t.TempDir(), "workers")
	var workers fixtureWorkers
	t.Cleanup(func() {
		for _, pid := range []int{workers.Exec, workers.Member, workers.Reparented, workers.Detached} {
			out, err := runPS(context.Background(), "-o", "command=", "-p", strconv.Itoa(pid))
			if pid > 1 && err == nil && strings.Contains(string(out), "sleep "+duration) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	s := startSupervisedCommand(t, []string{self, workerHelperArg, duration, pidFile}, cleanup)
	deadline := time.Now().Add(30 * time.Second)
	for {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			if err := json.Unmarshal(data, &workers); err != nil {
				t.Fatal(err)
			}
			return s, workers, duration
		}
		if !errors.Is(err, os.ErrNotExist) || time.Now().After(deadline) {
			t.Fatalf("worker helper did not publish its workers: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// fixtureRunning reports whether pid runs `sleep <duration>`. A zombie that
// waits for its reaper does not run.
func fixtureRunning(t *testing.T, pid int, duration string) bool {
	t.Helper()
	out, err := runPS(context.Background(), "-o", "stat=,command=", "-p", strconv.Itoa(pid))
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false
	}
	if err != nil {
		t.Fatalf("ps of PID %d: %v", pid, err)
	}
	line := strings.TrimSpace(string(out))
	return !strings.HasPrefix(line, "Z") && strings.Contains(line, "sleep "+duration)
}

func requireFixtureStopped(t *testing.T, name string, pid int, duration string) {
	t.Helper()
	// The signal is only queued when the supervisor returns.
	deadline := time.Now().Add(10 * time.Second)
	for fixtureRunning(t, pid, duration) {
		if time.Now().After(deadline) {
			t.Fatalf("%s worker PID %d still runs after the supervisor exited", name, pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestSuperviseGuestKillsWorkersWhenHelperEnds checks that no ordinary worker
// or helper-group member outlives the helper, whether the helper exits on its
// own or the control pipe closes, and that processes that are not proven to
// belong to the helper survive.
func TestSuperviseGuestKillsWorkersWhenHelperEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		end  func(*testing.T, *supervisedHelper)
	}{
		{"unexpected helper exit", func(t *testing.T, s *supervisedHelper) {
			if err := syscall.Kill(s.helperPID, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
		}},
		{"paused helper killed", func(t *testing.T, s *supervisedHelper) {
			for _, sig := range []syscall.Signal{syscall.SIGSTOP, syscall.SIGKILL} {
				if err := syscall.Kill(s.helperPID, sig); err != nil {
					t.Fatal(err)
				}
			}
		}},
		{"control pipe closed", func(_ *testing.T, s *supervisedHelper) { s.closeControl() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, workers, duration := startWorkerHelper(t, defaultGuestCleanup())
			bystander := exec.Command("sleep", duration)
			procgroup.Set(bystander)
			if err := bystander.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = bystander.Process.Kill()
				_ = bystander.Wait()
			})

			tc.end(t, s)
			select {
			case <-s.done:
			case <-time.After(supervisorCleanupBudget + supervisorReapMargin):
				t.Fatal("the supervisor did not exit within its cleanup budget")
			}
			s.requireHelperKilled(t)
			requireFixtureStopped(t, "exec", workers.Exec, duration)
			requireFixtureStopped(t, "helper-group", workers.Member, duration)
			requireFixtureStopped(t, "reparented", workers.Reparented, duration)
			// The documented limitation of the process runtime.
			if !fixtureRunning(t, workers.Detached, duration) {
				t.Errorf("detached worker PID %d was killed", workers.Detached)
			}
			if !fixtureRunning(t, bystander.Process.Pid, duration) {
				t.Errorf("unrelated PID %d was killed", bystander.Process.Pid)
			}
		})
	}
}

// TestSuperviseGuestBoundsCleanupAfterHelperExit checks that a slow process
// listing after an unexpected helper exit ends with the cleanup budget, and
// that the helper's group is killed without a listing.
func TestSuperviseGuestBoundsCleanupAfterHelperExit(t *testing.T) {
	t.Parallel()
	const budget = 400 * time.Millisecond
	clean := defaultGuestCleanup()
	clean.budget = budget
	clean.list = func(ctx context.Context) ([]process, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	s, workers, duration := startWorkerHelper(t, clean)
	if err := syscall.Kill(s.helperPID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.done:
	case <-time.After(budget + supervisorReapMargin):
		t.Fatal("the supervisor did not exit within its cleanup budget")
	}
	s.requireHelperKilled(t)
	requireFixtureStopped(t, "helper-group", workers.Member, duration)
}

// TestSuperviseGuestKillsSessionWhenBudgetEnds checks that a cleanup step that
// uses the whole budget does not keep the supervisor from listing the helper's
// session. A worker in a process group of its own survives the kill of the
// helper's group, so only that listing reaches it. The test is not parallel,
// because it replaces the default logger to read the supervisor's error log.
func TestSuperviseGuestKillsSessionWhenBudgetEnds(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	const budget = 400 * time.Millisecond
	withBudget := func(observe func(context.Context, int) (bool, error)) guestCleanup {
		clean := defaultGuestCleanup()
		clean.budget = budget
		clean.observeStopped = observe
		return clean
	}
	var listings atomic.Int32
	slowListing := withBudget(func(context.Context, int) (bool, error) { return true, nil })
	// Only the worker listing is slow; the session kill lists normally.
	slowListing.list = func(ctx context.Context) ([]process, error) {
		if listings.Add(1) == 1 {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return listProcesses(ctx)
	}
	for _, tc := range []struct {
		name  string
		clean guestCleanup
		// wantError is the failed step that the error log names, or "" for a
		// cleanup that logs no error.
		wantError string
	}{
		{"stop confirmation reports an error", withBudget(func(context.Context, int) (bool, error) {
			return false, errors.New("ps failed")
		}), "confirm guest helper stopped"},
		{"stop confirmation is slow", withBudget(func(ctx context.Context, _ int) (bool, error) {
			<-ctx.Done()
			return false, ctx.Err()
		}), "confirm guest helper stopped"},
		{"worker listing is slow", slowListing, "list guest exec process groups"},
		// The control keeps the production budget, so that load cannot end it.
		{"stop confirmation succeeds", defaultGuestCleanup(), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger, writer, flags := slog.Default(), log.Writer(), log.Flags()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			// SetDefault also redirects the log package, which the restore of
			// the previous logger does not undo.
			t.Cleanup(func() {
				slog.SetDefault(logger)
				log.SetOutput(writer)
				log.SetFlags(flags)
			})
			s, workers, duration := startWorkerHelper(t, tc.clean)

			s.closeAndWait(t, supervisorReapGrace)

			s.requireHelperKilled(t)
			requireFixtureStopped(t, "exec", workers.Exec, duration)
			requireFixtureStopped(t, "helper-group", workers.Member, duration)
			requireFixtureStopped(t, "reparented", workers.Reparented, duration)
			got := logs.String()
			if tc.wantError == "" {
				if strings.Contains(got, "level=ERROR") {
					t.Errorf("supervisor log = %q; want no error", got)
				}
				return
			}
			for _, want := range []string{"level=ERROR", "helper_exited=false", tc.wantError} {
				if !strings.Contains(got, want) {
					t.Errorf("supervisor log = %q; want it to contain %q", got, want)
				}
			}
			if strings.Contains(got, "kill guest session") {
				t.Errorf("supervisor log = %q; want a session kill without an error", got)
			}
		})
	}
}
