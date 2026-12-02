// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"fmt"
	"syscall"
	"time"
)

// supervisorStartTimeout bounds the wait for the guest supervisor's first
// reply (the helper PID or a startup error). The supervisor only has to start
// the helper, so a reply that takes longer means it is stuck.
const supervisorStartTimeout = 10 * time.Second

// supervisorReply is the supervisor's JSON message to the agent. The macOS
// launcher is its only producer; it is declared here so that the startup
// logic below compiles and is tested on every platform.
type supervisorReply struct {
	PID   int
	Errno syscall.Errno
	Error string
}

// awaitSupervisorReply waits for the first supervisor reply. It returns when
// decode returns, ctx ends or timeout expires, whichever comes first. A
// decode call that is still blocked afterwards keeps running in its
// goroutine, so the caller must unblock it by closing the reply reader.
func awaitSupervisorReply(ctx context.Context, timeout time.Duration, decode func() (supervisorReply, error)) (supervisorReply, error) {
	type result struct {
		reply supervisorReply
		err   error
	}
	// Buffered so an abandoned decode goroutine can still finish and exit.
	done := make(chan result, 1)
	go func() {
		reply, err := decode()
		done <- result{reply, err}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.reply, r.err
	case <-ctx.Done():
		return supervisorReply{}, fmt.Errorf("guest supervisor did not reply before the start was canceled: %w", context.Cause(ctx))
	case <-timer.C:
		return supervisorReply{}, fmt.Errorf("guest supervisor did not reply within %s: %w", timeout, context.DeadlineExceeded)
	}
}

// reapUnresponsiveSupervisor ends a supervisor whose start was abandoned. It
// blocks, so run it in a goroutine that owns the supervisor until it is
// reaped. Closing the control pipe asks a live supervisor to kill the helper
// and exit; kill is the fallback when it does not exit within grace (for
// example because it is stuck before it reads the control pipe).
func reapUnresponsiveSupervisor(closeControl, kill func(), exited <-chan struct{}, grace time.Duration) {
	closeControl()
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-exited:
	case <-timer.C:
		kill()
		<-exited
	}
}
