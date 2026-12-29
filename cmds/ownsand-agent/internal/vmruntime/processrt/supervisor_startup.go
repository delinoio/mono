// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
	"time"
)

// supervisorStartTimeout bounds the wait for the guest supervisor's first
// reply (the helper PID or a startup error). The supervisor only has to start
// the helper, so a reply that takes longer means it is stuck.
const supervisorStartTimeout = 10 * time.Second

// supervisorSignalTimeout bounds one signal exchange with the guest
// supervisor after startup. The supervisor only has to deliver a signal to the
// helper's group and report the result, so a missing reply means it is stuck.
// It is a variable only so that the launcher tests can shorten it.
var supervisorSignalTimeout = 5 * time.Second

// supervisorCleanupBudget bounds the supervisor's cleanup of the helper's exec
// workers: the stop confirmations and the process listings share it. When it
// ends, the supervisor still kills the helper's session and reaps the helper.
const supervisorCleanupBudget = helperStopTimeout

// supervisorSessionKillReserve is the least time that the supervisor gives the
// kill of the helper's session, also after the earlier steps used the whole
// cleanup budget. It comes out of supervisorReapMargin, so it must stay below
// it.
const supervisorSessionKillReserve = time.Second

// supervisorReapMargin is the time that the supervisor gets after its cleanup
// budget to finish the session kill, send the final signals, reap the helper
// and exit.
const supervisorReapMargin = 3 * time.Second

// supervisorReapGrace is how long reapUnresponsiveSupervisor lets a supervisor
// exit after the control pipe closed, before it kills the supervisor. It must
// exceed supervisorCleanupBudget: a supervisor killed during its cleanup never
// reaches the SIGKILL of the helper's group. It must also stay below
// stopTimeout, the wait of Delete and of a failed start for the exit.
const supervisorReapGrace = supervisorCleanupBudget + supervisorReapMargin

// Control bytes carry a signal number. The leaderOnly flag asks the
// supervisor to signal the helper process alone, not its process group.
const leaderOnly = 0x80

// supervisorReply is the supervisor's JSON message to the agent. The Linux
// and macOS launchers are its only producers; it is declared here so that the startup
// logic below compiles and is tested on every platform.
type supervisorReply struct {
	PID   int
	Errno syscall.Errno
	Error string
	// Start is the start time of the helper that the process table reports
	// (see identifiedProcess), or "" when the supervisor could not read it.
	Start string
	// KeeperPID is the Linux session member that reserves the session ID.
	KeeperPID int
	// keeperProcess is filled from the local descriptor channel after
	// decoding the startup reply.
	keeperProcess *os.File
}

// awaitSupervisorReply waits for the first supervisor reply. It returns when
// decode returns, ctx ends or timeout expires, whichever comes first. A
// decode call that is still blocked afterwards keeps running in its
// goroutine, so the caller must unblock it by closing the reply reader.
//
// The time at which decode returned decides the timeout, not the time at which
// the caller runs again. A reply that decode returned before the deadline is
// accepted, and a later one is rejected with the timeout error, even when the
// result and the timer are ready together: the deadline is one instant, not a
// race. In the same way, a result that is ready when ctx has ended is rejected
// with the context error, so that the outcome does not depend on which case
// select picks.
func awaitSupervisorReply(ctx context.Context, timeout time.Duration, decode func() (supervisorReply, error)) (supervisorReply, error) {
	return awaitSupervisorReplyAt(ctx, timeout, decode, time.Now)
}

// awaitSupervisorReplyAt is awaitSupervisorReply with an injectable clock, so
// that tests can decide whether a reply arrived before or after the deadline.
func awaitSupervisorReplyAt(ctx context.Context, timeout time.Duration, decode func() (supervisorReply, error), now func() time.Time) (supervisorReply, error) {
	type result struct {
		reply     supervisorReply
		err       error
		decodedAt time.Time
	}
	deadline := now().Add(timeout)
	// Buffered so an abandoned decode goroutine can still finish and exit.
	done := make(chan result, 1)
	go func() {
		reply, err := decode()
		done <- result{reply, err, now()}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	canceled := func() (supervisorReply, error) {
		return supervisorReply{}, fmt.Errorf("guest supervisor did not reply before the start was canceled: %w", context.Cause(ctx))
	}
	timedOut := func() (supervisorReply, error) {
		return supervisorReply{}, fmt.Errorf("guest supervisor did not reply within %s: %w", timeout, context.DeadlineExceeded)
	}
	receive := func(r result) (supervisorReply, error) {
		// A canceled context keeps precedence over a ready reply, as it does
		// when the context case wins the select. The caller then reports the
		// start as abandoned and the starter reaps the supervisor in the
		// background, instead of accepting a PID that the caller no longer
		// waits for and cleaning up synchronously.
		if ctx.Err() != nil {
			return canceled()
		}
		if r.decodedAt.Before(deadline) {
			return r.reply, r.err
		}
		return timedOut()
	}
	select {
	case r := <-done:
		return receive(r)
	case <-ctx.Done():
		return canceled()
	case <-timer.C:
		// A caller that runs late can find a timely result ready together
		// with the timer.
		select {
		case r := <-done:
			return receive(r)
		default:
			return timedOut()
		}
	}
}

// reapUnresponsiveSupervisor ends a supervisor whose start was abandoned. It
// blocks, so run it in a goroutine that owns the supervisor until it is
// reaped. Closing the control pipe asks a live supervisor to kill the helper
// and exit; kill is the fallback when it does not exit within grace (for
// example because it is stuck before it reads the control pipe). Pass
// supervisorReapGrace so that a live supervisor can finish its cleanup.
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

// supervisorChannel carries signals to the guest supervisor and pairs each
// with the reply that the supervisor writes for it. The channel is a plain
// byte stream, so a reply that arrives after its exchange gave up would be
// read as the answer to the next signal. A failed exchange therefore marks the
// channel broken for good: later signals fail fast instead of risking a stale
// reply.
type supervisorChannel struct {
	// mu keeps each signal paired with its reply when lifecycle calls overlap.
	mu      sync.Mutex
	control io.Writer
	decoder *json.Decoder
	timeout time.Duration
	// abandon runs once, when an exchange times out. It must tear down the
	// supervisor, so that the helper does not outlive a channel that can no
	// longer signal it and the runtime sees the helper exit.
	abandon func()
	broken  bool
}

func newSupervisorChannel(control io.Writer, replies io.Reader, timeout time.Duration, abandon func()) *supervisorChannel {
	return &supervisorChannel{control: control, decoder: json.NewDecoder(replies), timeout: timeout, abandon: abandon}
}

// closeReplies closes the reply reader of a supervisor that exited. The
// supervisor can write a reply and exit at once, so a reader may not have taken
// that reply yet. closeReplies therefore waits for the read of the first reply,
// which ends startupRead, and for a running signal exchange. The exit closed the
// only writer, so these reads end after the buffered data; bound only keeps the
// reap of the supervisor bounded.
func (c *supervisorChannel) closeReplies(replies io.Closer, startupRead <-chan struct{}, bound time.Duration) {
	select {
	case <-startupRead:
	case <-time.After(bound):
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	replies.Close()
}

// signal writes sig to the supervisor and waits for its reply, for at most
// the channel timeout. A timeout returns an error that wraps
// context.DeadlineExceeded, marks the channel broken and abandons the
// supervisor. Any other transport failure also breaks the channel and reports
// errHelperExited, as the helper's supervisor is gone. A reply that carries an
// error leaves the channel usable.
func (c *supervisorChannel) signal(sig syscall.Signal) error {
	return c.exchange(sig, byte(sig))
}

// signalLeader is signal for the helper process alone. The leaderOnly flag
// asks the supervisor not to signal the helper's process group.
func (c *supervisorChannel) signalLeader(sig syscall.Signal) error {
	return c.exchange(sig, byte(sig)|leaderOnly)
}

// exchange writes the control byte request, which carries sig, and waits for
// the reply.
func (c *supervisorChannel) exchange(sig syscall.Signal, request byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.broken {
		return errHelperExited
	}
	reply, err := awaitSupervisorReply(context.Background(), c.timeout, func() (supervisorReply, error) {
		// The write belongs to the bounded exchange: a stuck supervisor could
		// leave it blocked on a full pipe. An abandoned exchange keeps using
		// decoder, which is safe because the channel is never used again.
		if _, err := c.control.Write([]byte{request}); err != nil {
			return supervisorReply{}, err
		}
		var reply supervisorReply
		err := c.decoder.Decode(&reply)
		return reply, err
	})
	if err != nil {
		c.broken = true
		if errors.Is(err, context.DeadlineExceeded) {
			c.abandon()
			return fmt.Errorf("processrt: signal %d to the guest supervisor: %w", sig, err)
		}
		return errHelperExited
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	if reply.Errno != 0 {
		return reply.Errno
	}
	return nil
}
