// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// pauseOrResume runs PauseSandbox (pause true) or ResumeSandbox.
// ResumeSandbox is rejected while billing blocks the organization.
//
// A caller's pause removes the billing pause mark, so a sandbox that a caller
// paused stays paused after a billing recovery. It is the only way to take the
// ownership from billing, which otherwise keeps its mark until the sandbox
// ends (see BillingEnforcer.resume). The ordering lock serializes caller
// pauses with automatic resume dispatch on all instances. Even after the
// command wait expires, an unresolved resume prevents caller adoption and
// an unresolved caller pause prevents automatic billing actions.
func (h SandboxHandler) pauseOrResume(ctx context.Context, rawOrgID, rawSandboxID string, pause bool) (*ownsandv1.Sandbox, error) {
	orgID, err := normalizeID("organization_id", rawOrgID)
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	if !pause {
		if err := h.checkBilling(ctx, h.DB.Pool, orgID, restrictWhenBlocked); err != nil {
			return nil, err
		}
	}
	sandboxID, err := normalizeID("sandbox_id", rawSandboxID)
	if err != nil {
		return nil, err
	}
	if !pause {
		sb, err := h.pauseOrResumeSandbox(ctx, orgID, sandboxID, false, pauseOrResumeHooks{})
		if err != nil {
			return nil, err
		}
		return sb.proto(), nil
	}
	// The ordering lock is only taken for a sandbox of the caller's
	// organization, so a caller cannot make another organization's pause or
	// resume wait.
	if _, err := loadSandbox(ctx, h.DB.Pool, orgID, sandboxID, false); err != nil {
		return nil, h.internal(ctx, "load sandbox", err)
	}
	var sb *sandboxRow
	err = h.withSandboxOrderCaller(ctx, orgID, sandboxID, func(conn *pgx.Conn) error {
		_, pending, err := pendingSandboxCommands(ctx, conn, orgID, sandboxID)
		if err != nil {
			return h.internal(ctx, "check pending billing resume", err)
		}
		if pending != "" {
			return errUnavailable("an automatic billing resume is still unresolved; retry the pause")
		}
		sb, err = h.pauseOrResumeSandbox(ctx, orgID, sandboxID, true, pauseOrResumeHooks{
			enqueue: func(commandID string, send func() error) error {
				return h.enqueueCallerPause(ctx, conn, orgID, sandboxID, commandID, send)
			},
		})
		return err
	})
	var lockErr *orderLockError
	if errors.As(err, &lockErr) {
		return nil, h.internal(ctx, "order pause sandbox", lockErr.err)
	}
	if err != nil {
		return nil, err
	}
	return sb.proto(), nil
}

const callerPauseFinishTimeout = 5 * time.Second

var errSandboxCommandUnconfirmed = errors.New("the agent did not confirm the sandbox command")

type pauseOrResumeHooks struct {
	// billingPeriod guards dispatch for a scheduled billing pass.
	billingPeriod *lease.Period
	// beforeSend rechecks billing eligibility. errBillingStale drops obsolete
	// work and passes through to the worker.
	beforeSend func() error
	// enqueue wraps the send for durable billing ownership and resume tracking.
	enqueue func(commandID string, send func() error) error
}

// pauseOrResumeCommandWait returns how long pauseOrResumeSandbox waits for the
// agent result: Timing.CommandWait, unless a test set a one-shot override with
// nextCommandWait, which this call consumes.
func (s *Service) pauseOrResumeCommandWait() time.Duration {
	if d := s.nextCommandWait.Swap(nil); d != nil {
		return *d
	}
	return s.Timing.CommandWait
}

// commandConfirmationWait is the confirmation deadline of one pause or resume
// command.
type commandConfirmationWait struct {
	// expired reports whether the deadline passed.
	expired func() bool
	// timer receives when the deadline passed.
	timer <-chan time.Time
	// observe runs before the waiter looks at the result and the timer.
	observe func()
}

// startCommandConfirmationWait starts the confirmation deadline of one command.
// The caller runs stop when it no longer needs the wait.
func (s *Service) startCommandConfirmationWait() (wait commandConfirmationWait, stop func()) {
	if w := s.nextConfirmationWait.Swap(nil); w != nil {
		return *w, func() {}
	}
	d := s.pauseOrResumeCommandWait()
	deadline := time.Now().Add(d)
	timer := time.NewTimer(d)
	return commandConfirmationWait{
		expired: func() bool { return !time.Now().Before(deadline) },
		timer:   timer.C,
		observe: func() {},
	}, func() { timer.Stop() }
}

// pauseOrResumeSandbox pauses (pause true) or resumes an authorized sandbox
// through its device's agent channel and waits up to the command wait for
// the result. orgID and sandboxID must be canonical. A resume first reserves the
// vCPUs and memory of the sandbox; see withResumeReservation.
func (s *Service) pauseOrResumeSandbox(ctx context.Context, orgID, sandboxID string, pause bool, hooks pauseOrResumeHooks) (*sandboxRow, error) {
	sb, err := loadSandbox(ctx, s.DB.Pool, orgID, sandboxID, false)
	if err != nil {
		return nil, s.internal(ctx, "load sandbox", err)
	}
	from, to, rpc := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, "PauseSandbox"
	info := commandInfo{kind: cmdPauseSandbox, orgID: orgID, sandboxID: sandboxID}
	cmd := &ownsandv1.AgentCommand{CommandId: newID(), Command: &ownsandv1.AgentCommand_PauseSandbox{PauseSandbox: &ownsandv1.PauseSandboxCommand{SandboxId: sandboxID}}}
	if !pause {
		from, to, rpc = to, from, "ResumeSandbox"
		info.kind = cmdResumeSandbox
		cmd.Command = &ownsandv1.AgentCommand_ResumeSandbox{ResumeSandbox: &ownsandv1.ResumeSandboxCommand{SandboxId: sandboxID}}
	}
	state, _ := sb.shownState()
	// The stored state can still match the target after a failed runtime
	// rollback. Even a same-state request needs confirmation from the agent.
	if state != from && state != to {
		return nil, stateErr(state, rpc)
	}
	conn := s.Hub.Live(sb.DeviceID)
	if conn == nil {
		return nil, errUnavailable("the sandbox's device has no live agent channel")
	}
	if hooks.beforeSend != nil {
		if err := hooks.beforeSend(); err != nil {
			if errors.Is(err, errBillingStale) {
				return nil, err
			}
			return nil, s.internal(ctx, "prepare "+rpc, err)
		}
	}
	wait := s.Hub.Commands.Register(cmd.CommandId)
	defer s.Hub.Commands.Cancel(cmd.CommandId)
	send := func() error {
		if _, err := s.sendBillingCommand(ctx, conn, hooks.billingPeriod, info, cmd); err != nil {
			// A caller whose context ended while the send waited for queue
			// space did not lose the channel: report the caller's error, like
			// the result wait below, and leave the channel open.
			if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) && !errors.Is(err, hub.ErrChannelClosed) {
				return ctxErr
			}
			return errUnavailable("the agent channel closed")
		}
		return nil
	}
	enqueue := send
	if hooks.enqueue != nil {
		enqueue = func() error { return hooks.enqueue(cmd.CommandId, send) }
	}
	if !pause {
		queue := enqueue
		enqueue = func() error { return s.withResumeReservation(ctx, conn, orgID, sandboxID, cmd.CommandId, queue) }
	}
	if err := enqueue(); err != nil {
		return nil, err
	}
	confirmation, stop := s.startCommandConfirmationWait()
	defer stop()
	// The deadline applies to the delivery of the result, not to the time at
	// which this goroutine sees it.
	s.Hub.Commands.LimitDelivery(cmd.CommandId, confirmation.expired)
	confirmation.observe()
	var res *ownsandv1.AgentCommandResult
	select {
	case res = <-wait:
	case <-confirmation.timer:
		// A result that was delivered in time can be ready together with the
		// timer. Cancel orders this read after any delivery in progress.
		s.Hub.Commands.Cancel(cmd.CommandId)
		select {
		case res = <-wait:
		default:
			return nil, connect.NewError(connect.CodeUnavailable, fmt.Errorf("%s timed out: %w", rpc, errSandboxCommandUnconfirmed))
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-conn.Done():
		return nil, connect.NewError(connect.CodeUnavailable, fmt.Errorf("%s channel closed: %w", rpc, errSandboxCommandUnconfirmed))
	}
	if e := res.GetError(); e != nil {
		code := connect.Code(e.GetCode())
		if code < connect.CodeCanceled || code > connect.CodeUnauthenticated {
			code = connect.CodeInternal
		}
		return nil, connect.NewError(code, fmt.Errorf("%s: %s", rpc, e.GetMessage()))
	}
	entry := res.GetSandbox().GetSandbox()
	rev := entry.GetRevision()
	if canonicalUUID(entry.GetSandboxId()) != sandboxID || entry.GetState() != to || !uuidv7.Valid(rev.GetEpoch()) {
		return nil, errUnavailable("the agent did not confirm the requested sandbox state")
	}
	sb, err = loadSandbox(ctx, s.DB.Pool, orgID, sandboxID, false)
	if err != nil {
		return nil, s.internal(ctx, "load sandbox", err)
	}
	state, _ = sb.shownState()
	if state != to && state != from {
		return nil, stateErr(state, rpc)
	}
	if state != to || compareRevision(canonicalUUID(sb.Epoch), sb.Counter, canonicalUUID(rev.GetEpoch()), rev.GetCounter()) < 0 {
		return nil, errUnavailable("the requested sandbox state is no longer current or has not been recorded")
	}
	return sb, nil
}

func (h SandboxHandler) PauseSandbox(ctx context.Context, req *connect.Request[ownsandv1.PauseSandboxRequest]) (*connect.Response[ownsandv1.PauseSandboxResponse], error) {
	sb, err := h.pauseOrResume(ctx, req.Msg.GetOrganizationId(), req.Msg.GetSandboxId(), true)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ownsandv1.PauseSandboxResponse{Sandbox: sb}), nil
}

func (h SandboxHandler) ResumeSandbox(ctx context.Context, req *connect.Request[ownsandv1.ResumeSandboxRequest]) (*connect.Response[ownsandv1.ResumeSandboxResponse], error) {
	sb, err := h.pauseOrResume(ctx, req.Msg.GetOrganizationId(), req.Msg.GetSandboxId(), false)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ownsandv1.ResumeSandboxResponse{Sandbox: sb}), nil
}
