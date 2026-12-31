// SPDX-License-Identifier: FSL-1.1-ALv2

package devsession

import (
	"context"
	"fmt"
	"time"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// prepareTimeout bounds the exec that creates the workspace.
const prepareTimeout = 2 * time.Minute

// Adapter is the DEV_SESSION adapter of the work engine: the dispatcher
// binds a runner to the session, PREPARING creates the workspace path, and
// the runner is BUSY at once without a runner program.
type Adapter struct{ work.BaseAdapter }

var _ work.Adapter = Adapter{}

func (Adapter) Kind() sandrunv1.WorkloadKind { return sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION }

func (Adapter) BindsAtDispatch() bool { return true }

// MkdirCommand returns the command that ensures the workspace path is a
// directory, creating it and any missing parents.
func MkdirCommand(guest sandrunv1.GuestOs, path string) []string {
	if guest == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		return []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			"$workspace = " + work.QuotePowerShell(path) + "; " +
				"if (-not (Test-Path -LiteralPath $workspace)) { New-Item -ItemType Directory -Force -Path $workspace -ErrorAction Stop | Out-Null }; " +
				"if (-not (Test-Path -LiteralPath $workspace -PathType Container)) { throw 'The workspace path is not a directory.' }"}
	}
	return []string{"mkdir", "-p", "--", path}
}

// Prepare creates the workspace path when it is missing. SandRun installs no
// runner program for a dev session.
func (Adapter) Prepare(ctx context.Context, g *work.Guest) error {
	r := g.Runner
	if r.WorkspacePath == "" {
		return fmt.Errorf("the runner has no workspace path")
	}
	ctx, cancel := context.WithTimeout(ctx, prepareTimeout)
	defer cancel()
	res, err := g.Exec(ctx, ownsand.ExecParams{ExecID: newExecID(), Command: MkdirCommand(r.GuestOS, r.WorkspacePath), Timeout: prepareTimeout})
	if err != nil {
		return err
	}
	if res.Kind != ownsand.ExecResultExited || res.ExitCode == nil || *res.ExitCode != 0 {
		return fmt.Errorf("creating the workspace path failed (%s)", res.Kind)
	}
	return nil
}

// Start makes the runner BUSY at once: a dev session has no runner program.
func (Adapter) Start(context.Context, *work.Guest) (work.StartResult, error) {
	return work.StartResult{Busy: true}, nil
}

// SandboxEnded: an OwnSand TTL ends the session with SESSION_TTL_EXPIRED
// and the runner with DELETED. Queue exits end a still-waiting session
// without a runner loss. Any other OwnSand end fails the runner and the
// session: with RESTORE_FAILED when the device could not restore the paused
// sandbox, and with RUNNER_LOST otherwise.
func (Adapter) SandboxEnded(_ *work.Request, reason ownsandv1.SandboxEndReason) work.SandboxOutcome {
	switch reason {
	case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_QUEUE_EXPIRED:
		return work.SandboxOutcome{
			RunnerState: sandrunv1.RunnerState_RUNNER_STATE_DELETED, RunnerReason: sandrunv1.RunnerEndReason_RUNNER_END_REASON_SANDBOX_ENDED,
			Request: work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_EXPIRED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT},
		}
	case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CANCELED:
		return work.SandboxOutcome{
			RunnerState: sandrunv1.RunnerState_RUNNER_STATE_DELETED, RunnerReason: sandrunv1.RunnerEndReason_RUNNER_END_REASON_SANDBOX_ENDED,
			Request: work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_CANCELED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE},
		}
	case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED:
		return work.SandboxOutcome{
			RunnerState: sandrunv1.RunnerState_RUNNER_STATE_DELETED, RunnerReason: sandrunv1.RunnerEndReason_RUNNER_END_REASON_SANDBOX_ENDED,
			Request: work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_ENDED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_TTL_EXPIRED},
		}
	}
	out := work.BaseAdapter{}.SandboxEnded(nil, reason)
	if reason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED {
		out.Request.Reason = sandrunv1.RequestEndReason_REQUEST_END_REASON_RESTORE_FAILED
	}
	return out
}

// RunnerDeleted: a deletion by a user ends the session with
// SESSION_DELETED, the end of the owner's membership with MEMBER_REMOVED.
func (Adapter) RunnerDeleted(_ *work.Request, cause work.DeleteCause) (work.RequestEnd, bool) {
	if cause == work.DeleteMemberRemoved {
		return work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_ENDED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_MEMBER_REMOVED}, false
	}
	return work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_ENDED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_DELETED}, false
}
