// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/privacy"
	"github.com/delinoio/mono/oss-servers/gateway/resources"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
)

// A disconnected client cannot cancel the accounting transaction. The original
// durable reservation remains in force if the database fails during settlement.
// It returns the soonest time at which a tried route ends its provider limit.
func (g *gateway) settle(ctx context.Context, op *call, a keys.Access, req routing.Request, c routing.Candidate, price metering.Price, quote metering.Quote, result native.Result, resource resources.Request, now time.Time) (time.Time, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var recovery time.Time
	err := g.db.UpdateTx(ctx, func(tx pgx.Tx, s *state) error {
		if err := g.finishAttempt(s, op.id, a, req, c, price, quote, result, op.retention, resource, op.tags, now); err != nil {
			return err
		}
		if g.recordInference != nil && chargeInference(s.Requests[op.id], op.retention) {
			if err := g.recordInference(ctx, tx, op.organization); err != nil {
				return err
			}
		}
		recovery = time.Time{}
		for _, prior := range append(slices.Clone(op.tried), c) {
			// A marker for a refused credential names no route.
			if prior.Model != "" {
				recovery = routing.Sooner(recovery, s.Routing.RecoveryFor(req, prior, 0, now))
			}
		}
		return nil
	})
	return recovery, err
}

func (g *gateway) finishAttempt(s *state, id string, a keys.Access, req routing.Request, c routing.Candidate, price metering.Price, quote metering.Quote, result native.Result, retention privacy.Request, resource resources.Request, tags map[string]string, now time.Time) error {
	t := s.Requests[id]
	if t == nil || t.Workspace != a.Workspace || t.Key != a.KeyID || t.Status != "running" || len(t.Attempts) == 0 || s.Ledger.Active[id].Workspace != a.Workspace {
		return ledger.ErrInactive
	}
	last := &t.Attempts[len(t.Attempts)-1]
	latency := max(0, now.Sub(last.At))
	last.Status, last.Code, last.DurationMS = result.Status, result.Code, latency.Milliseconds()
	t.DurationMS = max(0, now.Sub(t.At).Milliseconds())
	if result.First > 0 {
		t.FirstMS = max(0, (last.At.Sub(t.At) + result.First).Milliseconds())
	}
	t.Provider, t.Model, t.Estimated, t.Maximum = c.Provider, c.Model, quote.Expected, quote.Maximum
	t.Status = "completed"
	failed := result.Code != "" || result.Uncertain || result.Status >= 300
	if failed {
		t.Status = "failed"
		s.Resources.Unavailable(resource, c.ResourceAccount(), result.Status)
	} else {
		s.Routing.Success(req, c, now)
	}
	if t.Run != "" {
		err := s.Keys.Record(t.Workspace, t.Run, keys.Event{RequestID: id, Kind: "attempt", At: last.At, Failure: last.Code, DurationMS: last.DurationMS})
		if err != nil {
			return err
		}
	}
	// A response withheld by a guardrail may already have incurred a charge.
	// A read or cancellation can report the first usage of a stored resource.
	responseID, usageMode := responseUsageKey(resource, id), resource.UsageMode()
	premature := !t.Mock && !resource.ReportsResponseUsage() && geminiArrayPremature(retention.Path, result)
	uncertain := !resource.ReportsResponseUsage() && (result.Uncertain || premature || failed && (result.Committed && !result.ClientRejected || result.Code == "policy_denied"))
	if uncertain {
		t.Status = "uncertain"
		t.Unsettled = true
	}
	billable := !t.Mock && (uncertain || !failed && usageMode != resources.UsageNone)
	var batch string
	if billable && resource.CreatesBatch() {
		batch = createdBatch(s, t, result.Body)
	}
	var u metering.Usage
	var parsed bool
	pending, deferred := s.Responses[responseID]
	if resource.CreatesDeferredResponse() && pending.ID != id {
		if report, ok := s.Responses[id]; ok {
			responseID, pending, deferred = id, report, true
		}
	}
	awaitingResponse := deferred && pending.ID == id
	// A successful priced background stream without an attributable final
	// report still holds its reservation for reconciliation by request ID.
	unattributedResponse := responseID == id && billable && !price.Free
	if billable && batch == "" && usageMode != resources.UsageNone {
		u, parsed = metering.Parse(result.Body)
		if !uncertain {
			switch {
			case deferred:
				// The filter persists final usage before delivery. The raw
				// result can contain a provisional report from any attempt.
				if resource.ReportsResponseUsage() {
					if err := g.settleReportedResponse(s, responseID, pending, now); err != nil {
						return err
					}
				}
				billable = false
			case !parsed && (usageMode == resources.UsageReportedOnly || resource.CreatesDeferredResponse() && !price.Free),
				parsed && !s.Resources.ClaimUsage(resource, c.ResourceAccount()):
				billable = false
			}
		}
	}
	rec := requestUsage(s, t, a, c, attributionOf(tags, price))
	if batch != "" {
		// The batch has not run yet. Keep the hold, and record the usage once
		// the batch reports its end.
		rec.Usage, rec.Estimated = quote.Usage, true
		if s.Batches == nil {
			s.Batches = map[string]metering.Record{}
		}
		if _, exists := s.Batches[batch]; !exists {
			s.Batches[batch] = rec
		}
		t.Unsettled = true
		slog.Info("batch usage pending", "request_id", id, "batch", batch, "model", c.Model)
	} else if awaitingResponse || unattributedResponse {
		t.Unsettled = true
	} else if billable {
		if !parsed {
			u = quote.Usage
			rec.Estimated = true
			// A completed event stream without a usage summary has no
			// metering evidence, for example a chat completion whose client
			// did not set stream_options.include_usage. The provider can
			// have generated far more than the estimate, so keep the hold
			// until the operator reconciles it. A free route has no charge
			// to verify.
			// The relay does not extract usage from Realtime frames. A
			// batch response without an ID also leaves its charge unknown.
			// A Gemini stream is complete without usage in either wire form,
			// as server-sent events or as one JSON array.
			realtime := retention.Path == "/v1/realtime" && result.Status == http.StatusSwitchingProtocols
			if !uncertain && !price.Free && (realtime || eventStream(result.Header) || resource.CreatesBatch() || geminiStream(retention.Path)) {
				u.Incomplete = true
				slog.Warn("usage missing from completed response", "request_id", id, "provider", c.Provider, "model", c.Model)
			}
		} else {
			u = withEstimatedMedia(u, quote.Usage)
		}
		if uncertain {
			// Incomplete stream summaries cannot establish a final provider charge.
			u.Incomplete = true
			u.ChargeUSD = ""
		}
		rec.Usage = u
		if err := s.Usage.Record(rec); err != nil {
			return err
		}
		rec = s.Usage.Records[t.Workspace][id]
		t.Unsettled = rec.Basis == metering.Unknown || uncertain
		t.Tokens = rec.Usage.Tokens()
		if !rec.Estimated && latency > 0 {
			t.TokensPerSecond = float64(u.Output) / latency.Seconds()
		}
	}
	if t.Unsettled {
		if err := s.Ledger.Uncertain(id); err != nil {
			return err
		}
	} else if err := g.debit(s, t, rec, billable, now); err != nil {
		return err
	}
	if err := finishRetention(s, t, retention, result, resource, failed, uncertain || awaitingResponse || unattributedResponse, now); err != nil {
		return err
	}
	if awaitingResponse {
		if err := g.settleReportedResponse(s, responseID, pending, now); err != nil {
			return err
		}
	}

	outcome := providerOutcome(result)
	if outcome != "" {
		s.Routing.ObserveResponse(c, outcome, result.Header, latency, now, s.space(t.Workspace).Config.Health)
	} else {
		// No evidence about the model, such as a client cancellation or a client
		// error, so a trial of an unhealthy model must not stay claimed.
		s.Routing.EndTrial(c)
	}
	s.Routing.UpdateQuota(c, result.Header, now)
	s.Monitor.Observe(monitor.Sample{Workspace: t.Workspace, Key: t.Key, Provider: c.Provider, Model: c.Model, Tokens: t.Tokens, MicroUSD: t.MicroUSD, Failed: failed, Mock: t.Mock, KeyFailure: outcome == routing.Unauthorized || outcome == routing.Throttled || outcome == routing.Exhausted || outcome == "", Latency: latency}, now)
	return nil
}

func requestUsage(s *state, t *trace, a keys.Access, c routing.Candidate, attributed attribution) metering.Record {
	return metering.Record{
		ID: t.ID, At: t.At, Workspace: t.Workspace, User: a.Owner, Team: s.Identity.Workspaces[t.Workspace].Team,
		Key: t.Key, Run: t.Run, Alias: t.Alias, Model: c.Model, Provider: c.Provider, ProviderKey: c.Key, Account: c.Account,
		Price: attributed.Price, Customer: attributed.Customer, Tags: attributed.Tags, Shadow: t.Shadow, Mock: t.Mock,
	}
}

// Some token summaries omit separately priced input media.
func withEstimatedMedia(u, estimate metering.Usage) metering.Usage {
	if u.ChargeUSD == "" {
		u.Images = max(u.Images, estimate.Images)
		u.AudioMS = max(u.AudioMS, estimate.AudioMS)
		u.VideoMS = max(u.VideoMS, estimate.VideoMS)
	}
	return u
}

func providerOutcome(result native.Result) routing.Outcome {
	switch {
	case result.Code == "dispatch_unavailable":
		// Preparation failed locally before contacting the provider.
		return ""
	case result.Code == "" && !result.Uncertain && result.Status < 300:
		return routing.Success
	case result.Code == "policy_denied" || result.Cause == native.CauseModelDenied:
		// A local policy or the plan refused this request, not the credential.
		return ""
	case result.Cause == native.CauseExhausted || result.Status == http.StatusPaymentRequired:
		return routing.Exhausted
	case result.Status == http.StatusTooManyRequests:
		return routing.Throttled
	case result.Status == http.StatusUnauthorized:
		return routing.Unauthorized
	case result.Status == http.StatusForbidden:
		// Without provider evidence, a 403 denies one request. It does not
		// show that the shared credential is invalid.
		return ""
	case result.Code == "timeout" || result.Status == http.StatusGatewayTimeout:
		return routing.Timeout
	case result.Status >= 500:
		return routing.Failure
	default:
		return "" // Client or policy errors do not measure provider health.
	}
}

// attributionOf separates the customer from the tags of a request, which
// carry it under a reserved name.
func attributionOf(tags map[string]string, price metering.Price) attribution {
	a := attribution{Customer: tags["\x00customer"], Tags: maps.Clone(tags), Price: price}
	delete(a.Tags, "\x00customer")
	return a
}

// eventStream reports whether the provider framed its response as server-sent
// events, whatever the request asked for.
func eventStream(header http.Header) bool {
	return strings.HasPrefix(strings.ToLower(header.Get("Content-Type")), "text/event-stream")
}

// geminiStream reports whether the request asked for a Gemini streaming
// response, which the provider can answer as server-sent events or as one
// JSON array.
func geminiStream(path string) bool {
	return strings.HasSuffix(path, ":streamGenerateContent")
}

// geminiArrayPremature reports whether a successful Gemini stream response
// arrived as a JSON array without its terminal signal.
func geminiArrayPremature(path string, result native.Result) bool {
	return result.Status >= 200 && result.Status < 300 && geminiStream(path) &&
		!eventStream(result.Header) && !metering.GeminiStreamArrayComplete(result.Body)
}

func finishRetention(s *state, t *trace, r privacy.Request, result native.Result, resource resources.Request, failed, uncertain bool, now time.Time) error {
	var body []byte
	var job string
	if !failed && !t.Shadow && !eventStream(result.Header) {
		switch r.Path {
		case string(resources.Video), string(resources.Batch):
			var out struct{ ID string }
			if r.Method == http.MethodPost && json.Unmarshal(result.Body, &out) == nil {
				if ownsResource(s, t, out.ID, resources.Kind(r.Path)) {
					job = out.ID
				}
			}
		default:
			sp := s.space(t.Workspace)
			cfg := sp.Config
			// A later workspace epoch has already invalidated this cache partition.
			// Managed results need fresh ownership and expiry checks on each read.
			if sp.Epoch == r.WorkspaceEpoch && cfg.StoreResults && cfg.CacheSeconds > 0 && !resource.Managed {
				body = result.Body
				r.CacheTTL = min(r.CacheTTL, time.Duration(cfg.CacheSeconds)*time.Second)
			}
		}
	}
	return s.Privacy.Complete(r, body, job, uncertain, now)
}

// debit updates all original budget windows and the durable Hybrid outbox once.
// Callers must roll back the enclosing transaction on any error.
func (g *gateway) debit(s *state, t *trace, r metering.Record, billable bool, now time.Time) error {
	observe := func(b ledger.Settled) {
		percent := 100.0
		if b.Amount > 0 {
			percent = 100 * float64(b.Used) / float64(b.Amount)
		}
		if b.Window == "" {
			s.Monitor.Notify(t.Workspace, monitor.Budget, b.Scope, percent, now)
			return
		}
		// Keep one threshold latch per calendar window. A late settlement
		// charges its original window and must not change the latch of the
		// window that is current at settlement time. The window key starts
		// with the period, for example "customer/daily/2027-01-15T00:00:00Z".
		s.Monitor.NotifyUntil(t.Workspace, monitor.Budget, b.Scope+"/"+b.Window, percent, b.End, now)
	}
	if err := s.Ledger.SettleWithBudgets(t.ID, r.MicroUSD, r.Usage.Tokens(), now, observe); err != nil {
		return err
	}
	t.MicroUSD, t.Tokens, t.Unsettled = r.MicroUSD, r.Usage.Tokens(), false
	// A settled request never needs a rebuilt usage record.
	delete(s.Attribution, t.ID)
	if t.Run != "" {
		var failure string
		if len(t.Attempts) > 0 {
			failure = t.Attempts[len(t.Attempts)-1].Code
		}
		if err := s.Keys.Record(t.Workspace, t.Run, keys.Event{RequestID: t.ID, Kind: "request", At: t.At, DurationMS: t.DurationMS, Tokens: t.Tokens, MicroUSD: t.MicroUSD, Failure: failure}); err != nil {
			return err
		}
	}
	if billable && g.cloud != nil {
		return s.Hybrid.Record(now, hybrid.Usage{Input: r.Usage.Input, Output: r.Usage.Output, MicroUSD: r.MicroUSD, Mock: t.Mock})
	}
	return nil
}

type reconcileInput struct {
	ID, ChargeUSD string
	Input, Output *int64
}

const invalidCharge = "The charge must be a nonnegative decimal string in USD, such as 0.0125."

func (s *state) reconcilableRequest(ws, id string) *trace {
	t := s.Requests[id]
	hold := s.Ledger.Active[id]
	if t == nil || t.Workspace != ws || !t.Unsettled || hold.Workspace != ws || !hold.Uncertain {
		return nil
	}
	return t
}

// reconcile accepts a confirmed provider amount, including explicit zero.
// A crash after dispatch can leave only a trace, a reservation and the stored
// attribution. Reconstruct the usage record from them without resending the
// original request.
func (g *gateway) reconcile(s *state, ws string, raw json.RawMessage, now time.Time) (any, error) {
	var in reconcileInput
	if err := decode(raw, &in); err != nil {
		return nil, err
	}
	if in.ID == "" {
		return nil, invalid("/ID", "Select the request to reconcile.", "Call request.list and use the ID of a request with ReconciliationEligible set to true.")
	}
	if in.ChargeUSD == "" {
		return nil, invalid("/ChargeUSD", invalidCharge, "")
	}
	t := s.reconcilableRequest(ws, in.ID)
	if t == nil {
		return nil, errDenied
	}
	hold := s.Ledger.Active[in.ID]
	r, exists := s.Usage.Records[ws][in.ID]
	batch, waiting, isBatch := s.pendingBatch(in.ID)
	response, deferred, isResponse := s.pendingResponse(in.ID)
	switch {
	case exists:
	case isBatch:
		// A batch request keeps its attribution and rates until it ends.
		r = waiting
	case isResponse:
		r = deferred
	default:
		r = metering.Record{ID: in.ID, Account: hold.Candidate.Account, Workspace: ws, At: t.At, Key: t.Key, Run: t.Run, Provider: t.Provider, Model: t.Model, Alias: t.Alias, Mock: t.Mock, Shadow: t.Shadow, Team: s.Identity.Workspaces[ws].Team}
		if k := s.Keys.Keys[t.Key]; k != nil && k.Workspace == ws {
			r.User = k.Owner
		}
		if n := len(t.Attempts); n > 0 {
			r.ProviderKey = t.Attempts[n-1].Key
		}
		stored, ok := s.Attribution[in.ID]
		if !ok {
			slog.Warn("missing dispatch attribution", "request_id", in.ID)
			return nil, errDenied
		}
		r.Customer, r.Tags, r.Price = stored.Customer, stored.Tags, stored.Price
	}
	if in.Input != nil {
		r.Usage.Input = *in.Input
		// An estimate can attribute all input to the cache. The verified total
		// replaces that breakdown when the two no longer agree.
		if u := r.Usage; u.Cached > u.Input || u.CacheWrite > u.Input-u.Cached {
			r.Usage.Cached, r.Usage.CacheWrite, r.Usage.CacheWrite5m, r.Usage.CacheWrite1h = 0, 0, 0, 0
		}
	}
	if in.Output != nil {
		r.Usage.Output = *in.Output
	}
	if in.Input != nil && in.Output != nil {
		r.Estimated = false
	}
	r.Usage.ChargeUSD = in.ChargeUSD
	cost, known := metering.Cost(r.Usage, r.Price)
	if !known {
		return nil, invalid("/ChargeUSD", invalidCharge, "Input and Output are token counts and must not be negative.")
	}
	if (t.Mock || r.Price.Free) && cost != 0 {
		return nil, invalid("/ChargeUSD", "The charge of a Mock or free request must be 0.", "")
	}
	r.Basis, r.MicroUSD = metering.Reported, cost
	if err := g.debit(s, t, r, !t.Mock, now); err != nil {
		return nil, err
	}
	if exists {
		s.Usage.Records[ws][in.ID] = r
	} else if err := s.Usage.Record(r); err != nil {
		return nil, err
	}
	if isBatch {
		delete(s.Batches, batch)
	}
	if isResponse {
		delete(s.Responses, response)
	}
	if err := s.Privacy.Recover(ws, in.ID, true, g.idempotencyTTL, now); err != nil {
		return nil, err
	}
	if t.Status == "uncertain" {
		t.Status = "reconciled"
	}
	return t, nil
}

func chargeInference(request *trace, original privacy.Request) bool {
	return request.Status == "completed" && !request.Mock && !request.Shadow && native.StartsInference(original.Method, original.Path)
}
