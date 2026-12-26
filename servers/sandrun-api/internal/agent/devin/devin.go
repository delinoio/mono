// SPDX-License-Identifier: FSL-1.1-ALv2

// Package devin is the DEVIN vendor of the AGENT_SESSION workload: SandRun is
// an orchestrator of a Devin outpost. The lease holder lists and watches
// the outpost's queue through the Devin Fleet API with the integration's
// API token (scope account.outposts.write), which never leaves SandRun,
// claims each pending session with an acceptor ID that SandRun chooses,
// creates the SandRun request, and starts one `devin worker start --session`
// per claimed session with the outpost token only. The owning contract is
// the Cursor and Devin section of docs/servers-sandrun-api-foundation.md,
// which records the endpoints, the command line and the gaps of the Devin
// documentation.
//
// Fleet API (https://docs.devin.ai/cloud/outposts/reference and
// https://docs.devin.ai/cloud/outposts/orchestration):
//
//   - GET  /opbeta/outposts (outpost name to ID)
//   - GET  /opbeta/outposts/devins?outpost=&phase=pending&first=&cursor=
//   - GET  /opbeta/outposts/devins?outpost=&watch=true&cursor= (SSE)
//   - GET  /opbeta/outposts/devins/{session_id}
//   - POST /opbeta/outposts/devins/{session_id}/claim {acceptor_id}
//   - POST /opbeta/outposts/devins/{session_id}/release {acceptor_id}
//   - POST /opbeta/outposts/devins/{session_id}/operator-message {message}
package devin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/vendorhttp"
	"github.com/delinoio/mono/servers/sandrun-api/internal/integration"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// DefaultBaseURL is the Devin API origin.
const DefaultBaseURL = "https://api.devin.ai"

// Rotate before Devin's five-minute stream limit.
const defaultWatchRefreshInterval = 4*time.Minute + 30*time.Second

var defaultWatchHTTP = newWatchHTTPClient(http.DefaultTransport.(*http.Transport), vendorhttp.DefaultCallTimeout)

func newWatchHTTPClient(transport *http.Transport, headerTimeout time.Duration) *http.Client {
	watchTransport := transport.Clone()
	watchTransport.ResponseHeaderTimeout = headerTimeout
	return &http.Client{Transport: watchTransport}
}

// DefaultReleaseGrace (recorded decision): after the worker exits, Devin
// asks the orchestrator to confirm that session_status is suspended or
// terminated before it releases the claim, because the status can lag the
// exit by a few seconds. SandRun releases the claim when the status confirms
// it, or 2 minutes after the request ended.
const DefaultReleaseGrace = 2 * time.Minute

// Options configures the vendor.
type Options struct {
	// BaseURL is the Devin API origin; empty selects DefaultBaseURL.
	BaseURL string
	// HTTP overrides both HTTP clients. By default, unary calls use
	// http.DefaultClient and watches use a separate client with a header timeout.
	HTTP *http.Client
	// WatchRefreshInterval overrides the scheduled rotation interval in tests.
	WatchRefreshInterval time.Duration
	// WatchErrorBodyTimeout overrides the watch diagnostic read timeout in tests.
	WatchErrorBodyTimeout time.Duration
	// ReleaseGrace is the longest wait for a confirmed session end before
	// SandRun releases the claim; zero selects DefaultReleaseGrace.
	ReleaseGrace time.Duration
}

// Vendor is the Devin vendor.
type Vendor struct {
	hub  *agent.Hub
	opts Options
	log  *slog.Logger
	// unstored remembers operator messages that the database did not record,
	// so that a retried release does not send them again.
	unstored unstoredMessages
}

var _ agent.Vendor = (*Vendor)(nil)

// Register adds the Devin vendor to the Hub.
func Register(hub *agent.Hub, opts Options) *Vendor {
	if opts.BaseURL == "" {
		opts.BaseURL = DefaultBaseURL
	}
	if opts.ReleaseGrace == 0 {
		opts.ReleaseGrace = DefaultReleaseGrace
	}
	v := &Vendor{hub: hub, opts: opts, log: hub.Service().Logger}
	hub.AddVendor(v)
	return v
}

func (*Vendor) Vendor() sandrunv1.AgentVendor { return sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN }
func (*Vendor) Source() work.Source           { return work.SourceDevin }

// api returns a client with the integration's API token. The token stays in
// sandrun: it never enters a runner.
func (v *Vendor) api(ctx context.Context, in integration.Integration) (*vendorhttp.Client, error) {
	token, err := v.hub.Credential(ctx, in, sandrunv1.AgentCredential_AGENT_CREDENTIAL_API_TOKEN)
	if err != nil {
		return nil, err
	}
	return &vendorhttp.Client{Vendor: "DEVIN", BaseURL: v.opts.BaseURL, HTTP: v.opts.HTTP, Logger: v.log, Auth: vendorhttp.Bearer(token)}, nil
}

// Entry is a queue entry of the Fleet API.
type Entry struct {
	Metadata struct {
		SessionID string          `json:"session_id"`
		OutpostID string          `json:"outpost_id"`
		CreatedAt json.RawMessage `json:"created_at"`
	} `json:"metadata"`
	Spec struct {
		Kind string `json:"kind"`
	} `json:"spec"`
	Status struct {
		Phase         string `json:"phase"`
		AcceptorID    string `json:"acceptor_id"`
		SessionStatus string `json:"session_status"`
	} `json:"status"`
}

// marker returns the demand marker of an entry: its creation time.
func (e *Entry) marker() string { return string(bytes.Trim(e.Metadata.CreatedAt, `"`)) }

type entryPage struct {
	Items       []Entry `json:"items"`
	Cursor      string  `json:"cursor"`
	HasNextPage bool    `json:"has_next_page"`
}

type watchEvent struct {
	Type   string `json:"type"`
	Object Entry  `json:"object"`
	Cursor string `json:"cursor"`
}

type outpostPage struct {
	Items []struct {
		Metadata struct {
			OutpostID string `json:"outpost_id"`
		} `json:"metadata"`
		Spec struct {
			Name string `json:"name"`
		} `json:"spec"`
	} `json:"items"`
	Cursor      string `json:"cursor"`
	HasNextPage bool   `json:"has_next_page"`
}

// outpostID resolves the integration's outpost_name: an outpost whose
// spec.name or metadata.outpost_id equals it and that has an ID. The Fleet API
// filters the queue by outpost ID only.
func (v *Vendor) outpostID(ctx context.Context, c *vendorhttp.Client, name string) (string, error) {
	cursor := ""
	usedCursors := make(map[string]struct{})
	for {
		q := url.Values{}
		if cursor != "" {
			q.Set("cursor", cursor)
			usedCursors[cursor] = struct{}{}
		}
		var page outpostPage
		if err := c.Do(ctx, "list_outposts", http.MethodGet, "/opbeta/outposts", q, nil, &page); err != nil {
			return "", err
		}
		for _, o := range page.Items {
			if o.Spec.Name != name && o.Metadata.OutpostID != name {
				continue
			}
			// The queue list and watch filter by ID, so a row without one
			// cannot be used. A later row or page can still have it.
			if o.Metadata.OutpostID == "" {
				v.log.WarnContext(ctx, "vendor_list_record_invalid", slog.String("reason", "missing_outpost_id"))
				continue
			}
			return o.Metadata.OutpostID, nil
		}
		_, used := usedCursors[page.Cursor]
		if !page.HasNextPage || page.Cursor == "" || used {
			return "", fmt.Errorf("no Devin outpost is named %q", name)
		}
		cursor = page.Cursor
	}
}

func (v *Vendor) Watch(ctx context.Context, w *agent.Watch) {
	w.Run(ctx, func() error { return v.watchSession(ctx, w) })
}

// watchSession resolves the outpost, lists its pending sessions, admits each one,
// and follows the watch stream from the list's cursor until scheduled rotation
// or a failure.
func (v *Vendor) watchSession(ctx context.Context, w *agent.Watch) error {
	c, err := v.api(ctx, w.In)
	if err != nil {
		return err
	}
	outpost, err := v.outpostID(ctx, c, w.In.OutpostName)
	if err != nil {
		return err
	}
	cursor := ""
	usedCursors := make(map[string]struct{})
	listedPending := make(map[string]struct{})
	for {
		q := url.Values{"outpost": {outpost}, "phase": {"pending"}, "first": {"200"}}
		if cursor != "" {
			q.Set("cursor", cursor)
			usedCursors[cursor] = struct{}{}
		}
		var page entryPage
		if err := c.Do(ctx, "list_queue", http.MethodGet, "/opbeta/outposts/devins", q, nil, &page); err != nil {
			return err
		}
		_, used := usedCursors[page.Cursor]
		stalled := page.HasNextPage && (page.Cursor == "" || used)
		for i := range page.Items {
			e := &page.Items[i]
			// An entry without a session ID cannot be claimed or matched to a
			// claim. Skip it before admission, as the watch stream does.
			if e.Metadata.SessionID == "" {
				w.Logger.WarnContext(ctx, "vendor_list_record_invalid", slog.String("reason", "missing_session_id"))
				continue
			}
			if e.Status.Phase == "pending" && e.matchesOutpost(outpost) {
				sid := e.Metadata.SessionID
				// A stalled page can repeat pending entries that SandRun already saw.
				if _, listed := listedPending[sid]; stalled && listed {
					continue
				}
				listedPending[sid] = struct{}{}
			}
			v.handle(ctx, w, c, outpost, "MODIFIED", e)
		}
		if stalled {
			w.Logger.WarnContext(ctx, "devin_queue_pagination_stalled", slog.String("outpost_id", outpost),
				slog.Bool("request_cursor_present", cursor != ""), slog.Bool("response_cursor_present", page.Cursor != ""))
			break
		}
		if page.Cursor != "" {
			cursor = page.Cursor
		}
		if !page.HasNextPage {
			break
		}
	}
	if err := w.ReconcileQueuedClaims(ctx, outpost, func(ctx context.Context, cl *agent.Claim) (agent.ClaimOwnership, error) {
		return v.queuedClaimOwnership(ctx, c, cl)
	}); err != nil {
		return err
	}
	return v.watchQueue(ctx, w, c, outpost, cursor)
}

func (v *Vendor) watchQueue(ctx context.Context, w *agent.Watch, c *vendorhttp.Client, outpost, cursor string) error {
	q := url.Values{"outpost": {outpost}, "watch": {"true"}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	refresh := v.opts.WatchRefreshInterval
	if refresh == 0 {
		refresh = defaultWatchRefreshInterval
	}
	streamCtx, cancel := context.WithTimeout(ctx, refresh)
	defer cancel()
	watch := *c
	if watch.HTTP == nil {
		watch.HTTP = defaultWatchHTTP
	}
	watch.StreamErrorBodyTimeout = v.opts.WatchErrorBodyTimeout
	err := watch.Stream(streamCtx, "watch_queue", "/opbeta/outposts/devins", q, nil, func(e vendorhttp.Event) error {
		var ev watchEvent
		if err := json.Unmarshal(e.Data, &ev); err != nil || ev.Object.Metadata.SessionID == "" {
			w.Logger.WarnContext(ctx, "vendor_event_invalid", slog.String("event", e.Name))
			return nil
		}
		// Bound the inline handler by the rotation deadline: Stream returns only
		// after this callback does, so a handler on the parent context could
		// hold an admission past the documented rotation. A canceled admission
		// leaves its pending-claim marker, which the next list's admission
		// reconciliation and ReconcileQueuedClaims resolve without losing or
		// duplicating the claim.
		v.handle(streamCtx, w, c, outpost, ev.Type, &ev.Object)
		return nil
	})
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err == context.DeadlineExceeded && streamCtx.Err() == context.DeadlineExceeded:
		return nil
	case err == nil:
		return errors.New("the Devin queue stream ended before scheduled rotation")
	}
	return err
}

func (e *Entry) matchesOutpost(outpost string) bool {
	return e.Metadata.OutpostID == "" || e.Metadata.OutpostID == outpost
}

// handle applies one queue entry state (at-least-once, so idempotent):
//
//   - a pending entry is admitted (claimed, or claimed again with the same
//     acceptor ID when SandRun's claim lapsed);
//   - an entry that SandRun's acceptor ID claimed and whose session runs means
//     that the worker took the session;
//   - a conflicting entry prompts a lookup to confirm claim loss.
func (v *Vendor) handle(ctx context.Context, w *agent.Watch, c *vendorhttp.Client, outpost, typ string, e *Entry) {
	if !e.matchesOutpost(outpost) {
		return
	}
	sid := e.Metadata.SessionID
	if sid == "" {
		// Defense in depth: the list and the watch stream already skip these
		// entries, so no admission or claim lookup runs with an empty ID.
		w.Logger.WarnContext(ctx, "vendor_event_invalid", slog.String("reason", "missing_session_id"))
		return
	}
	var err error
	switch {
	case typ == "DELETED" || e.Status.Phase == "claimed":
		err = v.handleClaim(ctx, w, c, outpost, typ == "DELETED", e)
	case e.Status.Phase == "pending":
		err = w.Admit(ctx, agent.Demand{VendorRequestID: sid, Marker: e.marker(), Scope: outpost,
			Claim: func(ctx context.Context, in integration.Integration, acceptorID string) error {
				client := c
				if in.ID != w.In.ID {
					var err error
					client, err = v.api(ctx, in)
					if err != nil {
						return err
					}
				}
				err := client.Do(ctx, "claim", http.MethodPost, "/opbeta/outposts/devins/"+url.PathEscape(sid)+"/claim", nil, map[string]string{"acceptor_id": acceptorID}, nil)
				if vendorhttp.Status(err) == http.StatusConflict {
					return agent.ErrClaimTaken
				}
				return err
			}})
	}
	if err != nil && ctx.Err() == nil {
		w.Logger.WarnContext(ctx, "agent_admit_failed", slog.String("vendor_request_id", sid), slog.Any("error", err))
	}
}

func (v *Vendor) handleClaim(ctx context.Context, w *agent.Watch, c *vendorhttp.Client, outpost string, deleted bool, e *Entry) error {
	sid := e.Metadata.SessionID
	cl, req, err := w.Claim(ctx, sid)
	if err != nil || cl == nil {
		return err
	}
	if deleted || e.Status.AcceptorID != cl.WorkerID {
		if cl.Scope != outpost || cl.State != agent.ClaimHeld {
			return nil
		}
		return w.Lost(ctx, cl, func(ctx context.Context) (bool, error) {
			current, err := v.entry(ctx, c, sid)
			if deleted && vendorhttp.Status(err) == http.StatusNotFound {
				return true, nil
			}
			if err != nil {
				return false, err
			}
			return current.Metadata.OutpostID == outpost && current.Status.Phase == "claimed" &&
				current.Status.AcceptorID != cl.WorkerID, nil
		})
	}
	if e.Status.SessionStatus == "running" && req.State == sandrunv1.RequestState_REQUEST_STATE_STARTING {
		return w.Taken(ctx, sid, cl.WorkerID)
	}
	return nil
}

func (v *Vendor) entry(ctx context.Context, c *vendorhttp.Client, sid string) (*Entry, error) {
	var e Entry
	if err := c.Do(ctx, "get_queue_entry", http.MethodGet, "/opbeta/outposts/devins/"+url.PathEscape(sid), nil, nil, &e); err != nil {
		return nil, err
	}
	if e.Metadata.SessionID == "" || e.Metadata.SessionID != sid {
		return nil, errors.New("DEVIN get_queue_entry: invalid queue entry: missing or mismatched session ID")
	}
	switch {
	case e.Status.Phase == "pending" && e.Status.AcceptorID == "":
		return &e, nil
	case e.Status.Phase == "claimed" && strings.TrimSpace(e.Status.AcceptorID) != "" && strings.TrimSpace(e.Status.SessionStatus) != "":
		return &e, nil
	default:
		return nil, errors.New("DEVIN get_queue_entry: invalid queue entry: incomplete or inconsistent status")
	}
}

// CheckQueuedClaim confirms the ownership of a claim before dispatch.
func (v *Vendor) CheckQueuedClaim(ctx context.Context, in integration.Integration, cl *agent.Claim) (agent.ClaimOwnership, error) {
	c, err := v.api(ctx, in)
	if err != nil {
		return agent.ClaimOwnershipUnknown, err
	}
	return v.queuedClaimOwnership(ctx, c, cl)
}

func (v *Vendor) queuedClaimOwnership(ctx context.Context, c *vendorhttp.Client, cl *agent.Claim) (agent.ClaimOwnership, error) {
	current, err := v.entry(ctx, c, cl.VendorRequestID)
	if vendorhttp.Status(err) == http.StatusNotFound {
		return agent.ClaimOwnershipLost, nil
	}
	if err != nil {
		return agent.ClaimOwnershipUnknown, err
	}
	if current.Metadata.OutpostID != cl.Scope || current.Status.Phase != "claimed" {
		return agent.ClaimOwnershipUnknown, nil
	}
	if current.Status.AcceptorID != cl.WorkerID {
		return agent.ClaimOwnershipLost, nil
	}
	return agent.ClaimOwnershipHeld, nil
}

// ObserveAdmission checks the current acceptor of the exact session.
func (v *Vendor) ObserveAdmission(ctx context.Context, in integration.Integration, cl *agent.Claim) (agent.AdmissionOwner, error) {
	c, err := v.api(ctx, in)
	if err != nil {
		return agent.AdmissionUnknown, err
	}
	e, err := v.entry(ctx, c, cl.VendorRequestID)
	if vendorhttp.Status(err) == http.StatusNotFound {
		return agent.AdmissionNotOurs, nil
	}
	if err != nil {
		return agent.AdmissionUnknown, err
	}
	if e.Status.AcceptorID == cl.WorkerID {
		return agent.AdmissionOurs, nil
	}
	return agent.AdmissionNotOurs, nil
}

// CheckStarted reads the claims' queue entries: an entry that SandRun's
// acceptor ID holds and whose session runs means that the worker took it.
func (v *Vendor) CheckStarted(ctx context.Context, in integration.Integration, claims []*agent.Claim, onStarted func(string)) error {
	c, err := v.api(ctx, in)
	if err != nil {
		return err
	}
	var errs []error
	for _, cl := range claims {
		e, err := v.entry(ctx, c, cl.VendorRequestID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if e.Status.AcceptorID == cl.WorkerID && e.Status.SessionStatus == "running" {
			onStarted(cl.RequestID)
		}
	}
	return errors.Join(errs...)
}

// operatorMessage is the banner that SandRun shows in a session that it gave
// up before a worker took it.
func operatorMessage(req *work.Request) string {
	switch req.EndReason {
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT:
		return "SandRun could not start a worker before the maximum queue wait of the runner profile ended."
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE:
		return "No device of the SandRun organization can run the runner profile of this outpost."
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED:
		return "SandRun could not start a worker for this session."
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER:
		return "A SandRun admin canceled the worker request of this session."
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED:
		return "The SandRun runner profile of this outpost was deleted."
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED:
		return "The SandRun organization no longer has an OwnSand device pool, so the OwnSand link of this outpost was removed."
	}
	return "SandRun stopped serving this session."
}

// Release gives up a claim. For a session that a worker served (a started
// request, or one that ended COMPLETED), SandRun first
// checks whether session_status is suspended or terminated. Once the release
// grace passes, a lookup error also permits a release attempt. If SandRun
// gave up before a worker took the session, it shows an operator message first
// and stores the confirmed message on the claim, so that a retry after a failed
// release shows no second message. An uncertain reply (no status or a 3xx
// answer) may have delivered the message, so SandRun stores that attempt on the
// claim too, and a retry after a failed release does not send it again. This
// includes a call that the caller canceled after it got a connection. When
// either write fails, the Vendor remembers the request in memory and later
// attempts skip the message and write again. A 429 or 5xx answer to the message keeps the
// claim held for a retry until the release grace has passed since the request
// ended; other failures do not hold the release.
// The release returns the session to the queue at once. Devin documents no
// release status codes: a 2xx and a 404 count as done, other 4xx answers
// except 429 also count as done (the claim is not SandRun's), and 429, 5xx
// and an unresolved 3xx keep the claim for a retry. A redirect that would
// change the release POST to another method is not followed, so it is an
// unresolved 3xx.
func (v *Vendor) Release(ctx context.Context, in integration.Integration, cl *agent.Claim, req *work.Request) (bool, error) {
	c, err := v.api(ctx, in)
	if err != nil {
		return false, err
	}
	c.CallTimeout = vendorhttp.DefaultCallTimeout
	sid := cl.VendorRequestID
	base := "/opbeta/outposts/devins/" + url.PathEscape(sid)
	if served(req) {
		e, err := v.entry(ctx, c, sid)
		graceElapsed := req.EndTime != nil && v.hub.Service().NowUTC().Sub(*req.EndTime) >= v.opts.ReleaseGrace
		switch {
		case vendorhttp.Status(err) == http.StatusNotFound:
			return true, nil
		case err != nil:
			if !graceElapsed {
				return false, err
			}
		case e.Status.AcceptorID != cl.WorkerID:
			return true, nil
		case !graceElapsed && e.Status.SessionStatus != "suspended" && e.Status.SessionStatus != "terminated":
			return false, nil
		}
	} else if sendsOperatorMessage(req) && cl.OperatorMessageTime == nil && cl.OperatorMessageUncertainTime == nil {
		// A confirmed message is stored on the claim, so a retry of a failed
		// release does not show it twice. A definitive transient answer (429 or
		// 5xx) means Devin delivered nothing, so the claim stays held and a
		// later poll retries the message before the release. Once the release
		// grace has passed since the request ended, the release goes on without
		// the message so that a failing message call cannot hold the claim
		// forever. Any other failure stays best effort: the release goes on. A
		// permanent 4xx delivered nothing and stores nothing. An uncertain reply
		// (a timeout, a dropped reply or a 3xx, which may have delivered the
		// message) stores the attempt in a separate field from the confirmed
		// time, so a retry of a failed release sends no second message.
		//
		// If the write that records a confirmed or uncertain message fails,
		// the claim still shows no message. The Vendor then remembers the
		// request in memory, skips the message call on every later release
		// attempt and tries the write again, so a retryable release answer
		// cannot show the message twice. The release itself goes on at once,
		// because a failing database must not hold the claim.
		if outcome, ok := v.unstored.get(req.ID); ok {
			v.recordMessage(ctx, cl, req, outcome)
		} else if mayHaveSent, err := postOperatorMessage(ctx, c, base, req); err != nil {
			st := vendorhttp.Status(err)
			transient := st == http.StatusTooManyRequests || st >= 500
			graceElapsed := req.EndTime == nil || v.hub.Service().NowUTC().Sub(*req.EndTime) >= v.opts.ReleaseGrace
			if transient && !graceElapsed {
				v.log.WarnContext(ctx, "devin_operator_message_retry", slog.String("request_id", req.ID), slog.Int("status", st), slog.Any("error", err))
				return false, err
			}
			if transient {
				v.log.WarnContext(ctx, "devin_operator_message_given_up", slog.String("request_id", req.ID), slog.Int("status", st), slog.Duration("release_grace", v.opts.ReleaseGrace), slog.Any("error", err))
			}
			v.log.WarnContext(ctx, "devin_operator_message_failed", slog.String("request_id", req.ID), slog.Any("error", err))
			// A canceled caller context does not show whether Devin got the
			// message. A call that never got a connection sent nothing, so the
			// release below fails and a later attempt still sends the message.
			// A call that got one may have delivered it, so the attempt is
			// stored although the context has ended.
			canceledBeforeSend := ctx.Err() != nil && st == 0 && !mayHaveSent
			if !transient && (st == 0 || (st >= 300 && st < 400)) && !canceledBeforeSend {
				writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), uncertainMarkTimeout)
				v.recordMessage(writeCtx, cl, req, messageUncertain)
				cancel()
			}
		} else {
			v.recordMessage(ctx, cl, req, messageConfirmed)
		}
	}
	// Only a success of the release POST confirms the release, so a redirect
	// must not turn it into a GET.
	c.KeepRedirectMethod = true
	err = c.Do(ctx, "release", http.MethodPost, base+"/release", nil, map[string]string{"acceptor_id": cl.WorkerID}, nil)
	st := vendorhttp.Status(err)
	switch {
	case err == nil:
		return true, nil
	case st == http.StatusTooManyRequests || st >= 500 || st == 0 || (st >= 300 && st < 400):
		// An unresolved redirect (3xx) does not show that Devin released the
		// session, so the claim stays held and a later poll retries.
		return false, err
	}
	return true, nil
}

// served reports whether the request had worker work. A request that ended
// COMPLETED ran its worker to a zero exit, even when SandRun never recorded
// RUNNING (start_time stays empty then), so it counts as served work.
func served(req *work.Request) bool {
	return req.StartTime != nil || req.EndReason == sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED
}

// sendsOperatorMessage reports whether the release of an ended request tells
// the session why SandRun gave it up.
func sendsOperatorMessage(req *work.Request) bool {
	return !served(req) && req.EndReason != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE
}

// ReleaseNeedsExclusion implements agent.ExclusiveReleaser. Devin shows every
// operator message that it accepts, so two instances must not release a claim
// that sends one at the same time.
func (v *Vendor) ReleaseNeedsExclusion(req *work.Request) bool { return sendsOperatorMessage(req) }

// uncertainMarkTimeout bounds the write of an uncertain operator message,
// which outlives a canceled caller context.
const uncertainMarkTimeout = 5 * time.Second

// postOperatorMessage shows the operator message of req. mayHaveSent reports
// that the call got a connection, so Devin may have received the message even
// when no reply arrived.
func postOperatorMessage(ctx context.Context, c *vendorhttp.Client, base string, req *work.Request) (mayHaveSent bool, err error) {
	var connected atomic.Bool
	traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	err = c.Do(traced, "operator_message", http.MethodPost, base+"/operator-message", nil, map[string]string{"message": operatorMessage(req)}, nil)
	return connected.Load(), err
}

// recordMessage records a confirmed or uncertain operator message on the
// claim. When the write fails, it remembers the request in memory, so that a
// retried release neither sends the message again nor gives up on recording
// it: every later release attempt writes again until the write succeeds.
func (v *Vendor) recordMessage(ctx context.Context, cl *agent.Claim, req *work.Request, outcome messageOutcome) {
	var err error
	var failure string
	switch outcome {
	case messageConfirmed:
		err, failure = v.hub.MarkOperatorMessageSent(ctx, cl), "devin_operator_message_mark_failed"
	case messageUncertain:
		err, failure = v.hub.MarkOperatorMessageUncertain(ctx, cl), "devin_operator_message_uncertain_mark_failed"
	}
	if err != nil {
		v.unstored.add(req.ID, outcome)
		v.log.WarnContext(ctx, failure, slog.String("request_id", req.ID), slog.Bool("remembered_in_memory", true), slog.Any("error", err))
		return
	}
	v.unstored.remove(req.ID)
}

// Exit codes of InstallScript.
var installCodes = map[int64]string{
	10: "the guest has no curl, which the Devin installer needs",
	11: "the guest has no bash, which the Devin installer needs",
	12: "the Devin installer failed",
	13: "the devin CLI is missing after the installation",
	14: "Devin workers need git on PATH in the guest image",
	15: "Devin workers support macOS on arm64 and Windows on x64 only",
}

// InstallScript returns the guest script of Prepare: the git and platform
// checks, then the official Devin CLI installer when `devin` is missing.
func InstallScript(guest sandrunv1.GuestOs) string {
	if agent.IsWindows(guest) {
		return agent.ScriptPrelude(guest) + `if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64') { exit 15 }
if (-not (Get-Command git.exe -ErrorAction SilentlyContinue)) { exit 14 }
if (Get-Command devin -ErrorAction SilentlyContinue) { exit 0 }
try { irm https://static.devin.ai/cli/setup.ps1 | iex } catch { exit 12 }
` + agent.ScriptPrelude(guest) + `if (-not (Get-Command devin -ErrorAction SilentlyContinue)) { exit 13 }
exit 0
`
	}
	return agent.ScriptPrelude(guest, devinBin) + `command -v git >/dev/null 2>&1 || exit 14
if [ "$(uname -s)" = Darwin ] && [ "$(uname -m)" != arm64 ]; then exit 15; fi
if command -v devin >/dev/null 2>&1; then exit 0; fi
command -v curl >/dev/null 2>&1 || exit 10
command -v bash >/dev/null 2>&1 || exit 11
# Check the download before Bash can execute any part of it.
tmp=$(mktemp) || exit 12
trap 'rm -f "$tmp"' EXIT
curl -fsSL https://cli.devin.ai/install.sh -o "$tmp" || exit 12
bash "$tmp" || exit 12
command -v devin >/dev/null 2>&1 || exit 13
`
}

// devinBin is an extra bin directory relative to $HOME that the start and
// install scripts search, because Devin does not document the install path.
const devinBin = ".devin/bin"

// Prepare checks git and the platform, and installs the devin CLI when it
// is missing.
func (v *Vendor) Prepare(ctx context.Context, g *work.Guest, _ integration.Integration) error {
	return agent.RunStep(ctx, g, "install the Devin CLI", InstallScript(g.Runner.GuestOS), agent.InstallTimeout, installCodes)
}

// Start writes the outpost token to the runner's credential file and
// starts the worker for the claimed session, as the orchestration guide
// documents for an orchestrator that claims first:
//
//	DEVIN_OUTPOSTS_TOKEN=<outpost token> \
//	  devin worker start --session=<session_id> --outpost=<outpost_id> --acceptor-id=<claim acceptor_id>
//
// The worker serves that session and exits.
func (v *Vendor) Start(ctx context.Context, g *work.Guest, in integration.Integration, cl *agent.Claim) (work.StartResult, error) {
	if g.ProgramExecID == "" {
		return work.StartResult{}, errors.New("the Devin program exec ID must be reserved before start")
	}
	token, err := v.hub.Credential(ctx, in, sandrunv1.AgentCredential_AGENT_CREDENTIAL_OUTPOST_TOKEN)
	if err != nil {
		return work.StartResult{}, err
	}
	dir, err := agent.WriteCredential(ctx, g, token)
	if err != nil {
		return work.StartResult{}, err
	}
	return agent.StartProgram(ctx, g, Program(dir, cl))
}

// Program returns the runner program of a claim.
func Program(dir string, cl *agent.Claim) agent.Program {
	return agent.Program{
		Dir: dir, CredentialEnv: "DEVIN_OUTPOSTS_TOKEN", ExtraBins: []string{devinBin},
		Args: []string{"devin", "worker", "start", "--session=" + cl.VendorRequestID, "--outpost=" + cl.Scope, "--acceptor-id=" + cl.WorkerID},
	}
}
