// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
)

// frozenSupervisor is the test fixture's handle on a supervisor process that
// the fixture freezes with SIGSTOP. Its process is owned by the agent code
// under test: once that code reaps it, the numeric PID no longer names the
// supervisor, because the kernel may hand it to an unrelated process. The
// fixture therefore sends a signal through the PID only while the supervisor
// has not been observed as reaped.
type frozenSupervisor struct {
	pid int
	// signal delivers sig to the process with the given PID. Tests replace it
	// with a recorder; production fixtures use syscall.Kill.
	signal func(pid int, sig syscall.Signal) error
	// reaped is set before the supervisor's exit becomes visible to the
	// test, so that a test that observed the exit never signals the PID.
	reaped atomic.Bool
}

func newFrozenSupervisor(pid int) *frozenSupervisor {
	return &frozenSupervisor{pid: pid, signal: func(pid int, sig syscall.Signal) error {
		return syscall.Kill(pid, sig)
	}}
}

// markReaped records that wait has reaped the supervisor. Call it before the
// exit notification that the test waits on is closed.
func (f *frozenSupervisor) markReaped() { f.reaped.Store(true) }

// freeze stops the supervisor so that it cannot answer a signal.
func (f *frozenSupervisor) freeze() error {
	if f.reaped.Load() {
		return nil
	}
	return f.signal(f.pid, syscall.SIGSTOP)
}

// resume continues the supervisor unless it was already reaped. It reports
// whether it sent a signal. A failed signal is ignored: the supervisor may
// exit between the check and the signal, and then there is nothing to resume.
func (f *frozenSupervisor) resume() bool {
	if f.reaped.Load() {
		return false
	}
	_ = f.signal(f.pid, sigCont)
	return true
}

// cleanupResume registers the resume of a frozen supervisor on every exit
// path of t. When the supervisor was reaped before the test ends, the cleanup
// does nothing.
func (f *frozenSupervisor) cleanupResume(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { f.resume() })
}

// operationRecorder is a process double: it records each signal that the
// fixture sends, and never touches a real process.
type operationRecorder struct {
	mu  sync.Mutex
	ops []recordedOperation
}

type recordedOperation struct {
	pid int
	sig syscall.Signal
}

func (r *operationRecorder) signal(pid int, sig syscall.Signal) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ops = append(r.ops, recordedOperation{pid: pid, sig: sig})
	return nil
}

func (r *operationRecorder) recorded() []recordedOperation {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedOperation(nil), r.ops...)
}

func newRecordedSupervisor(pid int) (*frozenSupervisor, *operationRecorder) {
	rec := &operationRecorder{}
	f := newFrozenSupervisor(pid)
	f.signal = rec.signal
	return f, rec
}

// TestFrozenSupervisorCleanupSkipsReapedSupervisor covers the happy path: the
// supervisor was frozen, then reaped. The cleanup must not signal the
// released PID.
func TestFrozenSupervisorCleanupSkipsReapedSupervisor(t *testing.T) {
	t.Parallel()
	f, rec := newRecordedSupervisor(4242)
	t.Run("session", func(t *testing.T) {
		f.cleanupResume(t)
		if err := f.freeze(); err != nil {
			t.Fatal(err)
		}
		if !f.resume() {
			t.Fatal("resume before the reap sent no signal; want one")
		}
		f.markReaped()
	})
	got := rec.recorded()
	want := []recordedOperation{{4242, syscall.SIGSTOP}, {4242, sigCont}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("operations = %v; want %v and nothing after the reap", got, want)
	}
}

// TestFrozenSupervisorCleanupResumesUnreapedSupervisor covers an early test
// failure: the supervisor is stopped and was not reaped, so the cleanup must
// release it.
func TestFrozenSupervisorCleanupResumesUnreapedSupervisor(t *testing.T) {
	t.Parallel()
	f, rec := newRecordedSupervisor(4243)
	t.Run("early failure", func(t *testing.T) {
		f.cleanupResume(t)
		if err := f.freeze(); err != nil {
			t.Fatal(err)
		}
	})
	got := rec.recorded()
	want := []recordedOperation{{4243, syscall.SIGSTOP}, {4243, sigCont}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("operations = %v; want freeze then one resume", got)
	}
}

// TestFrozenSupervisorDoesNotFreezeReapedSupervisor keeps the freeze from
// signaling a PID that was already released.
func TestFrozenSupervisorDoesNotFreezeReapedSupervisor(t *testing.T) {
	t.Parallel()
	f, rec := newRecordedSupervisor(4244)
	f.markReaped()
	if err := f.freeze(); err != nil {
		t.Fatal(err)
	}
	if f.resume() {
		t.Fatal("resume of a reaped supervisor sent a signal")
	}
	if got := rec.recorded(); len(got) != 0 {
		t.Fatalf("operations = %v; want none through a released PID", got)
	}
}
