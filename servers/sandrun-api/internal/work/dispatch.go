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
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand"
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
// that waits for a remote service, for example the claim check of a vendor,
// does not delay them.
//
// A separate loop ends the QUEUED requests whose maximum queue wait ended, and
// returns the RESUME_QUEUED dev sessions whose wait ended to PAUSED, on
// its own PassInterval ticker, and a pass does not wait for that work. Expiry
// asks the source whether it lost the claim before it records the expiry, and
// that check can take as long as a vendor call. The loop runs the expiry of each
// organization in its own goroutine (see maxExpiryOrganizations), so a stalled
// check delays neither a pass nor the expiry of another organization. The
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

// expireAll expires the overdue QUEUED requests of every organization that has
// one and returns when that work ended.
func (e *Engine) expireAll(ctx context.Context) {
	var wg sync.WaitGroup
	e.startExpiry(ctx, &wg)
	wg.Wait()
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

// Pass runs one dispatcher pass for an organization: it ends the requests
// whose maximum queue wait ended and whose workload kind needs no source check,
// dispatches the uncovered requests in queue order and creates warm runners
// when no request is uncovered. It leaves the overdue requests of the kinds
// with a remote source check (RemoteDispatchChecker) to the expiry loop and neither
// dispatches them nor counts them as demand.
func (e *Engine) Pass(ctx context.Context, orgID string) {
	if err := e.pass(ctx, orgID); err != nil && ctx.Err() == nil {
		e.svc.Logger.WarnContext(ctx, "dispatcher_pass_failed", slog.String("organization_id", orgID), slog.Any("error", err))
	}
}

func (e *Engine) pass(ctx context.Context, orgID string) error {
	// Expire the overdue requests whose expiry needs no source check. The
	// expiry loop ends the others, because their check can stall on a vendor.
	if err := e.expireOrganization(ctx, orgID, false); err != nil {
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
		if a.BindsAtDispatch() {
			for warm := oldestWarm(runners, p.ID); warm != nil; warm = oldestWarm(runners, p.ID) {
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
			e.releaseClaim(ctx, r)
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

// expire ends the QUEUED requests whose maximum queue wait ended, each after
// the source check of its workload kind.
func (e *Engine) expire(ctx context.Context, orgID string) error {
	return e.expireOrganization(ctx, orgID, true)
}

// expireOrganization is expire for the dispatcher pass when withSourceCheck is
// false: it leaves the requests of the kinds whose source check calls a vendor
// (RemoteDispatchChecker) to the expiry loop, so that the pass never waits for
// a vendor call. It also returns the RESUME_QUEUED dev sessions whose maximum
// queue wait ended to PAUSED.
func (e *Engine) expireOrganization(ctx context.Context, orgID string, withSourceCheck bool) error {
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
		if remote, ok := e.adapters[req.Kind].(RemoteDispatchChecker); ok && remote.ChecksRemotely() && !withSourceCheck {
			continue
		}
		// Give the source a chance to confirm loss before recording expiry.
		// An uncertain check still leaves the queue deadline in force.
		e.checkDispatch(ctx, e.adapters[req.Kind], req)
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
// The leased claim poller releases any held claim after the expiry commits.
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
	if start.bound {
		e.kickRunner(warm.ID)
		return warmBound, nil
	}
	return outcome, nil
}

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

// sandboxRequest builds the CreateSandbox request of a runner: no device
// ID, the profile's source, resources, network and TTLs, and the SandRun
// labels.
func sandboxRequest(p *profile.Profile, r *Runner) *ownsandv1.CreateSandboxRequest {
	req := &ownsandv1.CreateSandboxRequest{
		IdempotencyKey: r.IdempotencyKey,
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
	createReq, err := proto.MarshalOptions{Deterministic: true}.Marshal(sreq)
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "dispatch_create_runner_failed", slog.String("organization_id", p.OrganizationID), slog.Any("error", err))
		return createFailed
	}
	var expired bool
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
			if bind {
				expired, err = e.expireQueuedTx(ctx, tx, cur)
				if err != nil || expired {
					return err
				}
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
	var ended *Request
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
		ended, _, err = e.endRequestTx(ctx, tx, requestID, RequestEnd{State: reqFailed, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE})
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
