// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
)

// RunDispatcher is the dispatcher lease component. It runs a pass for an
// organization when Kick names it and a pass for every organization with
// queued requests or warm runner profiles at least every PassInterval.
func (e *Engine) RunDispatcher(ctx context.Context) error {
	t := time.NewTicker(e.timing.PassInterval)
	defer t.Stop()
	e.passAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case orgID := <-e.kicks:
			e.Pass(ctx, orgID)
		case <-t.C:
			e.passAll(ctx)
		}
	}
}

func (e *Engine) passAll(ctx context.Context) {
	rows, err := e.queryWorkIDs(ctx, `SELECT organization_id::text FROM requests WHERE state = $1
		UNION SELECT organization_id::text FROM runner_profiles WHERE warm_count > 0 AND guest_os <> $3
		UNION SELECT organization_id::text FROM runners WHERE state = $2`, int16(reqQueued), int16(runWarm), int16(profile.UnavailableGuestOS))
	var orgs []string
	if err == nil {
		orgs, err = pgx.CollectRows(rows, pgx.RowTo[string])
	}
	if err != nil {
		if ctx.Err() == nil {
			e.svc.Logger.WarnContext(ctx, "dispatcher_list_failed", slog.Any("error", err))
		}
		return
	}
	for _, org := range orgs {
		if ctx.Err() != nil {
			return
		}
		e.Pass(ctx, org)
	}
}

// Pass runs one dispatcher pass for an organization: it ends the requests
// whose maximum queue wait ended, dispatches the uncovered requests in queue
// order and creates warm runners when no request is uncovered.
func (e *Engine) Pass(ctx context.Context, orgID string) {
	if err := e.pass(ctx, orgID); err != nil && ctx.Err() == nil {
		e.svc.Logger.WarnContext(ctx, "dispatcher_pass_failed", slog.String("organization_id", orgID), slog.Any("error", err))
	}
}

func (e *Engine) pass(ctx context.Context, orgID string) error {
	if err := e.failUnsupportedQueued(ctx, orgID); err != nil {
		return err
	}
	if err := e.expire(ctx, orgID); err != nil {
		return err
	}
	lk, ok, err := e.links.Get(ctx, e.svc.DB.Pool, orgID)
	if err != nil || !ok || !lk.Dispatchable() {
		return err
	}
	client, activeLink, err := e.links.Client(ctx, orgID)
	if err != nil {
		return err
	}
	profiles, err := e.profiles.ListAll(ctx, e.svc.DB.Pool, orgID)
	if err != nil {
		return err
	}
	byID := map[string]*profile.Profile{}
	for _, p := range profiles {
		byID[p.ID] = p
	}
	queued, err := e.queue(ctx, orgID)
	if err != nil {
		return err
	}
	runners, err := e.openRunners(ctx, orgID)
	if err != nil {
		return err
	}
	// A correction can make a profile eligible while its old runners still
	// have an unsupported guest. Keep bound reservations in coverage until
	// their driver ends them, but do not offer unbound runners to new work.
	runners = slices.DeleteFunc(runners, func(r *Runner) bool {
		return r.RequestID == "" && !profile.GuestOSAvailable(r.GuestOS)
	})
	uncovered := e.uncovered(queued, runners)
	reclaimed := false
	for _, req := range uncovered {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p := byID[req.ProfileID]
		a := e.adapters[req.Kind]
		if p == nil || a == nil || !profile.GuestOSAvailable(p.GuestOS) {
			// A deleted profile's requests end in its deletion hook; a kind
			// without an adapter waits until its maximum queue wait.
			continue
		}
		if a.BindsAtDispatch() {
			if warm := oldestWarm(runners, p.ID); warm != nil {
				outcome, err := e.assignWarm(ctx, req, warm)
				if err != nil {
					e.svc.Logger.WarnContext(ctx, "dispatch_assign_failed", slog.String("request_id", req.ID), slog.Any("error", err))
				}
				switch outcome {
				case warmLinkIneligible:
					return nil
				case warmBound:
					warm.RequestID = req.ID
				case warmUnavailable:
					runners = slices.DeleteFunc(runners, func(r *Runner) bool { return r == warm })
				}
				continue
			}
		}
		res := e.createRunner(ctx, client, p, req, req.PoolKey, activeLink.CredentialRevision)
		if res == createLinkChanged || res == createProfileChanged {
			// The next pass reloads the link, profiles and queue.
			return nil
		}
		if res == createUnavailable && !reclaimed {
			reclaimed = e.reclaimWarm(ctx, queued, runners, p.ID)
		}
		if res == createStalled {
			// OwnSand did not answer in time: end this organization's pass,
			// so one stalled organization delays the others at most by one
			// CreateTimeout per pass. The driver repeats the call.
			return nil
		}
	}
	if len(uncovered) > 0 {
		return nil
	}
	// No uncovered request: fill the warm counts.
	for _, p := range profiles {
		if err := ctx.Err(); err != nil {
			return err
		}
		a := e.adapters[p.Kind]
		if a == nil || p.WarmCount == 0 || !profile.GuestOSAvailable(p.GuestOS) {
			continue
		}
		if !a.BindsAtDispatch() {
			if e.fillPoolWarm(ctx, client, a, p, activeLink.CredentialRevision, queued, runners) == createStalled {
				return nil
			}
			continue
		}
		idle := 0
		for _, r := range runners {
			if r.ProfileID == p.ID && r.RequestID == "" && (r.State == runCreating || r.State == runPrep || r.State == runWarm) {
				idle++
			}
		}
		for ; idle < int(p.WarmCount); idle++ {
			res := e.createRunner(ctx, client, p, nil, "", activeLink.CredentialRevision)
			if res == createStalled {
				return nil
			}
			if res != createOK && res != createStoreFailed {
				break
			}
		}
	}
	return nil
}

// fillPoolWarm keeps the warm count of a profile of a kind without
// BindsAtDispatch in each runner pool that its WarmPooler lists. Every
// request is covered when it runs, so a pool's runners in CREATING,
// PREPARING or WAITING_FOR_WORK without a request beyond its QUEUED
// requests are its warm runners. A runner with a failed sandbox ID write
// still counts toward the warm total. Other failures end fill for this
// profile and return their result to the dispatcher.
func (e *Engine) fillPoolWarm(ctx context.Context, client ownsandclient.Client, a Adapter, p *profile.Profile, linkRevision string, queued []*Request, runners []*Runner) createResult {
	wp, ok := a.(WarmPooler)
	if !ok {
		return createSkipped
	}
	pools, err := wp.WarmPools(ctx, p.OrganizationID)
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "dispatch_warm_pools_failed", slog.String("organization_id", p.OrganizationID), slog.Any("error", err))
		return createSkipped
	}
	for _, pool := range pools {
		idle := 0
		for _, r := range runners {
			if r.ProfileID == p.ID && r.PoolKey == pool && r.RequestID == "" && !r.surplusRemovalPending && (r.State == runCreating || r.State == runPrep || r.State == runWaiting) {
				idle++
			}
		}
		for _, q := range queued {
			if q.ProfileID == p.ID && q.PoolKey == pool {
				idle--
			}
		}
		for ; idle < int(p.WarmCount); idle++ {
			res := e.createRunner(ctx, client, p, nil, pool, linkRevision)
			if res != createOK && res != createStoreFailed {
				return res
			}
		}
	}
	return createOK
}

// failUnsupportedQueued ends work even if the link cannot dispatch or a
// pending reservation covers the request. Recheck eligibility under the profile
// lock so a concurrent profile correction or deletion can take effect.
func (e *Engine) failUnsupportedQueued(ctx context.Context, orgID string) error {
	rows, err := e.queryWorkIDs(ctx, `SELECT r.request_id::text, r.runner_profile_id::text
		FROM requests r JOIN runner_profiles p USING (organization_id, runner_profile_id)
		WHERE r.organization_id = $1 AND r.state = $2 AND p.guest_os = $3`,
		orgID, int16(reqQueued), int16(profile.UnavailableGuestOS))
	if err != nil {
		return err
	}
	type candidate struct{ RequestID, ProfileID string }
	candidates, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (candidate, error) {
		var c candidate
		err := row.Scan(&c.RequestID, &c.ProfileID)
		return c, err
	})
	if err != nil {
		return err
	}
	for _, c := range candidates {
		var ended *Request
		err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
			if err := profile.LockShare(ctx, tx, orgID, c.ProfileID); err != nil {
				return err
			}
			p, err := e.profiles.Get(ctx, tx, orgID, c.ProfileID)
			if err != nil || profile.GuestOSAvailable(p.GuestOS) {
				return err
			}
			req, err := e.LockRequest(ctx, tx, c.RequestID)
			if err != nil || req.State != reqQueued {
				return err
			}
			ended, _, err = e.endRequestTx(ctx, tx, req.ID, RequestEnd{
				State: reqFailed, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_UNSUPPORTED_GUEST_OS,
			})
			return err
		})
		if isCode(err, connect.CodeNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if ended != nil {
			e.releaseClaim(ctx, ended)
		}
	}
	return nil
}

// expire ends the QUEUED requests whose maximum queue wait ended.
func (e *Engine) expire(ctx context.Context, orgID string) error {
	rows, err := e.queryWorkIDs(ctx, "SELECT request_id::text FROM requests WHERE organization_id = $1 AND state = $2 AND queue_deadline <= $3",
		orgID, int16(reqQueued), e.svc.NowUTC())
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		var ended *Request
		err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
			r, err := e.LockRequest(ctx, tx, id)
			if err != nil {
				return err
			}
			ended, err = e.expireQueuedTx(ctx, tx, r)
			return err
		})
		if err != nil {
			return err
		}
		if ended != nil {
			e.releaseClaim(ctx, ended)
		}
	}
	return nil
}

// expireQueuedTx ends a locked request if it is still queued at its deadline.
// The caller releases the returned request's claim after commit.
func (e *Engine) expireQueuedTx(ctx context.Context, tx pgx.Tx, req *Request) (*Request, error) {
	if req.State != reqQueued || e.svc.NowUTC().Before(req.QueueDeadline) {
		return nil, nil
	}
	ended, _, err := e.endRequestTx(ctx, tx, req.ID, RequestEnd{State: reqExpired, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT})
	return ended, err
}

// queue returns the QUEUED requests in queue order: priority (HIGH first),
// queue time (oldest first), request ID.
func (e *Engine) queue(ctx context.Context, orgID string) ([]*Request, error) {
	rows, err := e.svc.DB.Pool.Query(ctx, "SELECT "+requestColumns+` FROM requests WHERE organization_id = $1 AND state = $2
		ORDER BY priority, queue_time, request_id`, orgID, int16(reqQueued))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Request
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (e *Engine) openRunners(ctx context.Context, orgID string) ([]*Runner, error) {
	rows, err := e.svc.DB.Pool.Query(ctx, "SELECT "+runnerColumns+" FROM runners WHERE organization_id = $1 AND state = ANY($2) ORDER BY create_time, runner_id",
		orgID, openRunnerStates)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Runner
	for rows.Next() {
		r, err := scanRunner(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// uncovered returns the queued requests that no runner covers, in queue
// order. A request of a binding kind is covered only by its own runner, so
// every QUEUED one is uncovered. For the other kinds, the oldest QUEUED
// requests of a runner pool count as covered while the pool has as many
// runners in CREATING, PREPARING or WAITING_FOR_WORK.
func (e *Engine) uncovered(queued []*Request, runners []*Runner) []*Request {
	pools := map[string]int{}
	for _, r := range runners {
		a := e.adapters[r.Kind]
		if a == nil || a.BindsAtDispatch() || r.RequestID != "" || r.surplusRemovalPending {
			continue
		}
		if r.State == runCreating || r.State == runPrep || r.State == runWaiting {
			pools[r.ProfileID+"\x00"+r.PoolKey]++
		}
	}
	// Coverage goes to the oldest requests of a pool, not to the queue
	// order across priorities.
	byAge := append([]*Request(nil), queued...)
	sort.SliceStable(byAge, func(i, j int) bool {
		if !byAge[i].QueueTime.Equal(byAge[j].QueueTime) {
			return byAge[i].QueueTime.Before(byAge[j].QueueTime)
		}
		return byAge[i].ID < byAge[j].ID
	})
	covered := map[string]bool{}
	for _, r := range runners {
		// A QUEUED request whose runner is being created is taken.
		if r.RequestID != "" {
			covered[r.RequestID] = true
		}
	}
	for _, req := range byAge {
		a := e.adapters[req.Kind]
		if a == nil || a.BindsAtDispatch() {
			continue
		}
		key := req.ProfileID + "\x00" + req.PoolKey
		if pools[key] > 0 {
			pools[key]--
			covered[req.ID] = true
		}
	}
	var out []*Request
	for _, req := range queued {
		if !covered[req.ID] {
			out = append(out, req)
		}
	}
	return out
}

func oldestWarm(runners []*Runner, profileID string) *Runner {
	for _, r := range runners {
		if idleWarmForProfile(r, profileID) {
			return r
		}
	}
	return nil
}

func idleWarmForProfile(r *Runner, profileID string) bool {
	return r.ProfileID == profileID && r.State == runWarm && r.RequestID == ""
}

type warmAssignment int

const (
	warmUnavailable warmAssignment = iota
	warmAvailable
	warmBound
	warmLinkIneligible
)

// assignWarm reports whether the pass can continue and use the runner.
func (e *Engine) assignWarm(ctx context.Context, req *Request, warm *Runner) (warmAssignment, error) {
	var start bindingResult
	var commitAttempted bool
	outcome := warmUnavailable
	err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) (err error) {
		defer func() { commitAttempted = err == nil }()
		if err := api.LockOrganizationShare(ctx, tx, req.OrganizationID); err != nil {
			return err
		}
		// Hold the link lock through binding so teardown either prevents
		// the binding or sees it when it starts runner cleanup.
		var state int16
		var removing bool
		err = tx.QueryRow(ctx, "SELECT state, removing FROM ownsand_links WHERE organization_id = $1 FOR SHARE", req.OrganizationID).Scan(&state, &removing)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if errors.Is(err, pgx.ErrNoRows) || removing || sandrunv1.OwnSandLinkState(state) != sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE {
			outcome = warmLinkIneligible
			return nil
		}
		if err := profile.LockShare(ctx, tx, req.OrganizationID, warm.ProfileID); err != nil {
			if isCode(err, connect.CodeNotFound) {
				return nil
			}
			return err
		}
		r, err := e.lockRunner(ctx, tx, warm.ID)
		if err != nil || !idleWarmForProfile(r, warm.ProfileID) {
			return err
		}
		start, err = e.bindStartTx(ctx, tx, r, req.ID)
		outcome = warmAvailable
		return err
	})
	if err != nil {
		// pgx can return a retryable "conn closed" error after losing
		// the COMMIT reply. Only a server rejection settles the outcome.
		if commitAttempted && !db.CommitRejected(err) {
			return warmUnavailable, err
		}
		// This transaction could not bind the runner. Check whether the
		// runner is still eligible before another request tries to lock it.
		r, readErr := e.GetRunner(ctx, e.svc.DB.Pool, req.OrganizationID, warm.ID)
		if readErr != nil {
			return warmUnavailable, errors.Join(err, readErr)
		}
		if idleWarmForProfile(r, warm.ProfileID) {
			return warmAvailable, err
		}
		return warmUnavailable, err
	}
	if start.expired != nil {
		e.releaseClaim(ctx, start.expired)
	}
	if start.bound {
		e.kickRunner(warm.ID)
		return warmBound, nil
	}
	return outcome, nil
}

type createResult int

const (
	createOK createResult = iota
	// OwnSand returned a sandbox, but its ID could not be stored. The
	// reservation remains and its driver retries on the normal poll.
	createStoreFailed
	createUnavailable
	createFailed
	createSkipped
	createWarmDeferred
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

// sandboxRequest builds the CreateSandbox request of a runner: no device
// ID, the profile's source, resources, network and TTLs, and the SandRun
// labels.
func sandboxRequest(p *profile.Profile, r *Runner) *ownsandv1.CreateSandboxRequest {
	req := &ownsandv1.CreateSandboxRequest{
		IdempotencyKey: r.IdempotencyKey,
		Source:         &ownsandv1.SandboxSource{},
		Resources:      &ownsandv1.Resources{VcpuCount: p.Resources.VCPUCount, MemoryMib: p.Resources.MemoryMiB, DiskGib: p.Resources.DiskGiB},
		IdleTtl:        durationpb.New(p.IdleTTL),
		MaxTtl:         durationpb.New(p.MaxTTL),
		Network:        &ownsandv1.Network{Mode: ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND},
		Labels: map[string]string{
			ownsandclient.LabelOrganizationID: r.OrganizationID, ownsandclient.LabelRunnerID: r.ID, ownsandclient.LabelRunnerProfileID: p.ID,
		},
	}
	if p.TemplateID != "" {
		req.Source.Source = &ownsandv1.SandboxSource_TemplateId{TemplateId: p.TemplateID}
	} else {
		req.Source.Source = &ownsandv1.SandboxSource_BaseImage{BaseImage: profile.OwnSandBaseImage(p.BaseImage)}
	}
	return req
}

// createRunner stores a new runner with its idempotency key, binds the
// request for binding kinds, and calls CreateSandbox. linkRevision is the
// credential revision of client. req is nil for a warm runner. pool is the
// runner pool of a kind without BindsAtDispatch.
func (e *Engine) createRunner(ctx context.Context, client ownsandclient.Client, p *profile.Profile, req *Request, pool, linkRevision string) createResult {
	if !profile.GuestOSAvailable(p.GuestOS) {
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
	// result before the driver can retry. A duplicate rejection can bind
	// a queued request to the runner that already failed its start.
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
	createReq, err := proto.MarshalOptions{Deterministic: true}.Marshal(sreq)
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "dispatch_create_runner_failed", slog.String("organization_id", p.OrganizationID), slog.Any("error", err))
		return createFailed
	}
	err = e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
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
			if bind {
				// The request stays QUEUED until OwnSand creates the sandbox.
				// The bound runner keeps the next pass from dispatching it again.
				r.RequestID = req.ID
			}
		}
		now := e.svc.NowUTC()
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
	if errors.Is(err, errWarmDeferred) {
		return createWarmDeferred
	}
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "dispatch_create_runner_failed", slog.String("organization_id", p.OrganizationID), slog.Any("error", err))
		return createFailed
	}
	stored = true
	sb, err := e.createSandbox(ctx, client, sreq)
	res := e.applyCreate(ctx, r, sb, err)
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
func (e *Engine) applyCreate(ctx context.Context, r *Runner, sb *ownsandv1.Sandbox, err error) createResult {
	var start bindingResult
	switch {
	case err == nil:
		uerr := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, "UPDATE runners SET ownsand_sandbox_id = $2, ownsand_device_id = $3, update_time = $4 WHERE runner_id = $1 AND ownsand_sandbox_id IS NULL",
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
			start, err = e.bindStartTx(ctx, tx, cur, cur.RequestID)
			return err
		})
		if uerr != nil {
			// The driver repeats CreateSandbox with the same key and gets
			// the same sandbox.
			e.svc.Logger.WarnContext(ctx, "runner_sandbox_store_failed", slog.String("runner_id", r.ID), slog.Any("error", uerr))
			return createStoreFailed
		}
		if start.expired != nil {
			e.releaseClaim(ctx, start.expired)
		}
		e.ensureDriver(r.ID)
		e.kickRunner(r.ID)
		return createOK
	case rejected(err, connect.CodeUnavailable):
		// No device has free capacity: the sandbox does not exist, so the
		// runner is removed and its request returns to the queue.
		e.dropRunner(ctx, r, sandrunv1.RequestEndReason_REQUEST_END_REASON_UNSPECIFIED)
		return createUnavailable
	case rejected(err, connect.CodeFailedPrecondition):
		// No device in the OwnSand organization is eligible for the profile.
		e.dropRunner(ctx, r, sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE)
		return createFailed
	case rejected(err, connect.CodeInvalidArgument), rejected(err, connect.CodeNotFound), rejected(err, connect.CodePermissionDenied):
		// OwnSand rejected the request (for example, an unknown template):
		// a start failure that counts as an attempt.
		berr := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
			var err error
			start, err = e.bindStartTx(ctx, tx, r, r.RequestID)
			return err
		})
		if berr != nil {
			e.svc.Logger.WarnContext(ctx, "runner_update_failed", slog.String("runner_id", r.ID), slog.Any("error", berr))
		} else if start.expired != nil {
			e.releaseClaim(ctx, start.expired)
		}
		e.startFailed(ctx, r, createSandboxRejected)
		return createFailed
	default:
		// The response may be lost: the runner stays CREATING with its key,
		// and its driver repeats the call.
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
// capacity rejection it removes the runner. Other rejections record the
// failure and end any demand that is still queued. A no-device rejection
// also backs off warm fill.
func (e *Engine) dropRunner(ctx context.Context, r *Runner, reason sandrunv1.RequestEndReason) {
	failed := reason != sandrunv1.RequestEndReason_REQUEST_END_REASON_UNSPECIFIED
	noDevice := reason == sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE
	var ended *Request
	err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		if noDevice {
			if err := lockWarmOutcomeProfile(ctx, tx, r); err != nil {
				return err
			}
		}
		if failed && r.sponsorRequestID != "" {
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
		cur, err := e.lockRunner(ctx, tx, r.ID)
		if err != nil || cur.State != runCreating {
			return err
		}
		if !failed {
			_, err := tx.Exec(ctx, "DELETE FROM runners WHERE runner_id = $1", r.ID)
			return err
		}
		if _, err := e.setRunnerTx(ctx, tx, r.ID, []sandrunv1.RunnerState{runCreating}, runFailed, "end_reason = $4, sandbox_cleanup = $5",
			int16(sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED), cur.SandboxID != ""); err != nil {
			return err
		}
		requestID := cur.RequestID
		if requestID == "" {
			requestID = cur.sponsorRequestID
		}
		if requestID == "" {
			if noDevice && cur.warmProfileRevision != "" {
				// Device eligibility can change without a profile or link edit.
				_, err := e.recordWarmFailure(ctx, tx, cur, false)
				return err
			}
			return nil
		}
		req, err := e.LockRequest(ctx, tx, requestID)
		if isCode(err, connect.CodeNotFound) {
			// Request retention can remove the sponsor while a runner is
			// still retrying creation.
			return nil
		}
		if err != nil || req.State != reqQueued {
			return err
		}
		if noDevice {
			ended, err = e.expireQueuedTx(ctx, tx, req)
			if err != nil || ended != nil {
				return err
			}
		}
		ended, _, err = e.endRequestTx(ctx, tx, requestID, RequestEnd{State: reqFailed, Reason: reason})
		return err
	})
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "dispatch_drop_runner_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		return
	}
	if ended != nil {
		e.releaseClaim(ctx, ended)
	}
}

type bindingResult struct {
	bound   bool
	expired *Request
}

// bindStartTx checks the locked request's deadline before binding a runner
// or counting a start attempt. The caller releases an expired request's
// claim after commit.
func (e *Engine) bindStartTx(ctx context.Context, tx pgx.Tx, r *Runner, requestID string) (bindingResult, error) {
	if requestID == "" {
		return bindingResult{}, nil
	}
	req, err := e.LockRequest(ctx, tx, requestID)
	if err != nil || req.State != reqQueued {
		return bindingResult{}, err
	}
	expired, err := e.expireQueuedTx(ctx, tx, req)
	if err != nil || expired != nil {
		return bindingResult{expired: expired}, err
	}
	if r.State == runWarm {
		if _, err := tx.Exec(ctx, "UPDATE runners SET request_id = $2, update_time = $3 WHERE runner_id = $1", r.ID, req.ID, e.svc.NowUTC()); err != nil {
			return bindingResult{}, err
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE requests SET start_attempts = start_attempts + 1 WHERE request_id = $1", req.ID); err != nil {
		return bindingResult{}, err
	}
	if err := e.startRequestTx(ctx, tx, req.ID, r.ID, []sandrunv1.RequestState{reqQueued}, reqStarting); err != nil {
		return bindingResult{}, err
	}
	return bindingResult{bound: true}, nil
}

// requeueTx returns a STARTING request to QUEUED with its original queue
// time after a start failure.
func (e *Engine) requeueTx(ctx context.Context, tx pgx.Tx, requestID string) error {
	req, err := e.LockRequest(ctx, tx, requestID)
	if err != nil || req.State != reqStarting {
		return err
	}
	now := e.svc.NowUTC()
	r, err := scanRequest(tx.QueryRow(ctx, "UPDATE requests SET state = $2, runner_id = NULL, update_time = $3 WHERE request_id = $1 RETURNING "+requestColumns,
		requestID, int16(reqQueued), now))
	if err != nil {
		return err
	}
	e.observeRequestTransition(ctx, tx, r, reqStarting, now)
	return nil
}

// reclaimWarm deletes one warm runner of another profile after OwnSand had
// no capacity: the one of the lowest priority profile first, then the
// oldest. The warm runners of a runner pool of a WarmReclaimer kind count
// too (see warmPoolRunners). It reports whether it deleted one.
func (e *Engine) reclaimWarm(ctx context.Context, queued []*Request, runners []*Runner, profileID string) bool {
	type candidate struct {
		r    *Runner
		prio sandrunv1.Priority
	}
	var cands []candidate
	prios := map[string]sandrunv1.Priority{}
	priority := func(r *Runner) sandrunv1.Priority {
		if prio, ok := prios[r.ProfileID]; ok {
			return prio
		}
		prio := sandrunv1.Priority_PRIORITY_LOW + 1 // a deleted profile goes first
		if p, err := e.profiles.Get(ctx, e.svc.DB.Pool, r.OrganizationID, r.ProfileID); err == nil {
			prio = p.Priority
		}
		prios[r.ProfileID] = prio
		return prio
	}
	for _, r := range runners {
		if r.ProfileID != profileID && r.State == runWarm && r.RequestID == "" {
			cands = append(cands, candidate{r, priority(r)})
		}
	}
	for _, r := range e.warmPoolRunners(queued, runners) {
		if r.ProfileID != profileID {
			cands = append(cands, candidate{r, priority(r)})
		}
	}
	// Priority values grow from HIGH (1) to LOW (3): the larger value is the
	// lower priority. Equal priorities go oldest first.
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].prio != cands[j].prio {
			return cands[i].prio > cands[j].prio
		}
		if !cands[i].r.CreateTime.Equal(cands[j].r.CreateTime) {
			return cands[i].r.CreateTime.Before(cands[j].r.CreateTime)
		}
		return cands[i].r.ID < cands[j].r.ID
	})
	for _, c := range cands {
		best := c.r
		if wr, ok := e.adapters[best.Kind].(WarmReclaimer); ok && !e.adapters[best.Kind].BindsAtDispatch() {
			// A pool runner may have taken work meanwhile (the adapter then
			// keeps it), so the next candidate is tried.
			done, err := wr.ReclaimWarm(ctx, best)
			if err != nil {
				e.svc.Logger.WarnContext(ctx, "warm_reclaim_failed", slog.String("runner_id", best.ID), slog.Any("error", err))
			}
			if !done {
				continue
			}
		} else if _, err := e.deleteRunner(ctx, best.OrganizationID, best.ID, sandrunv1.RunnerEndReason_RUNNER_END_REASON_WARM_RECLAIMED, 0); err != nil {
			e.svc.Logger.WarnContext(ctx, "warm_reclaim_failed", slog.String("runner_id", best.ID), slog.Any("error", err))
			return false
		}
		best.State = runDeleting
		return true
	}
	return false
}

// warmPoolRunners returns the warm runners of the runner pools of the
// WarmReclaimer kinds: in each pool, the idle runners (CREATING, PREPARING
// or WAITING_FOR_WORK without a request) beyond the pool's QUEUED requests.
// The newest idle runners count as warm, as in the surplus rule, so the
// older ones keep covering the requests.
func (e *Engine) warmPoolRunners(queued []*Request, runners []*Runner) []*Runner {
	demand := map[string]int{}
	for _, q := range queued {
		demand[q.ProfileID+"\x00"+q.PoolKey]++
	}
	idle := map[string][]*Runner{}
	var keys []string
	for _, r := range runners {
		a := e.adapters[r.Kind]
		if _, ok := a.(WarmReclaimer); !ok || a.BindsAtDispatch() || r.RequestID != "" || r.surplusRemovalPending {
			continue
		}
		if r.State != runCreating && r.State != runPrep && r.State != runWaiting {
			continue
		}
		key := r.ProfileID + "\x00" + r.PoolKey
		if idle[key] == nil {
			keys = append(keys, key)
		}
		idle[key] = append(idle[key], r)
	}
	var out []*Runner
	for _, key := range keys {
		// runners is oldest first.
		list := idle[key]
		if n := len(list) - demand[key]; n > 0 {
			out = append(out, list[len(list)-n:]...)
		}
	}
	return out
}
