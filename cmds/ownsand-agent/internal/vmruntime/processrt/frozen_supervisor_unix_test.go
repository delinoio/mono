// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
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
