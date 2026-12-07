// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package guest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
)

// escalationProbe controls grace timer and poll delivery and records SIGKILL
// calls without sending a signal.
type escalationProbe struct {
	timerStarted chan time.Duration
	fire         chan time.Time
	poll         chan time.Time
	alive        atomic.Bool
	probes       atomic.Int64
	timerStops   atomic.Int64
	mu           sync.Mutex
	kills        []*os.Process
}

func newEscalationProbe(h *harness, alive bool) *escalationProbe {
	p := &escalationProbe{
		timerStarted: make(chan time.Duration, 1),
		fire:         make(chan time.Time, 1),
		poll:         make(chan time.Time, 3),
	}
	p.alive.Store(alive)
	h.srv.execs.mu.Lock()
	h.srv.execs.killGrace = time.Hour
	h.srv.execs.escalationHooks = escalationHooks{
		graceTimer: func(d time.Duration) (<-chan time.Time, func() bool) {
			p.timerStarted <- d
			return p.fire, func() bool { p.timerStops.Add(1); return true }
		},
		pollTicker: func(time.Duration) (<-chan time.Time, func()) {
			return p.poll, func() {}
		},
		groupAlive: func(*os.Process) bool {
			// Count the probe after it has read the liveness flag, so a test
			// that waits for a probe can change the flag without racing it.
			alive := p.alive.Load()
			p.probes.Add(1)
			return alive
		},
		killGroup: func(proc *os.Process) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.kills = append(p.kills, proc)
		},
	}
	h.srv.execs.mu.Unlock()
	// A test that fails while the timer is held must not leave the
	// escalation goroutine behind.
	h.t.Cleanup(func() {
		close(p.fire)
		waitForEscalation(h.t, &h.srv.execs.escalations)
	})
	return p
}

func (p *escalationProbe) waitForTimerStart(t *testing.T) {
	t.Helper()
	select {
	case d := <-p.timerStarted:
		if d != time.Hour {
			t.Fatalf("grace timer started with %v", d)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the escalation did not start its grace timer")
	}
}

func waitForEscalation(t *testing.T, escalations *sync.WaitGroup) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		escalations.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the escalation did not finish")
	}
}

func (p *escalationProbe) killCalls() []*os.Process {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*os.Process(nil), p.kills...)
}

// waitFor polls cond until it holds or a generous failure bound passes. The
// bound only separates a hung test from a slow one; no assertion depends on
// how long cond took.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// runTimedOutLeader waits for the leader to install its trap before delivering
// the timeout. The escalation probe controls group-liveness checks. It returns
// the PID that the leader recorded for itself.
func runTimedOutLeader(t *testing.T, h *harness) int {
	t.Helper()
	armed := controlExecTimeout(h)
	req := execReq(t, "/bin/sh", "-c", `trap 'exit 0' TERM
printf '%s\n' "$$" > "$READY_FILE"
while :; do sleep 0.05; done`)
	ready := filepath.Join(t.TempDir(), "leader.pid")
	req.Env = map[string]string{"READY_FILE": ready}
	req.Timeout = durationpb.New(300 * time.Millisecond)
	collect := h.startExecWithin(req)
	leader := readPidFile(t, ready)
	deliverExecTimeout(t, armed)
	evs := collect()
	if err := requireExplicitZeroExit(evs[len(evs)-1], true); err != nil {
		t.Fatal(err)
	}
	return leader
}

// requireKillTarget reports whether the recorded SIGKILL calls are exactly one
// call that targets the process group led by leader.
func requireKillTarget(kills []*os.Process, leader int) error {
	if len(kills) != 1 {
		return fmt.Errorf("%d kill calls after the grace timer fired, want 1 for leader PID %d", len(kills), leader)
	}
	if kills[0] == nil {
		return fmt.Errorf("the kill call has no process, want leader PID %d", leader)
	}
	if kills[0].Pid != leader {
		return fmt.Errorf("kill targeted PID %d, want leader PID %d", kills[0].Pid, leader)
	}
	return nil
}

// The kill target check must reject a different positive PID. The synthetic
// process only records a number; no signal is sent.
func TestRequireKillTargetRejectsOtherPID(t *testing.T) {
	t.Parallel()
	const leader = 4242
	if err := requireKillTarget([]*os.Process{{Pid: leader}}, leader); err != nil {
		t.Fatalf("the leader PID was rejected: %v", err)
	}
	err := requireKillTarget([]*os.Process{{Pid: leader + 1}}, leader)
	if err == nil {
		t.Fatal("a different positive PID was accepted")
	}
	if msg := err.Error(); !strings.Contains(msg, "4243") || !strings.Contains(msg, "4242") {
		t.Fatalf("diagnostic %q does not name the observed and expected PIDs", msg)
	}
	for name, kills := range map[string][]*os.Process{
		"none":      nil,
		"nil":       {nil},
		"two":       {{Pid: leader}, {Pid: leader}},
		"nonleader": {{Pid: 1}},
	} {
		if err := requireKillTarget(kills, leader); err == nil {
			t.Fatalf("%s kill calls were accepted", name)
		}
	}
}

// The group SIGKILL must wait for the grace timer, and the terminal event must
// not wait for the escalation.
func TestExecTimeoutEscalationKillsGroupOnlyAfterGraceTimer(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	p := newEscalationProbe(h, true)
	leader := runTimedOutLeader(t, h)

	// The terminal event arrived while the grace timer was still held.
	p.waitForTimerStart(t)
	// The escalation polls the group while its timer is held, and it must
	// not signal the group in that time.
	for range cap(p.poll) {
		p.poll <- time.Time{}
	}
	waitFor(t, "group polls while the timer is held", func() bool { return p.probes.Load() >= int64(cap(p.poll)) })
	if n := len(p.killCalls()); n != 0 {
		t.Fatalf("%d SIGKILL calls while the grace timer was held", n)
	}
	if n := p.timerStops.Load(); n != 0 {
		t.Fatalf("grace timer released %d times before it fired", n)
	}

	p.fire <- time.Now()
	waitForEscalation(t, &h.srv.execs.escalations)
	if err := requireKillTarget(p.killCalls(), leader); err != nil {
		t.Fatal(err)
	}
}

// A group that is gone when the grace timer fires gets no SIGKILL, because its
// id can name an unrelated group by then.
func TestExecTimeoutEscalationSkipsKillWhenGroupGoneAtGraceTimer(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	p := newEscalationProbe(h, true)
	runTimedOutLeader(t, h)
	p.waitForTimerStart(t)
	// Keep the poll channel empty so only the grace timer can trigger a
	// group liveness check.
	p.alive.Store(false)
	p.fire <- time.Time{}
	waitForEscalation(t, &h.srv.execs.escalations)
	if n := len(p.killCalls()); n != 0 {
		t.Fatalf("%d SIGKILL calls for an empty group", n)
	}
	if n := p.probes.Load(); n != 1 {
		t.Fatalf("grace timer checked group liveness %d times, want 1", n)
	}
}

// A pending SIGKILL must not outlive its process group: once every member is
// gone the group id can be reused by an unrelated process group, so the
// escalation ends at that point and not at the end of the grace period.
func TestExecTimeoutEscalationEndsWhenGroupEmpties(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	p := newEscalationProbe(h, true)
	runTimedOutLeader(t, h)
	p.waitForTimerStart(t)

	// A poll that finds a live member leaves the escalation pending.
	p.poll <- time.Time{}
	waitFor(t, "the first group poll", func() bool { return p.probes.Load() >= 1 })
	if n := p.timerStops.Load(); n != 0 {
		t.Fatalf("grace timer released %d times while the group was alive", n)
	}
	if n := len(p.killCalls()); n != 0 {
		t.Fatalf("%d SIGKILL calls while the group was alive", n)
	}

	// The next poll finds the group empty and ends the escalation without the
	// grace timer firing.
	p.alive.Store(false)
	p.poll <- time.Time{}
	waitForEscalation(t, &h.srv.execs.escalations)
	if n := p.timerStops.Load(); n != 1 {
		t.Fatalf("grace timer released %d times after the group emptied, want 1", n)
	}
	if n := len(p.killCalls()); n != 0 {
		t.Fatalf("%d SIGKILL calls for an empty group", n)
	}
	if n := p.probes.Load(); n != 2 {
		t.Fatalf("escalation checked group liveness %d times, want 2", n)
	}
}
