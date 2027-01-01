// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/guard"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/privacy"
	"github.com/delinoio/mono/oss-servers/gateway/resources"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/secrets"
)

func reject(w http.ResponseWriter, r *http.Request, id string, err error) {
	status, code, retry := 503, "verification_failed", true
	var wait recoveringError
	switch {
	case errors.As(err, &wait):
		status, code = 429, "rate_limit"
		setRetryAfter(w, wait.at, time.Now())
	case errors.Is(err, keys.ErrDenied):
		status, code, retry = 401, "authentication", false
	case errors.Is(err, errInvalid), errors.Is(err, native.ErrInvalid), errors.Is(err, resources.ErrInvalid), errors.Is(err, guard.ErrPayload):
		status, code, retry = 400, "invalid_request", false
	case errors.Is(err, errDenied), errors.Is(err, guard.ErrBlocked), errors.Is(err, ledger.ErrPriority):
		status, code, retry = 403, "permission_denied", false
	case errors.Is(err, routing.ErrNoRoute):
		status, code, retry = 422, "no_eligible_route", false
	case errors.Is(err, resources.ErrUnavailable):
		status, code, retry = 404, "resource_unavailable", false
	case errors.Is(err, ledger.ErrBudget), errors.Is(err, ledger.ErrLimit):
		status, code, retry = 402, "budget_exhausted", false
	case errors.Is(err, ledger.ErrUnknownPrice):
		status, code, retry = 503, "price_unknown", false
	case errors.Is(err, ledger.ErrCapacity):
		status, code = 429, "capacity"
	case errors.Is(err, ledger.ErrFull):
		status, code = 429, "queue_full"
	case errors.Is(err, ledger.ErrExpired):
		status, code = 429, "queue_expired"
	case errors.Is(err, ledger.ErrRate):
		status, code = 429, "rate_limit"
	case errors.Is(err, privacy.ErrConflict):
		status, code, retry = 409, "idempotency_conflict", false
	case errors.Is(err, context.DeadlineExceeded):
		status, code = 504, "timeout"
	}
	slog.Info("request declined", "request_id", id, "code", code)
	native.Error(w, r, status, code, id, retry)
}

func (g *gateway) decline(ctx context.Context, op *call, d dispatch) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if d.access.Workspace == "" && op.retention.Workspace == "" {
		return
	}
	err := g.db.Update(ctx, func(s *state) error {
		t := s.Requests[op.id]
		if t == nil {
			if s.Requests == nil {
				s.Requests = map[string]*trace{}
			}
			t = &trace{ID: op.id, Workspace: d.access.Workspace, Key: d.access.KeyID, Run: d.access.RunID, At: op.start, Status: "denied"}
			s.Requests[op.id] = t
		}
		if t.Status == "queued" {
			s.Ledger.Cancel(op.id)
			t.Status = "cancelled"
			if err := s.Privacy.Recover(t.Workspace, t.ID, true, g.idempotencyTTL, time.Now()); err != nil {
				return err
			}
		}
		t.Events = append(t.Events, d.events...)
		return nil
	})
	if err != nil {
		slog.Error("decline record unavailable", "request_id", op.id)
	}
}

func replay(w http.ResponseWriter, r *http.Request, d dispatch) {
	hit := d.replay
	if hit.ID != "" {
		w.Header().Set("X-Request-ID", hit.ID)
	}
	w.Header().Set("Content-Type", "application/json")
	switch hit.Status {
	case privacy.Pending:
		w.WriteHeader(202)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "pending", "request_id": hit.ID})
	case privacy.Replay:
		body, _, err := guard.Response(hit.Body, d.decision.Guards...)
		if err != nil {
			reject(w, r, hit.ID, err)
			return
		}
		w.Header().Set("X-Delino-Gateway-Cache", "hit")
		_, _ = w.Write(body)
	default:
		native.Error(w, r, 409, string(hit.Status), w.Header().Get("X-Request-ID"), false)
	}
}

// Resolve the key outside PostgreSQL. Recheck the revision, live token and
// policy before the first upstream byte, including on queue exit and retries.
func (g *gateway) prepare(ctx context.Context, r *http.Request, op *call, d *dispatch) error {
	c := d.candidate
	var refresh error
	if c.Key != "" {
		d.target.Key, refresh = secrets.Resolve(ctx, g.key, d.access.Workspace, c.Key, d.target.BaseURL, d.credential.Value)
	}
	err := g.db.Update(ctx, func(s *state) error {
		now := time.Now().UTC()
		a, err := g.authorize(s, r, now, true)
		if err != nil {
			return err
		}
		sp := s.space(a.Workspace)
		if !reflect.DeepEqual(a, d.access) || sp.Epoch != d.epoch || s.Requests[op.id] == nil || s.Requests[op.id].Status != "running" {
			return errDenied
		}
		if c.Key != "" {
			cred := sp.Credentials[c.Key]
			if cred.Revision != d.credential.Revision {
				return errDenied
			}
			if s.ownerDenial(a.Workspace, cred, a) != "" {
				return errDenied
			}
			cred.Status.Record(now, refresh)
			sp.Credentials[c.Key] = cred
			if refresh != nil {
				return nil
			}
		}
		// Resource expiry and deletion change neither the access, the epoch
		// nor the credential revision. Recheck the references that admit
		// resolved so that no stale upstream identifier is dispatched.
		if err := s.Resources.Revalidate(d.grant, d.resource, c.ResourceAccount(), now); err != nil {
			slog.Info("resource grant lapsed before dispatch", "request_id", op.id)
			return err
		}
		if d.decision.Request.TokenQuota == routing.SeparateTokenQuota {
			if err := s.Routing.ConsumeRequest(c, now); err != nil {
				return err
			}
		} else if err := s.Routing.Consume(c, d.decision.Admission.Candidates[d.index].Tokens, now); err != nil {
			return err
		}
		return s.Ledger.MarkDispatched(op.id)
	})
	if err != nil {
		return err
	}
	return refresh
}

func (g *gateway) dispatch(ctx context.Context, w http.ResponseWriter, r *http.Request, op *call, d *dispatch) native.Result {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	body, err := d.resource.UpstreamBody()
	if err != nil {
		return native.Result{Code: "invalid_request", Status: http.StatusBadRequest}
	}
	d.request.Body = body
	if err := g.prepare(ctx, r, op, d); err != nil {
		// A concurrent dispatch can take the last quota after admission. The
		// provider received nothing, so another route can still serve this.
		return native.Result{Code: "dispatch_unavailable", Status: 503, Retryable: errors.Is(err, secrets.ErrUnavailable) || errors.Is(err, routing.ErrQuota)}
	}
	if len(op.tried) == 0 && !isShadow(ctx) {
		g.shadow(r, op.original, d.access, d.cfg)
	}
	if d.access.RunID != "" {
		model, provider := d.candidate.Model, d.candidate.Provider
		go pollRunAuthorization(ctx, cancel, op.id, time.Now(), func(ctx context.Context) error {
			return g.db.View(ctx, func(s *state) error {
				access, err := g.authorize(s, r, time.Now(), false)
				if err != nil {
					return err
				}
				if !access.Allows(model, provider) {
					return errDenied
				}
				return nil
			})
		})
	}
	filter := func(framing native.Framing, body []byte, events []guard.Event, filterErr error) ([]byte, error) {
		if len(events) == 0 && !d.resource.Bound() {
			return body, filterErr
		}
		stream := framing == native.FramingEvents
		var resource resources.Request
		var rewritten []byte
		var needsWrite bool
		apply := func(s *state, write bool) error {
			now := time.Now().UTC()
			if _, err := g.authorize(s, r, now, !stream); err != nil {
				return err
			}
			t := s.Requests[op.id]
			if t == nil || s.space(t.Workspace).Epoch != d.epoch {
				return errDenied
			}
			if write {
				t.Events = append(t.Events, events...)
			}
			// Each transaction starts from the original bytes and request.
			// A handle assigned by the read pass may differ after a concurrent write.
			resource, rewritten = d.resource, body
			if filterErr != nil || len(body) == 0 || !resource.Bound() {
				return nil
			}
			var err error
			rewritten, needsWrite, err = s.Resources.Response(d.grant, &resource, d.candidate.ResourceAccount(), body, now)
			if err != nil || !write && needsWrite {
				return err
			}
			if resource.CreatesDeferredResponse() || resource.ReportsResponseUsage() {
				needsWrite, err = s.recordBackgroundResponseUsage(t, d, resource, rewritten, write)
			}
			return err
		}
		if stream && len(events) == 0 {
			if err := g.db.View(ctx, func(s *state) error { return apply(s, false) }); err != nil {
				return nil, err
			}
			if !needsWrite {
				d.resource = resource
				return rewritten, filterErr
			}
		}
		if err := g.db.Update(ctx, func(s *state) error { return apply(s, true) }); err != nil {
			return nil, err
		}
		d.resource = resource
		return rewritten, filterErr
	}
	if d.target.SessionHeader != "" {
		d.target.Session = g.upstreamSession(d, op)
	}
	guardResponse(&d.target, op.id, d.request, d.decision.Guards, filter)
	return native.Dispatch(ctx, w, r, d.request, d.target)
}

func pollRunAuthorization(ctx context.Context, cancel context.CancelFunc, requestID string, dispatchedAt time.Time, check func(context.Context) error) {
	const verificationGrace = 5 * time.Second
	deadline := dispatchedAt.Add(verificationGrace)
	timeout := time.NewTimer(time.Until(deadline))
	defer timeout.Stop()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	ticks := ticker.C
	checked := make(chan error, 1)
	failing := false
poll:
	for {
		select {
		case <-ctx.Done():
			return
		case <-timeout.C:
			break poll
		case <-ticks:
			if !time.Now().Before(deadline) {
				break poll
			}
			// Allow one read at a time. Its result can arrive after cancellation.
			ticks = nil
			go func() { checked <- check(ctx) }()
		case err := <-checked:
			if ctx.Err() != nil {
				return
			}
			now := time.Now()
			if !now.Before(deadline) {
				break poll
			}
			ticks = ticker.C
			switch {
			case err == nil:
				deadline = now.Add(verificationGrace)
				timeout.Reset(time.Until(deadline))
				failing = false
			case errors.Is(err, keys.ErrDenied), errors.Is(err, errDenied):
				cancel()
				return
			case !failing:
				slog.WarnContext(ctx, "run authorization unavailable", "request_id", requestID, "outcome", "read_failed")
				failing = true
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	cancel()
	if !failing {
		slog.WarnContext(ctx, "run authorization unavailable", "request_id", requestID, "outcome", "read_failed")
	}
	slog.WarnContext(ctx, "run authorization unavailable", "request_id", requestID, "outcome", "cancelled")
}

// guardResponse selects the guard mode from the framing that the provider
// actually returns. A provider can answer a streaming request with one JSON
// body, or a plain request with server-sent events. Inspect a JSON body as a
// single document, and buffer event streams to check tool names split across
// deltas. The request stream flag only applies when no framing is reported,
// as for WebSocket messages.
func guardResponse(t *native.Target, id string, request native.Request, policies []guard.Policy, filter func(native.Framing, []byte, []guard.Event, error) ([]byte, error)) {
	var framing native.Framing
	forward := func(b []byte, events []guard.Event, err error) ([]byte, error) {
		return filter(framing, b, events, err)
	}
	if request.Method == http.MethodGet && request.Operation == "/v1/responses/{id}/input_items" {
		t.Framed = func(f native.Framing) { framing = f }
		t.Filter = func(b []byte) ([]byte, error) {
			return forward(guard.ResponseInputItems(b, policies...))
		}
		return
	}
	stream := request.Stream
	s := guard.NewStream(policies...)
	events := stream
	t.Framed = func(f native.Framing) {
		framing = f
		events = f == native.FramingEvents
		if events != stream {
			slog.Info("response framing differs from request", "request_id", id, "stream_requested", stream, "framing", f.String())
		}
	}
	t.Filter = func(b []byte) ([]byte, error) {
		if len(policies) == 0 {
			return forward(b, nil, nil)
		}
		if events {
			return forward(s.Push(b))
		}
		return forward(guard.Response(b, policies...))
	}
	if len(policies) > 0 {
		t.Finish = func() ([]byte, error) { return forward(s.Finish()) }
	}
}

const (
	initialQueuePollDelay = 50 * time.Millisecond
	maxQueuePollDelay     = time.Second
)

func queuePollDelay(delay time.Duration) time.Duration {
	// Jitter across a 20% window to spread state writes. Narrow the window
	// at the cap so even the longest wait ends within a second.
	jitter := delay / 10
	earliest, latest := delay-jitter, min(delay+jitter, maxQueuePollDelay)
	return earliest + rand.N(latest-earliest)
}

func (g *gateway) infer(w http.ResponseWriter, r *http.Request) {
	op := &call{id: newID(), start: time.Now().UTC(), tags: map[string]string{}}
	ctx, end := monitor.Start(r.Context(), op.id)
	defer end()
	w.Header().Set("X-Request-ID", op.id)
	admission, release := g.admissionContext(ctx)
	defer release()
	// Reject a missing, ambiguous or bad credential before the request body is
	// read, so that an anonymous client cannot make the process buffer up to
	// 64 MiB per request. A missing or ambiguous token is refused without
	// database access. Otherwise this read takes no lock, so a bad credential
	// also cannot take the installation row lock that all authenticated
	// mutations share. It authorizes nothing: admission checks the credential
	// again under the lock.
	if native.Token(r) == "" {
		slog.Info("request without a usable credential", "request_id", op.id)
		reject(w, r, op.id, keys.ErrDenied)
		return
	}
	var preview decision
	var previewConfig settings
	if err := g.db.View(admission, func(s *state) error {
		a, err := g.authorize(s, r, time.Now().UTC(), false)
		if err != nil {
			return err
		}
		previewConfig = s.space(a.Workspace).Config
		// Collect guards in the existing authentication snapshot. The write
		// transaction still plans the request and checks the current guards.
		_, _, _ = preview.scopes(a, previewConfig, r.Header.Get("X-Delino-Gateway-Customer"))
		return nil
	}); err != nil {
		reject(w, r, op.id, err)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<20))
	if err != nil {
		native.Error(w, r, 413, "payload_too_large", op.id, false)
		return
	}
	op.original, err = native.Parse(r, body)
	if err != nil {
		var refused native.BatchInputError
		if errors.As(err, &refused) {
			slog.Info("batch input refused", "request_id", op.id, "line", refused.Line, "reason", refused.Reason)
			refused.Respond(w, r, op.id)
			return
		}
		reject(w, r, op.id, err)
		return
	}
	if len(r.Header.Values("X-Delino-Gateway-Run")) > 1 || len(r.Header.Values("X-Delino-Gateway-Tags")) > 1 {
		reject(w, r, op.id, errInvalid)
		return
	}
	if raw := r.Header.Get("X-Delino-Gateway-Tags"); raw != "" {
		if len(raw) > 4096 || decode([]byte(raw), &op.tags) != nil {
			reject(w, r, op.id, errInvalid)
			return
		}
		for k := range op.tags {
			if strings.ContainsRune(k, 0) {
				reject(w, r, op.id, errInvalid)
				return
			}
		}
	}
	op.tags["\x00customer"] = r.Header.Get("X-Delino-Gateway-Customer")
	if len(r.Header.Values("Idempotency-Key")) > 1 {
		reject(w, r, op.id, errInvalid)
		return
	}
	q := op.original
	_, aliasKnown := previewConfig.Aliases[cmp.Or(q.Model, previewConfig.DefaultAlias)]
	if len(preview.Guards) > 0 && len(q.Body) > 0 && aliasKnown && inspectableRequest(q) &&
		len(r.Header.Values("X-Delino-Gateway-Customer")) <= 1 && len(r.Header.Values("X-Delino-Gateway-Priority")) <= 1 {
		digest, err := inspectionPolicyDigest(preview.Guards)
		if err != nil {
			reject(w, r, op.id, err)
			return
		}
		deadline := op.start.Add(time.Duration(cmp.Or(previewConfig.TimeoutSeconds, 120)) * time.Second)
		inspectCtx, cancel := context.WithDeadline(admission, deadline)
		err = g.inspectRequest(inspectCtx, op, &inspectionRequired{policies: preview.Guards, digest: digest})
		cancel()
		// A deadline from the snapshot can be stale. Admission checks the
		// live deadline and retries inspection if it can still admit.
		if err != nil && (!errors.Is(err, context.DeadlineExceeded) || admission.Err() != nil) {
			reject(w, r, op.id, err)
			return
		}
	}
	var last dispatch
	var result native.Result
	attempts := 0
	var skipped time.Time
	queueDelay := initialQueuePollDelay
	for {
		// A fallback belongs to a request that already reached a provider, so
		// only the first admission ends when the server drains.
		phase := admission
		if attempts > 0 {
			phase = ctx
		}
		d, err := g.admit(phase, r, op)
		if errors.Is(err, errCheckBilling) {
			allowed, checkErr := g.allowInference(phase, op.organization)
			if checkErr == nil && allowed {
				// Recheck the live key, policy and route under the lock.
				continue
			}
			err = checkErr
			if err == nil {
				err = errDenied
			}
		}
		if err == nil && d.queued {
			select {
			case <-phase.Done():
				err = phase.Err()
			case <-time.After(queuePollDelay(queueDelay)):
				queueDelay = min(2*queueDelay, maxQueuePollDelay)
				continue
			}
		}
		if err != nil {
			if len(op.tried) > 0 {
				skipped = d.decision.Plan.RetryAt()
				break
			}
			g.decline(ctx, op, d)
			reject(w, r, op.id, err)
			return
		}
		if d.replay.Status != "" {
			replay(w, r, d)
			return
		}
		attempts++
		attemptCtx, cancel := context.WithDeadline(ctx, op.deadline)
		result = g.dispatch(attemptCtx, w, r, op, &d)
		last = d
		cancel()
		if !canFallBack(result) || ctx.Err() != nil || !time.Now().Before(op.deadline) {
			break
		}
		op.prior = result
		op.exclude(d.candidate, result)
	}
	d := last
	recovery, err := g.settle(ctx, op, d.access, d.decision.Request, d.candidate, d.decision.Prices[d.index], d.decision.Quotes[d.index], result, d.resource, time.Now().UTC())
	if err != nil {
		slog.Error("settlement pending", "request_id", op.id)
		if !result.Committed {
			native.Error(w, r, 503, "settlement_pending", op.id, false)
		}
		return
	}
	if d.resource.CreatesBatch() || d.resource.ReadsBatch() {
		g.settleBatches(ctx, d.access.Workspace, result.Body)
	}
	slog.Info("request finished", "request_id", op.id, "status", result.Status, "attempts", attempts, "mock", d.candidate.Mock)
	if !result.Committed {
		final, at := finalFailure(op.failures, result, skipped, routing.Sooner(recovery, skipped))
		writeFailure(w, r, op.id, final, at, time.Now())
	}
}
