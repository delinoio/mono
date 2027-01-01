// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/guard"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/privacy"
	"github.com/delinoio/mono/oss-servers/gateway/resources"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
)

// call is transient. Only the trace and keyed fingerprints enter the database.
type call struct {
	id              string
	organization    string
	start, deadline time.Time
	original        native.Request
	input           *admissionInput
	inspection      *requestInspection
	tried           []routing.Candidate
	prior           native.Result
	failures        []native.Result
	retention       privacy.Request
	tags            map[string]string
}

type admissionInput struct {
	resources resources.ParsedRequest
	planning  planningBody
}

type dispatch struct {
	events     []guard.Event
	access     keys.Access
	cfg        settings
	decision   decision
	index      int
	candidate  routing.Candidate
	epoch      uint64
	credential credential
	grant      resources.Grant
	resource   resources.Request
	request    native.Request
	target     native.Target
	replay     privacy.Result
	queued     bool
}

type requestInspectionKey struct {
	body, policies [sha256.Size]byte
	audioOutput    bool
}

type requestInspection struct {
	key           requestInspectionKey
	resourceInput *resources.ParsedRequest
	events        []guard.Event
	err           error
}

type inspectionRequired struct {
	policies []guard.Policy
	digest   [sha256.Size]byte
}

func (*inspectionRequired) Error() string { return "request requires content inspection" }

// A single full-size inspection can use substantial memory. Share the slot
// across installations in the process to bound the additional working set.
var requestInspectionSlot = make(chan struct{}, 1)

// guardRequest applies the content and tool policies to a request.
func guardRequest(ctx context.Context, q native.Request, policies []guard.Policy) ([]byte, []guard.Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if q.AudioOutput {
		if events, err := guard.AudioOutput(policies...); err != nil {
			return nil, events, err
		}
	}
	return guard.RequestContext(ctx, q.Body, policies...)
}

func inspectableRequest(q native.Request) bool {
	return q.Path != "/v1/realtime" && !strings.HasPrefix(q.ContentType, "multipart/") &&
		!strings.HasSuffix(q.Path, "/content") && q.Path != "/v1/audio/speech"
}

func inspectionPolicyDigest(policies []guard.Policy) ([sha256.Size]byte, error) {
	encoded, err := json.Marshal(policies)
	return sha256.Sum256(encoded), err
}

func (g *gateway) inspectRequest(ctx context.Context, op *call, needed *inspectionRequired) error {
	select {
	case requestInspectionSlot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-requestInspectionSlot }()
	if err := ctx.Err(); err != nil {
		return err
	}
	q := op.original
	key := requestInspectionKey{body: sha256.Sum256(q.Body), policies: needed.digest, audioOutput: q.AudioOutput}
	inspect := g.requestInspector
	if inspect == nil {
		inspect = guardRequest
	}
	body, events, err := inspect(ctx, q, needed.policies)
	result := &requestInspection{key: key, events: events, err: err}
	if err == nil && ctx.Err() == nil && !bytes.Equal(q.Body, body) {
		// Keep reference validation with the inspection that rewrote the body.
		input := resources.ParseRequest(q.Method, q.Path, q.Query, body)
		result.resourceInput = &input
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	op.inspection = result
	return nil
}

func (g *gateway) authorize(s *state, r *http.Request, now time.Time, recordUse bool) (keys.Access, error) {
	authenticate := s.Keys.CheckToken
	if recordUse {
		authenticate = s.Keys.Authenticate
	}
	a, err := authenticate(native.Token(r), r.Header.Get("X-Delino-Gateway-Run"), now)
	if err != nil {
		return a, keys.ErrDenied
	}
	if !s.Identity.Authorize(a.Owner, a.Workspace, identity.Use) {
		return a, errDenied
	}
	if g.cloud != nil && !g.cloud.Allowed(&s.Hybrid, now) {
		return a, errDenied
	}
	return a, nil
}

var errCheckBilling = errors.New("hosted inference requires billing authorization")

func (g *gateway) admit(ctx context.Context, r *http.Request, op *call) (dispatch, error) {
	if op.input == nil {
		q := op.original
		op.input = &admissionInput{
			resources: resources.ParseRequest(q.Method, q.Path, q.Query, q.Body),
			planning:  planningBody{text: selectionText(q.Body), measurement: measureRequest(q.Body).ForQuotes()},
		}
	}
	// Admission starts from the same original body on each pass. Hash it
	// outside the transaction, and only when the call needs inspection.
	var bodyDigest [sha256.Size]byte
	if op.inspection != nil {
		bodyDigest = sha256.Sum256(op.original.Body)
	}
	for {
		d, err := g.admitOnce(ctx, r, op, bodyDigest)
		var needed *inspectionRequired
		if !errors.As(err, &needed) {
			return d, err
		}
		inspectionCtx, cancel := context.WithDeadline(ctx, op.deadline)
		err = g.inspectRequest(inspectionCtx, op, needed)
		cancel()
		if err != nil {
			return d, err
		}
		bodyDigest = op.inspection.key.body
	}
}

func (g *gateway) admitOnce(ctx context.Context, r *http.Request, op *call, bodyDigest [sha256.Size]byte) (dispatch, error) {
	var d dispatch
	err := g.db.Update(ctx, func(s *state) error {
		now := time.Now().UTC()
		a, err := g.authorize(s, r, now, true)
		if err != nil {
			return err
		}
		sp := s.space(a.Workspace)
		cfg := sp.Config
		q := op.original
		// Return before d.access is set, so that this invalid request records
		// no denied trace and no resource error replaces invalid_request.
		if missingDefaultAlias(cfg, q) {
			return errInvalid
		}
		d.access = a
		d.cfg, d.epoch = cfg, sp.Epoch
		if !shadowAllowed(ctx, cfg, a, q.Model) {
			return errDenied
		}
		if op.deadline.IsZero() {
			op.deadline = op.start.Add(time.Duration(cmp.Or(cfg.TimeoutSeconds, 120)) * time.Second)
		}
		if !now.Before(op.deadline) {
			return context.DeadlineExceeded
		}
		d.grant = resources.Grant{Workspace: a.Workspace, Key: cmp.Or(a.EphemeralID, a.KeyID), BaseURL: g.publicOrigin}
		if cfg.ResourceSeconds > 0 {
			d.grant.Expires = now.Add(time.Duration(cfg.ResourceSeconds) * time.Second)
		}
		d.resource, err = s.Resources.Prepare(d.grant, op.input.resources, now)
		if err != nil {
			return err
		}
		if d.resource.CreatesBatch() {
			// The provider runs the model that the input file names, so plan
			// for that model. A file without these facts is not proven to be
			// batch input, for example one from before the gateway read them.
			if d.resource.Input == nil {
				slog.Info("batch input unverified", "request_id", op.id)
				return errInvalid
			}
			q.Workload = d.resource.Input
		}
		d.resource.Input = cmp.Or(q.BatchInput, d.resource.Input)
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		dec, err := planRequest(s, a, q, &op.input.planning, r.Header, ip, op.id, d.resource.Account, op.tried, now)
		if err != nil {
			d.decision = dec
			return recovering(err, dec.Plan)
		}
		if len(dec.Plan.Routes) == 0 {
			return routing.ErrNoRoute
		}
		d.decision = dec
		if len(dec.Guards) > 0 {
			if !inspectableRequest(q) {
				return errDenied
			}
			if len(q.Body) > 0 {
				digest, err := inspectionPolicyDigest(dec.Guards)
				if err != nil {
					return err
				}
				key := requestInspectionKey{body: bodyDigest, policies: digest, audioOutput: q.AudioOutput}
				result := op.inspection
				if result == nil || result.key != key {
					// Roll back and inspect the original body without the row lock.
					return &inspectionRequired{policies: dec.Guards, digest: key.policies}
				}
				d.events = result.events
				if result.err != nil {
					return result.err
				}
				if result.resourceInput != nil {
					input := d.resource.Input
					d.resource, err = s.Resources.Prepare(d.grant, *result.resourceInput, now)
					if err != nil {
						return err
					}
					d.resource.Input = input
				}
			}
		}
		d.request = q
		d.request.Path, d.request.Query, d.request.Body = d.resource.Path, d.resource.Query, d.resource.Body
		if s.Requests == nil {
			s.Requests = map[string]*trace{}
		}
		t := s.Requests[op.id]
		first := t == nil
		if first {
			t = &trace{ID: op.id, Workspace: a.Workspace, Key: a.KeyID, Child: a.EphemeralID, Run: a.RunID, Alias: dec.Request.Model, At: op.start, Deadline: op.deadline.Add(15 * time.Second), Shadow: isShadow(ctx)}
			t.Events = d.events
			s.Requests[op.id] = t
		} else if t.Status != "queued" && t.Status != "running" {
			return ledger.ErrExpired
		}
		partition, _ := json.Marshal([]any{a, sp.Epoch, r.Header.Get("X-Delino-Gateway-Customer"), t.Shadow})
		if first {
			variant, _ := json.Marshal([]string{q.ContentType, r.Header.Get("Anthropic-Version"), r.Header.Get("Anthropic-Beta"), r.Header.Get("OpenAI-Beta"), r.Header.Get("X-Delino-Gateway-Run"), r.Header.Get("X-Delino-Gateway-Customer"), r.Header.Get("X-Delino-Gateway-Tags")})
			op.retention = privacy.Request{
				Workspace: a.Workspace, Key: a.KeyID, ID: op.id, Secret: g.key,
				Method: q.Method, Path: q.Path, Query: q.Query, Body: op.original.Body,
				Variant: string(variant), Partition: string(partition), WorkspaceEpoch: sp.Epoch,
				Idempotency: r.Header.Get("Idempotency-Key"), Retention: g.idempotencyTTL,
			}
		} else if op.retention.Partition != string(partition) {
			return errDenied
		}
		setRoute := func(c routing.Candidate) {
			p := &op.retention
			p.Provider, p.Model, p.Version = c.Account, c.Model, c.Version
			p.AllowStore = cfg.StoreResults && !q.Stream && !t.Shadow && c.Version != "" && (q.Path == "/v1/chat/completions" || q.Path == "/v1/embeddings")
			p.CacheTTL = time.Duration(cfg.CacheSeconds) * time.Second
			if days := dec.Plan.Policy.MaxRetentionDays; days != nil && *days <= cfg.CacheSeconds/86400 {
				p.CacheTTL = min(p.CacheTTL, time.Duration(*days)*24*time.Hour)
			}
		}
		setRoute(dec.Plan.Routes[0])
		if first {
			hit, err := s.Privacy.Claim(op.retention, now)
			if err != nil {
				return err
			}
			if hit.Status != privacy.New {
				delete(s.Requests, op.id)
				if hit.JobID != "" {
					res, e := s.Resources.Prepare(d.grant, resources.ParseRequest(http.MethodGet, q.Path+"/"+hit.JobID, "", nil), now)
					if e != nil || !s.reaches(sp, a, cfg.Aliases[dec.Request.Model], q.Operation, res.Account, dec.Plan.Policy, now) {
						return errDenied
					}
					hit.Body, _ = json.Marshal(map[string]string{"id": hit.JobID})
				}
				d.replay = hit
				return nil
			}
		}
		if len(op.tried) == 0 {
			if body, ok := s.Privacy.Lookup(op.retention, now); ok {
				// A hit still consumes the caller's request allowance. It does
				// not occupy provider capacity or spend provider tokens.
				hit := dec.Admission
				hit.Queue.Enabled = false
				hit.Candidates = hit.Candidates[:1]
				choice := &hit.Candidates[0]
				choice.Cost, choice.Tokens, choice.UnknownPrice = 0, 0, false
				n := 1
				if dec.Plan.Routes[0].Key != "" {
					n++
				}
				choice.Scopes, choice.Upstream = choice.Scopes[:len(choice.Scopes)-n], nil
				if _, err := s.Ledger.Admit(hit, now); err != nil {
					return err
				}
				t.DurationMS = max(0, now.Sub(t.At).Milliseconds())
				if err := g.debit(s, t, metering.Record{}, false, now); err != nil {
					return err
				}
				t.Hit, t.Status, t.Model, t.Provider = true, "completed", op.retention.Model, dec.Plan.Routes[0].Provider
				d.replay = privacy.Result{ID: op.id, Status: privacy.Replay, Body: body}
				s.Ledger.Cancel(op.id)
				return s.Privacy.Complete(op.retention, body, "", false, now)
			}
			d.index, err = s.Ledger.Admit(dec.Admission, now)
		} else {
			d.index, err = s.Ledger.Reroute(dec.Admission, now)
		}
		if errors.Is(err, ledger.ErrQueued) {
			if t.Status != "queued" && a.RunID != "" {
				_ = s.Keys.Record(a.Workspace, a.RunID, keys.Event{RequestID: op.id, Kind: "queued", At: now})
			}
			t.Status = "queued"
			d.queued = true
			return nil
		}
		if err != nil {
			return err
		}
		c := dec.Plan.Routes[d.index]
		if len(op.tried) > 0 {
			prev := op.tried[len(op.tried)-1]
			if prev.Mock != c.Mock {
				return errDenied
			}
			prior := &t.Attempts[len(t.Attempts)-1]
			prior.Status, prior.Code, prior.Next, prior.DurationMS = op.prior.Status, op.prior.Code, c.Provider, now.Sub(prior.At).Milliseconds()
			if outcome := providerOutcome(op.prior); outcome != "" {
				s.Routing.ObserveResponse(prev, outcome, op.prior.Header, now.Sub(prior.At), now, cfg.Health)
			} else {
				s.Routing.EndTrial(prev)
			}
			s.Routing.UpdateQuota(prev, op.prior.Header, now)
			if a.RunID != "" {
				_ = s.Keys.Record(a.Workspace, a.RunID, keys.Event{RequestID: op.id, Kind: "fallback", At: now, Failure: prior.Code, DurationMS: prior.DurationMS})
			}
		}
		if (g.recordInference != nil || g.allowInference != nil) && !c.Mock && !t.Shadow && native.StartsInference(q.Method, q.Path) {
			// Revoking a service stops future dispatches, but must not prevent
			// settlement of a call that already reached the provider.
			member, err := s.Identity.KeyMember(a.Owner)
			if err != nil {
				return errDenied
			}
			if op.organization != "" && op.organization != member.Organization {
				return errDenied
			}
			if op.organization == "" {
				op.organization = member.Organization
				if g.allowInference != nil {
					// Roll back the tentative reservation and idempotency claim
					// before calling the billing service outside the row lock.
					return errCheckBilling
				}
			}
		}
		setRoute(c)
		s.Routing.BeginTrial(c, now)
		d.candidate = c
		if used, ok := sp.Credentials[c.Key]; ok {
			used = used.use(op.start, now)
			sp.Credentials[c.Key] = used
			d.credential = used
		}
		p := cfg.Providers[c.Provider]
		d.target = native.Target{Model: c.Model, BaseURL: p.BaseURL, Total: c.Timeout, First: time.Duration(cfg.FirstSeconds) * time.Second, Idle: time.Duration(cfg.IdleSeconds) * time.Second}
		d.target.Auth, d.target.SessionHeader, d.target.ForwardUserAgent = p.Auth, sessionHeader(p), p.ForwardUserAgent
		if p.Mock {
			step := native.Step{}
			if len(p.Steps) > 0 {
				if sp.Cursors == nil {
					sp.Cursors = map[string]int{}
				}
				step = p.Steps[min(sp.Cursors[p.Name], len(p.Steps)-1)]
				sp.Cursors[p.Name]++
			}
			d.target.Mock = &step
		}
		t.Status, t.Mock, t.Provider, t.Model = "running", c.Mock, c.Provider, c.Model
		t.Estimated, t.Maximum = dec.Quotes[d.index].Expected, dec.Quotes[d.index].Maximum
		reason := cmp.Or(dec.Plan.Rule, "eligible")
		if dec.Plan.Affinity {
			reason = "session"
		}
		t.Attempts = append(t.Attempts, attempt{Provider: c.Provider, Key: c.Key, Model: c.Model, At: now, Reason: reason, Pool: c.Pool})
		// A fallback replaces the price with that of the route it dispatches to.
		if s.Attribution == nil {
			s.Attribution = map[string]attribution{}
		}
		attributed := attributionOf(op.tags, dec.Prices[d.index])
		attributed.ResponseReport = d.resource.ReportsResponseUsage()
		attributed.ShortCacheWrite = dec.shortCacheWrite
		attributed.LongCacheWrite = dec.longCacheWrite
		s.Attribution[op.id] = attributed
		return nil
	})
	return d, err
}
