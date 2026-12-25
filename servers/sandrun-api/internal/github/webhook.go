// SPDX-License-Identifier: FSL-1.1-ALv2

package github

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
	"github.com/delinoio/mono/servers/sandrun-api/internal/webhook"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// maxDeliveryIDLength bounds X-GitHub-Delivery (a GUID).
const maxDeliveryIDLength = 100

// RunnerNamePrefix is the prefix of the GitHub runner name sandrun-<runner_id>.
const RunnerNamePrefix = "sandrun-"

// selfHostedLabel is the label that GitHub gives every self-hosted runner.
const selfHostedLabel = "self-hosted"

// WebhookHandler serves POST /webhooks/github.
type WebhookHandler struct{ l *Layer }

// workflowJobEvent is the part of a workflow_job payload that SandRun reads.
type workflowJobEvent struct {
	Action       string `json:"action"`
	Installation *struct {
		ID int64 `json:"id"`
	} `json:"installation"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	WorkflowJob struct {
		ID         int64    `json:"id"`
		RunID      int64    `json:"run_id"`
		Name       string   `json:"name"`
		Labels     []string `json:"labels"`
		RunnerName *string  `json:"runner_name"`
		Conclusion *string  `json:"conclusion"`
		// StartedAt is raw so that a malformed value, of any JSON type,
		// cannot make the whole delivery fail to parse; see jobStartTime.
		StartedAt json.RawMessage `json:"started_at"`
	} `json:"workflow_job"`
}

// installationEvent is the part of an installation payload that SandRun reads.
type installationEvent struct {
	Action       string                 `json:"action"`
	Installation githubapi.Installation `json:"installation"`
}

// outcome is what one delivery did, for the answer, the metric and the log.
type outcome struct {
	result         webhook.Result
	event, action  string
	githubInstID   int64
	githubJobID    int64
	organizationID string
	requestID      string
	runnerID       string
	detail         string
	// after runs after the commit.
	after []func(context.Context)
}

func (o *outcome) ignore(detail string) error {
	o.result, o.detail = webhook.ResultIgnored, detail
	return nil
}

// ignoreNoRequest ignores a delivery that created no request. It keeps
// the detail of an earlier ignore that explains why.
func (o *outcome) ignoreNoRequest() error {
	if o.detail != "" {
		return nil
	}
	return o.ignore("labels match no runner profile")
}

// errBadPayload rejects a signed body that does not parse.
var errBadPayload = errors.New("invalid payload")

func (h WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l := h.l
	ctx := r.Context()
	o := &outcome{event: r.Header.Get("X-GitHub-Event")}
	status := http.StatusNoContent
	defer func() {
		l.m.WebhookDelivery(webhook.SenderGitHub.Label(), string(o.result))
		level := slog.LevelInfo
		if status >= 400 {
			level = slog.LevelWarn
		}
		l.svc.Logger.LogAttrs(ctx, level, "github_webhook_delivery", slog.String("delivery_id", safeHeader(r.Header.Get("X-GitHub-Delivery"))),
			slog.String("event", safeHeader(o.event)), slog.String("action", safeHeader(o.action)), slog.String("result", string(o.result)),
			slog.Int("status", status), slog.Int64("github_installation_id", o.githubInstID), slog.Int64("github_job_id", o.githubJobID),
			slog.String("organization_id", o.organizationID), slog.String("request_id", o.requestID), slog.String("runner_id", o.runnerID),
			slog.String("detail", o.detail))
	}()
	answer := func(code int, result webhook.Result) {
		status, o.result = code, result
		w.WriteHeader(code)
	}
	if !l.Configured() {
		answer(http.StatusServiceUnavailable, webhook.ResultNotConfigured)
		return
	}
	body, err := webhook.ReadBody(w, r)
	if errors.Is(err, webhook.ErrTooLarge) {
		answer(http.StatusRequestEntityTooLarge, webhook.ResultTooLarge)
		return
	}
	if err != nil {
		answer(http.StatusBadRequest, webhook.ResultInvalidPayload)
		return
	}
	// The signature is checked before anything of the body is read.
	if !githubapi.VerifySignature(l.secret, body, r.Header.Get("X-Hub-Signature-256")) {
		answer(http.StatusUnauthorized, webhook.ResultInvalidSignature)
		return
	}
	deliveryID := r.Header.Get("X-GitHub-Delivery")
	if deliveryID == "" || len(deliveryID) > maxDeliveryIDLength || safeHeader(deliveryID) != deliveryID {
		answer(http.StatusBadRequest, webhook.ResultInvalidPayload)
		return
	}
	// settled is the status that PostgreSQL reports for the transaction after
	// an uncertain COMMIT. It stays unknown when COMMIT succeeds, is rejected
	// or the transaction rolls back.
	var settled db.CommitOutcome
	err = l.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		// The callback makes InTx ask PostgreSQL for the final status of an
		// uncertain COMMIT before it returns.
		db.OnCommitSettled(tx, func(outcome db.CommitOutcome) { settled = outcome })
		o.after = nil
		isNew, err := webhook.Record(ctx, tx, webhook.SenderGitHub, deliveryID, l.svc.NowUTC())
		if err != nil {
			return err
		}
		if !isNew {
			o.result = webhook.ResultDuplicate
			return nil
		}
		o.result = webhook.ResultProcessed
		switch o.event {
		case "workflow_job":
			return l.workflowJob(ctx, tx, body, o)
		case "installation":
			return l.installationEvent(ctx, tx, body, o)
		}
		return o.ignore("event not handled")
	})
	if errors.Is(err, errBadPayload) {
		answer(http.StatusBadRequest, webhook.ResultInvalidPayload)
		return
	}
	if err != nil && !db.CommitRejected(err) && settled == db.CommitOutcomeCommitted {
		// COMMIT can fail after PostgreSQL committed, for example when the
		// connection drops before the reply. PostgreSQL reported the
		// transaction as committed, so the delivery ID and the state changes
		// are durable. Answering 500 would make the redelivery find a
		// duplicate and skip the follow-up work for good. The outcome and
		// o.after were set by the one run of the transaction function, which
		// InTx does not retry. Only an outcome that PostgreSQL reports as
		// committed counts: an aborted or unknown outcome keeps the 500
		// below, and the redelivery is processed again or ignored as a
		// duplicate.
		l.svc.Logger.WarnContext(ctx, "github_webhook_commit_reply_lost", slog.String("delivery_id", deliveryID), slog.Any("error", err))
		err = nil
	}
	if err != nil {
		if ctx.Err() == nil {
			l.svc.Logger.ErrorContext(ctx, "github_webhook_failed", slog.String("delivery_id", deliveryID), slog.Any("error", err))
		}
		// Not recorded: the redelivery job, or GitHub, delivers it again.
		answer(http.StatusInternalServerError, webhook.ResultFailed)
		return
	}
	answer(http.StatusNoContent, o.result)
	if len(o.after) == 0 {
		return
	}
	// The follow-up work (kicks and sandbox deletions) runs
	// after the answer, because GitHub counts a delivery that takes more
	// than 10 seconds as failed.
	after, bgCtx := o.after, context.WithoutCancel(ctx)
	l.bg.Add(1)
	go func() {
		defer l.bg.Done()
		for _, fn := range after {
			fn(bgCtx)
		}
	}()
}

// safeHeader keeps printable ASCII of a header for the log, at most 100
// bytes.
func safeHeader(v string) string {
	if len(v) > maxDeliveryIDLength {
		v = v[:maxDeliveryIDLength]
	}
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if c := v[i]; c > ' ' && c < 0x7f {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// MatchProfileName returns the runner profile name of a job's labels: the
// labels must be exactly one label sandrun-<name>, optionally with
// self-hosted (GitHub compares labels without case, not around whitespace:
// a label with surrounding whitespace never matches). Every other job is
// ignored, so a SandRun runner never waits for a job whose other labels it
// does not have.
func MatchProfileName(labels []string) (string, bool) {
	name := ""
	for _, label := range labels {
		// A label with surrounding whitespace is a different label on GitHub.
		if label != strings.TrimSpace(label) {
			return "", false
		}
		label = strings.ToLower(label)
		if label == selfHostedLabel {
			continue
		}
		n, ok := strings.CutPrefix(label, RunnerNamePrefix)
		if !ok || n == "" || (name != "" && n != name) {
			return "", false
		}
		name = n
	}
	return name, name != ""
}

// matchProfile returns the GITHUB_JOB profile with the given name, or nil.
func (l *Layer) matchProfile(ctx context.Context, tx pgx.Tx, orgID, name string) (*profile.Profile, error) {
	profiles, err := l.profiles.ListAll(ctx, tx, orgID)
	if err != nil {
		return nil, err
	}
	for _, p := range profiles {
		if p.Kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB && p.Name == name {
			return p, nil
		}
	}
	return nil, nil
}

func (l *Layer) requestOfJob(ctx context.Context, tx pgx.Tx, orgID string, jobID int64) (*work.Request, error) {
	r, err := work.ScanRequest(tx.QueryRow(ctx, "SELECT "+work.RequestColumns+" FROM requests WHERE organization_id = $1 AND source = $2 AND source_key = $3 FOR UPDATE",
		orgID, int16(work.SourceGitHub), strconv.FormatInt(jobID, 10)))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// createRequestTx creates the request of a matching job (or returns the
// existing one). workflowJob already holds the organization lock.
func (l *Layer) createRequestTx(ctx context.Context, tx pgx.Tx, inst *Installation, ev *workflowJobEvent, o *outcome) (*work.Request, error) {
	name, ok := MatchProfileName(ev.WorkflowJob.Labels)
	if !ok {
		return nil, nil
	}
	p, err := l.matchProfile(ctx, tx, inst.OrganizationID, name)
	if err != nil || p == nil {
		return nil, err
	}
	if err := profile.LockShare(ctx, tx, inst.OrganizationID, p.ID); err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return nil, nil
		}
		return nil, err
	}
	p, err = l.profiles.Get(ctx, tx, inst.OrganizationID, p.ID)
	if err != nil {
		return nil, err
	}
	if p.Kind != sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB || p.Name != name {
		return nil, nil
	}
	if !l.profiles.Eligible(p) {
		// A profile that an earlier release saved can fail the current
		// rules (a WINDOWS guest). The job stays with GitHub and no runner
		// ever starts for it.
		l.svc.Logger.WarnContext(ctx, "github_job_profile_guest_os_unsupported", slog.String("organization_id", inst.OrganizationID),
			slog.String("runner_profile_id", p.ID), slog.String("profile_name", p.Name), slog.Int64("github_job_id", ev.WorkflowJob.ID))
		_ = o.ignore("runner profile guest OS is not supported")
		return nil, nil
	}
	// Serialize with the surplus check, which reads queued demand and retires
	// an idle runner under this lock. The insertion then either precedes the
	// capacity decision and counts in it, or waits until that decision commits.
	// The order (organization, installation, profile, pool) matches the worker.
	if err := lockSurplusPool(ctx, tx, inst.ID, p.ID); err != nil {
		return nil, err
	}
	req, created, err := l.engine.CreateRequest(ctx, tx, work.NewRequest{Profile: p, Source: work.SourceGitHub,
		SourceKey: strconv.FormatInt(ev.WorkflowJob.ID, 10), PoolKey: inst.PoolKey()})
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO github_jobs (request_id, organization_id, github_installation_id, github_job_id, github_workflow_run_id,
		repository_full_name, job_name) VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT DO NOTHING`,
		req.ID, inst.OrganizationID, inst.GitHubID, ev.WorkflowJob.ID, ev.WorkflowJob.RunID, ev.Repository.FullName, ev.WorkflowJob.Name); err != nil {
		return nil, err
	}
	if created {
		org := inst.OrganizationID
		o.after = append(o.after, func(context.Context) { l.svc.WorkChanged(org) })
	}
	return req, nil
}

// sandRunRunner returns the open GITHUB_JOB runner of a pool that a GitHub
// runner name sandrun-<runner_id> names, or nil.
func (l *Layer) sandRunRunner(ctx context.Context, tx pgx.Tx, inst *Installation, runnerName *string) (*work.Runner, error) {
	if runnerName == nil {
		return nil, nil
	}
	id, ok := strings.CutPrefix(*runnerName, RunnerNamePrefix)
	if !ok || !uuidv7.Valid(id) {
		return nil, nil
	}
	r, err := l.engine.GetRunner(ctx, tx, inst.OrganizationID, strings.ToLower(id))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if r.Kind != sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB || r.PoolKey != inst.PoolKey() {
		return nil, nil
	}
	return r, nil
}

func (l *Layer) workflowJob(ctx context.Context, tx pgx.Tx, body []byte, o *outcome) error {
	var ev workflowJobEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return errBadPayload
	}
	o.action, o.githubJobID = ev.Action, ev.WorkflowJob.ID
	if ev.Installation == nil || ev.Installation.ID <= 0 || ev.WorkflowJob.ID <= 0 {
		return o.ignore("no installation or job")
	}
	o.githubInstID = ev.Installation.ID
	inst, err := l.byGitHubID(ctx, tx, ev.Installation.ID, lockNone)
	if err != nil {
		return err
	}
	// The unlocked read only finds the organization to lock. It must not
	// decide to ignore a suspended or deleted link: a concurrent verified
	// unsuspend can still be uncommitted, and the delivery must then wait for
	// it and read the new state.
	if inst == nil {
		return o.ignore("installation not linked or not active")
	}
	o.organizationID = inst.OrganizationID
	// The share lock of the link makes the job wait for a concurrent
	// state change (installation event or unlink), which ends the pool's
	// requests or reactivates the link, and then read the new state, so no
	// request is stored after a deactivation and none is lost to an
	// unsuspend. The organization is locked first, in the order of the unlink.
	if err := api.LockOrganizationShare(ctx, tx, inst.OrganizationID); err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return o.ignore("organization is being deleted")
		}
		return err
	}
	org := inst.OrganizationID
	if inst, err = l.byGitHubID(ctx, tx, ev.Installation.ID, lockShare); err != nil {
		return err
	}
	if inst == nil || !inst.Active() || inst.OrganizationID != org {
		return o.ignore("installation not linked or not active")
	}
	switch ev.Action {
	case "queued":
		req, err := l.createRequestTx(ctx, tx, inst, &ev, o)
		if err != nil {
			return err
		}
		if req == nil {
			return o.ignoreNoRequest()
		}
		o.requestID = req.ID
		if req.State != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
			return nil
		}
		return scheduleSurplusCheck(ctx, tx, inst, req.ProfileID, false)
	case "in_progress":
		return l.jobInProgress(ctx, tx, inst, &ev, o)
	case "completed":
		return l.jobCompleted(ctx, tx, inst, &ev, o)
	}
	// waiting (for approvals) and future actions.
	return o.ignore("action not handled")
}

// jobInProgress binds the job's request to the runner that GitHub names
// and marks both RUNNING and BUSY. A request whose queued delivery was lost
// is created first.
func (l *Layer) jobInProgress(ctx context.Context, tx pgx.Tx, inst *Installation, ev *workflowJobEvent, o *outcome) error {
	req, err := l.requestOfJob(ctx, tx, inst.OrganizationID, ev.WorkflowJob.ID)
	if err != nil {
		return err
	}
	if req == nil {
		if req, err = l.createRequestTx(ctx, tx, inst, ev, o); err != nil {
			return err
		}
		if req == nil {
			return o.ignoreNoRequest()
		}
		// CreateRequest returns an existing row of an insert race without a
		// lock. Lock it, so the state below cannot change under this delivery.
		if req, err = l.requestOfJob(ctx, tx, inst.OrganizationID, ev.WorkflowJob.ID); err != nil {
			return err
		}
		if req == nil {
			return o.ignoreNoRequest()
		}
	}
	o.requestID = req.ID
	if work.RequestTerminal(req.State) {
		return l.jobInProgressAfterEnd(ctx, tx, inst, req, ev, o)
	}
	if req.State == sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		// A repeated delivery (new delivery ID) must not look up or lock the
		// bound runner: teardown paths lock the runner first and then the
		// request, so waiting on the runner while holding the request lock
		// inverts that order.
		return o.ignore("request already running")
	}
	r, err := l.sandRunRunner(ctx, tx, inst, ev.WorkflowJob.RunnerName)
	if err != nil {
		return err
	}
	if r == nil {
		// Another runner with the SandRun label (not one of SandRun) took the job.
		// The request stays until the completed event.
		return o.ignore("runner is not a SandRun runner of the pool")
	}
	o.runnerID = r.ID
	if r.ProfileID != req.ProfileID {
		return o.ignore("runner belongs to another profile")
	}
	expired, err := l.engine.MarkBusyStartedTx(ctx, tx, inst.OrganizationID, r.ID, req.ID, l.jobStartTime(ev))
	if err != nil {
		if connect.CodeOf(err) == connect.CodeFailedPrecondition {
			// The runner no longer waits (for example, its program exited
			// first). MarkBusyTx changed nothing; the completed event ends
			// the request.
			return o.ignore("runner does not wait for work")
		}
		return err
	}
	runnerID := r.ID
	o.after = append(o.after, func(context.Context) { l.engine.RunnerChanged(runnerID) })
	if expired {
		// The job started at or after the request's queue deadline: the
		// request ended with EXPIRED and MAX_QUEUE_WAIT in the same locked
		// path as the sweep, and the runner serves the job as BUSY.
		o.detail = "job started after the queue deadline"
		o.after = append(o.after, func(context.Context) { l.svc.WorkChanged(inst.OrganizationID) })
	}
	return nil
}

// jobInProgressAfterEnd handles an in_progress event whose request already
// ended (for example, the expiry sweep ended it with MAX_QUEUE_WAIT before
// the event arrived). GitHub ran the job on the named runner, so a SandRun
// runner of the request's pool and profile that still waits for work changes
// to BUSY, as when the event gets the request first. Without it, the runner
// would count as idle capacity for other queued jobs while it is occupied.
// The request keeps its terminal state; it records the runner ID when it has
// none. The program exit and the completed event clean the runner up as for
// any GitHub job. Any other runner or state leaves the event ignored.
func (l *Layer) jobInProgressAfterEnd(ctx context.Context, tx pgx.Tx, inst *Installation, req *work.Request, ev *workflowJobEvent, o *outcome) error {
	r, err := l.sandRunRunner(ctx, tx, inst, ev.WorkflowJob.RunnerName)
	if err != nil {
		return err
	}
	if r == nil || r.ProfileID != req.ProfileID {
		return o.ignore("request already ended")
	}
	o.runnerID = r.ID
	if err := l.engine.MarkBusyForEndedRequestTx(ctx, tx, inst.OrganizationID, r.ID, req.ID); err != nil {
		if connect.CodeOf(err) == connect.CodeFailedPrecondition {
			// The runner no longer waits for work or already serves a request.
			return o.ignore("request already ended")
		}
		return err
	}
	runnerID := r.ID
	o.after = append(o.after, func(context.Context) { l.engine.RunnerChanged(runnerID) })
	o.detail = "job started after its request ended"
	return nil
}

// jobStartTime returns when the job started, for the queue deadline check.
// It is the started_at of the payload. GitHub sets it when a runner takes the
// job, so a delivery that arrives late still tells the real start. A missing
// or malformed value falls back to the processing time, and a value in the
// future (clock skew) is capped at the processing time.
func (l *Layer) jobStartTime(ev *workflowJobEvent) time.Time {
	now := l.svc.NowUTC()
	var value string
	// An absent field or a value that is not a string is an error here. A JSON
	// null leaves value empty, which does not parse as a time.
	if err := json.Unmarshal(ev.WorkflowJob.StartedAt, &value); err != nil {
		return now
	}
	started, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return now
	}
	if started.After(now) {
		return now
	}
	return started.UTC()
}

// jobCompleted ends the job's request: ENDED and COMPLETED when the job ran
// on a SandRun runner, CANCELED and CANCELED_BY_SOURCE when it never started.
// A job without a request gets an ended request. The transaction also
// records a surplus check for the lease holder.
func (l *Layer) jobCompleted(ctx context.Context, tx pgx.Tx, inst *Installation, ev *workflowJobEvent, o *outcome) error {
	req, err := l.requestOfJob(ctx, tx, inst.OrganizationID, ev.WorkflowJob.ID)
	if err != nil {
		return err
	}
	if req == nil {
		// The queued delivery failed or was lost, and its redelivery may
		// still come. The request is created and ended at once, so a late
		// queued or in_progress delivery finds an ended request and does not
		// start runners for a job that ended.
		if req, err = l.createRequestTx(ctx, tx, inst, ev, o); err != nil {
			return err
		}
		if req == nil {
			return o.ignoreNoRequest()
		}
	}
	o.requestID = req.ID
	if !work.RequestTerminal(req.State) {
		// GitHub documents no field that tells that a job never started, so
		// SandRun decides: the job started when SandRun bound it to a runner, or
		// when the completed event names a SandRun runner of the pool (the
		// in_progress delivery was lost or came late).
		started := req.State == sandrunv1.RequestState_REQUEST_STATE_RUNNING
		end := work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_ENDED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED}
		if !started {
			r, err := l.sandRunRunner(ctx, tx, inst, ev.WorkflowJob.RunnerName)
			if err != nil {
				return err
			}
			started = r != nil
			if r != nil && r.ProfileID == req.ProfileID && r.PoolKey == req.PoolKey {
				end.RunnerID = r.ID
			}
		}
		if !started {
			end = work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_CANCELED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE}
		}
		if _, err := l.engine.EndRequestTx(ctx, tx, req.ID, end); err != nil {
			return err
		}
	}
	if err := scheduleSurplusCheck(ctx, tx, inst, req.ProfileID, true); err != nil {
		return err
	}
	o.after = append(o.after, func(context.Context) { l.svc.WorkChanged(inst.OrganizationID) })
	return nil
}

// retireRenamed deletes the runners of a pool that wait for a job and whose
// registration has another label than the profile now (the profile was
// renamed): jobs with the new label never go to them, but the dispatcher
// counts them as runners of the pool, so the new jobs would wait. They are
// removed with removeIdleRunner (CLEAN_UP), and the dispatcher starts
// runners with the current label. Finish any committed deregistration even
// if the profile label has since changed back. A runner whose removal GitHub
// refuses took a job of the old label and stays. A false result defers surplus
// cleanup until a later attempt.
func (l *Layer) retireRenamed(ctx context.Context, orgID, profileID, pool string) bool {
	p, err := l.profiles.Get(ctx, l.svc.DB.Pool, orgID, profileID)
	if connect.CodeOf(err) == connect.CodeNotFound {
		return true
	}
	if err != nil {
		l.svc.Logger.WarnContext(ctx, "github_renamed_runners_failed", slog.String("organization_id", orgID), slog.Any("error", err))
		return false
	}
	rows, err := l.svc.DB.Pool.Query(ctx, `SELECT r.runner_id::text FROM runners r JOIN github_runners g ON g.runner_id = r.runner_id
		WHERE r.organization_id = $1 AND r.runner_profile_id = $2 AND r.pool_key = $3 AND r.request_id IS NULL AND r.state = ANY($4)
		AND (lower(g.github_label) <> lower($5) OR (g.registration_removed AND g.github_runner_id IS NOT NULL))
		ORDER BY r.create_time, r.runner_id`, orgID, profileID, pool,
		[]int16{int16(sandrunv1.RunnerState_RUNNER_STATE_CREATING), int16(sandrunv1.RunnerState_RUNNER_STATE_PREPARING), int16(sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)},
		p.GitHubLabel())
	if err != nil {
		l.svc.Logger.WarnContext(ctx, "github_renamed_runners_failed", slog.String("organization_id", orgID), slog.Any("error", err))
		return false
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		l.svc.Logger.WarnContext(ctx, "github_renamed_runners_failed", slog.String("organization_id", orgID), slog.Any("error", err))
		return false
	}
	if len(ids) == 0 {
		return true
	}
	inst, err := l.poolInstallation(ctx, l.svc.DB.Pool, orgID, pool)
	if err != nil {
		l.svc.Logger.WarnContext(ctx, "github_renamed_runners_failed", slog.String("organization_id", orgID), slog.Any("error", err))
		return false
	}
	complete := true
	rename := &renamePool{profileID: profileID, key: pool}
	for _, id := range ids {
		deleted, err := l.removeIdleRunner(ctx, inst, orgID, id, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP, rename)
		if err != nil {
			l.svc.Logger.WarnContext(ctx, "github_renamed_runner_delete_failed", slog.String("organization_id", orgID), slog.String("runner_id", id), slog.Any("error", err))
			complete = false
			continue
		}
		if deleted {
			l.svc.Logger.InfoContext(ctx, "github_renamed_runner_removed", slog.String("organization_id", orgID), slog.String("runner_id", id))
		}
	}
	return complete
}

// renamePool identifies the profile and pool used to select rename candidates.
type renamePool struct {
	profileID    string
	key          string
	claimedLabel string // Set when a profile is trying to reuse this label.
}

// removeIdleRunner deletes a GITHUB_JOB runner of inst's pool with reason
// while it is in CREATING, PREPARING or WAITING_FOR_WORK without a request,
// and reports whether it did. It decides on the current state, not on an
// earlier snapshot: under the runner row lock that recordRegistration also
// takes, a runner with a recorded registration keeps it until GitHub
// accepted its removal (a refusal means that the runner took a job, and it
// stays), and a runner without one changes to DELETING, so its start
// records the registration later, removes it and does not start the runner
// program. Without an ACTIVE installation (or a GitHub App configuration),
// a registered runner stays.
func (l *Layer) removeIdleRunner(ctx context.Context, inst *Installation, orgID, runnerID string, reason sandrunv1.RunnerEndReason, rename *renamePool) (bool, error) {
	// Two rounds: the registration removal, then the deletion.
	for range 2 {
		registered := false
		var d *work.Runner
		err := l.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
			current, err := l.lockIdleRunnerInstallation(ctx, tx, orgID, inst)
			if err != nil {
				return err
			}
			if reason == sandrunv1.RunnerEndReason_RUNNER_END_REASON_SURPLUS && (current == nil || !current.Active()) {
				return nil
			}
			if reason == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WARM_RECLAIMED {
				// The dispatcher chose this runner from a snapshot taken
				// before its provider calls. Queued demand can have arrived
				// since, so decide on the current demand.
				needed, err := l.warmRunnerCoversDemand(ctx, tx, current, orgID, runnerID)
				if err != nil || needed {
					return err
				}
			}
			reg, idle, err := l.idleRunnerRegistration(ctx, tx, orgID, runnerID, lockUpdate, rename)
			if err != nil || !idle {
				return err
			}
			var claimed bool
			if err := tx.QueryRow(ctx, surplusClaimExistsSQL, runnerID).Scan(&claimed); err != nil || claimed {
				return err
			}
			if reg != nil && !reg.removed && reg.githubRunnerID != 0 {
				registered = true
				return nil
			}
			d, err = l.engine.DeleteIdleRunnerTx(ctx, tx, orgID, runnerID, reason)
			return err
		})
		if connect.CodeOf(err) == connect.CodeNotFound {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !registered {
			if d == nil {
				return false, nil
			}
			l.engine.RunnerChanged(d.ID)
			// The lease-scoped reconciler can finish surplus deletion even
			// if this instance stops after committing DELETING.
			if reason != sandrunv1.RunnerEndReason_RUNNER_END_REASON_SURPLUS {
				l.engine.DeleteSandboxOf(ctx, orgID, d.ID)
			}
			l.svc.WorkChanged(orgID)
			return true, nil
		}
		if !l.Configured() || inst == nil {
			return false, nil
		}
		// Keep the installation active during GitHub I/O. Job deliveries
		// can still take the installation share lock and update the runner.
		removed := false
		err = l.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
			current, err := l.lockIdleRunnerInstallation(ctx, tx, orgID, inst)
			if err != nil || current == nil || !current.Active() {
				return err
			}
			var claimed bool
			if err := tx.QueryRow(ctx, surplusClaimExistsSQL, runnerID).Scan(&claimed); err != nil || claimed {
				return err
			}
			if rename != nil {
				// Recheck under the profile lock, which stays held through
				// deregistration. Job deliveries can still update the runner.
				reg, idle, err := l.idleRunnerRegistration(ctx, tx, orgID, runnerID, lockNone, rename)
				if err != nil || !idle || reg.githubRunnerID == 0 {
					return err
				}
				if !reg.removed {
					refused, err := l.removeKnownRegistration(ctx, tx, current, runnerID, reg)
					if err != nil || refused {
						return err
					}
				}
				removed = true
				return nil
			}
			if reason == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WARM_RECLAIMED {
				// The first transaction released the pool lock before this
				// provider call, so a job can have queued since. Decide again
				// under the profile and pool locks that request insertion takes,
				// and keep the pool lock through the bounded provider call and
				// the removal marker, so no job of the pool can slip in between
				// the decision and the removal. Unrelated pools stay unlocked.
				// The runner row stays unlocked: job assignment can still take
				// it, and GitHub then refuses the removal.
				needed, err := l.warmRunnerCoversDemand(ctx, tx, current, orgID, runnerID)
				if err != nil || needed {
					return err
				}
				if _, idle, err := l.idleRunnerRegistration(ctx, tx, orgID, runnerID, lockNone, nil); err != nil || !idle {
					return err
				}
				reg, err := l.registration(ctx, tx, runnerID)
				if err != nil {
					return err
				}
				if reg == nil || reg.removed || reg.githubRunnerID == 0 {
					removed = true
					return nil
				}
				refused, err := l.removeKnownRegistrationWithin(ctx, tx, current, runnerID, reg, l.timing.WarmReclaimRemovalTimeout)
				removed = !refused
				return err
			}
			refused, err := l.removeRegistration(ctx, tx, current, runnerID)
			removed = !refused
			return err
		})
		if connect.CodeOf(err) == connect.CodeNotFound {
			return false, nil
		}
		if err != nil || !removed {
			return false, err
		}
	}
	return false, nil
}

// warmRunnerCoversDemand reports whether the idle runner is needed for the
// queued requests of its own pool (profile and pool key). It takes the
// profile and pool locks that request insertion takes, so no matching
// request can be inserted until tx ends. The runner is needed when the other
// eligible idle runners of the pool number fewer than the queued requests, so
// that the runners that remain after its removal still cover the demand. A
// runner with a surplus claim, a removed GitHub registration, a registration
// in a former runner group or one with a former profile label is not eligible:
// it cannot take a queued job of the current group and label, as the
// dispatcher's coverage rules say. The runner itself is never counted, so its own removal marker, which a
// first reclaim round commits, does not change the outcome of the second
// round. A runner that is gone or not idle is not needed here: the caller's
// idle check decides on it. A runner whose own removal marker and GitHub runner
// ID are committed is not needed either, whatever demand arrived since: GitHub
// no longer has its registration, so it cannot take a job, and the reclaim must
// finish moving it to DELETING and release its sandbox.
func (l *Layer) warmRunnerCoversDemand(ctx context.Context, tx pgx.Tx, inst *Installation, orgID, runnerID string) (bool, error) {
	var profileID, pool string
	err := tx.QueryRow(ctx, `SELECT runner_profile_id::text, coalesce(pool_key, '')
		FROM runners WHERE organization_id = $1 AND runner_id = $2`, orgID, runnerID).Scan(&profileID, &pool)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Take the profile lock before the pool lock and the runner lock, as
	// request insertion and surplus claims do.
	if err := profile.LockShare(ctx, tx, orgID, profileID); err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return false, nil
		}
		return false, err
	}
	if inst != nil {
		if err := lockSurplusPool(ctx, tx, inst.ID, profileID); err != nil {
			return false, err
		}
	}
	var deregistered bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM github_runners
		WHERE runner_id = $1 AND registration_removed AND github_runner_id IS NOT NULL)`, runnerID).Scan(&deregistered); err != nil || deregistered {
		return false, err
	}
	var others, queued int
	err = tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM runners r
			WHERE r.organization_id = $1 AND r.runner_profile_id = $2 AND r.pool_key = $3
			  AND r.runner_id::text <> $6
			  AND r.request_id IS NULL AND r.state = ANY($4)
			  AND NOT EXISTS (SELECT FROM github_surplus_checks WHERE claimed_runner_id = r.runner_id)
			  AND NOT EXISTS (SELECT FROM github_runners g
				WHERE g.runner_id = r.runner_id AND g.registration_removed AND g.github_runner_id IS NOT NULL)
			  AND NOT runner_group_stale(r.runner_id) AND NOT runner_label_stale(r.runner_id)),
		(SELECT count(*) FROM requests
			WHERE organization_id = $1 AND runner_profile_id = $2 AND pool_key = $3 AND state = $5)`,
		orgID, profileID, pool, surplusIdleStates, int16(sandrunv1.RequestState_REQUEST_STATE_QUEUED), runnerID).Scan(&others, &queued)
	return others < queued, err
}

// idleRunnerRegistration rechecks a rename candidate using the current profile
// label. Take the profile lock before the runner lock, as label publication does.
func (l *Layer) idleRunnerRegistration(ctx context.Context, tx pgx.Tx, orgID, runnerID string, lock rowLock, rename *renamePool) (*registration, bool, error) {
	var label string
	if rename != nil {
		if err := profile.LockShare(ctx, tx, orgID, rename.profileID); err != nil {
			return nil, false, err
		}
		p, err := l.profiles.Get(ctx, tx, orgID, rename.profileID)
		if err != nil {
			return nil, false, err
		}
		label = p.GitHubLabel()
	}

	var state int16
	var bound bool
	var profileID, pool string
	err := tx.QueryRow(ctx, `SELECT state, request_id IS NOT NULL, runner_profile_id::text, coalesce(pool_key, '')
		FROM runners WHERE organization_id = $1 AND runner_id = $2`+lock.clause(), orgID, runnerID).
		Scan(&state, &bound, &profileID, &pool)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	switch sandrunv1.RunnerState(state) {
	case sandrunv1.RunnerState_RUNNER_STATE_CREATING, sandrunv1.RunnerState_RUNNER_STATE_PREPARING, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK:
	default:
		return nil, false, nil
	}
	if bound || (rename != nil && (profileID != rename.profileID || pool != rename.key)) {
		return nil, false, nil
	}
	reg, err := l.registration(ctx, tx, runnerID)
	if err != nil {
		return nil, false, err
	}
	if rename != nil {
		if reg == nil || (rename.claimedLabel != "" && !strings.EqualFold(reg.label, rename.claimedLabel)) {
			return nil, false, nil
		}
		// Completion can resume after a lease handover. A new registration
		// clears the removal flag under the runner row lock.
		confirmed := reg.removed && reg.githubRunnerID != 0
		if !confirmed && strings.EqualFold(reg.label, label) {
			return nil, false, nil
		}
	}
	return reg, true, nil
}

// lockIdleRunnerInstallation uses the organization deletion lock order.
// The caller's installation is a snapshot and might have changed.
func (l *Layer) lockIdleRunnerInstallation(ctx context.Context, tx pgx.Tx, orgID string, inst *Installation) (*Installation, error) {
	if err := api.LockOrganizationShare(ctx, tx, orgID); err != nil {
		return nil, err
	}
	if inst == nil {
		return nil, nil
	}
	current, err := l.installation(ctx, tx, orgID, inst.ID, lockShare)
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil, nil
	}
	return current, err
}

// installationEvent applies deleted, suspend and unsuspend. deleted and
// suspend mark the link DELETED or SUSPENDED, end its QUEUED requests with
// CANCELED, end its started requests, and delete its runners that wait for
// a job. unsuspend makes a SUSPENDED link ACTIVE again (recorded decision:
// GitHub delivers events of the installation again). Other actions (for
// example created and new_permissions_accepted) are recorded and ignored.
func (l *Layer) installationEvent(ctx context.Context, tx pgx.Tx, body []byte, o *outcome) error {
	var ev installationEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return errBadPayload
	}
	o.action, o.githubInstID = ev.Action, ev.Installation.ID
	if ev.Installation.ID <= 0 {
		return o.ignore("no installation")
	}
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock("+installationLifecycleKey+")", ev.Installation.ID); err != nil {
		return err
	}
	inst, err := l.byGitHubID(ctx, tx, ev.Installation.ID, lockNone)
	if err != nil {
		return err
	}
	if inst == nil {
		return o.ignore("installation not linked")
	}
	org := inst.OrganizationID
	o.organizationID = org
	// Organization deletion locks the organization before work and cascades
	// to the installation. Lock the organization first, then recheck the link.
	if err := api.LockOrganizationShare(ctx, tx, org); err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return o.ignore("organization is being deleted")
		}
		return err
	}
	if inst, err = l.byGitHubID(ctx, tx, ev.Installation.ID, lockUpdate); err != nil {
		return err
	}
	if inst == nil || inst.OrganizationID != org {
		return o.ignore("installation not linked to this organization")
	}
	now := l.svc.NowUTC()
	// The payload login is never stored directly: a redelivered old payload
	// would overwrite a newer login. Only the verified suspension actions
	// below store the current login from the locked GitHub lookup.
	var state sandrunv1.GitHubInstallationState
	var noTransition string
	switch ev.Action {
	case "deleted":
		state = sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_DELETED
	case "suspend":
		state = sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_SUSPENDED
		if inst.State == state {
			noTransition = "installation already suspended"
		}
	case "unsuspend":
		state = sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_ACTIVE
		if inst.State != sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_SUSPENDED {
			noTransition = "installation not suspended"
		}
	default:
		return o.ignore("action not handled")
	}
	if inst.State == sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_DELETED {
		return o.ignore("installation already deleted")
	}
	login := inst.Login
	if state != sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_DELETED {
		// For an already applied action, check GitHub only if the payload
		// suggests that the login changed.
		if noTransition != "" && (ev.Installation.Account.Login == "" || ev.Installation.Account.Login == login) {
			return o.ignore(noTransition)
		}
		// Read GitHub under the installation lock so concurrent deliveries
		// cannot apply earlier state and login checks after later ones.
		lookupCtx, cancel := context.WithTimeout(ctx, installationStateTimeout)
		current, err := l.gh.InstallationState(lookupCtx, inst.GitHubID)
		cancel()
		if err != nil {
			return err
		}
		if current.Suspended != (state == sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_SUSPENDED) {
			return o.ignore("suspension action disagrees with GitHub state")
		}
		login = current.Login
	}
	if noTransition == "" || login != inst.Login {
		if _, err := tx.Exec(ctx, `UPDATE github_installations SET state = $2, update_time = $3, github_account_login = $4
			WHERE installation_id = $1`, inst.ID, int16(state), now, login); err != nil {
			return err
		}
	}
	if noTransition != "" {
		return o.ignore(noTransition)
	}
	if state == sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_ACTIVE {
		return nil
	}
	// GitHub no longer gives the app tokens for the installation, so the
	// registrations of the deleted runners cannot be removed; GitHub removes
	// JIT runners that never connect by itself.
	deleted, err := l.deactivateTx(ctx, tx, inst, nil)
	if err != nil {
		return err
	}
	o.after = append(o.after, func(ctx context.Context) {
		for _, id := range deleted {
			// The installation webhook is request-scoped; the deletion must
			// outlive it.
			l.engine.DeleteSandboxOf(context.WithoutCancel(ctx), org, id)
		}
		l.svc.WorkChanged(org)
	})
	return nil
}
