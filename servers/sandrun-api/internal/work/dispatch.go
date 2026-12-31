// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
)

// RunDispatcher is the dispatcher lease component. It runs a pass for an
// organization when Kick names it and a pass for every organization with
// queued requests or warm runner profiles at least every PassInterval. A pass
// runs beside the passes of other organizations (see passScheduler), so one
// that waits for a remote service,
// does not delay them.
//
// A separate loop ends the QUEUED requests whose maximum queue wait ended, and
// returns the RESUME_QUEUED dev sessions whose wait ended to PAUSED, on
// its own PassInterval ticker, and a pass does not wait for that work.
// The loop runs the expiry of each
// organization in its own goroutine (see maxExpiryOrganizations), so a stalled
// transaction delays neither a pass nor the expiry of another organization. The
// dispatcher waits for its passes and this work before it returns.
func (e *Engine) RunDispatcher(ctx context.Context) error {
	expiryCtx, stopExpiry := context.WithCancel(ctx)
	expiryDone := make(chan struct{})
	go func() {
		defer close(expiryDone)
		e.runExpiry(expiryCtx)
	}()
	// Wait for the expiry loop so no database work outlives the component.
	defer func() {
		stopExpiry()
		<-expiryDone
	}()
	passCtx, stopPasses := context.WithCancel(ctx)
	passes := newPassScheduler(maxPassOrganizations, maxPassSlotHold, e.Pass)
	defer func() {
		stopPasses()
		passes.wait()
	}()
	t := time.NewTicker(e.timing.PassInterval)
	defer t.Stop()
	e.passAll(passCtx, passes)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case orgID := <-e.kicks:
			passes.schedule(passCtx, orgID)
		case <-t.C:
			e.passAll(passCtx, passes)
		}
	}
}

// maxExpiryOrganizations bounds the organizations whose queue expiry runs at
// once. An organization that finds no free slot waits in line for one (see
// admitExpiry).
const maxExpiryOrganizations = 8

// runExpiry ends the QUEUED requests past their maximum queue wait at least
// every PassInterval until ctx ends, independent of the dispatcher passes. It
// does not wait for the expiry of an organization before the next round, and it
// returns after all of that work ended.
func (e *Engine) runExpiry(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	t := time.NewTicker(e.timing.PassInterval)
	defer t.Stop()
	e.startExpiry(ctx, &wg)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.startExpiry(ctx, &wg)
		}
	}
}

// startExpiry starts the expiry of every organization with an overdue QUEUED
// request in its own goroutine, tracked by wg. A failure in one organization
// does not stop the others. An organization whose earlier round still runs, or
// that admitExpiry finds no free slot for, waits for a later round.
func (e *Engine) startExpiry(ctx context.Context, wg *sync.WaitGroup) {
	rows, err := e.queryWorkIDs(ctx, `SELECT DISTINCT organization_id::text FROM requests
		WHERE (state = $1 AND queue_deadline <= $2) OR (state = $3 AND resume_queue_deadline <= $2)`,
		int16(reqQueued), e.svc.NowUTC(), int16(reqResumeQueued))
	var orgs []string
	if err == nil {
		orgs, err = pgx.CollectRows(rows, pgx.RowTo[string])
	}
	if err != nil {
		if ctx.Err() == nil {
			e.svc.Logger.WarnContext(ctx, "dispatcher_expiry_list_failed", slog.Any("error", err))
		}
		return
	}
	if ctx.Err() != nil {
		return
	}
	for _, org := range e.admitExpiry(orgs) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer e.endExpiry(org)
			if err := e.expire(ctx, org); err != nil && ctx.Err() == nil {
				e.svc.Logger.WarnContext(ctx, "dispatcher_expiry_failed", slog.String("organization_id", org), slog.Any("error", err))
			}
		}()
	}
}

// admitExpiry reserves the free expiry slots for organizations of one scan and
// returns those whose round the caller must start. eligible lists, without
// duplicates, every organization that has an overdue QUEUED request.
//
// Free slots go by the line of eligible organizations, not by the order of a
// scan, so that order cannot keep one of them out: an admitted organization
// moves to the end of the line, and one that becomes eligible joins at the end.
// An organization that is no longer eligible leaves the line, which bounds it.
func (e *Engine) admitExpiry(eligible []string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	joining := make(map[string]bool, len(eligible))
	for _, org := range eligible {
		joining[org] = true
	}
	line := make([]string, 0, len(eligible))
	for _, org := range e.expiryLine {
		if joining[org] {
			line = append(line, org)
			delete(joining, org)
		}
	}
	for _, org := range eligible {
		if joining[org] {
			line = append(line, org)
		}
	}
	if e.expiring == nil {
		e.expiring = map[string]struct{}{}
	}
	var admitted []string
	waiting := line[:0]
	for _, org := range line {
		if _, running := e.expiring[org]; running || len(e.expiring) >= maxExpiryOrganizations {
			waiting = append(waiting, org)
			continue
		}
		e.expiring[org] = struct{}{}
		admitted = append(admitted, org)
	}
	e.expiryLine = append(waiting, admitted...)
	return admitted
}

func (e *Engine) endExpiry(orgID string) {
	e.mu.Lock()
	delete(e.expiring, orgID)
	e.mu.Unlock()
}

// passAll schedules a pass of every organization with queued requests or warm
// runners to keep.
func (e *Engine) passAll(ctx context.Context, passes *passScheduler) {
	rows, err := e.queryWorkIDs(ctx, `SELECT organization_id::text FROM requests WHERE state = $1 OR state = $3
		UNION SELECT organization_id::text FROM runner_profiles WHERE warm_count > 0
		UNION SELECT organization_id::text FROM runners WHERE state = $2`, int16(reqQueued), int16(runWarm), int16(reqResumeQueued))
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
		passes.schedule(ctx, org)
	}
}

// Only defer when OwnSand reports a pause and there is no other live
// candidate for this guest. OwnSand remains authoritative for placement,
// including missing capability reports, empty pools and permanent refusals.
func placementPaused(devices []*ownsandv1.Device, guest ownsandv1.GuestOs) bool {
	paused := false
	for _, d := range devices {
		if d.GetState() == ownsandv1.DeviceState_DEVICE_STATE_OFFLINE || d.GetState() == ownsandv1.DeviceState_DEVICE_STATE_REMOVED {
			continue
		}
		if guests := d.GetCapabilities().GetGuestOses(); len(guests) > 0 && !slices.Contains(guests, guest) {
			continue
		}
		if !d.GetNewWorkPaused() {
			return false
		}
		paused = true
	}
	return paused
}

// Pass runs one dispatcher pass for an organization: it ends the requests
// whose maximum queue wait ended,
// dispatches uncovered requests in queue order and creates warm runners.
func (e *Engine) Pass(ctx context.Context, orgID string) {
	if err := e.pass(ctx, orgID); err != nil && ctx.Err() == nil {
		e.svc.Logger.WarnContext(ctx, "dispatcher_pass_failed", slog.String("organization_id", orgID), slog.Any("error", err))
	}
}

func (e *Engine) pass(ctx context.Context, orgID string) error {
	if err := e.expire(ctx, orgID); err != nil {
		return err
	}
	// End the work of profiles that no longer pass the rules before any
	// OwnSand call, even while the link cannot dispatch.
	if err := e.failIneligible(ctx, orgID); err != nil {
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
	// Cache lookups for this pass and credential revision. A later pass
	// can recover from a provider error or a changed template.
	templates := make(map[string]templateCheck)
	devices := sync.OnceValues(func() ([]*ownsandv1.Device, error) {
		readCtx, cancel := context.WithTimeout(ctx, e.timing.createTimeout())
		defer cancel()
		return client.ListDevices(readCtx)
	})
	byID := map[string]*profile.Profile{}
	for _, p := range profiles {
		byID[p.ID] = p
	}
	queued, err := e.queue(ctx, orgID)
	if err != nil {
		return err
	}
	// The expiry loop ends the remaining requests past their deadline after
	// their source check. A pass must not wait for that check, so it skips them.
	queued = e.liveQueued(queued)
	runners, err := e.openRunners(ctx, orgID)
	if err != nil {
		return err
	}
	uncovered := e.uncovered(queued, runners)
	reclaim := reclaimNone
requests:
	for _, req := range uncovered {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e.svc.Fixture == nil && req.Kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION {
			if err := e.svc.CheckSessionDispatch(ctx, orgID, req.OwnerUserID, req.ID); err != nil {
				e.svc.Logger.WarnContext(ctx, "sandrun_dispatch_blocked", "request_id", req.ID)
				continue
			}
		}
		if req.State == reqResumeQueued {
			// A resume needs no profile and no new runner: it can only use the
			// device that holds the sandbox of the dev session.
			runner := requestRunner(runners, req)
			switch e.dispatchResume(ctx, client, req, runner) {
			case createUnavailable:
				if reclaim == reclaimNone {
					reclaim = e.reclaimWarmForResume(ctx, orgID, req, queued, runners, runner)
				}
			case createStalled:
				// See the createStalled case below.
				return nil
			}
			continue
		}
		p := byID[req.ProfileID]
		a := e.adapters[req.Kind]
		if p == nil || a == nil {
			// A deleted profile's requests end in its deletion hook; a kind
			// without an adapter waits until its maximum queue wait.
			continue
		}
		if !e.checkDispatch(ctx, a, req) {
			continue
		}
		hosts, err := devices()
		if err != nil {
			return err
		}
		if placementPaused(hosts, profile.OwnSandGuestOS(p.GuestOS)) {
			continue
		}
		if a.BindsAtDispatch() {
			for warm := oldestWarm(runners, p.ID, hosts); warm != nil; warm = oldestWarm(runners, p.ID, hosts) {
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
					if err := ctx.Err(); err != nil {
						return err
					}
					runners = slices.DeleteFunc(runners, func(r *Runner) bool { return r == warm })
					continue
				}
				continue requests
			}
		}
		res := e.createRunner(ctx, client, p, req, req.PoolKey, activeLink.CredentialRevision, templates)
		if res == createLinkChanged || res == createProfileChanged {
			// The next pass reloads the link, profiles and queue.
			return nil
		}
		if res == createUnavailable && reclaim == reclaimNone {
			reclaim = e.reclaimWarmForDemand(ctx, orgID, req, queued, runners, func(r *Runner) bool { return r.ProfileID != p.ID })
		}
		if res == createStalled {
			// OwnSand did not answer in time: end this organization's pass,
			// so it does not spend one CreateTimeout on each further request.
			// The driver repeats the call.
			return nil
		}
	}
	// A reservation covers the job for deduplication, but consumes no
	// capacity until placed. Other deferred requests must not block it.
	if reclaim == reclaimNone && slices.ContainsFunc(runners, waitingForPlacement) {
		placed := slices.DeleteFunc(slices.Clone(runners), waitingForPlacement)
		// Only consider requests that lost coverage without the
		// reservations. Some uncovered requests may have bound a warm
		// runner during this pass, so their positions can change.
		alreadyUncovered := make(map[string]bool, len(uncovered))
		for _, req := range uncovered {
			alreadyUncovered[req.ID] = true
		}
		for _, req := range e.uncovered(queued, placed) {
			if alreadyUncovered[req.ID] {
				continue
			}
			e.reclaimWarmForDemand(ctx, orgID, req, queued, runners, func(r *Runner) bool {
				return r.ProfileID != req.ProfileID && r.DeviceID != ""
			})
			break
		}
		return nil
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
		if a == nil || p.WarmCount == 0 || !e.profiles.Eligible(p) {
			continue
		}
		hosts, err := devices()
		if err != nil {
			return err
		}
		if placementPaused(hosts, profile.OwnSandGuestOS(p.GuestOS)) {
			continue
		}
		if !a.BindsAtDispatch() {
			if res := e.fillPoolWarm(ctx, client, a, p, activeLink.CredentialRevision, queued, runners, templates); res == createStalled || res == createWarmDemand {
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
			res := e.createRunner(ctx, client, p, nil, "", activeLink.CredentialRevision, templates)
			if res == createStalled || res == createWarmDemand {
				return nil
			}
			if res != createOK && res != createStoreFailed {
				break
			}
		}
	}
	return nil
}

// failIneligible ends the QUEUED requests of the saved profiles that fail
// the current rules (see profile.Rules.WindowsGuests) with a failure and a
// warning that names the profile, so no request waits for a runner that
// can never start and the dispatcher sends no OwnSand create for it. Each
// profile is checked again under its lock, so an administrator who just
// repaired the profile keeps its requests.
func (e *Engine) failIneligible(ctx context.Context, orgID string) error {
	unsupported := e.profiles.Rules().UnsupportedGuestOSes()
	if len(unsupported) == 0 {
		return nil
	}
	guests := make([]int16, len(unsupported))
	for i, g := range unsupported {
		guests[i] = int16(g)
	}
	rows, err := e.queryWorkIDs(ctx, `SELECT DISTINCT q.runner_profile_id::text FROM requests q
		JOIN runner_profiles p ON p.runner_profile_id = q.runner_profile_id
		WHERE q.organization_id = $1 AND q.state = $2 AND p.guest_os = ANY($3)`, orgID, int16(reqQueued), guests)
	if err != nil {
		return err
	}
	profileIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, profileID := range profileIDs {
		var ended []*Request
		var name string
		err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
			ended = nil
			if err := api.LockOrganizationShare(ctx, tx, orgID); err != nil {
				return err
			}
			if err := profile.LockShare(ctx, tx, orgID, profileID); err != nil {
				if isCode(err, connect.CodeNotFound) {
					return nil
				}
				return err
			}
			p, err := e.profiles.Get(ctx, tx, orgID, profileID)
			if err != nil {
				return err
			}
			if e.profiles.Eligible(p) {
				return nil
			}
			name = p.Name
			ended, err = e.endQueuedTx(ctx, tx, orgID, profileID, RequestEnd{State: reqFailed, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED})
			return err
		})
		if err != nil {
			return err
		}
		for _, r := range ended {
			e.svc.Logger.WarnContext(ctx, "dispatch_profile_guest_os_unsupported",
				slog.String("organization_id", orgID), slog.String("runner_profile_id", profileID), slog.String("profile_name", name),
				slog.String("request_id", r.ID), slog.String("guest_os", sandrunv1.GuestOs_GUEST_OS_WINDOWS.String()),
				slog.String("detail", "the profile's guest OS is not supported, so the request ended without an OwnSand create"))
		}
	}
	return nil
}

func (e *Engine) checkDispatch(ctx context.Context, a Adapter, req *Request) bool {
	checker, ok := a.(DispatchChecker)
	if !ok {
		return true
	}
	ready, err := checker.CheckDispatch(ctx, req)
	if err != nil && ctx.Err() == nil {
		e.svc.Logger.WarnContext(ctx, "dispatch_request_check_failed", slog.String("request_id", req.ID), slog.Any("error", err))
	}
	return err == nil && ready
}

// fillPoolWarm keeps the warm count of a profile of a kind without
// BindsAtDispatch in each runner pool that its WarmPooler lists. Every
// request is covered when it runs, so a pool's runners in CREATING,
// PREPARING or WAITING_FOR_WORK without a request beyond its QUEUED
// requests are its warm runners. A runner with a failed sandbox ID write
// still counts toward the warm total. Other failures end fill for this
// profile and return their result to the dispatcher.
func (e *Engine) fillPoolWarm(ctx context.Context, client ownsandclient.Client, a Adapter, p *profile.Profile, linkRevision string, queued []*Request, runners []*Runner, templates map[string]templateCheck) createResult {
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
			if r.ProfileID == p.ID && r.PoolKey == pool && r.RequestID == "" && r.coversQueue() && (r.State == runCreating || r.State == runPrep || r.State == runWaiting) {
				idle++
			}
		}
		for _, q := range queued {
			if q.ProfileID == p.ID && q.PoolKey == pool {
				idle--
			}
		}
		for ; idle < int(p.WarmCount); idle++ {
			res := e.createRunner(ctx, client, p, nil, pool, linkRevision, templates)
			if res != createOK && res != createStoreFailed {
				return res
			}
		}
	}
	return createOK
}

// expire ends overdue requests and returns overdue resume attempts to PAUSED.
func (e *Engine) expire(ctx context.Context, orgID string) error {
	rows, err := e.queryWorkIDs(ctx, `SELECT request_id::text FROM requests
		WHERE organization_id = $1 AND ((state = $2 AND queue_deadline <= $3) OR (state = $4 AND resume_queue_deadline <= $3))`,
		orgID, int16(reqQueued), e.svc.NowUTC(), int16(reqResumeQueued))
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		req, err := e.GetRequest(ctx, e.svc.DB.Pool, orgID, id)
		if err != nil {
			return err
		}
		if req.State == reqResumeQueued {
			if err := e.expireResume(ctx, id); err != nil {
				return err
			}
			continue
		}
		if req.State != reqQueued {
			continue
		}
		err = e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
			r, err := e.LockRequest(ctx, tx, id)
			if err != nil {
				return err
			}
			_, err = e.expireQueuedTx(ctx, tx, r)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// expireQueuedTx ends a locked request if it is still queued at its deadline.
func (e *Engine) expireQueuedTx(ctx context.Context, tx pgx.Tx, req *Request) (bool, error) {
	if req.State != reqQueued || e.svc.NowUTC().Before(req.QueueDeadline) {
		return false, nil
	}
	ended, _, err := e.endRequestTx(ctx, tx, req.ID, RequestEnd{State: reqExpired, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT})
	return ended != nil, err
}

// queue returns the QUEUED and RESUME_QUEUED requests in queue order: priority
// (HIGH first), queue time (oldest first), request ID. The queue time of a
// RESUME_QUEUED request is the time at which its owner asked for the resume.
func (e *Engine) queue(ctx context.Context, orgID string) ([]*Request, error) {
	return e.queueFrom(ctx, e.svc.DB.Pool, orgID)
}

// rowQuerier is the query surface that a pool and a transaction share.
type rowQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (e *Engine) queueFrom(ctx context.Context, q rowQuerier, orgID string) ([]*Request, error) {
	rows, err := q.Query(ctx, "SELECT "+requestColumns+` FROM requests WHERE organization_id = $1 AND (state = $2 OR state = $3)
		ORDER BY priority, CASE WHEN state = $3 THEN COALESCE(resume_queue_time, queue_time) ELSE queue_time END, request_id`,
		orgID, int16(reqQueued), int16(reqResumeQueued))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Request, error) {
		return scanRequest(row)
	})
}

// liveQueued drops the requests at or past their queue deadline. A request
// that is still QUEUED then waits for the expiry loop, which checks its source
// before it ends the request (see expireQueuedTx), so it is not demand: a pass
// neither dispatches it nor lets it stop a warm fill or hold a reclamation.
// Every re-read of the queue that decides on demand applies this filter, so
// the decisions agree with the pass snapshot. It returns a new slice.
func (e *Engine) liveQueued(queued []*Request) []*Request {
	now := e.svc.NowUTC()
	return slices.DeleteFunc(slices.Clone(queued), func(r *Request) bool { return !now.Before(r.queueDeadline()) })
}

func (e *Engine) openRunners(ctx context.Context, orgID string) ([]*Runner, error) {
	return e.openRunnersFrom(ctx, e.svc.DB.Pool, orgID)
}

func (e *Engine) openRunnersFrom(ctx context.Context, q rowQuerier, orgID string) ([]*Runner, error) {
	rows, err := q.Query(ctx, "SELECT "+runnerColumns+" FROM runners WHERE organization_id = $1 AND state = ANY($2) ORDER BY create_time, runner_id",
		orgID, openRunnerStates)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Runner, error) {
		return scanRunner(row)
	})
}

func waitingForPlacement(r *Runner) bool {
	return r.State == runCreating && r.SandboxID != "" && r.DeviceID == ""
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
		if a == nil || a.BindsAtDispatch() || r.RequestID != "" || !r.coversQueue() {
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
		// A request that a bound runner already covers must not also
		// spend a waiting runner of the pool.
		if covered[req.ID] {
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
		// The runner of a RESUME_QUEUED request holds its paused sandbox, so it
		// does not cover the capacity that the resume waits for.
		if !covered[req.ID] || req.State == reqResumeQueued {
			out = append(out, req)
		}
	}
	return out
}

func oldestWarm(runners []*Runner, profileID string, devices []*ownsandv1.Device) *Runner {
	for _, r := range runners {
		if idleWarmForProfile(r, profileID) && !slices.ContainsFunc(devices, func(d *ownsandv1.Device) bool {
			return d.GetNewWorkPaused() && d.GetDeviceId() == r.DeviceID
		}) {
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
	if start.bound {
		e.kickRunner(warm.ID)
		return warmBound, nil
	}
	return outcome, nil
}

type bindingResult struct {
	bound   bool
	expired bool
}

// bindStartTx checks the locked request's deadline before binding a runner
// or counting a start attempt.
func (e *Engine) bindStartTx(ctx context.Context, tx pgx.Tx, r *Runner, requestID string) (bindingResult, error) {
	if requestID == "" {
		return bindingResult{}, nil
	}
	req, err := e.LockRequest(ctx, tx, requestID)
	if err != nil || req.State != reqQueued {
		return bindingResult{}, err
	}
	expired, err := e.expireQueuedTx(ctx, tx, req)
	if err != nil || expired {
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

// reclaimResult is what a reclamation attempt leaves for the rest of its
// pass.
type reclaimResult int

const (
	// reclaimNone: no warm runner was deleted; a later rejected request of
	// the pass may try again.
	reclaimNone reclaimResult = iota
	// reclaimDone: the pass deleted its one warm runner.
	reclaimDone
	// reclaimDeferred: the deletion order could not be established, so the
	// pass deletes no warm runner.
	reclaimDeferred
)

// reclaimWarmForDemand reclaims a warm runner after OwnSand had no capacity
// for req, but only while req still needs capacity. The pass read its queue
// and runner snapshot before the create call, which can take up to
// CreateTimeout: req can have been canceled, ended or taken by a runner since
// then, and a reclaimed warm runner would serve nobody. It reads the queue and
// the open runners again and reclaims only when req is still among the
// uncovered requests. The candidates still come from the pass's snapshot;
// the reclaim rechecks each one under locks. If a read fails, it reclaims
// nothing; a later pass repeats the attempt.
//
// eligible selects the warm runners whose deletion can help req.
func (e *Engine) reclaimWarmForDemand(ctx context.Context, orgID string, req *Request, queued []*Request, runners []*Runner, eligible func(*Runner) bool) reclaimResult {
	current, err := e.queue(ctx, orgID)
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "warm_reclaim_skipped", slog.String("request_id", req.ID), slog.String("reason", "queue_read_failed"), slog.Any("error", err))
		return reclaimNone
	}
	open, err := e.openRunners(ctx, orgID)
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "warm_reclaim_skipped", slog.String("request_id", req.ID), slog.String("reason", "runner_read_failed"), slog.Any("error", err))
		return reclaimNone
	}
	// An overdue request is not demand, also when the create call that this
	// reclamation follows pushed it past its deadline: the expiry loop owns it.
	open = slices.DeleteFunc(open, waitingForPlacement)
	if !slices.ContainsFunc(e.uncovered(e.liveQueued(current), open), func(r *Request) bool { return r.ID == req.ID }) {
		e.svc.Logger.InfoContext(ctx, "warm_reclaim_skipped", slog.String("request_id", req.ID), slog.String("reason", "demand_ended"))
		return reclaimNone
	}
	return e.reclaimWarm(ctx, queued, runners, eligible)
}

// reclaimWarm deletes one eligible warm runner after OwnSand had no capacity:
// the one of the lowest priority profile first, then the
// oldest. The warm runners of a runner pool of a WarmReclaimer kind count
// too (see warmPoolRunners). A deleted profile's runner goes first. When the
// priority of a candidate cannot be read for another reason, the order is
// unknown and no runner is deleted.
func (e *Engine) reclaimWarm(ctx context.Context, queued []*Request, runners []*Runner, eligible func(*Runner) bool) reclaimResult {
	type candidate struct {
		r    *Runner
		prio sandrunv1.Priority
	}
	var cands []candidate
	prios := map[string]sandrunv1.Priority{}
	priority := func(r *Runner) (sandrunv1.Priority, error) {
		if prio, ok := prios[r.ProfileID]; ok {
			return prio, nil
		}
		var prio sandrunv1.Priority
		p, err := e.profiles.Get(ctx, e.svc.DB.Pool, r.OrganizationID, r.ProfileID)
		switch {
		case err == nil:
			prio = p.Priority
		case isCode(err, connect.CodeNotFound):
			prio = sandrunv1.Priority_PRIORITY_LOW + 1 // a deleted profile goes first
		default:
			return 0, err
		}
		prios[r.ProfileID] = prio
		return prio, nil
	}
	var warm []*Runner
	for _, r := range runners {
		if r.State == runWarm && r.RequestID == "" {
			warm = append(warm, r)
		}
	}
	for _, r := range append(warm, e.warmPoolRunners(queued, runners)...) {
		if !eligible(r) {
			continue
		}
		prio, err := priority(r)
		if err != nil {
			e.svc.Logger.WarnContext(ctx, "warm_reclaim_skipped", slog.String("runner_id", r.ID), slog.String("profile_id", r.ProfileID), slog.String("reason", "priority_read_failed"), slog.Any("error", err))
			return reclaimDeferred
		}
		cands = append(cands, candidate{r, prio})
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
			return reclaimNone
		}
		best.State = runDeleting
		return reclaimDone
	}
	return reclaimNone
}

// warmPoolRunners returns the warm runners of the runner pools of the
// WarmReclaimer kinds: in each pool, the idle runners (CREATING, PREPARING
// or WAITING_FOR_WORK without a request) beyond the pool's QUEUED requests.
// The newest idle runners count as warm, as in the surplus rule, so the
// older ones keep covering the requests.
func (e *Engine) warmPoolRunners(queued []*Request, runners []*Runner) []*Runner {
	demand := map[string]int{}
	for _, q := range queued {
		if q.State != reqQueued {
			// A resume takes no runner of a pool.
			continue
		}
		demand[q.ProfileID+"\x00"+q.PoolKey]++
	}
	idle := map[string][]*Runner{}
	var keys []string
	for _, r := range runners {
		a := e.adapters[r.Kind]
		if _, ok := a.(WarmReclaimer); !ok || a.BindsAtDispatch() || r.RequestID != "" || !r.coversQueue() {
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
