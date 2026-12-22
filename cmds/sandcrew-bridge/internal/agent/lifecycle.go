// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// observation is how groupBackend.observe ended, and so what is left of the
// ownership of the process group.
type observation int

const (
	// observationRetained: the leader exited and is not reaped. The operating
	// system still reserves its PID and process group ID, so a group probe or
	// signal cannot reach an unrelated group that reuses the number. The
	// leader is then released only by release.
	observationRetained observation = iota + 1
	// observationReaped: observe reaped the leader, and the platform still
	// admits group operations after that (see the backend). release is not
	// called.
	observationReaped
	// observationLost: observe cannot observe the leader and did not reap it
	// itself. Nothing proves that the group ID is still reserved, so
	// execProcess revokes every group operation and then calls reapLost.
	observationLost
)

// groupBackend is the platform part of the agent process lifecycle. execProcess
// owns every call, so a backend never sees two calls that overlap in a way its
// contract forbids.
type groupBackend interface {
	// observe blocks until the leader of the process group has exited, or
	// until it cannot be observed. It returns how the leader ended and what
	// it left of the leader identity. The Exit is zero and err names the
	// cause only for observationLost.
	observe() (exit Exit, observed observation, err error)
	// othersAlive reports whether a process of the group other than the
	// leader still runs. The retained, exited leader does not count. A
	// backend that cannot tell answers true. It is never called after
	// release or a lost observation.
	othersAlive() bool
	// signal sends sig to the process group, or to the leader only where
	// the platform has no process group signals. execProcess never calls it
	// after release or a lost observation.
	signal(sig syscall.Signal) error
	// release reaps the retained leader. execProcess calls it once, after
	// the last probe and signal.
	release()
	// reapLost ends a leader that still runs, if the backend can prove that
	// it is still an unreaped child, reaps it and returns how it ended.
	// execProcess calls it once, only after observationLost and after it
	// revoked group operations.
	reapLost() Exit
}

// reapExit reaps the leader with Cmd.Wait and returns how it ended.
func reapExit(cmd *exec.Cmd) Exit {
	err := cmd.Wait()
	state := cmd.ProcessState
	if state == nil {
		return Exit{Code: -1, Signal: fmt.Sprint(err)}
	}
	return exitOf(state)
}

// reapWait bounds how long Kill waits for the final reap after the last
// signal. Cmd.Wait can spend up to waitDelay copying stderr that a tool
// holds. A leader that survives SIGKILL (an uninterruptible sleep) must not
// block the stop; the reap then happens when the leader finally exits.
const reapWait = waitDelay + time.Second

// execProcess runs the leader, its process group cleanup and the single reap
// in one lifecycle. Three goroutine roles share it:
//
//   - run observes the leader exit, starts the cleanup on its own (a natural
//     exit) and reaps the leader once the cleanup ends.
//   - cleanup, started by the first of run and Kill, probes and signals the
//     group. It ends before the leader is released.
//   - Kill only starts the cleanup and returns its completion signal, so an
//     explicit stop and a natural exit share one cleanup and one reap.
type execProcess struct {
	backend groupBackend

	exited  chan struct{} // closed when the leader exit is observed
	exit    Exit          // valid after exited is closed
	lossErr error         // valid after exited is closed

	mu       sync.Mutex // serializes group operations with the release
	released bool       // true once group operations are revoked for good

	cleanupOnce sync.Once
	cleaned     chan struct{} // closed when the last group operation is done
	reaped      chan struct{} // closed when the leader is reaped
	stopped     chan struct{} // closed when the stop completes
}

func newExecProcess(backend groupBackend) *execProcess {
	p := &execProcess{
		backend: backend,
		exited:  make(chan struct{}),
		cleaned: make(chan struct{}),
		reaped:  make(chan struct{}),
		stopped: make(chan struct{}),
	}
	go p.run()
	return p
}

// Wait returns how the leader ended as soon as its exit is observed. The
// reap and the group cleanup follow; Kill reports their completion.
func (p *execProcess) Wait() Exit {
	<-p.exited
	return p.exit
}

// Kill starts the process group cleanup, if it has not started, and returns
// its completion signal: SIGTERM to the group and SIGKILL after killGrace when
// a process of the group still runs. The exit of the leader alone does not end
// the stop: a tool of the agent can ignore SIGTERM.
func (p *execProcess) Kill() <-chan struct{} {
	p.startCleanup()
	return p.stopped
}

// observationLoss returns why the exit of the leader could not be observed,
// or nil. It is valid after Wait returned.
func (p *execProcess) observationLoss() error { return p.lossErr }

func (p *execProcess) run() {
	exit, observed, err := p.backend.observe()
	if observed == observationLost {
		// Revoke before the reap: a stop that is already active must not
		// reach a group ID that the reap frees or that is already free.
		p.revoke()
		p.lossErr = err
		exit = p.backend.reapLost()
	}
	p.exit = exit
	close(p.exited)
	// A leader that exits on its own needs the same cleanup as an explicit
	// stop; the agent calls Kill right after Wait, which then joins this one.
	p.startCleanup()
	<-p.cleaned
	p.revoke()
	if observed == observationRetained {
		p.backend.release()
	}
	close(p.reaped)
}

// revoke ends the admission of group operations. It returns after an operation
// that was already admitted ended.
func (p *execProcess) revoke() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.released = true
}

func (p *execProcess) startCleanup() {
	p.cleanupOnce.Do(func() {
		go func() {
			p.cleanup()
			close(p.cleaned)
			// The stop completes with the reap, or after a bound when the
			// leader does not exit.
			timer := time.NewTimer(reapWait)
			defer timer.Stop()
			select {
			case <-p.reaped:
			case <-timer.C:
			}
			close(p.stopped)
		}()
	})
}

func (p *execProcess) cleanup() {
	select {
	case <-p.exited:
		// An empty group finishes early.
		if !p.othersAlive() {
			return
		}
	default:
	}
	if err := p.signal(syscall.SIGTERM); err != nil {
		_ = p.signal(syscall.SIGKILL)
		return
	}
	deadline := time.NewTimer(killGrace)
	defer deadline.Stop()
	ticker := time.NewTicker(groupPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.C:
			_ = p.signal(syscall.SIGKILL)
			return
		case <-ticker.C:
			select {
			case <-p.exited:
				if !p.othersAlive() {
					return
				}
			default:
			}
		}
	}
}

// signal and othersAlive admit a group operation only while the group is not
// revoked.
func (p *execProcess) signal(sig syscall.Signal) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.released {
		return syscall.ESRCH
	}
	return p.backend.signal(sig)
}

func (p *execProcess) othersAlive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.released {
		return false
	}
	return p.backend.othersAlive()
}
