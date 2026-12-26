// SPDX-License-Identifier: FSL-1.1-ALv2

// Package cursor is the CURSOR vendor of the AGENT_SESSION workload: SandRun
// is the controller of a Cursor self-hosted pool. The lease holder lists
// and watches the pool's pending requests with the integration's service
// account API key, claims each request with a worker ID that SandRun chooses,
// creates the SandRun request, and starts one `agent worker` per claimed
// request in an OwnSand sandbox. The API key stays in SandRun: the worker
// gets a session token that serves only its claim. The owning contract is the
// Cursor and Devin section of docs/servers-sandrun-api-foundation.md, which
// records the endpoints, the command line and the gaps of the Cursor
// documentation.
//
// Cursor API (https://cursor.com/docs/cloud-agent/self-hosted/pool and the
// Workers and Pools sections of https://cursor.com/docs/cloud-agent/api/endpoints):
//
//   - GET  /v0/private-workers/pending-requests?pool=&limit=&pageToken=
//   - GET  /v0/private-workers/pending-requests/stream?pool=&cursor= (SSE)
//   - POST /v0/private-workers/claim {id, workerId}
//   - POST /v0/private-workers/claims/{id}/release
//   - POST /v0/private-workers/claims/{id}/fail {message}
//   - POST /v0/private-workers/tokens {id, workerId}
//   - GET  /v0/private-workers?workerIds=
package cursor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/vendorhttp"
	"github.com/delinoio/mono/servers/sandrun-api/internal/integration"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// DefaultBaseURL is the Cursor API origin.
const DefaultBaseURL = "https://api.cursor.com"

// Defaults of Options.
const (
	// DefaultRelistInterval: a stream cursor expires 5 minutes after the list
	// that issued it, and Cursor recommends listing again every 5 minutes
	// with jitter, so SandRun lists again after 4 minutes plus up to 30 seconds.
	DefaultRelistInterval = 4 * time.Minute
	relistJitter          = 30 * time.Second
	// DefaultIdleReleaseTimeout (recorded decision): the worker waits 10
	// minutes for follow-up messages after its session's turn ends, then
	// exits with code 0 and the runner ends. Cursor's default is 1 hour,
	// which would keep the runner's capacity for an idle session.
	DefaultIdleReleaseTimeout = 600
	// workerBatch is the largest workerIds list of one status call.
	workerBatch = 100
	// admissionQueueSize holds one page of pending requests.
	admissionQueueSize = 100
)

// Options configures the vendor.
type Options struct {
	// BaseURL is the Cursor API origin; empty selects DefaultBaseURL.
	BaseURL string
	// HTTP sends the API calls; nil selects http.DefaultClient.
	HTTP *http.Client
	// RelistInterval is the time after a list when the watch lists again;
	// zero selects DefaultRelistInterval (plus jitter).
	RelistInterval time.Duration
	// IdleReleaseTimeout is the worker's --idle-release-timeout in seconds;
	// zero selects DefaultIdleReleaseTimeout.
	IdleReleaseTimeout int
	// OnOffer, when non-nil, is called after the watcher offers a pending
	// request observation to the admission queue. accepted is the result of
	// the offer: false means the queue was full. It exists so that tests can
	// wait for the watcher to handle an observation instead of sleeping; the
	// callback must not block.
	OnOffer func(id string, createdAtMs int64, accepted bool)
}

// Vendor is the Cursor vendor.
type Vendor struct {
	hub  *agent.Hub
	opts Options
	log  *slog.Logger
}

var _ agent.Vendor = (*Vendor)(nil)

// Register adds the Cursor vendor to the Hub.
func Register(hub *agent.Hub, opts Options) *Vendor {
	if opts.BaseURL == "" {
		opts.BaseURL = DefaultBaseURL
	}
	if opts.IdleReleaseTimeout == 0 {
		opts.IdleReleaseTimeout = DefaultIdleReleaseTimeout
	}
	v := &Vendor{hub: hub, opts: opts, log: hub.Service().Logger}
	hub.AddVendor(v)
	return v
}

func (*Vendor) Vendor() sandrunv1.AgentVendor { return sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR }
func (*Vendor) Source() work.Source           { return work.SourceCursor }

// api returns a client with the integration's service account API key.
// The key is sent with Basic authentication (the key as user name and an
// empty password), as the Cursor examples do.
func (v *Vendor) api(ctx context.Context, in integration.Integration) (*vendorhttp.Client, error) {
	key, err := v.hub.Credential(ctx, in, sandrunv1.AgentCredential_AGENT_CREDENTIAL_SERVICE_ACCOUNT_API_KEY)
	if err != nil {
		return nil, err
	}
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte(key+":"))
	return &vendorhttp.Client{Vendor: "CURSOR", BaseURL: v.opts.BaseURL, HTTP: v.opts.HTTP, Logger: v.log, SameOrigin: true,
		Auth: func(h http.Header) { h.Set("Authorization", basic) }}, nil
}

// PendingRequest is one entry of the pending request list or a `created`
// event.
type PendingRequest struct {
	ID              string `json:"id"`
	CreatedAtMs     int64  `json:"createdAtMs"`
	ClaimedWorkerID string `json:"claimedWorkerId,omitempty"`
	WakeTimeoutMs   int64  `json:"wakeTimeoutMs,omitempty"`
}

type pendingPage struct {
	Requests      []PendingRequest `json:"requests"`
	NextPageToken string           `json:"nextPageToken"`
	StreamCursor  string           `json:"streamCursor"`
}

// Watch keeps one admission worker for the lifetime of the integration's
// watcher. It uses the watcher's context across list and stream sessions.
func (v *Vendor) Watch(ctx context.Context, w *agent.Watch) {
	admissions := newAdmissionQueue(admissionQueueSize)
	done := make(chan struct{})
	go func() {
		defer close(done)
		admissions.run(ctx, func(a pendingAdmission) bool { return v.admit(ctx, w, a.client, a.request) })
	}()

	var offeredPrefix map[demandKey]struct{}
	w.Run(ctx, func() error { return v.watchSession(ctx, w, admissions, &offeredPrefix) })
	<-done
}

// watchSession lists pending requests and follows the final page's cursor.
// A relist timeout or an expired cursor ends the session on schedule.
func (v *Vendor) watchSession(ctx context.Context, w *agent.Watch, admissions *admissionQueue, offeredPrefix *map[demandKey]struct{}) error {
	c, err := v.api(ctx, w.In)
	if err != nil {
		return err
	}
	pool := w.In.PoolName
	// An entry whose admission failed is no longer bypassed: this list
	// offers it again, even when the queue overflows again.
	for key := range admissions.takeFailed() {
		delete(*offeredPrefix, key)
	}
	cursor := ""
	token := ""
	usedTokens := make(map[string]struct{})
	nextPrefix := make(map[demandKey]struct{})
	overflowed := false
	var listedAt time.Time
	for {
		q := url.Values{"pool": {pool}, "limit": {"100"}}
		if token != "" {
			q.Set("pageToken", token)
			usedTokens[token] = struct{}{}
		}
		var page pendingPage
		if err := c.Do(ctx, "list_pending_requests", http.MethodGet, "/v0/private-workers/pending-requests", q, nil, &page); err != nil {
			return err
		}
		if _, used := usedTokens[page.NextPageToken]; used {
			return errors.New("the Cursor pending request list repeated a page token")
		}
		token = page.NextPageToken
		if token == "" {
			listedAt = time.Now()
		}
		// After the first failed offer, keep listing for the final cursor.
		if !overflowed {
			for _, r := range page.Requests {
				if r.ClaimedWorkerID != "" {
					continue
				}
				// A record without an ID cannot be claimed. Skip it before
				// admission so that no reservation is persisted without a
				// vendor request ID. The created stream event applies the
				// same rule.
				if r.ID == "" {
					w.Logger.WarnContext(ctx, "vendor_list_record_invalid", slog.String("reason", "missing_id"))
					continue
				}
				key := r.key()
				if _, bypass := (*offeredPrefix)[key]; !bypass && !v.offer(admissions, c, r) {
					overflowed = true
					break
				}
				nextPrefix[key] = struct{}{}
			}
		}
		cursor = page.StreamCursor
		if token == "" {
			break
		}
	}
	// Update recovery state only after the list completes.
	if overflowed {
		w.Logger.DebugContext(ctx, "agent_demand_deferred", slog.String("cause", "admission_queue_full"))
		*offeredPrefix = nextPrefix
	} else {
		*offeredPrefix = nil
	}
	relist := v.opts.RelistInterval
	if relist == 0 {
		relist = DefaultRelistInterval + rand.N(relistJitter)
	}
	sctx, cancel := context.WithDeadline(ctx, listedAt.Add(relist))
	defer cancel()
	q := url.Values{"pool": {pool}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	err = c.Stream(sctx, "watch_pending_requests", "/v0/private-workers/pending-requests/stream", q, nil, func(e vendorhttp.Event) error {
		switch e.Name {
		case "created":
			var r PendingRequest
			if err := json.Unmarshal(e.Data, &r); err != nil || r.ID == "" {
				w.Logger.WarnContext(ctx, "vendor_event_invalid", slog.String("event", e.Name))
				return nil
			}
			if r.ClaimedWorkerID == "" && !v.offer(admissions, c, r) {
				w.Logger.DebugContext(ctx, "agent_demand_deferred", slog.String("cause", "admission_queue_full"))
			}
		case "claimed", "claimed_offline", "expired", "heartbeat":
			// claimed: SandRun's own claims and those of other controllers.
			// claimed_offline: a claim whose worker is offline; SandRun does not
			// adopt it (see the contract). expired: the request left the queue
			// unclaimed, so SandRun holds no claim of it.
		}
		return nil
	})
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, context.DeadlineExceeded) && sctx.Err() != nil:
		return nil
	case vendorhttp.Status(err) == http.StatusGone:
		return nil
	case err == nil:
		return errors.New("the Cursor pending request stream ended")
	}
	return err
}

// offer offers one observation of a pending request to the admission queue
// and reports it to Options.OnOffer.
func (v *Vendor) offer(admissions *admissionQueue, c *vendorhttp.Client, r PendingRequest) bool {
	accepted := admissions.offer(c, r)
	if v.opts.OnOffer != nil {
		v.opts.OnOffer(r.ID, r.CreatedAtMs, accepted)
	}
	return accepted
}

// admit claims one pending request. It reports false when the admission
// failed with a retryable error, so that the watcher offers the entry again.
// A definite Cursor answer (any 4xx except 408 and 429, such as 404 for an
// entry that left the queue) is final and keeps the entry bypassed.
func (v *Vendor) admit(ctx context.Context, w *agent.Watch, c *vendorhttp.Client, r PendingRequest) bool {
	err := w.Admit(ctx, agent.Demand{
		VendorRequestID: r.ID, Marker: strconv.FormatInt(r.CreatedAtMs, 10), Scope: w.In.PoolName,
		Claim: func(ctx context.Context, in integration.Integration, workerID string) error {
			client := c
			if in.ID != w.In.ID {
				var err error
				client, err = v.api(ctx, in)
				if err != nil {
					return err
				}
			}
			err := client.Do(ctx, "claim", http.MethodPost, "/v0/private-workers/claim", nil, map[string]any{"id": r.ID, "workerId": workerID}, nil)
			if vendorhttp.Status(err) == http.StatusConflict {
				// Another worker or controller holds the request (or SandRun's
				// earlier attempt committed; see the contract's gaps).
				return agent.ErrClaimTaken
			}
			return err
		},
	})
	if err != nil && ctx.Err() == nil {
		w.Logger.WarnContext(ctx, "agent_admit_failed", slog.String("vendor_request_id", r.ID), slog.Any("error", err))
	}
	return err == nil || !retryableAdmitError(err)
}

// retryableAdmitError reports whether a later offer of the entry can succeed.
func retryableAdmitError(err error) bool {
	switch st := vendorhttp.Status(err); {
	case st == 0, st >= 500, st == http.StatusRequestTimeout, st == http.StatusTooManyRequests:
		return true
	}
	return false
}

// ObserveAdmission uses Cursor's session token endpoint to check the exact
// request and worker binding. A pending list or the absence of a connected
// worker cannot confirm that binding. SandRun discards the returned token.
func (v *Vendor) ObserveAdmission(ctx context.Context, in integration.Integration, cl *agent.Claim) (agent.AdmissionOwner, error) {
	c, err := v.api(ctx, in)
	if err != nil {
		return agent.AdmissionUnknown, err
	}
	return observeBinding(ctx, c, cl)
}

func observeBinding(ctx context.Context, c *vendorhttp.Client, cl *agent.Claim) (agent.AdmissionOwner, error) {
	_, err := createSessionToken(ctx, c, "observe_claim", cl)
	if vendorhttp.Status(err) == http.StatusNotFound {
		return agent.AdmissionNotOurs, nil
	}
	if err != nil {
		return agent.AdmissionUnknown, err
	}
	return agent.AdmissionOurs, nil
}

// createSessionToken asks Cursor for a session token of the claim and checks
// that the answer names the same request and worker. The token connects only
// that worker and stops working when the claim is released. Cursor answers 404
// when no claim binds the worker to the request. op names the call in logs.
func createSessionToken(ctx context.Context, c *vendorhttp.Client, op string, cl *agent.Claim) (string, error) {
	var binding struct {
		ID       string `json:"id"`
		WorkerID string `json:"workerId"`
		Token    string `json:"token"`
	}
	if err := c.Do(ctx, op, http.MethodPost, "/v0/private-workers/tokens", nil,
		map[string]string{"id": cl.VendorRequestID, "workerId": cl.WorkerID}, &binding); err != nil {
		return "", err
	}
	if binding.ID != cl.VendorRequestID || binding.WorkerID != cl.WorkerID {
		return "", fmt.Errorf("CURSOR %s: invalid claim binding", op)
	}
	return binding.Token, nil
}

type workerStatus struct {
	Workers []struct {
		WorkerID      string `json:"workerId"`
		ConnectedAtMs int64  `json:"connectedAtMs"`
		IsInUse       bool   `json:"isInUse"`
	} `json:"workers"`
}

// CheckStarted confirms workers that are connected or in use. It reports
// each confirmation of a successful batch and returns the errors of failed batches.
func (v *Vendor) CheckStarted(ctx context.Context, in integration.Integration, claims []*agent.Claim, onStarted func(string)) error {
	c, err := v.api(ctx, in)
	if err != nil {
		return err
	}
	var errs []error
	for batch := range slices.Chunk(claims, workerBatch) {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		ids := make([]string, len(batch))
		byWorker := make(map[string]string, len(batch))
		for i, cl := range batch {
			ids[i] = cl.WorkerID
			byWorker[cl.WorkerID] = cl.RequestID
		}
		var st workerStatus
		if err := c.Do(ctx, "get_workers", http.MethodGet, "/v0/private-workers", url.Values{"workerIds": {strings.Join(ids, ",")}}, nil, &st); err != nil {
			errs = append(errs, err)
			continue
		}
		for _, wk := range st.Workers {
			if req, ok := byWorker[wk.WorkerID]; ok && (wk.ConnectedAtMs > 0 || wk.IsInUse) {
				onStarted(req)
			}
		}
	}
	return errors.Join(errs...)
}

// failMessage is the message that ends the waiting turn of a request that
// SandRun gave up before a worker took it (1 to 500 characters).
func failMessage(req *work.Request) string {
	switch req.EndReason {
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT:
		return "SandRun could not start a worker before the maximum queue wait of the runner profile ended."
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE:
		return "No device of the SandRun organization can run the runner profile of this pool."
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED:
		return "SandRun could not start a worker for this request."
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER:
		return "A SandRun admin canceled this request."
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED:
		return "The SandRun runner profile of this pool was deleted."
	case sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED:
		return "The SandRun organization no longer has an OwnSand device pool."
	}
	if !work.RequestTerminal(req.State) {
		return "The SandRun organization of this pool was deleted."
	}
	return "SandRun could not serve this request."
}

// Release gives up a claim:
//
//   - A request that SandRun gave up before a worker took it (no start time,
//     not COMPLETED, not canceled by the source) ends the user's waiting turn with `fail`
//     and a message. When Cursor answers that no turn waits or that the
//     worker is connected, SandRun releases the claim instead.
//   - Otherwise SandRun releases the claim, which returns a waiting follow-up
//     to the queue and tells a running worker to exit.
//
// `404` means that no live claim exists (released, expired or adopted) and
// counts as done; `400 Worker in use` and `5xx` keep the claim for a retry.
//
// `fail` and `release` name only the request ID, and SandRun can retry a
// release whose outcome it did not record, after Cursor gave the request to
// another worker. Release therefore checks the exact request and worker binding
// first (see ObserveAdmission). Without that binding the claim counts as done
// and Release sends neither call; a failed check keeps the claim for a retry.
// Cursor documents no conditional release, so a binding that changes between
// the check and the call is not detected.
func (v *Vendor) Release(ctx context.Context, in integration.Integration, cl *agent.Claim, req *work.Request) (bool, error) {
	c, err := v.api(ctx, in)
	if err != nil {
		return false, err
	}
	c.CallTimeout = vendorhttp.DefaultCallTimeout
	switch owner, err := observeBinding(ctx, c, cl); {
	case err != nil:
		return false, err
	case owner == agent.AdmissionNotOurs:
		v.log.InfoContext(ctx, "agent_claim_binding_absent", slog.String("organization_id", cl.OrganizationID),
			slog.String("request_id", cl.RequestID), slog.String("vendor_request_id", cl.VendorRequestID))
		return true, nil
	}
	path := "/v0/private-workers/claims/" + url.PathEscape(cl.VendorRequestID)
	// A request that ended COMPLETED ran its worker to a zero exit, even when
	// SandRun never recorded RUNNING (start_time stays empty then), so it counts
	// as served work.
	served := req.StartTime != nil || req.EndReason == sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED
	if !served && req.EndReason != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
		err := c.Do(ctx, "fail_claim", http.MethodPost, path+"/fail", nil, map[string]string{"message": failMessage(req)}, nil)
		switch st := vendorhttp.Status(err); {
		case err == nil, st == http.StatusNotFound:
			return true, nil
		case st != http.StatusBadRequest:
			return false, err
		}
	}
	err = c.Do(ctx, "release_claim", http.MethodPost, path+"/release", nil, nil, nil)
	switch vendorhttp.Status(err) {
	case http.StatusNotFound:
		return true, nil
	case 0:
		return err == nil, err
	}
	return false, err
}

// Prepare checks for the Cursor `agent` CLI with `agent --version` and
// installs it with the official installer when it is missing. Windows
// guests need Git for Windows with Git Bash, without which the worker does
// not start.
func (v *Vendor) Prepare(ctx context.Context, g *work.Guest, _ integration.Integration) error {
	guest := g.Runner.GuestOS
	return agent.RunStep(ctx, g, "install the Cursor agent CLI", InstallScript(guest), agent.InstallTimeout, installCodes)
}

// Exit codes of InstallScript.
var installCodes = map[int64]string{
	10: "the guest has no curl, which the Cursor installer needs",
	11: "the guest has no bash, which the Cursor installer needs",
	12: "the Cursor installer failed",
	13: "the Cursor agent CLI is missing after the installation",
	14: "Cursor workers on Windows need Git for Windows with Git Bash in the guest image",
}

// InstallScript returns the guest script of Prepare.
func InstallScript(guest sandrunv1.GuestOs) string {
	if agent.IsWindows(guest) {
		return agent.ScriptPrelude(guest) + `$git = Get-Command git.exe -ErrorAction SilentlyContinue
$bash = $null
if ($git) { $c = Join-Path (Split-Path (Split-Path $git.Source)) 'bin\bash.exe'; if (Test-Path $c) { $bash = $c } }
if (-not $bash -and (Test-Path "$env:ProgramFiles\Git\bin\bash.exe")) { $bash = "$env:ProgramFiles\Git\bin\bash.exe" }
if (-not $bash) { exit 14 }
if (Get-Command agent -ErrorAction SilentlyContinue) { exit 0 }
try { irm 'https://cursor.com/install?win32=true' | iex } catch { exit 12 }
` + agent.ScriptPrelude(guest) + `if (-not (Get-Command agent -ErrorAction SilentlyContinue)) { exit 13 }
exit 0
`
	}
	return agent.ScriptPrelude(guest) + `if agent --version >/dev/null 2>&1; then exit 0; fi
command -v curl >/dev/null 2>&1 || exit 10
command -v bash >/dev/null 2>&1 || exit 11
# Check the download before Bash can execute any part of it.
tmp=$(mktemp) || exit 12
trap 'rm -f "$tmp"' EXIT
curl -fsS https://cursor.com/install -o "$tmp" || exit 12
bash "$tmp" || exit 12
# The first probe makes the shell remember the path of a broken launcher that
# is later on PATH. Forget it so that the final probe finds the new launcher.
hash -r 2>/dev/null || true
agent --version >/dev/null 2>&1 || exit 13
`
}

// Start writes a session token of the claim to the runner's credential file
// and starts one pool worker for the claim:
//
//	CURSOR_AGENT_WORKER_ID=<claim workerId> \
//	  agent worker --pool <pool> --worker-dir <home> --idle-release-timeout 600 \
//	  --auth-token-file <credential file> start
//
// The options come before `start`, as the Cursor reference documents. The
// service account API key stays in SandRun and never reaches the guest. The
// token expires 7 days after it is created, which is not shorter than the
// largest max_ttl of an agent sandbox, so SandRun does not replace it. The
// worker serves the one agent of the claim and exits when its claim is
// released or at the idle release timeout (exit code 0).
func (v *Vendor) Start(ctx context.Context, g *work.Guest, in integration.Integration, cl *agent.Claim) (work.StartResult, error) {
	if g.ProgramExecID == "" {
		return work.StartResult{}, errors.New("the Cursor program exec ID must be reserved before start")
	}
	c, err := v.api(ctx, in)
	if err != nil {
		return work.StartResult{}, err
	}
	c.CallTimeout = vendorhttp.DefaultCallTimeout
	token, err := createSessionToken(ctx, c, "create_session_token", cl)
	if err != nil {
		// %v, not %w: no exec was sent yet, so a deadline of this call must
		// not count as an unconfirmed program start (work.StartUncertain).
		return work.StartResult{}, fmt.Errorf("create the Cursor session token: %v", err)
	}
	if token == "" {
		return work.StartResult{}, errors.New("CURSOR create_session_token: the answer has no token")
	}
	dir, err := agent.WriteCredential(ctx, g, token)
	if err != nil {
		return work.StartResult{}, err
	}
	return agent.StartProgram(ctx, g, Program(dir, cl, v.opts.IdleReleaseTimeout))
}

// Program returns the runner program of a claim. The worker reads the session
// token from the credential file, and reads it again when it reconnects.
func Program(dir string, cl *agent.Claim, idleRelease int) agent.Program {
	return agent.Program{
		Dir: dir, Credential: agent.CredentialInFile,
		Env: [][2]string{{"CURSOR_AGENT_WORKER_ID", cl.WorkerID}},
		Args: []string{"agent", "worker", "--pool", cl.Scope, "--worker-dir", agent.HomeArg,
			"--idle-release-timeout", strconv.Itoa(idleRelease), "--auth-token-file", agent.CredentialFileArg, "start"},
	}
}
