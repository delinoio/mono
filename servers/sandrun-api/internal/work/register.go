// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/jobs"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/link"
	"github.com/delinoio/mono/servers/sandrun-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
)

// The retention cutoffs are 720 elapsed hours (30 days), not an interval of 30
// days, because PostgreSQL subtracts an interval of days on the calendar of the
// session time zone. In a zone with a daylight-saving transition, that makes the
// cutoff an hour early or late. An interval of hours gives the same cutoff in
// every session time zone.
const (
	// endedRequestsRetentionSQL deletes ended requests more than 30 days after
	// their end time, unless a vendor claim is still held. The poller and
	// organization teardown need the request to release a held claim.
	// Migration 00005_agent_claims.sql stores ClaimHeld as state 1.
	endedRequestsRetentionSQL = `
		DELETE FROM requests
		WHERE end_time < $1::timestamptz - interval '720 hours'
		  AND NOT EXISTS (
			SELECT 1 FROM agent_claims
			WHERE agent_claims.request_id = requests.request_id AND agent_claims.state = 1
		  )`
	// endedRunnersRetentionSQL deletes ended runners more than 30 days after
	// their end time, unless their sandbox still has to be cleaned up.
	endedRunnersRetentionSQL = "DELETE FROM runners WHERE end_time < $1::timestamptz - interval '720 hours' AND NOT sandbox_cleanup"
)

// Register mounts WorkService, registers the lease components, the daily
// retention of ended requests and runners (30 days) and the clean-up hooks
// of OwnSand link removal, runner profile deletion and organization
// deletion, and returns the engine for the adapters of later layers.
func Register(r *app.Registry, links *link.Links, profiles *profile.Profiles, m *metrics.Metrics, timing Timing, watch WatchQueueTiming) *Engine {
	e := New(r.Service, links, profiles, m, timing)
	watch = WatchQueueTiming{
		StreamsPerUser: cmp.Or(watch.StreamsPerUser, watchStreamsPerUser),
		Keepalive:      cmp.Or(watch.Keepalive, watchKeepalive),
		Lifetime:       cmp.Or(watch.Lifetime, watchLifetime),
		WriteGrace:     cmp.Or(watch.WriteGrace, watchWriteGrace),
		Poll:           cmp.Or(watch.Poll, watchPoll),
		Now:            watch.Now,
	}
	if watch.Now == nil {
		watch.Now = time.Now
	}
	h := &Handler{e: e, watch: watch}
	opts := r.HandlerOptions()
	path, handler := sandrunv1connect.NewWorkServiceHandler(h, opts...)
	r.Handle(path, handler)
	r.Handle(sandrunv1connect.WorkServiceWatchQueueProcedure, h.withWatchQueueDeadline(handler, connect.NewErrorWriter(opts...)))
	r.AddLeaseComponent(lease.ComponentFunc{ComponentName: "dispatcher", RunFunc: e.RunDispatcher})
	r.AddLeaseComponent(lease.ComponentFunc{ComponentName: "runner_reconciler", RunFunc: e.RunReconciler})
	r.AddLeaseComponent(lease.ComponentFunc{ComponentName: "work_gauges", RunFunc: e.RunGauges})
	r.AddDailyJob(jobs.SQLJob(r.Service.DB, "ended_requests", endedRequestsRetentionSQL))
	r.AddDailyJob(jobs.SQLJob(r.Service.DB, "ended_runners", endedRunnersRetentionSQL))

	links.OnRemoval(link.RemovalHook{
		Name: "work",
		Prepare: func(ctx context.Context, orgID string) error {
			return e.cleanUpOrganizationRunners(ctx, orgID, DeleteOwnSandUnlink)
		},
		InTx: func(ctx context.Context, tx pgx.Tx, orgID string) (func(context.Context), error) {
			ended, err := e.endOpenTx(ctx, tx, orgID, "", RequestEnd{State: reqCanceled, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED})
			if err != nil {
				return nil, err
			}
			return func(ctx context.Context) { e.releaseClaims(ctx, ended) }, nil
		},
	})
	profiles.OnDeletion(profile.DeletionHook{
		Name:  "work",
		Claim: e.claimProfileWorkTx,
		Prepare: func(ctx context.Context, orgID, profileID string) error {
			// Only runners that are already DELETING, from the claim or an
			// earlier attempt, so a retry resumes a sandbox deletion after a
			// nonterminal OwnSand response. A runner that arrives later is
			// ended by InTx, after its own membership recheck.
			return e.cleanUpRunners(ctx, orgID, DeleteCleanUp, func(r *Runner) bool {
				return r.ProfileID == profileID && r.State == runDeleting
			})
		},
		InTx: e.deleteProfileWorkTx,
	})
	r.OnOrganizationDeletion(api.OrganizationDeletionHook{
		Name: "work",
		Prepare: func(ctx context.Context, d api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
			claim, err := links.ClaimOrganizationRemoval(ctx, d)
			if err != nil {
				return api.OrganizationDeletionSteps{}, err
			}
			cleanupCtx, stop := links.WatchRemoval(ctx, claim)
			abort := func(ctx context.Context) {
				stop()
				links.ReleaseRemoval(ctx, claim)
			}
			if claim.HasLink() {
				if err := e.cleanUpOrganizationRunners(cleanupCtx, d.OrganizationID, DeleteCleanUp); err != nil {
					abort(ctx)
					return api.OrganizationDeletionSteps{}, err
				}
			}
			var ended []*Request
			return api.OrganizationDeletionSteps{
				PrepareContext: cleanupCtx,
				Abort:          abort,
				InTx: func(ctx context.Context, tx pgx.Tx) error {
					if err := links.CheckRemoval(cleanupCtx, tx, claim); err != nil {
						return err
					}
					if err := stop(); err != nil {
						return err
					}
					var err error
					ended, err = e.endOpenTx(ctx, tx, d.OrganizationID, "", RequestEnd{State: reqCanceled, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER})
					if err != nil {
						return err
					}
					return e.checkNoPendingCleanupTx(ctx, tx, d.OrganizationID)
				},
				AfterCommit: func(ctx context.Context) {
					e.releaseClaims(ctx, ended)
				},
			}, nil
		},
	})
	return e
}

// claimProfileWorkTx marks the runners of a profile that are not busy and are
// unbound or wait for work as DELETING, and ends their requests. The caller
// holds the profile lock. The sandbox deletion follows the commit.
func (e *Engine) claimProfileWorkTx(ctx context.Context, tx pgx.Tx, orgID, profileID string) (func(context.Context), error) {
	// GitHub can bind a waiting runner while holding its request lock.
	// Lock queued requests before runners to use the same order.
	if _, err := tx.Exec(ctx, "SELECT 1 FROM requests WHERE organization_id = $1 AND runner_profile_id = $2 AND state = $3 ORDER BY request_id FOR UPDATE",
		orgID, profileID, int16(reqQueued)); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT runner_id::text FROM runners WHERE organization_id = $1 AND runner_profile_id = $2
		AND state = ANY($3) AND state <> $4 AND (request_id IS NULL OR state = $5) ORDER BY runner_id FOR UPDATE`,
		orgID, profileID, openRunnerStates, int16(runBusy), int16(runWaiting))
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var deletions []*Deletion
	for _, id := range ids {
		d, err := e.DeleteRunnerTx(ctx, tx, orgID, id, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP, DeleteCleanUp)
		if err != nil {
			return nil, err
		}
		if d != nil {
			deletions = append(deletions, d)
		}
	}
	return func(ctx context.Context) {
		for _, d := range deletions {
			// Claim releases are quick and must complete, so they ignore
			// cancellation.
			if d.ended != nil && d.prevReq != reqRunning {
				e.releaseClaim(context.WithoutCancel(ctx), d.ended)
			}
			e.kickRunner(d.runner.ID)
			e.Kick(orgID)
		}
	}, nil
}

func (e *Engine) deleteProfileWorkTx(ctx context.Context, tx pgx.Tx, orgID, profileID string) (func(context.Context), error) {
	// GitHub can bind a waiting runner while holding its request lock.
	// Lock queued requests before runners to use the same order.
	ended, err := e.endQueuedTx(ctx, tx, orgID, profileID, RequestEnd{State: reqCanceled, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED})
	if err != nil {
		return nil, err
	}
	// The profile lock excludes new reservations. Mark the runners that
	// arrived after Prepare, and check their eligibility under their locks.
	rows, err := tx.Query(ctx, `SELECT runner_id::text FROM runners WHERE organization_id = $1 AND runner_profile_id = $2
		AND ((request_id IS NULL AND state IN ($3, $4, $5)) OR state = $6) ORDER BY runner_id FOR UPDATE`,
		orgID, profileID, int16(runCreating), int16(runPrep), int16(runWarm), int16(runWaiting))
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var deletions []*Deletion
	for _, id := range ids {
		d, err := e.DeleteRunnerTx(ctx, tx, orgID, id, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP, DeleteCleanUp)
		if err != nil {
			return nil, err
		}
		deletions = append(deletions, d)
	}
	return func(ctx context.Context) {
		// Claim releases are quick and must complete, so they ignore
		// cancellation. The inline sandbox deletions stop when the profile
		// deletion request ends: the committed DELETING runners keep their
		// state and the reconciler finishes them.
		for _, r := range ended {
			e.releaseClaim(context.WithoutCancel(ctx), r)
		}
		for _, d := range deletions {
			if ctx.Err() != nil {
				return
			}
			e.FinishDeletionScoped(ctx, d)
		}
	}, nil
}

func (e *Engine) releaseClaims(ctx context.Context, requests []*Request) {
	for _, r := range requests {
		if r.State == reqCanceled {
			e.releaseClaim(ctx, r)
		}
	}
}

// cleanUpOrganizationRunners runs before the organization loses its OwnSand
// key. List pending terminal work after cleaning open runners because an open
// runner can fail to start during cleanup.
func (e *Engine) cleanUpOrganizationRunners(ctx context.Context, orgID string, cause DeleteCause) error {
	if err := e.cleanUpRunners(ctx, orgID, cause, func(*Runner) bool { return true }); err != nil {
		return err
	}
	rows, err := e.svc.DB.Pool.Query(ctx, "SELECT runner_id::text FROM runners WHERE organization_id = $1 AND sandbox_cleanup AND state IN ($2, $3)",
		orgID, int16(runDeleted), int16(runFailed))
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		if err := api.CheckTeardown(ctx); err != nil {
			return err
		}
		if err := e.cleanUpEnded(ctx, id, orgID); err != nil {
			errs = append(errs, fmt.Errorf("clean up sandbox of ended runner %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// checkNoPendingCleanupTx fails the final organization-deletion transaction
// when a runner of the organization still has cleanup work. A late JIT result
// can commit the cleanup mark and the GitHub registration ID after
// cleanUpOrganizationRunners listed the terminal runners, and the cascade of
// the organization would delete the runner and registration rows that the
// reconciler needs to retry the removal. The registration transaction holds
// the runner row until it commits, so locking the rows here waits for it and
// reads the committed mark; a later registration transaction waits for this
// one and then fails on the deleted runner. The error is retryable and keeps
// the organization and its cleanup records; a retry runs the cleanup again.
func (e *Engine) checkNoPendingCleanupTx(ctx context.Context, tx pgx.Tx, orgID string) error {
	rows, err := tx.Query(ctx, "SELECT sandbox_cleanup FROM runners WHERE organization_id = $1 ORDER BY runner_id FOR UPDATE", orgID)
	if err != nil {
		return err
	}
	marks, err := pgx.CollectRows(rows, pgx.RowTo[bool])
	if err != nil {
		return err
	}
	pending := 0
	for _, mark := range marks {
		if mark {
			pending++
		}
	}
	if pending > 0 {
		e.svc.Logger.WarnContext(ctx, "organization_deletion_runner_cleanup_pending", slog.String("organization_id", orgID), slog.Int("runners", pending))
		return api.ErrUnavailable("a runner still has cleanup work pending; retry the organization deletion later")
	}
	return nil
}

// cleanUpRunners marks matching open runners DELETING (CLEAN_UP) and
// applies the request outcome for cause before it deletes each sandbox.
// It fails when a sandbox cannot be deleted, so the caller keeps the OwnSand key.
func (e *Engine) cleanUpRunners(ctx context.Context, orgID string, cause DeleteCause, match func(*Runner) bool) error {
	runners, err := e.openRunners(ctx, orgID)
	if err != nil {
		return err
	}
	client, lk, cerr := e.links.ClientForRemoval(ctx, orgID)
	var errs []error
	for _, r := range runners {
		if !match(r) {
			continue
		}
		if err := api.CheckTeardown(ctx); err != nil {
			return err
		}
		r, err := e.deleteRunnerMatching(ctx, context.WithoutCancel(ctx), orgID, r.ID, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP, cause, match)
		if err != nil {
			if isCode(err, connect.CodeNotFound) {
				// OwnSand rejected the creation and the dispatcher removed
				// the reservation after the list.
				continue
			}
			errs = append(errs, err)
			continue
		}
		if r == nil {
			continue
		}
		if err := e.removeRegistration(ctx, r); err != nil {
			errs = append(errs, fmt.Errorf("remove the registration of runner %s: %w", r.ID, err))
			continue
		}
		if cerr != nil {
			errs = append(errs, cerr)
			continue
		}
		id := r.SandboxID
		if id == "" {
			// The CreateSandbox response may be lost or still in flight.
			var ok bool
			if id, ok = e.resolveCreate(ctx, client, lk.CredentialRevision, r); !ok {
				errs = append(errs, fmt.Errorf("resolve the sandbox creation of runner %s", r.ID))
				continue
			}
		}
		if id != "" {
			if err := api.CheckTeardown(ctx); err != nil {
				return err
			}
			if err := e.deleteSandboxAttempt(ctx, client, id); err != nil && !rejected(err, connect.CodeNotFound) &&
				(!rejected(err, connect.CodeUnauthenticated) || !e.keyRejectionFinal(ctx, orgID, lk.CredentialRevision)) {
				// A key that OwnSand rejected on the wire cannot delete the
				// sandbox; its idle_ttl ends it. An intermediary's HTTP 401
				// or the rejection of a key that an admin replaced meanwhile
				// keeps the deletion pending.
				errs = append(errs, fmt.Errorf("delete sandbox of runner %s: %w", r.ID, err))
				continue
			}
		}
		if err := api.CheckTeardown(ctx); err != nil {
			return err
		}
		if err := e.finishDelete(ctx, r.ID); err != nil {
			// The runner stays DELETING with its end reason. The caller keeps
			// the link or profile, and a retry finishes it.
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// endQueuedTx ends the QUEUED requests of an organization (of one profile
// when profileID is set).
func (e *Engine) endQueuedTx(ctx context.Context, tx pgx.Tx, orgID, profileID string, end RequestEnd) ([]*Request, error) {
	return e.endWhereTx(ctx, tx, orgID, profileID, []int16{int16(reqQueued)}, end)
}

// endOpenTx ends every open request of an organization: QUEUED ones with
// end, and started ones (including the pause states of a dev session) whose
// runner the clean-up deleted with the adapter's deletion outcome. It also ends
// the runner rows that remain.
func (e *Engine) endOpenTx(ctx context.Context, tx pgx.Tx, orgID, profileID string, end RequestEnd) ([]*Request, error) {
	out, err := e.endWhereTx(ctx, tx, orgID, profileID, []int16{int16(reqQueued)}, end)
	if err != nil {
		return nil, err
	}
	rest, err := e.endWhereTx(ctx, tx, orgID, profileID, startedRequestStates,
		RequestEnd{State: reqFailed, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED})
	if err != nil {
		return nil, err
	}
	// A runner that is already DELETING keeps the end reason of its deletion.
	if _, err := tx.Exec(ctx, "UPDATE runners SET end_reason = CASE WHEN state = $6 THEN end_reason ELSE $3 END, state = $2, end_time = $4, update_time = $4 WHERE organization_id = $1 AND state = ANY($5)",
		orgID, int16(runDeleted), int16(sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP), e.svc.NowUTC(), openRunnerStates, int16(runDeleting)); err != nil {
		return nil, err
	}
	return append(out, rest...), nil
}

func (e *Engine) endWhereTx(ctx context.Context, tx pgx.Tx, orgID, profileID string, states []int16, end RequestEnd) ([]*Request, error) {
	rows, err := tx.Query(ctx, "SELECT request_id::text FROM requests WHERE organization_id = $1 AND ($2 = '' OR runner_profile_id::text = $2) AND state = ANY($3) ORDER BY request_id FOR UPDATE",
		orgID, profileID, states)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var out []*Request
	for _, id := range ids {
		r, _, err := e.endRequestTx(ctx, tx, id, end)
		if err != nil {
			return nil, err
		}
		if r != nil {
			out = append(out, r)
		}
	}
	return out, nil
}
