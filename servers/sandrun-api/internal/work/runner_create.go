// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
)

type createResult int

const (
	createOK createResult = iota
	// OwnSand answered with a success, but no sandbox ID was stored: the reply
	// had none or the write failed. The reservation remains and its driver
	// retries on the normal poll.
	createStoreFailed
	createUnavailable
	createFailed
	createSkipped
	createWarmDeferred
	// createWarmDemand: a QUEUED request became uncovered after the pass read
	// the queue. The pass ends so the next pass dispatches it first.
	createWarmDemand
	createLinkChanged
	createProfileChanged
	// createStalled: the call reached CreateTimeout (an uncertain result).
	createStalled
)

// createSandbox calls CreateSandbox bounded by CreateTimeout, so a stalled
// OwnSand call cannot block the dispatcher, a driver or a deletion.
func (e *Engine) createSandbox(ctx context.Context, client ownsandclient.Client, req *ownsandv1.CreateSandboxRequest) (*ownsandv1.Sandbox, error) {
	ctx, cancel := context.WithTimeout(ctx, e.timing.createTimeout())
	defer cancel()
	return client.CreateSandbox(ctx, req)
}

// The two APIs number HIGH and LOW in opposite orders.
func sandboxPriority(p sandrunv1.Priority) ownsandv1.SandboxPriority {
	switch p {
	case sandrunv1.Priority_PRIORITY_HIGH:
		return ownsandv1.SandboxPriority_SANDBOX_PRIORITY_HIGH
	case sandrunv1.Priority_PRIORITY_LOW:
		return ownsandv1.SandboxPriority_SANDBOX_PRIORITY_LOW
	default:
		return ownsandv1.SandboxPriority_SANDBOX_PRIORITY_NORMAL
	}
}

// sandboxRequest builds the CreateSandbox request of a runner: no device
// ID, the profile's source, resources, network and TTLs, and the SandRun
// labels.
func sandboxRequest(p *profile.Profile, r *Runner) *ownsandv1.CreateSandboxRequest {
	req := &ownsandv1.CreateSandboxRequest{
		IdempotencyKey: r.IdempotencyKey,
		Priority:       sandboxPriority(p.Priority),
		Source:         &ownsandv1.SandboxSource{},
		Resources:      &ownsandv1.Resources{VcpuCount: p.Resources.VCPUCount, MemoryMib: p.Resources.MemoryMiB, DiskGib: p.Resources.DiskGiB},
		IdleTtl:        durationpb.New(p.IdleTTL),
		Network:        &ownsandv1.Network{Mode: ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND},
		Labels: map[string]string{
			ownsandclient.LabelOrganizationID: r.OrganizationID, ownsandclient.LabelRunnerID: r.ID, ownsandclient.LabelRunnerProfileID: p.ID,
		},
	}
	if p.MaxTTL > 0 {
		// Without max_ttl, OwnSand creates a sandbox without a maximum
		// lifetime (DEV_SESSION profiles only).
		req.MaxTtl = durationpb.New(p.MaxTTL)
	}
	if p.TemplateID != "" {
		req.Source.Source = &ownsandv1.SandboxSource_TemplateId{TemplateId: p.TemplateID}
	} else {
		req.Source.Source = &ownsandv1.SandboxSource_BaseImage{BaseImage: profile.OwnSandBaseImage(p.BaseImage)}
	}
	return req
}

type templateCheck struct {
	guest ownsandv1.GuestOs
	err   error
}

// templateAllowsCreate reports whether the profile's template permits a
// create. stalled is true when the lookup reached its CreateTimeout budget
// (also for a cached result of such a lookup) while ctx is still live, so the
// caller ends the organization pass like a stalled CreateSandbox call.
func (e *Engine) templateAllowsCreate(ctx context.Context, client ownsandclient.Client, p *profile.Profile, templates map[string]templateCheck) (allowed, stalled bool) {
	if p.TemplateID == "" {
		return true, false
	}
	check, ok := templates[p.TemplateID]
	if !ok {
		lookupCtx, cancel := context.WithTimeout(ctx, e.timing.createTimeout())
		check.guest, check.err = client.TemplateGuestOS(lookupCtx, p.TemplateID)
		cancel()
		templates[p.TemplateID] = check
		if check.err != nil && !ownsandclient.TemplateConfirmedMissing(check.err) && ctx.Err() == nil {
			e.svc.Logger.WarnContext(ctx, "dispatch_template_lookup_failed",
				slog.String("runner_profile_id", p.ID), slog.Any("error", check.err))
		}
	}
	// Let CreateSandbox handle a template that OwnSand confirmed as missing
	// through its existing rejection path. Other lookup errors defer dispatch
	// to a later pass, including a not_found that an intermediary's plain
	// HTTP 404 produced: it does not prove that the template is missing.
	if check.err != nil {
		if ctx.Err() == nil && (errors.Is(check.err, context.DeadlineExceeded) || isCode(check.err, connect.CodeDeadlineExceeded)) {
			return false, true
		}
		return ownsandclient.TemplateConfirmedMissing(check.err), false
	}
	if check.guest != profile.OwnSandGuestOS(p.GuestOS) {
		e.svc.Logger.WarnContext(ctx, "dispatch_template_guest_os_mismatch", slog.String("runner_profile_id", p.ID),
			slog.String("expected_guest_os", p.GuestOS.String()), slog.String("actual_guest_os", check.guest.String()))
		return false, false
	}
	return true, false
}

// createRunner stores a new runner with its idempotency key, binds the
// request for binding kinds, and calls CreateSandbox. linkRevision is the
// credential revision of client. req is nil for a warm runner. pool is the
// runner pool of a kind without BindsAtDispatch.
func (e *Engine) createRunner(ctx context.Context, client ownsandclient.Client, p *profile.Profile, req *Request, pool, linkRevision string, templates map[string]templateCheck) createResult {
	// No OwnSand call for a profile that fails the rules: requests end in
	// failIneligible, and a warm runner is never created for it.
	if !e.profiles.Eligible(p) {
		return createSkipped
	}
	allowed, stalled := e.templateAllowsCreate(ctx, client, p, templates)
	if stalled {
		return createStalled
	}
	if !allowed {
		return createSkipped
	}
	a := e.adapters[p.Kind]
	r := &Runner{
		ID: api.NewID(), OrganizationID: p.OrganizationID, ProfileID: p.ID, Kind: p.Kind, GuestOS: p.GuestOS,
		IdempotencyKey: api.NewID(), WorkspacePath: p.WorkspacePath, PoolKey: pool,
	}
	bind := req != nil && a.BindsAtDispatch()
	if req == nil {
		r.warmProfileRevision = p.WarmRevision
		r.warmLinkRevision = linkRevision
	} else if !bind {
		r.sponsorRequestID = req.ID
	}
	// The dispatcher owns the first CreateSandbox call and applies its
	// result before the driver can retry.
	stored := false
	e.initialCreates.Store(r.ID, struct{}{})
	defer func() {
		e.initialCreates.Delete(r.ID)
		if stored {
			e.ensureDriver(r.ID)
		}
	}()
	// The request is stored with the runner, so every retry sends the same
	// parameters with the key.
	sreq := sandboxRequest(p, r)
	var expired bool
	err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := api.LockOrganizationShare(ctx, tx, p.OrganizationID); err != nil {
			return err
		}
		// The link row lock serializes reservation with credential changes
		// and with the removal mark set before teardown deletes runners.
		var removing bool
		var state int16
		var currentLinkRevision string
		if err := tx.QueryRow(ctx, "SELECT removing, state, credential_revision::text FROM ownsand_links WHERE organization_id = $1 FOR SHARE", p.OrganizationID).Scan(&removing, &state, &currentLinkRevision); err != nil {
			return err
		}
		if removing || sandrunv1.OwnSandLinkState(state) != sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE {
			return errSkip
		}
		if currentLinkRevision != linkRevision {
			return errLinkChanged
		}
		if req == nil {
			// Recheck the pool under a lock: WarmPools ran before this
			// transaction, so the pool may have ended since then.
			if locker, ok := a.(WarmPoolLocker); ok && pool != "" {
				active, err := locker.LockWarmPool(ctx, tx, p.OrganizationID, pool)
				if err != nil {
					return err
				}
				if !active {
					return errSkip
				}
			}
			if err := e.allowWarmCreate(ctx, tx, r); err != nil {
				return err
			}
		} else {
			// Hold the profile lock through reservation so updates and
			// deletion serialize with both binding and pool demand.
			current, err := profile.LockShareRevision(ctx, tx, p.OrganizationID, p.ID, p.WarmRevision)
			if err != nil {
				return err
			}
			if !current {
				return errDispatchProfileChanged
			}
		}
		if req != nil {
			cur, err := e.LockRequest(ctx, tx, req.ID)
			if err != nil {
				if !bind && isCode(err, connect.CodeNotFound) {
					return errSkip
				}
				return err
			}
			if cur.State != reqQueued {
				return errSkip
			}
			// Queue priority belongs to the request even if its profile changed.
			sreq.Priority = sandboxPriority(cur.Priority)
			if bind {
				expired, err = e.expireQueuedTx(ctx, tx, cur)
				if err != nil || expired {
					return err
				}
				// The request stays QUEUED until OwnSand creates the sandbox.
				// The bound runner keeps the next pass from dispatching it again.
				r.RequestID = req.ID
			} else if cur.Kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB {
				// Only CI demand joins the shared placement queue. Preserve this
				// duration on every replay because it is part of the create key.
				wait := min(cur.QueueDeadline.Sub(e.svc.NowUTC()), profile.MaxQueueWait)
				if wait <= 0 {
					return errSkip
				}
				sreq.MaxQueueWait = durationpb.New(wait)
			}
		}
		now := e.svc.NowUTC()
		createReq, err := proto.MarshalOptions{Deterministic: true}.Marshal(sreq)
		if err != nil {
			return err
		}
		created, err := scanRunner(tx.QueryRow(ctx, `INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state, request_id, pool_key,
			idempotency_key, create_request, workspace_path, create_time, update_time, warm_profile_revision, warm_link_revision, sponsor_request_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12, $13, $14, $15) RETURNING `+runnerColumns,
			r.ID, r.OrganizationID, r.ProfileID, int16(r.Kind), int16(r.GuestOS), int16(runCreating), nullable(r.RequestID), nullable(r.PoolKey),
			r.IdempotencyKey, createReq, r.WorkspacePath, now, nullable(r.warmProfileRevision), nullable(r.warmLinkRevision), nullable(r.sponsorRequestID)))
		if err != nil {
			return err
		}
		*r = *created
		e.observeRunnerTransition(ctx, tx, r, sandrunv1.RunnerState_RUNNER_STATE_UNSPECIFIED, now, false)
		return nil
	})
	if errors.Is(err, errSkip) {
		return createSkipped
	}
	if errors.Is(err, errLinkChanged) {
		return createLinkChanged
	}
	if errors.Is(err, errDispatchProfileChanged) {
		return createProfileChanged
	}
	if errors.Is(err, errWarmDemand) {
		return createWarmDemand
	}
	if errors.Is(err, errWarmDeferred) {
		return createWarmDeferred
	}
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "dispatch_create_runner_failed", slog.String("organization_id", p.OrganizationID), slog.Any("error", err))
		return createFailed
	}
	if expired {
		return createSkipped
	}
	stored = true
	if !e.canReplayCreate(r) {
		// The driver reconciles the reservation if the initial call was delayed.
		return createFailed
	}
	sb, err := e.createSandbox(ctx, client, sreq)
	res := e.applyCreate(ctx, client, r, sb, err, true)
	if res == createFailed && ctx.Err() == nil && (errors.Is(err, context.DeadlineExceeded) || isCode(err, connect.CodeDeadlineExceeded)) {
		return createStalled
	}
	return res
}

// storedCreateRequest returns the CreateSandbox request that the runner was
// created with.
func (e *Engine) storedCreateRequest(ctx context.Context, runnerID string) (*ownsandv1.CreateSandboxRequest, error) {
	var raw []byte
	if err := e.svc.DB.Pool.QueryRow(ctx, "SELECT create_request FROM runners WHERE runner_id = $1", runnerID).Scan(&raw); err != nil {
		return nil, err
	}
	req := &ownsandv1.CreateSandboxRequest{}
	if err := proto.Unmarshal(raw, req); err != nil {
		return nil, err
	}
	return req, nil
}

var (
	errSkip                   = errors.New("skip")
	errLinkChanged            = errors.New("OwnSand link credential revision changed")
	errDispatchProfileChanged = errors.New("runner profile revision changed")
)

// applyCreate applies a CreateSandbox result to a stored CREATING runner.
// firstCall is true for the call that the dispatcher sends right after it
// stored the runner: no earlier call exists for the key.
func (e *Engine) applyCreate(ctx context.Context, client ownsandclient.Client, r *Runner, sb *ownsandv1.Sandbox, err error, firstCall bool) createResult {
	switch {
	case err == nil && sb.GetSandboxId() == "":
		// A success without a sandbox ID proves nothing about the creation:
		// the sandbox may exist under an ID that this reply lost. There is no
		// ID to store, so the runner stays CREATING and its driver replays the
		// stored request. The reservation counts toward the warm total, as one
		// whose ID write failed does.
		e.svc.Logger.WarnContext(ctx, "runner_create_response_without_sandbox_id", slog.String("runner_id", r.ID),
			slog.String("organization_id", r.OrganizationID), slog.Bool("sandbox_omitted", sb == nil))
		e.markCreateUncertain(ctx, r)
		e.ensureDriver(r.ID)
		return createStoreFailed
	case err == nil:
		uerr := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
			// A queued reservation gets its device in a later poll. Both
			// writes must refer to the same sandbox, including on replay.
			tag, err := tx.Exec(ctx, `UPDATE runners SET ownsand_sandbox_id = $2, ownsand_device_id = $3, update_time = $4
				WHERE runner_id = $1 AND (ownsand_sandbox_id IS NULL OR
					(ownsand_sandbox_id = $2 AND ownsand_device_id = '' AND $3 <> ''))`,
				r.ID, sb.GetSandboxId(), sb.GetDeviceId(), e.svc.NowUTC())
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			cur, err := e.lockRunner(ctx, tx, r.ID)
			if err != nil {
				return err
			}
			if RunnerTerminal(cur.State) {
				// The runner ended while the call ran: the reconciler deletes
				// the sandbox.
				_, err := tx.Exec(ctx, "UPDATE runners SET sandbox_cleanup = true WHERE runner_id = $1", r.ID)
				return err
			}
			if cur.State != runCreating {
				// A DELETING runner keeps the sandbox ID, so its driver deletes
				// the sandbox, and starts nothing.
				return nil
			}
			if sb.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_QUEUED || queueExit(sb) {
				// A placement reservation alone is not a start attempt.
				return nil
			}
			_, err = e.bindStartTx(ctx, tx, cur, cur.RequestID)
			if isCode(err, connect.CodeNotFound) {
				// Keep the sandbox ID so cleanup can delete it directly.
				_, err = e.retireOrphanTx(ctx, tx, cur)
			}
			return err
		})
		if uerr != nil {
			// The driver will recover the sandbox from OwnSand.
			e.svc.Logger.WarnContext(ctx, "runner_sandbox_store_failed", slog.String("runner_id", r.ID), slog.Any("error", uerr))
			return createStoreFailed
		}
		e.ensureDriver(r.ID)
		e.kickRunner(r.ID)
		return createOK
	case rejected(err, connect.CodeResourceExhausted) && ownsand.IsBillingError(err):
		// Billing blocks the organization until its billing changes.
		return e.holdBlockedCreate(ctx, client, r, firstCall)
	case rejected(err, connect.CodeUnavailable):
		// No device has free capacity: the sandbox does not exist, so the
		// runner is removed and its request returns to the queue.
		e.dropRunner(ctx, r, false)
		return createUnavailable
	case rejected(err, connect.CodeFailedPrecondition):
		// No device in the OwnSand organization is eligible for the profile.
		e.dropRunner(ctx, r, true)
		return createFailed
	case rejected(err, connect.CodeInvalidArgument), rejected(err, connect.CodeNotFound), rejected(err, connect.CodePermissionDenied):
		// The failure and any bound start attempt commit together. On
		// rollback the driver retries with the stored request and key.
		e.startFailed(ctx, r, createSandboxRejected)
		return createFailed
	default:
		// The response may be lost: the runner stays CREATING while its
		// driver resolves the original create.
		e.markCreateUncertain(ctx, r)
		e.ensureDriver(r.ID)
		return createFailed
	}
}

// rejected reports whether OwnSand itself answered CreateSandbox with the
// code. OwnSand answers an error only before it commits a sandbox, so such
// an answer proves that the key created nothing. An error that the client
// made from a transport failure or from the HTTP status of an intermediary
// (for example a proxy's 503, which the client reads as unavailable) is not
// such an answer: the sandbox may exist, so the result is uncertain.
func rejected(err error, code connect.Code) bool {
	return isCode(err, code) && connect.IsWireError(err)
}

// dropRunner handles a runner whose sandbox was never created. For a
// capacity rejection it removes the runner. For a no-device rejection it
// records the failure, backs off warm fill, or ends demand that is still queued.
func (e *Engine) dropRunner(ctx context.Context, r *Runner, noDevice bool) {
	err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		// Take the profile lock before the runner lock, as profile deletion
		// does, for both outcomes: a no-capacity reply also updates the
		// profile's warm retry state.
		if err := lockWarmOutcomeProfile(ctx, tx, r); err != nil {
			return err
		}
		if noDevice && r.RequestID == "" && r.sponsorRequestID != "" {
			// Profile deletion locks queued requests before runners. Hold the
			// profile lock before taking those same locks in the reverse order.
			err := api.LockOrganizationShare(ctx, tx, r.OrganizationID)
			if err == nil {
				err = profile.LockShare(ctx, tx, r.OrganizationID, r.ProfileID)
			}
			if isCode(err, connect.CodeNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
		}
		// Lock the sponsor request before the runner, in the order that GitHub
		// deactivation uses: it locks open requests and then idle runners.
		// Locking the runner first would invert that order and deadlock.
		var sponsor *Request
		sponsored := noDevice && r.RequestID == "" && r.sponsorRequestID != ""
		if sponsored {
			var err error
			sponsor, err = e.LockRequest(ctx, tx, r.sponsorRequestID)
			if isCode(err, connect.CodeNotFound) {
				// Request retention can remove the sponsor while a runner is
				// still retrying creation.
				sponsor = nil
			} else if err != nil {
				return err
			}
		}
		cur, err := e.lockRunner(ctx, tx, r.ID)
		if err != nil || cur.State != runCreating {
			return err
		}
		if sponsored && (cur.RequestID != "" || cur.sponsorRequestID != r.sponsorRequestID) {
			// The runner changed its binding while this transaction waited for
			// the sponsor lock, so the sponsor locked above is no longer the
			// request that this result concerns.
			return nil
		}
		if !noDevice {
			if _, err := tx.Exec(ctx, "DELETE FROM runners WHERE runner_id = $1", r.ID); err != nil {
				return err
			}
			// A definitive no-capacity reply breaks a streak of qualifying
			// rejections; the cooldown schedule is unchanged.
			return clearWarmRejections(ctx, tx, cur)
		}
		if _, err := e.setRunnerTx(ctx, tx, r.ID, []sandrunv1.RunnerState{runCreating}, runFailed, "end_reason = $4",
			int16(sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED)); err != nil {
			return err
		}
		requestID := cur.RequestID
		if requestID == "" {
			requestID = cur.sponsorRequestID
		}
		if sponsored {
			// The sponsor was locked before the runner; a missing sponsor
			// lets the runner failure commit alone.
			if sponsor == nil {
				return nil
			}
		}
		if requestID == "" {
			if cur.warmProfileRevision != "" {
				// Device eligibility can change without a profile or link edit.
				_, err := e.recordWarmFailure(ctx, tx, cur, false)
				return err
			}
			return nil
		}
		req := sponsor
		if !sponsored {
			var err error
			req, err = e.LockRequest(ctx, tx, requestID)
			if isCode(err, connect.CodeNotFound) {
				// Request retention can remove the request while a runner is
				// still retrying creation.
				return nil
			}
			if err != nil {
				return err
			}
		}
		if req.State != reqQueued {
			return nil
		}
		expired, err := e.expireQueuedTx(ctx, tx, req)
		if err != nil || expired {
			return err
		}
		_, _, err = e.endRequestTx(ctx, tx, requestID, RequestEnd{State: reqFailed, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE})
		return err
	})
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "dispatch_drop_runner_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		return
	}
}
