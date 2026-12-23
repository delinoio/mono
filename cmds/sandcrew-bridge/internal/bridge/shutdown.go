// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"errors"
	"math"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func (b *Bridge) stopAndReportExit() ExitCode {
	b.logger.Info("stopping the agent")
	if b.stopAndWait() {
		return b.agentExited()
	}
	// The log can fail while the bridge waits for the adapter. The stop
	// timeout must not report that as a normal stop.
	if b.failed() {
		return ExitEventLogFailed
	}
	return ExitAgentExited
}

func (b *Bridge) agentExited() ExitCode {
	// Done normally follows prompt completion. Take the result here when
	// the exit case won the select, without waiting past the drain deadline.
	select {
	case result := <-b.turnDone:
		b.finishTurn(result, false)
	default:
	}
	// A credential refresh that finished before the exit can still wait in the
	// watcher's quiet period. Report it before the log is sealed.
	b.flushCredential()
	exit := b.currentAgent().Exit()
	event := agentExitedEvent(exit)
	b.logger.Info("agent exited", "exit_code", exit.Code, "signal", exit.Signal)
	if !b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_AgentExited{AgentExited: event}}) {
		return ExitEventLogFailed
	}
	return ExitAgentExited
}

// agentExitedEvent builds the agent_exited event for an agent exit. A signal
// sets only the signal. Otherwise the event carries the exit code twice: the
// signed legacy exit_code, which wraps a code above math.MaxInt32 (the
// Windows exit code 0xC0000005 reads as -1073741819), and the unsigned
// exit_code_unsigned, which holds the full code. exit_code_unsigned stays
// unset for a negative code (the agent has no code then) and for a value that
// does not fit 32 bits.
func agentExitedEvent(exit agent.Exit) *sandcrewv1.AgentExited {
	event := &sandcrewv1.AgentExited{}
	if exit.Signal != "" {
		event.Result = &sandcrewv1.AgentExited_Signal{Signal: exit.Signal}
		return event
	}
	// The wrap of a code above math.MaxInt32 is the documented legacy value.
	event.Result = &sandcrewv1.AgentExited_ExitCode{ExitCode: int32(exit.Code)}
	if exit.Code >= 0 && uint64(exit.Code) <= math.MaxUint32 {
		unsigned := uint32(exit.Code)
		event.ExitCodeUnsigned = &unsigned
	}
	return event
}

// currentAgent returns the published adapter, or nil before publication.
func (b *Bridge) currentAgent() agent.Agent {
	b.agentMu.Lock()
	defer b.agentMu.Unlock()
	return b.agent
}

// stopAdapter stops a once, however many paths request it.
func (b *Bridge) stopAdapter(a agent.Agent) {
	b.stopOnce.Do(a.Stop)
}

func (b *Bridge) stopAgent() {
	if a := b.currentAgent(); a != nil {
		b.stopAdapter(a)
	}
}

// waitAgentDone waits until a's process ended, at most stopTimeout. It
// reports whether the agent ended. Callers go through stopAndWait, which
// runs it once.
func (b *Bridge) waitAgentDone(a agent.Agent) bool {
	select {
	case <-a.Done():
		return true
	case <-b.cfg.StopTimer(stopTimeout):
		b.logger.Warn("the agent did not stop in time")
		return false
	}
}

// stopAndWait stops the agent and waits until its process ended, at most
// stopTimeout. It reports whether the stopped agent's exit is available.
//
// The wait runs once per Run: the explicit stop of the loop or the start
// path and the deferred cleanup of run share one stopTimeout budget, so a
// hung adapter costs 15 seconds, not 30. Later calls return the first
// result, also a timeout, without a new wait. A call before the adapter is
// published does nothing and does not use up the budget.
func (b *Bridge) stopAndWait() bool {
	a := b.currentAgent()
	if a == nil {
		return false
	}
	b.stopWaitOnce.Do(func() {
		b.stopAdapter(a)
		b.stopWaited = b.waitAgentDone(a)
	})
	return b.stopWaited
}

// stopCaused reports whether err is the failure of a call that the end of ctx
// caused. ctx is the Run context: it ends with context.Canceled for a signal
// or a cancellation by the caller, and with context.DeadlineExceeded for a
// deadline of the caller. The bridge's own call deadlines belong to a child
// context, so ctx has no error for them.
func stopCaused(ctx context.Context, err error) bool {
	stopErr := ctx.Err()
	return stopErr != nil && errors.Is(err, stopErr)
}

// canceledByStop reports whether err is the end of a call that a bridge stop
// (the end of the Run context) caused.
func (b *Bridge) canceledByStop(err error) bool {
	return stopCaused(b.ctx, err)
}
