// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

// OwnSand keeps a create key for 24 hours after its reservation. Use the
// earlier SandRun reservation time and allow an hour for clock skew and
// delivery. Require the entire RPC budget to fit before the cutoff.
const (
	createReplayWindow  = 23 * time.Hour
	createSandboxAbsent = "sandbox_absent_after_create_replay_cutoff"
)

func (e *Engine) canReplayCreate(r *Runner) bool {
	now := e.svc.NowUTC()
	return !now.Before(r.CreateTime) &&
		now.Add(e.timing.createTimeout()).Before(r.CreateTime.Add(createReplayWindow))
}

// findCreatedSandbox checks all pages of the linked OwnSand organization.
// A nil sandbox with no error means the complete list had no live match.
func (e *Engine) findCreatedSandbox(ctx context.Context, client ownsandclient.Client, r *Runner, req *ownsandv1.CreateSandboxRequest) (*ownsandv1.Sandbox, error) {
	// A previous replay may still be in flight after there is too little
	// time to start another one. Wait for its budget before reading absence.
	if e.svc.NowUTC().Before(r.CreateTime.Add(createReplayWindow)) {
		return nil, errors.New("the runner sandbox create window has not settled")
	}
	var match *ownsandv1.Sandbox
	tokens := map[string]bool{}
	token := ""
	for {
		page, err := e.listSandboxPage(ctx, client, token)
		if err != nil {
			return nil, err
		}
		if page == nil {
			return nil, errors.New("OwnSand returned no sandbox page")
		}
		for _, sb := range page.GetSandboxes() {
			if sb == nil {
				return nil, errors.New("OwnSand returned an empty sandbox entry")
			}
			labels := sb.GetLabels()
			if ownsand.IsTerminal(sb.GetState()) || labels[ownsandclient.LabelRunnerID] != r.ID {
				continue
			}
			if match != nil {
				return nil, errors.New("multiple active OwnSand sandboxes have the same runner label")
			}
			if sb.GetSandboxId() == "" || (sb.GetDeviceId() == "" && sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_QUEUED) ||
				labels[ownsandclient.LabelOrganizationID] != r.OrganizationID ||
				labels[ownsandclient.LabelRunnerProfileID] != r.ProfileID ||
				!proto.Equal(sb.GetSource(), req.GetSource()) ||
				!proto.Equal(sb.GetResources(), req.GetResources()) {
				return nil, errors.New("OwnSand sandbox identity conflicts with the stored runner create request")
			}
			// The runner needs the network mode and the lifetimes of its
			// stored request. A sandbox with other settings is not the
			// original one, and binding it would change the runner.
			if networkMode(sb.GetNetwork()) != networkMode(req.GetNetwork()) ||
				!proto.Equal(sb.GetIdleTtl(), req.GetIdleTtl()) ||
				!proto.Equal(sb.GetMaxTtl(), req.GetMaxTtl()) {
				return nil, errors.New("OwnSand sandbox network or lifetime settings conflict with the stored runner create request")
			}
			if _, known := ownsandv1.SandboxState_name[int32(sb.GetState())]; !known || sb.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED {
				return nil, errors.New("OwnSand returned an unknown sandbox state")
			}
			match = sb
		}
		token = page.GetNextPageToken()
		if token == "" {
			return match, nil
		}
		if tokens[token] || len(page.GetSandboxes()) == 0 {
			return nil, errors.New("OwnSand sandbox listing did not advance")
		}
		tokens[token] = true
	}
}

// networkMode returns the mode of n. An absent network message means
// NETWORK_MODE_OUTBOUND in both CreateSandboxRequest and Sandbox, so the
// comparison treats an absent message and an explicit outbound mode as equal.
func networkMode(n *ownsandv1.Network) ownsandv1.NetworkMode {
	if n == nil {
		return ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	}
	return n.GetMode()
}

// listSandboxPage reads one page under its own RPC budget. The budget is per
// call, so a long listing of prompt pages finishes. The caller's context
// alone bounds the whole scan, and the progress checks of findCreatedSandbox
// stop a listing that does not advance.
func (e *Engine) listSandboxPage(ctx context.Context, client ownsandclient.Client, token string) (*ownsandv1.ListSandboxesResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, e.timing.createTimeout())
	defer cancel()
	page, err := client.ListSandboxPage(ctx, token)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return page, nil
}

func (e *Engine) logCreateLookupError(ctx context.Context, r *Runner, err error) {
	e.svc.Logger.WarnContext(ctx, "runner_create_reconciliation_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
}

// maxCreateBillingBackoff caps the wait between two CreateSandbox calls of a
// runner while OwnSand rejects them for billing.
const maxCreateBillingBackoff = 5 * time.Minute

// createBillingBackoff is the wait after the given number of consecutive
// typed billing rejections: PassInterval, doubled for each further rejection
// up to maxCreateBillingBackoff. Only a change of the organization's billing
// can lift the rejection, so a replay on every poll is wasted.
func (e *Engine) createBillingBackoff(failures int16) time.Duration {
	d := e.timing.PassInterval
	if d <= 0 {
		d = time.Second
	}
	for i := int16(1); i < failures && d < maxCreateBillingBackoff; i++ {
		d *= 2
	}
	return min(d, maxCreateBillingBackoff)
}

// createBillingWait is the time left before a runner may send CreateSandbox
// again after a typed billing rejection.
func (e *Engine) createBillingWait(r *Runner) time.Duration {
	if r.createBillingRetryAfter == nil {
		return 0
	}
	return max(0, r.createBillingRetryAfter.Sub(e.svc.NowUTC()))
}

// recordCreateBilling stores a typed billing rejection and the time of the
// next CreateSandbox call. It updates r too.
func (e *Engine) recordCreateBilling(ctx context.Context, r *Runner) error {
	failures := min(r.createBillingFailures+1, 63)
	retryAfter := e.svc.NowUTC().Add(e.createBillingBackoff(failures))
	if _, err := e.svc.DB.Pool.Exec(ctx, `UPDATE runners SET create_billing_failures = $2, create_billing_retry_after = $3
		WHERE runner_id = $1 AND ownsand_sandbox_id IS NULL`, r.ID, failures, retryAfter); err != nil {
		return err
	}
	r.createBillingFailures, r.createBillingRetryAfter = failures, &retryAfter
	e.svc.Logger.WarnContext(ctx, "runner_create_billing_blocked", slog.String("runner_id", r.ID),
		slog.Int("failures", int(failures)), slog.Time("retry_after", retryAfter), slog.Bool("uncertain", r.createUncertain))
	return nil
}

// markCreateUncertain records that a CreateSandbox call of the runner ended
// without an answer that proves its key created nothing, or is about to be
// sent and may end that way. A later billing rejection, which OwnSand sends
// before it looks up the key, then cannot stand for the absence of a
// sandbox. It reports whether the flag is stored. A caller that is about to
// send CreateSandbox must not send when it is false: a committed sandbox
// whose ID write is lost would then look like an absent one.
func (e *Engine) markCreateUncertain(ctx context.Context, r *Runner) bool {
	if r.createUncertain {
		return true
	}
	if _, err := e.svc.DB.Pool.Exec(ctx, "UPDATE runners SET create_uncertain = true WHERE runner_id = $1 AND ownsand_sandbox_id IS NULL", r.ID); err != nil {
		e.svc.Logger.WarnContext(ctx, "runner_create_uncertain_store_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		return false
	}
	r.createUncertain = true
	return true
}

// lookupCreatedSandbox reads the sandbox that the stored create request of r
// committed. It returns nil when the lookup failed or found no sandbox. An
// empty result does not prove that an earlier create failed: a create that
// is still in flight can commit later.
func (e *Engine) lookupCreatedSandbox(ctx context.Context, client ownsandclient.Client, r *Runner, req *ownsandv1.CreateSandboxRequest) *ownsandv1.Sandbox {
	attempt, cancel := context.WithTimeout(ctx, e.timing.createTimeout())
	defer cancel()
	sb, err := client.GetSandboxByCreateRequest(attempt, req)
	if err != nil {
		e.logCreateLookupError(ctx, r, err)
		return nil
	}
	if sb.GetSandboxId() == "" {
		return nil
	}
	return sb
}

// holdBlockedCreate handles a typed billing rejection of CreateSandbox. The
// runner stays CREATING and sends no further CreateSandbox until its backoff
// ends, so billing that stays blocked costs no replay per poll.
//
// OwnSand rejects a blocked organization before it looks up the key, so the
// rejection says nothing about an earlier call. The first call of a runner
// has no earlier call: the key created nothing, and the next call is safe.
// After any other call, the sandbox may exist: the read-only lookup recovers
// it, and without a match the runner waits. A replay that follows a recorded
// rejection is such a call, because its result may be lost before SandRun
// stores the ID. The caller therefore stores the uncertainty before it sends
// a replay (see stepCreating), and a rejection of a call that is not the
// first one is treated as uncertain even if that write failed.
func (e *Engine) holdBlockedCreate(ctx context.Context, client ownsandclient.Client, r *Runner, firstCall bool) createResult {
	earlierCallUnknown := r.createUncertain || !firstCall
	if earlierCallUnknown {
		// Keep the state across a restart even without a recorded rejection.
		e.markCreateUncertain(ctx, r)
	}
	if err := e.recordCreateBilling(ctx, r); err != nil {
		e.svc.Logger.WarnContext(ctx, "runner_create_billing_store_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		return createFailed
	}
	e.ensureDriver(r.ID)
	if !earlierCallUnknown {
		return createFailed
	}
	req, err := e.storedCreateRequest(ctx, r.ID)
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "runner_create_request_load_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		return createFailed
	}
	if sb := e.lookupCreatedSandbox(ctx, client, r, req); sb != nil {
		return e.applyCreate(ctx, client, r, sb, nil, false)
	}
	return createFailed
}
