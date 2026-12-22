// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package sandruntest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// execGroupSetup prints its marker before it publishes the PID file. Tests treat
// the PID file as the signal that setup is complete, so a test that interrupts
// the shell as soon as it reads the file cannot lose the marker.
const execGroupSetup = `sleep 30 & child=$!; printf ready; printf '%s %s\n' "$$" "$child" > "$PID_FILE"`

// holdExecDeadline replaces the request timer of the fake with a manual one.
// The returned function delivers the deadline, so a test chooses the moment
// at which the shell reached the state under test and the speed of the runner
// cannot move the deadline ahead of it. It fails the test when the request
// armed its timer more than once, and the returned function fails it when the
// request never armed one.
func holdExecDeadline(t *testing.T, s *Server, want time.Duration) (deliver func()) {
	t.Helper()
	return holdExecDeadlineWithin(t, s, want, 5*time.Second)
}

// holdExecDeadlineWithin is holdExecDeadline with an explicit limit on how
// long deliver waits for the request to arm its timer.
func holdExecDeadlineWithin(t testing.TB, s *Server, want, armWait time.Duration) (deliver func()) {
	t.Helper()
	// Only the first arm sends, so the hook never blocks exec startup.
	armed := make(chan func(), 1)
	var arms atomic.Int32
	s.guest.armExecTimeout = func(_ *exec.Cmd, timeout time.Duration, fire func()) func() bool {
		if timeout != want {
			t.Errorf("request timeout = %s, want %s", timeout, want)
		}
		if n := arms.Add(1); n == 1 {
			armed <- fire
		} else {
			t.Errorf("the exec request armed its timeout %d times, want once", n)
		}
		return func() bool { return true }
	}
	return func() {
		t.Helper()
		select {
		case fire := <-armed:
			fire()
		case <-time.After(armWait):
			t.Errorf("the exec request did not arm its timeout")
		}
	}
}

// errorRecorder collects the failures that a helper reports, so a test can
// assert on them without failing itself.
type errorRecorder struct {
	testing.TB
	mu     sync.Mutex
	errors []string
}

func (r *errorRecorder) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

func (r *errorRecorder) reported() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.errors)
}

func TestExecDeadlineHoldArmCounts(t *testing.T) {
	const timeout = 300 * time.Millisecond
	for _, tc := range []struct {
		name string
		arms int
		want []string
	}{
		{name: "one arm", arms: 1},
		{name: "extra arm before startup returns", arms: 2, want: []string{"the exec request armed its timeout 2 times, want once"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New()
			t.Cleanup(s.Close)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			client, ds := createExecTestSession(t, ctx, s, t.TempDir())
			recorder := &errorRecorder{TB: t}
			deliverDeadline := holdExecDeadlineWithin(recorder, s, timeout, 5*time.Second)
			hook := s.guest.armExecTimeout
			s.guest.armExecTimeout = func(cmd *exec.Cmd, timeout time.Duration, fire func()) (stop func() bool) {
				for range tc.arms {
					stop = hook(cmd, timeout, fire)
				}
				return stop
			}
			stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
				OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: streamTestExecID,
				Command: []string{"/bin/sh", "-c", "exec sleep 30"},
				Timeout: durationpb.New(timeout),
			}))
			if err != nil {
				t.Fatal(err)
			}
			deliverDeadline()
			events := receiveExecEvents(t, stream, err)
			if len(events) != 2 || !events[1].GetExited().GetTimedOut() {
				t.Errorf("events = %v, want started and a timed-out exit", events)
			}
			s.Close()
			if got := recorder.reported(); !slices.Equal(got, tc.want) {
				t.Errorf("reported errors = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("missing arm", func(t *testing.T) {
		s := New()
		t.Cleanup(s.Close)
		recorder := &errorRecorder{TB: t}
		holdExecDeadlineWithin(recorder, s, timeout, 10*time.Millisecond)()
		want := []string{"the exec request did not arm its timeout"}
		if got := recorder.reported(); !slices.Equal(got, want) {
			t.Errorf("reported errors = %q, want %q", got, want)
		}
	})
}

func TestExecDeadlineDuringOutputDrain(t *testing.T) {
	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	workspace := t.TempDir()
	client, ds := createExecTestSession(t, ctx, s, workspace)
	pids := newExecGroupPIDFile(t, workspace)
	const timeout = 300 * time.Millisecond
	deliverDeadline := holdExecDeadline(t, s, timeout)
	startedAt := time.Now()
	stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: streamTestExecID,
		Command: []string{"/bin/sh", "-c", execGroupSetup + "; exit 0"},
		Env:     map[string]string{"PID_FILE": pids.path},
		Timeout: durationpb.New(timeout),
	}))
	if err != nil {
		t.Fatal(err)
	}
	// The deadline arrives only after the foreground shell exited. The
	// descendant keeps the output pipes open, so the drain is still pending.
	leader, child := readExecGroupPIDs(t, pids.path)
	waitForExecTestProcessExit(t, leader)
	deliverDeadline()
	events := receiveExecEvents(t, stream, err)
	if elapsed := time.Since(startedAt); elapsed >= 3*time.Second {
		t.Errorf("exec finished in %s, want the pipe drain to remain bounded", elapsed)
	}
	final := checkExecGroupEvents(t, events)
	if !hasExplicitZeroExitCode(final) || final.GetExited().GetTimedOut() {
		t.Errorf("terminal event = %v, want exit code 0 without timeout", final)
	}

	if execTestProcessRunning(leader) || !execTestProcessRunning(child) {
		t.Errorf("expected exited leader %d and surviving descendant %d", leader, child)
	}

	attach, err := client.AttachDevSessionExec(ctx, listTestRequest(&sandrunv1.AttachDevSessionExecRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: streamTestExecID,
	}))
	attached := checkExecGroupEvents(t, receiveExecEvents(t, attach, err))
	if !proto.Equal(final, attached) {
		t.Errorf("attach reported %v, want %v", attached, final)
	}
	s.Close()
	if !execTestProcessRunning(child) {
		t.Errorf("Close signaled the descendant of a completed exec")
	}
}

func TestExecGroupCancellation(t *testing.T) {
	for _, stop := range []string{"deadline", "server close"} {
		t.Run(stop, func(t *testing.T) {
			s := New()
			t.Cleanup(s.Close)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			workspace := t.TempDir()
			client, ds := createExecTestSession(t, ctx, s, workspace)
			pids := newExecGroupPIDFile(t, workspace)
			req := &sandrunv1.ExecDevSessionRequest{
				OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: streamTestExecID,
				Command: []string{"/bin/sh", "-c", execGroupSetup + "; wait"},
				Env:     map[string]string{"PID_FILE": pids.path},
			}
			deadline := stop == "deadline"
			var deliverDeadline func()
			if deadline {
				const timeout = 300 * time.Millisecond
				req.Timeout = durationpb.New(timeout)
				deliverDeadline = holdExecDeadline(t, s, timeout)
			}
			stream, err := client.ExecDevSession(ctx, listTestRequest(req))
			var final *sandrunv1.DevSessionExecEvent
			if deadline {
				if err != nil {
					t.Fatal(err)
				}
				// The deadline arrives only after setup published the PID file.
				readExecGroupPIDs(t, pids.path)
				deliverDeadline()
				final = checkExecGroupEvents(t, receiveExecEvents(t, stream, err))
			} else {
				if err != nil {
					t.Fatal(err)
				}
				defer stream.Close()
				leader, child := readExecGroupPIDs(t, pids.path)
				if !execTestProcessRunning(leader) || !execTestProcessRunning(child) {
					t.Fatal("expected a running process group before Close")
				}
				s.Close()
				// Close also closes the HTTP server. Inspect the retained result.
				final = s.guest.execs[streamTestExecID].final
			}
			exited := final.GetExited()
			if exited.GetSignal() != int32(syscall.SIGKILL) || exited.GetTimedOut() != deadline {
				t.Errorf("terminal event = %v, want SIGKILL and timed_out=%t", final, deadline)
			}
			leader, child := readExecGroupPIDs(t, pids.path)
			waitForExecTestProcessExit(t, leader)
			waitForExecTestProcessExit(t, child)
			pids.childExited = true
		})
	}
}

func TestCloseDuringExecOutputDrain(t *testing.T) {
	testCloseDuringExecOutputDrain(t, false)
}

func TestCloseRacesExecOutputDrainCompletion(t *testing.T) {
	testCloseDuringExecOutputDrain(t, true)
}

func testCloseDuringExecOutputDrain(t *testing.T, raceCompletion bool) {
	t.Helper()
	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	workspace := t.TempDir()
	client, ds := createExecTestSession(t, ctx, s, workspace)
	pids := newExecGroupPIDFile(t, workspace)
	stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: streamTestExecID,
		Command: []string{"/bin/sh", "-c", "trap 'exit 17' USR1; " + execGroupSetup + "; wait"},
		Env:     map[string]string{"PID_FILE": pids.path},
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	leader, child := readExecGroupPIDs(t, pids.path)
	if !execTestProcessRunning(child) {
		t.Fatalf("descendant %d was not running before the direct child exited", child)
	}
	groupID, err := syscall.Getpgid(child)
	if err != nil {
		t.Fatal(err)
	}
	s.guest.mu.Lock()
	p := s.guest.execs[streamTestExecID]
	s.guest.mu.Unlock()
	// Start the one-second drain window only after the process checks and setup.
	if err := syscall.Kill(leader, syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	waitForExecTestProcessReaped(t, leader)
	if groupID == leader || syscall.Kill(groupID, 0) != nil {
		t.Errorf("process group %d has no fixture anchor after command %d exited", groupID, leader)
	}
	p.mu.Lock()
	final := p.final
	p.mu.Unlock()
	if final != nil {
		t.Fatal("exec finished before Close could interrupt output drain")
	}

	if raceCompletion {
		// Closing the descendant's pipe lets Wait finish independently of Close.
		// Either operation can win ownership of group cleanup.
		stopped := make(chan error, 1)
		go func() { stopped <- syscall.Kill(child, syscall.SIGTERM) }()
		s.Close()
		if err := <-stopped; err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Fatal(err)
		}
	} else {
		s.Close()
	}
	if execTestProcessRunning(child) {
		t.Fatalf("descendant %d was still running when Close returned", child)
	}
	pids.childExited = true
	if !errors.Is(syscall.Kill(groupID, 0), syscall.ESRCH) {
		t.Errorf("process group anchor %d was not reaped", groupID)
	}
	exited := p.final.GetExited()
	if exited.GetExitCode() != 17 || exited.GetTimedOut() || string(p.out[0].data) != "ready" {
		t.Errorf("stdout = %q, terminal event = %v, want ready and exit 17 without timeout", p.out[0].data, p.final)
	}
}

func TestExecDeadlineSkipsExitedGroupLeader(t *testing.T) {
	pids := newExecGroupPIDFile(t, t.TempDir())
	cmd := newExecCommand(t.Context(), []string{"/bin/sh", "-c", execGroupSetup + "; exit 0"}, map[string]string{"PID_FILE": pids.path})
	group := new(execGroup)
	t.Cleanup(group.release)
	if err := group.start(t.Context(), cmd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	leader, child := readExecGroupPIDs(t, pids.path)
	waitForExecTestProcessExit(t, leader)

	checkDeadline := func(phase string) {
		t.Helper()
		if err := group.cancel(true); !errors.Is(err, os.ErrProcessDone) {
			t.Errorf("deadline with %s leader returned %v, want os.ErrProcessDone", phase, err)
		}
		if !execTestProcessRunning(child) {
			t.Errorf("deadline with %s leader killed descendant %d", phase, child)
		}
	}
	checkDeadline("unreaped")
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	checkDeadline("reaped")
}

func checkExecGroupEvents(t *testing.T, events []*sandrunv1.DevSessionExecEvent) *sandrunv1.DevSessionExecEvent {
	t.Helper()
	requireStarted(t, events, 0)
	var stdout strings.Builder
	var exits int
	for _, event := range events {
		stdout.Write(event.GetStdout().GetData())
		if event.GetExited() != nil {
			exits++
		}
	}
	final := events[len(events)-1]
	if stdout.String() != "ready" || exits != 1 || final.GetExited() == nil {
		t.Fatalf("events = %v, want retained stdout and one final exit", events)
	}
	return final
}

type execGroupPIDFile struct {
	path        string
	childExited bool
}

func newExecGroupPIDFile(t *testing.T, dir string) *execGroupPIDFile {
	t.Helper()
	pids := &execGroupPIDFile{path: filepath.Join(dir, "pids")}
	t.Cleanup(func() { pids.killChild(syscall.Kill) })
	return pids
}

func (pids *execGroupPIDFile) killChild(signal func(int, syscall.Signal) error) {
	// After exit, the recorded PID may belong to another process.
	if pids.childExited {
		return
	}
	_, child, err := loadExecGroupPIDs(pids.path)
	if err == nil {
		_ = signal(child, syscall.SIGKILL)
	}
}

func TestExecGroupPIDFileCleanup(t *testing.T) {
	t.Run("exited child", func(t *testing.T) {
		pids, cmd := startExecGroupCleanupChild(t, "exit 0")
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		pids.childExited = true
		pids.killChild(func(pid int, sig syscall.Signal) error {
			t.Errorf("cleanup tried to send %v to PID %d after child exit", sig, pid)
			return nil
		})
	})

	t.Run("unfinished child", func(t *testing.T) {
		pids, cmd := startExecGroupCleanupChild(t, "exec sleep 30")
		var calls int
		pids.killChild(func(pid int, sig syscall.Signal) error {
			calls++
			if pid != cmd.Process.Pid || sig != syscall.SIGKILL {
				t.Fatalf("cleanup sent %v to PID %d, want SIGKILL to child PID %d", sig, pid, cmd.Process.Pid)
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			return nil
		})
		if calls != 1 {
			t.Fatalf("cleanup made %d signal calls, want 1", calls)
		}
		err := cmd.Wait()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("child wait returned %v, want a signal exit", err)
		}
		status, ok := exitErr.Sys().(syscall.WaitStatus)
		if !ok || status.Signal() != syscall.SIGKILL {
			t.Errorf("child status = %v, want SIGKILL", exitErr.ProcessState)
		}
	})
}

func startExecGroupCleanupChild(t *testing.T, command string) (*execGroupPIDFile, *exec.Cmd) {
	t.Helper()
	pids := &execGroupPIDFile{path: filepath.Join(t.TempDir(), "pids")}
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", command)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	data := fmt.Appendf(nil, "%d %d\n", os.Getpid(), cmd.Process.Pid)
	if err := os.WriteFile(pids.path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return pids, cmd
}

func readExecGroupPIDs(t *testing.T, path string) (int, int) {
	t.Helper()
	var leader, child int
	var err error
	for range 100 {
		leader, child, err = loadExecGroupPIDs(path)
		if err == nil {
			return leader, child
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("could not read process IDs: %v", err)
	return 0, 0
}

func loadExecGroupPIDs(path string) (int, int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	var leader, child int
	if _, err := fmt.Sscan(string(data), &leader, &child); err != nil {
		return 0, 0, err
	}
	if leader <= 0 || child <= 0 {
		return 0, 0, fmt.Errorf("invalid process IDs %d and %d", leader, child)
	}
	return leader, child, nil
}

func execTestProcessRunning(pid int) bool {
	out, err := exec.Command("/bin/ps", "-o", "state=", "-p", strconv.Itoa(pid)).Output()
	state := strings.TrimSpace(string(out))
	return err == nil && state != "" && !strings.HasPrefix(state, "Z")
}

func waitForExecTestProcessExit(t *testing.T, pid int) {
	t.Helper()
	for range 100 {
		if !execTestProcessRunning(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("process %d is still running", pid)
}

func waitForExecTestProcessReaped(t *testing.T, pid int) {
	t.Helper()
	for range 100 {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("process %d was not reaped", pid)
}

// drainingExec is an exec whose foreground shell exited with code 17 while a
// descendant still holds the output pipes, so the exec is draining its output.
type drainingExec struct {
	stream *connect.ServerStreamForClient[sandrunv1.ExecDevSessionResponse]
	proc   *proc
	leader int
	child  int
	// pids owns the teardown that kills the descendant. Set childExited once
	// the descendant is confirmed stopped.
	pids *execGroupPIDFile
}

func startDrainingExec(t *testing.T, ctx context.Context, s *Server, client sandrunv1connect.DevSessionServiceClient, ds *sandrunv1.DevSession, execID string) drainingExec {
	t.Helper()
	pids := newExecGroupPIDFile(t, t.TempDir())
	stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: execID,
		Command: []string{"/bin/sh", "-c", "trap 'exit 17' USR1; " + execGroupSetup + "; wait"},
		Env:     map[string]string{"PID_FILE": pids.path},
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	leader, child := readExecGroupPIDs(t, pids.path)
	s.guest.mu.Lock()
	p := s.guest.execs[execID]
	s.guest.mu.Unlock()
	// The signal ends the foreground shell. The drain window starts here. The
	// caller holds it open with execDrainDelay for as long as the test needs.
	if err := syscall.Kill(leader, syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	waitForExecTestProcessReaped(t, leader)
	p.mu.Lock()
	final := p.final
	p.mu.Unlock()
	if final != nil || !execTestProcessRunning(child) {
		t.Fatalf("exec %s is not draining: final = %v, descendant %d running = %t", execID, final, child, execTestProcessRunning(child))
	}
	return drainingExec{stream: stream, proc: p, leader: leader, child: child, pids: pids}
}

func TestDeleteDuringExecOutputDrain(t *testing.T) {
	for _, scope := range []string{"dev session", "organization"} {
		t.Run(scope, func(t *testing.T) {
			s := New()
			t.Cleanup(s.Close)
			// Hold both drains pending until the delete or the cleanup stops them,
			// so the fixture state does not depend on how long the setup takes.
			s.guest.execDrainDelay = time.Minute
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			client, target := createExecTestSession(t, ctx, s, t.TempDir())
			_, control := createExecTestSession(t, ctx, s, t.TempDir())
			victim := startDrainingExec(t, ctx, s, client, target, streamTestExecID)
			// Setting up the control takes longer than the ordinary one-second
			// drain, which would end the target's drain if it were not held.
			time.Sleep(execOutputDrainDelay + 200*time.Millisecond)
			survivor := startDrainingExec(t, ctx, s, client, control, "018f0000-0000-7000-8000-00000000000b")
			for _, d := range []drainingExec{victim, survivor} {
				d.proc.mu.Lock()
				final := d.proc.final
				d.proc.mu.Unlock()
				if final != nil || !execTestProcessRunning(d.child) {
					t.Fatalf("exec is not draining before the %s delete: final = %v, descendant %d running = %t", scope, final, d.child, execTestProcessRunning(d.child))
				}
			}

			var err error
			if scope == "dev session" {
				_, err = client.DeleteDevSession(ctx, listTestRequest(&sandrunv1.DeleteDevSessionRequest{
					OrganizationId: target.GetOrganizationId(), DevSessionId: target.GetDevSessionId(),
				}))
			} else {
				orgs := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, s.URL)
				_, err = orgs.DeleteOrganization(ctx, listTestRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: target.GetOrganizationId()}))
			}
			if err != nil {
				t.Fatal(err)
			}
			// The delete returns only after the exec goroutine finished, so the
			// descendant is gone and the result is final without any wait.
			if execTestProcessRunning(victim.child) {
				t.Errorf("descendant %d was still running when the %s delete returned", victim.child, scope)
			} else {
				victim.pids.childExited = true
				victim.pids.killChild(func(pid int, sig syscall.Signal) error {
					t.Errorf("cleanup tried to send %v to PID %d after the %s delete stopped it", sig, pid, scope)
					return nil
				})
			}
			victim.proc.mu.Lock()
			final := victim.proc.final
			victim.proc.mu.Unlock()
			if exited := final.GetExited(); exited == nil || exited.GetExitCode() != 17 || exited.GetTimedOut() {
				t.Errorf("terminal event = %v, want the foreground exit 17 without timeout", final)
			}
			if !execTestProcessRunning(survivor.child) {
				t.Errorf("the delete stopped descendant %d of another organization", survivor.child)
			}
		})
	}
}
