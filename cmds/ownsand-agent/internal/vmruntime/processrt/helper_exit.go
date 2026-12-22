// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"time"
)

// helperExit is what the runtime knows about the original guest helper after
// its supervisor ended. A reaped supervisor is not proof that the helper
// exited: on macOS the helper has no parent-death signal, so a supervisor that
// was killed leaves the helper running.
type helperExit int

const (
	// helperExitUnconfirmed means that the supervisor ended and nothing proves
	// that the original helper exited. It is the zero value, so a missing
	// verdict never authorizes cleanup.
	helperExitUnconfirmed helperExit = iota
	// helperExitVerified means that the original helper exited, and that the
	// supervisor or a check of the helper's process identity proved it.
	helperExitVerified
	// helperNeverStarted means that the startup proves that no helper started.
	helperNeverStarted
)

// String names the verdict for logs.
func (e helperExit) String() string {
	switch e {
	case helperExitVerified:
		return "verified"
	case helperNeverStarted:
		return "never-started"
	default:
		return "unconfirmed"
	}
}

// proven reports whether the verdict authorizes the removal of the sandbox
// files: the helper exited, or it never started.
func (e helperExit) proven() bool { return e == helperExitVerified || e == helperNeverStarted }

// errHelperExitUnconfirmed reports that the supervisor ended but the exit of
// its helper is not confirmed, so the runtime keeps the sandbox tracked and
// its files in place until a later check confirms the exit.
var errHelperExitUnconfirmed = errors.New("processrt: the guest supervisor ended but the guest helper exit is unconfirmed")

// identifiedProcess names one incarnation of a process. The operating system
// reuses PIDs, so only the PID together with the start time that the process
// table reports identifies the original helper. An empty start means that the
// start time is unknown, so the identity cannot be verified.
type identifiedProcess struct {
	pid   int
	start string
}

// known reports whether the identity can be verified.
func (p identifiedProcess) known() bool { return p.pid > 0 && p.start != "" }

// processProbe is one observation of the process table for a PID.
type processProbe struct {
	// exists is false when the process table has no such PID.
	exists bool
	// dead is true for a process that only waits to be reaped (zombie).
	dead bool
	// start is the start time that the process table reports.
	start string
}

// helperExitCheck configures confirmHelperExit. Tests inject the process
// table and the kill.
type helperExitCheck struct {
	// probe observes the process table for pid.
	probe func(ctx context.Context, pid int) (processProbe, error)
	// kill ends the helper's process group and its session. confirmHelperExit
	// calls it at most once, right after a probe that showed the original
	// helper.
	kill func(ctx context.Context, pid int) error
	// poll is the interval between probes.
	poll time.Duration
}

// confirmHelperExit decides whether the original helper identified by id
// exited, within the deadline of ctx. A PID that the process table does not
// list, a zombie, and a PID that a process with another start time holds
// prove the exit. A process that still matches id is the original helper: it
// is killed once, because the identity was verified just before, and the check
// goes on until the exit shows or ctx ends. Without a known identity, nothing
// can be verified and nothing is killed.
func confirmHelperExit(ctx context.Context, id identifiedProcess, check helperExitCheck) helperExit {
	if !id.known() {
		return helperExitUnconfirmed
	}
	poll := check.poll
	if poll <= 0 {
		poll = stopPoll
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	killed := false
	for {
		probe, err := check.probe(ctx, id.pid)
		if err == nil {
			if !probe.exists || probe.dead || probe.start != id.start {
				return helperExitVerified
			}
			if !killed {
				killed = true
				// An error is not evidence: the next probe decides.
				_ = check.kill(ctx, id.pid)
			}
		}
		select {
		case <-ctx.Done():
			return helperExitUnconfirmed
		case <-ticker.C:
		}
	}
}

// helperEnd tells the runtime when the supervisor of a helper ended and what
// that proves.
type helperEnd struct {
	// done receives one verdict, after the supervisor was reaped and the exit
	// of the helper was checked. It has a buffer, so the sender never blocks.
	done <-chan helperExit
	// reconfirm repeats the check after done delivered an unconfirmed verdict.
	// It verifies the original helper by its identity, kills it when it still
	// runs, and is bounded by the deadline of ctx and the cleanup budget.
	reconfirm func(ctx context.Context) helperExit
}

// settledEnd returns an end whose verdict is known already.
func settledEnd(verdict helperExit) helperEnd {
	done := make(chan helperExit, 1)
	done <- verdict
	return helperEnd{done: done, reconfirm: func(context.Context) helperExit { return verdict }}
}

// neverStartedEnd is the end of a start that failed before any helper or
// supervisor started.
func neverStartedEnd() helperEnd { return settledEnd(helperNeverStarted) }
