// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"errors"
	"slices"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// fakeBackend records every group operation so a test can assert the order of
// probes, signals, the release and the exit. It runs inside a synctest bubble,
// so the lifecycle timers use a controlled clock.
type fakeBackend struct {
	t *testing.T

	exitCh chan Exit // observe returns the value sent here
	// members counts the live group members besides the leader. A SIGTERM
	// ends the members when termEnds is true; a SIGKILL always does.
	members  int
	termEnds bool
	termErr  error
	exitOn   syscall.Signal // a signal that makes the leader exit, or 0
	// observed is how observe ends. For observationLost, the Exit sent on
	// exitCh ends observe and reapLost returns it.
	observed observation
	lostExit Exit
	lostGate chan struct{} // when set, reapLost blocks until it closes

	mu         sync.Mutex
	ops        []string
	released   int
	afterClose int // group operations after the release
}

func newFakeBackend(t *testing.T) *fakeBackend {
	return &fakeBackend{t: t, exitCh: make(chan Exit, 1), observed: observationRetained}
}

func (b *fakeBackend) record(op string) {
	b.ops = append(b.ops, op)
	if b.released > 0 {
		b.afterClose++
	}
}

func (b *fakeBackend) observe() (Exit, observation, error) {
	exit := <-b.exitCh
	if b.observed == observationLost {
		b.lostExit = exit
		return Exit{}, b.observed, errObservationLost
	}
	return exit, b.observed, nil
}

var errObservationLost = errors.New("synthetic observation loss")

func (b *fakeBackend) othersAlive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.record("probe")
	return b.members > 0
}

func (b *fakeBackend) signal(sig syscall.Signal) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.record(sig.String())
	if sig == syscall.SIGTERM && b.termErr != nil {
		return b.termErr
	}
	if sig == syscall.SIGKILL || (sig == syscall.SIGTERM && b.termEnds) {
		b.members = 0
	}
	if sig == b.exitOn || sig == syscall.SIGKILL {
		select {
		case b.exitCh <- Exit{Code: -1, Signal: sig.String()}:
		default:
		}
	}
	return nil
}

func (b *fakeBackend) release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.released++
	b.ops = append(b.ops, "release")
}

// reapLost counts as the release: the identity is not safe to use from here.
func (b *fakeBackend) reapLost() Exit {
	b.mu.Lock()
	b.released++
	b.ops = append(b.ops, "reap-lost")
	b.mu.Unlock()
	if b.lostGate != nil {
		<-b.lostGate
	}
	return b.lostExit
}

func (b *fakeBackend) setMembers(n int) {
	b.mu.Lock()
	b.members = n
	b.mu.Unlock()
}

func (b *fakeBackend) opsCopy() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.ops...)
}

func countOp(ops []string, want string) int {
	n := 0
	for _, op := range ops {
		if op == want {
			n++
		}
	}
	return n
}

func (b *fakeBackend) check(wantReleased int) {
	b.t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.released != wantReleased {
		b.t.Errorf("released %d times, want %d (ops %v)", b.released, wantReleased, b.ops)
	}
	if b.afterClose != 0 {
		b.t.Errorf("%d group operations after the release (ops %v)", b.afterClose, b.ops)
	}
}

func withGrace(t *testing.T, grace time.Duration) {
	t.Helper()
	old := killGrace
	killGrace = grace
	t.Cleanup(func() { killGrace = old })
}

func TestLifecycleEmptyGroupFinishesEarly(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newFakeBackend(t)
		p := newExecProcess(b)
		start := time.Now()
		b.exitCh <- Exit{Code: 7}
		if exit := p.Wait(); exit != (Exit{Code: 7}) {
			t.Fatalf("Wait() = %+v, want code 7", exit)
		}
		<-p.Kill()
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("an empty group took %s, want no wait", elapsed)
		}
		ops := b.opsCopy()
		if want := []string{"probe", "release"}; len(ops) != 2 || ops[0] != want[0] || ops[1] != want[1] {
			t.Fatalf("ops = %v, want %v", ops, want)
		}
		b.check(1)
	})
}

func TestLifecycleLiveMemberFollowsTheGraceOnce(t *testing.T) { //nolint:paralleltest // Not parallel: replaces killGrace.
	synctest.Test(t, func(t *testing.T) {
		withGrace(t, 5*time.Second)
		b := newFakeBackend(t)
		b.members = 1
		p := newExecProcess(b)
		b.exitCh <- Exit{Code: 0}
		p.Wait()
		start := time.Now()
		// A member that ends on SIGTERM after 1 s: the cleanup finishes at
		// the first poll that finds the group empty, without SIGKILL.
		time.AfterFunc(time.Second, func() { b.setMembers(0) })
		<-p.Kill()
		elapsed := time.Since(start)
		if elapsed < time.Second || elapsed > time.Second+groupPollInterval {
			t.Fatalf("stop took %s, want about 1s", elapsed)
		}
		ops := b.opsCopy()
		if countOp(ops, "terminated") != 1 || countOp(ops, "killed") != 0 || countOp(ops, "release") != 1 {
			t.Fatalf("ops = %v, want one SIGTERM, no SIGKILL, one release", ops)
		}
		if ops[len(ops)-1] != "release" {
			t.Fatalf("ops = %v, want the release last", ops)
		}
		b.check(1)
	})
}

func TestLifecycleSurvivingMemberEscalatesAfterTheGrace(t *testing.T) { //nolint:paralleltest // Not parallel: replaces killGrace.
	synctest.Test(t, func(t *testing.T) {
		withGrace(t, 5*time.Second)
		b := newFakeBackend(t)
		b.members = 1 // ignores SIGTERM
		p := newExecProcess(b)
		b.exitCh <- Exit{Code: 3}
		p.Wait()
		start := time.Now()
		<-p.Kill()
		if elapsed := time.Since(start); elapsed != 5*time.Second {
			t.Fatalf("stop took %s, want the 5s grace", elapsed)
		}
		ops := b.opsCopy()
		if countOp(ops, "terminated") != 1 || countOp(ops, "killed") != 1 || countOp(ops, "release") != 1 {
			t.Fatalf("ops = %v, want one SIGTERM, one SIGKILL, one release", ops)
		}
		if ops[len(ops)-1] != "release" || ops[len(ops)-2] != "killed" {
			t.Fatalf("ops = %v, want SIGKILL then the release", ops)
		}
		b.check(1)
	})
}

func TestLifecycleNaturalExitAndExplicitStopShareOneCleanup(t *testing.T) { //nolint:paralleltest // Not parallel: replaces killGrace.
	synctest.Test(t, func(t *testing.T) {
		withGrace(t, 5*time.Second)
		b := newFakeBackend(t)
		b.members = 1
		p := newExecProcess(b)

		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() { <-p.Kill() })
		}
		// Kill started the cleanup while the leader ran: SIGTERM first.
		synctest.Wait()
		if got := b.opsCopy(); len(got) != 1 || got[0] != "terminated" {
			t.Fatalf("ops = %v, want one SIGTERM while the leader runs", got)
		}
		// The leader exits on its own while the tool ignores SIGTERM.
		b.exitCh <- Exit{Code: 9}
		if exit := p.Wait(); exit != (Exit{Code: 9}) {
			t.Fatalf("Wait() = %+v, want code 9", exit)
		}
		wg.Wait()
		ops := b.opsCopy()
		if countOp(ops, "terminated") != 1 || countOp(ops, "killed") != 1 || countOp(ops, "release") != 1 {
			t.Fatalf("ops = %v, want one SIGTERM, one SIGKILL, one release", ops)
		}
		b.check(1)
	})
}

func TestLifecycleExplicitStopEndsTheLeaderAndTheGroup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newFakeBackend(t)
		b.members = 2
		b.termEnds = true
		b.exitOn = syscall.SIGTERM
		p := newExecProcess(b)
		<-p.Kill()
		if exit := p.Wait(); exit != (Exit{Code: -1, Signal: "terminated"}) {
			t.Fatalf("Wait() = %+v, want SIGTERM", exit)
		}
		ops := b.opsCopy()
		if countOp(ops, "killed") != 0 || countOp(ops, "release") != 1 {
			t.Fatalf("ops = %v, want no SIGKILL and one release", ops)
		}
		b.check(1)
	})
}

func TestLifecycleNoGroupOperationAfterTheRelease(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newFakeBackend(t)
		p := newExecProcess(b)
		b.exitCh <- Exit{Code: 0}
		<-p.Kill()
		before := b.opsCopy()
		// The identity is released: a later probe or signal must not
		// reach the backend, and a later Kill must not start anything.
		if p.othersAlive() {
			t.Fatal("othersAlive() = true after the release")
		}
		if err := p.signal(syscall.SIGKILL); err == nil {
			t.Fatal("signal succeeded after the release")
		}
		<-p.Kill()
		if after := b.opsCopy(); len(after) != len(before) {
			t.Fatalf("ops grew after the release: %v -> %v", before, after)
		}
		b.check(1)
	})
}

func TestLifecycleSignalErrorFallsBackToSIGKILL(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// A platform without group signals (Windows) fails SIGTERM; the
		// stop ends the leader with SIGKILL and does not wait for a grace.
		b := newFakeBackend(t)
		b.termErr = syscall.ENOTSUP
		b.observed = observationReaped
		p := newExecProcess(b)
		start := time.Now()
		<-p.Kill()
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("stop took %s, want no grace", elapsed)
		}
		ops := b.opsCopy()
		if countOp(ops, "terminated") != 1 || countOp(ops, "killed") != 1 || countOp(ops, "release") != 0 {
			t.Fatalf("ops = %v, want SIGTERM then SIGKILL and no release", ops)
		}
		if exit := p.Wait(); exit.Signal != "killed" {
			t.Fatalf("Wait() = %+v, want SIGKILL", exit)
		}
	})
}

func TestLifecycleLostObservationSendsNoGroupOperation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newFakeBackend(t)
		b.members = 1
		b.observed = observationLost
		p := newExecProcess(b)
		want := Exit{Code: -1, Signal: "wait: no child processes"}
		start := time.Now()
		b.exitCh <- want
		if exit := p.Wait(); exit != want {
			t.Fatalf("Wait() = %+v, want %+v", exit, want)
		}
		<-p.Kill()
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("stop took %s, want no grace", elapsed)
		}
		if ops := b.opsCopy(); !slices.Equal(ops, []string{"reap-lost"}) {
			t.Fatalf("ops = %v, want only the reap", ops)
		}
		if err := p.observationLoss(); !errors.Is(err, errObservationLost) {
			t.Fatalf("observationLoss() = %v", err)
		}
		b.check(1)
	})
}

func TestLifecycleLostObservationRevokesAnActiveStop(t *testing.T) { //nolint:paralleltest // Not parallel: replaces killGrace.
	synctest.Test(t, func(t *testing.T) {
		withGrace(t, 5*time.Second)
		b := newFakeBackend(t)
		b.members = 1 // ignores SIGTERM
		b.observed = observationLost
		b.lostGate = make(chan struct{})
		p := newExecProcess(b)
		stopped := p.Kill()
		synctest.Wait()
		b.exitCh <- Exit{Code: 2}
		synctest.Wait()
		// The stop is still active while the reap runs. Its escalation
		// after the grace period must not reach the group.
		time.Sleep(2 * killGrace)
		synctest.Wait()
		if ops := b.opsCopy(); !slices.Equal(ops, []string{"terminated", "reap-lost"}) {
			t.Fatalf("ops = %v, want no group operation after the revocation", ops)
		}
		close(b.lostGate)
		<-stopped
		if exit := p.Wait(); exit != (Exit{Code: 2}) {
			t.Fatalf("Wait() = %+v, want code 2", exit)
		}
		if ops := b.opsCopy(); !slices.Equal(ops, []string{"terminated", "reap-lost"}) {
			t.Fatalf("ops = %v, want no later group operation", ops)
		}
		b.check(1)
	})
}
