// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/codex/codexfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin/devinfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/vendorhttp"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
	"github.com/jackc/pgx/v5"
)

// lookupGate holds one vendor lookup at a barrier until the test releases it.
type lookupGate struct {
	armed    atomic.Bool
	entered  chan struct{}
	release  chan struct{}
	enterOne sync.Once
	releaseO sync.Once
}

func newLookupGate() *lookupGate {
	return &lookupGate{entered: make(chan struct{}), release: make(chan struct{})}
}

// hold blocks the caller when the gate is armed, until release or ctx ends.
func (g *lookupGate) hold(ctx context.Context) {
	if !g.armed.Load() {
		return
	}
	g.enterOne.Do(func() { close(g.entered) })
	select {
	case <-ctx.Done():
	case <-g.release:
	}
}

func (g *lookupGate) open() { g.releaseO.Do(func() { close(g.release) }) }

// pollHeldAtGate runs one poll in a goroutine, waits until the gate holds a
// lookup, and returns a function that waits for the poll to end.
func pollHeldAtGate(t *testing.T, w *agentWorld, g *lookupGate) (wait func()) {
	t.Helper()
	g.armed.Store(true)
	done := make(chan struct{})
	t.Cleanup(g.open)
	go func() {
		defer close(done)
		w.l.Agents.Poll(t.Context())
	}()
	select {
	case <-g.entered:
	case <-done:
		t.Fatal("the poll ended before it reached the held lookup")
	case <-time.After(lockWaitTimeout):
		t.Fatal("the poll did not reach the held lookup")
	}
	return func() {
		g.open()
		select {
		case <-done:
		case <-time.After(lockWaitTimeout):
			t.Fatal("the poll did not end after the lookup was released")
		}
	}
}

// advanceBetweenClaims moves the fixture clock after the first claim is
// admitted. The fixture clock stays fixed until a test advances it, so two
// admissions without this call store the same create_time and the poll order
// of the claims is undefined.
func advanceBetweenClaims(w *agentWorld) { w.env.Clock.Advance(time.Millisecond) }

// assertClaimOrder checks that the claim of firstID is strictly older than the
// claim of secondID. The startup poll reads held claims by create_time, so the
// first claim is the first lookup.
func assertClaimOrder(t *testing.T, w *agentWorld, firstID, secondID string) {
	t.Helper()
	var older bool
	err := w.env.DB.Pool.QueryRow(t.Context(),
		`SELECT f.create_time < s.create_time FROM agent_claims f, agent_claims s WHERE f.request_id = $1 AND s.request_id = $2`,
		firstID, secondID).Scan(&older)
	if err != nil {
		t.Fatal(err)
	}
	if !older {
		t.Fatalf("claim of request %s is not strictly older than the claim of request %s", firstID, secondID)
	}
}

// assertStartupsWait checks that no claim round has moved the requests yet:
// each one is still STARTING on a runner that waits for work.
func assertStartupsWait(t *testing.T, w *agentWorld, ids ...string) {
	t.Helper()
	for _, id := range ids {
		req := w.request(t, id)
		runner := w.runner(t, req.GetRunnerId())
		if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING || runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
			t.Fatalf("request %s is %s on a %s runner before the explicit poll, want STARTING and WAITING_FOR_WORK",
				id, req.GetState(), runner.GetState())
		}
	}
}

// assertConfirmedBeforeStalledLookup checks the state while the second claim
// lookup of one poll is held: the first request already runs on a BUSY
// runner, and the second one still waits.
func assertConfirmedBeforeStalledLookup(t *testing.T, w *agentWorld, firstID, secondID string) {
	t.Helper()
	first := w.request(t, firstID)
	if first.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || w.runner(t, first.GetRunnerId()).GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY {
		t.Fatalf("first request %s, runner %s while the second lookup is held, want RUNNING and BUSY",
			first.GetState(), w.runner(t, first.GetRunnerId()).GetState())
	}
	second := w.request(t, secondID)
	if second.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING || w.runner(t, second.GetRunnerId()).GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
		t.Fatalf("second request %s, runner %s while its lookup is held, want STARTING and WAITING_FOR_WORK",
			second.GetState(), w.runner(t, second.GetRunnerId()).GetState())
	}
}

func TestDevinPollPersistsConfirmationBeforeLaterLookup(t *testing.T) {
	t.Parallel()
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	const first, second = "ses-first", "ses-second"
	gate := newLookupGate()
	proxy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/opbeta/outposts/devins/"+second {
			gate.hold(r.Context())
		}
		fake.Server.Config.Handler.ServeHTTP(rw, r)
	}))
	t.Cleanup(proxy.Close)
	timing := fastAgentTiming()
	timing.DisableClaimPolling = true // Only the explicit Hub.Poll runs a claim round.
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: proxy.URL, ReleaseGrace: time.Minute}})
	eventually(t, "the Devin watch", func() bool { return fake.Streams() == 1 })

	fake.AddSession(first, true)
	firstReq := w.requestBySource(t, first)
	advanceBetweenClaims(w.agentWorld)
	fake.AddSession(second, true)
	secondReq := w.requestBySource(t, second)
	for _, r := range []string{firstReq.GetRequestId(), secondReq.GetRequestId()} {
		started := w.waitRequest(t, r, sandrunv1.RequestState_REQUEST_STATE_STARTING)
		w.waitRunner(t, started.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
	}
	assertClaimOrder(t, w.agentWorld, firstReq.GetRequestId(), secondReq.GetRequestId())
	// Silent changes: only the poll can find that the workers took the sessions.
	fake.SetSessionStatusSilently(first, "running")
	fake.SetSessionStatusSilently(second, "running")
	assertStartupsWait(t, w.agentWorld, firstReq.GetRequestId(), secondReq.GetRequestId())

	wait := pollHeldAtGate(t, w.agentWorld, gate)
	assertConfirmedBeforeStalledLookup(t, w.agentWorld, firstReq.GetRequestId(), secondReq.GetRequestId())
	wait()
	w.waitRequest(t, secondReq.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
}

func TestCodexPollPersistsConfirmationBeforeLaterLookup(t *testing.T) {
	t.Parallel()
	for _, guest := range []sandrunv1.GuestOs{sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS} {
		t.Run(guest.String(), func(t *testing.T) {
			t.Parallel()
			timing := fastAgentTiming()
			timing.DisableClaimPolling = true // Only the explicit Hub.Poll runs a claim round.
			w := newCodexWorldWithTiming(t, guest, timing)
			const first, second = "sess_first", "sess_second"
			w.openai.AddSession(first, "ccarenv_first")
			if code := w.deliver(t, "wh_first", codexfake.ActionRequired(first)); code != http.StatusOK {
				t.Fatalf("first delivery %d", code)
			}
			firstReq := w.requestBySource(t, first+":ccarenv_first")
			advanceBetweenClaims(w.agentWorld)
			w.openai.AddSession(second, "ccarenv_second")
			if code := w.deliver(t, "wh_second", codexfake.ActionRequired(second)); code != http.StatusOK {
				t.Fatalf("second delivery %d", code)
			}
			secondReq := w.requestBySource(t, second+":ccarenv_second")
			for _, r := range []string{firstReq.GetRequestId(), secondReq.GetRequestId()} {
				started := w.waitRequest(t, r, sandrunv1.RequestState_REQUEST_STATE_STARTING)
				w.waitRunner(t, started.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
			}
			assertClaimOrder(t, w.agentWorld, firstReq.GetRequestId(), secondReq.GetRequestId())
			gate := newLookupGate()
			w.openai.SetReadHook(func(ctx context.Context, s codexfake.Session) {
				if s.ID == second && !s.NeedsConnection {
					gate.hold(ctx)
				}
			})
			for _, id := range []string{first, second} {
				w.openai.Update(id, func(s *codexfake.Session) { s.NeedsConnection, s.Status = false, "in_progress" })
			}

			assertStartupsWait(t, w.agentWorld, firstReq.GetRequestId(), secondReq.GetRequestId())

			wait := pollHeldAtGate(t, w.agentWorld, gate)
			assertConfirmedBeforeStalledLookup(t, w.agentWorld, firstReq.GetRequestId(), secondReq.GetRequestId())
			wait()
			w.waitRequest(t, secondReq.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
		})
	}
}

// startupCheckKey tags the context of the explicit poll that a test observes.
type startupCheckKey struct{}

// startupCheckFailure is one agent_session_check_failed record of a tagged poll.
type startupCheckFailure struct {
	integrationID string
	err           error
}

// startupCheckLog forwards every record and reports each
// agent_session_check_failed record whose context carries startupCheckKey.
type startupCheckLog struct {
	slog.Handler
	failures chan<- startupCheckFailure
}

func (h startupCheckLog) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "agent_session_check_failed" && ctx.Value(startupCheckKey{}) != nil {
		var f startupCheckFailure
		r.Attrs(func(a slog.Attr) bool {
			switch a.Key {
			case "agent_integration_id":
				f.integrationID = a.Value.String()
			case "error":
				if err, ok := a.Value.Any().(error); ok {
					f.err = err
				}
			}
			return true
		})
		select {
		case h.failures <- f:
		default:
		}
	}
	return h.Handler.Handle(ctx, r)
}

func (h startupCheckLog) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.Handler = h.Handler.WithAttrs(attrs)
	return h
}

func (h startupCheckLog) WithGroup(name string) slog.Handler {
	h.Handler = h.Handler.WithGroup(name)
	return h
}

// A failed lookup of a later claim leaves the confirmation of the earlier one.
// The poll must also report the failed lookup: states alone cannot tell a
// failed lookup from a lookup that the poll skipped.
func TestCodexPollKeepsConfirmationWhenLaterLookupFails(t *testing.T) {
	t.Parallel()
	timing := fastAgentTiming()
	timing.DisableClaimPolling = true // Only the explicit Hub.Poll runs a claim round.
	failures := make(chan startupCheckFailure, 8)
	w := newCodexWorldWithTiming(t, sandrunv1.GuestOs_GUEST_OS_LINUX, timing, func(o *app.Options) {
		o.Logger = slog.New(startupCheckLog{Handler: o.Logger.Handler(), failures: failures})
	})
	const first, second = "sess_ok", "sess_bad"
	w.openai.AddSession(first, "ccarenv_ok")
	if code := w.deliver(t, "wh_ok", codexfake.ActionRequired(first)); code != http.StatusOK {
		t.Fatalf("first delivery %d", code)
	}
	firstReq := w.requestBySource(t, first+":ccarenv_ok")
	advanceBetweenClaims(w.agentWorld)
	w.openai.AddSession(second, "ccarenv_bad")
	if code := w.deliver(t, "wh_bad", codexfake.ActionRequired(second)); code != http.StatusOK {
		t.Fatalf("second delivery %d", code)
	}
	secondReq := w.requestBySource(t, second+":ccarenv_bad")
	for _, r := range []string{firstReq.GetRequestId(), secondReq.GetRequestId()} {
		started := w.waitRequest(t, r, sandrunv1.RequestState_REQUEST_STATE_STARTING)
		w.waitRunner(t, started.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
	}
	assertClaimOrder(t, w.agentWorld, firstReq.GetRequestId(), secondReq.GetRequestId())
	w.openai.Update(first, func(s *codexfake.Session) { s.NeedsConnection, s.Status = false, "in_progress" })
	w.openai.Respond(second, http.StatusInternalServerError, "")
	assertStartupsWait(t, w.agentWorld, firstReq.GetRequestId(), secondReq.GetRequestId())

	w.l.Agents.Poll(context.WithValue(t.Context(), startupCheckKey{}, true))
	select {
	case f := <-failures:
		if f.integrationID != w.integrationID {
			t.Fatalf("startup check failure for integration %q, want %q", f.integrationID, w.integrationID)
		}
		if got := vendorhttp.Status(f.err); got != http.StatusInternalServerError {
			t.Fatalf("startup check failure %v has HTTP status %d, want %d", f.err, got, http.StatusInternalServerError)
		}
		if f.err == nil || !strings.Contains(f.err.Error(), secondReq.GetRequestId()) || strings.Contains(f.err.Error(), firstReq.GetRequestId()) {
			t.Fatalf("startup check failure %v does not name only the second request %s", f.err, secondReq.GetRequestId())
		}
	default:
		t.Fatal("the poll did not report a failed startup check for the second request")
	}
	assertConfirmedBeforeStalledLookup(t, w.agentWorld, firstReq.GetRequestId(), secondReq.GetRequestId())
}

// TestDevinPollChecksStartupWhileEndedClaimReleaseIsBlocked: a vendor release
// of an ended claim that does not return must not delay the startup check of
// another STARTING request past the poll round.
func TestDevinPollChecksStartupWhileEndedClaimReleaseIsBlocked(t *testing.T) {
	t.Parallel()
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	const ended, starting = "ses-ended", "ses-starting"
	gate := newLookupGate()
	proxy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/"+ended+"/release") {
			gate.hold(r.Context())
		}
		fake.Server.Config.Handler.ServeHTTP(rw, r)
	}))
	t.Cleanup(proxy.Close)
	timing := fastAgentTiming()
	timing.DisableClaimPolling = true // Only the explicit Hub.Poll runs a claim round.
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: proxy.URL, ReleaseGrace: time.Minute}})
	eventually(t, "the Devin watch", func() bool { return fake.Streams() == 1 })

	fake.AddSession(ended, true)
	endedReq := w.requestBySource(t, ended)
	fake.AddSession(starting, true)
	startingReq := w.requestBySource(t, starting)
	for _, r := range []string{endedReq.GetRequestId(), startingReq.GetRequestId()} {
		started := w.waitRequest(t, r, sandrunv1.RequestState_REQUEST_STATE_STARTING)
		w.waitRunner(t, started.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
	}
	// The cancellation commits without its release step, so only the poller
	// releases the claim. A silent change lets only the poll find the start.
	ctx := context.Background()
	err := w.env.DB.InTx(ctx, func(tx pgx.Tx) error {
		_, err := w.l.Engine.EndRequestTx(ctx, tx, endedReq.GetRequestId(), work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_CANCELED,
			Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	fake.SetSessionStatusSilently(starting, "running")
	// No claim round has run: the canceled claim has no release attempt and
	// the other request still waits for its startup check.
	if n := fake.Releases(ended); n != 0 {
		t.Fatalf("ended claim releases = %d before the explicit poll, want 0", n)
	}
	assertStartupsWait(t, w.agentWorld, startingReq.GetRequestId())

	wait := pollHeldAtGate(t, w.agentWorld, gate)
	// The release is blocked in the vendor, yet the startup check ran.
	w.waitRequest(t, startingReq.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if n := fake.Releases(ended); n != 0 {
		t.Fatalf("ended claim releases = %d while the vendor call is held, want 0", n)
	}
	wait()
	eventually(t, "the ended claim release after the vendor call returns", func() bool { return fake.Releases(ended) == 1 })
}

// TestDevinPollChecksStartupWhileAdmissionObservationIsHeld: the vendor lookup
// of a durable pending marker that does not return must not delay the startup
// check of an unrelated request. The marker stays until the lookup returns,
// and the lookup then settles it.
func TestDevinPollChecksStartupWhileAdmissionObservationIsHeld(t *testing.T) {
	t.Parallel()
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	const pending, starting = "ses-pending", "ses-starting"
	gate := newLookupGate()
	proxy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/opbeta/outposts/devins/"+pending {
			gate.hold(r.Context())
		}
		fake.Server.Config.Handler.ServeHTTP(rw, r)
	}))
	t.Cleanup(proxy.Close)
	timing := fastAgentTiming()
	timing.DisableClaimPolling = true // Only the explicit Hub.Poll runs a claim round.
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: proxy.URL, ReleaseGrace: time.Minute}})
	eventually(t, "the Devin watch", func() bool { return fake.Streams() == 1 })

	fake.AddSession(starting, true)
	startingReq := w.requestBySource(t, starting)
	started := w.waitRequest(t, startingReq.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_STARTING)
	w.waitRunner(t, started.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
	// A legacy marker that the vendor does not confirm as ours: the lookup
	// settles it by removing the marker without a release.
	fake.AddSession(pending, false)
	fake.ClaimElsewhere(pending)
	_, err := w.env.DB.Pool.Exec(t.Context(), `INSERT INTO pending_agent_claims
		(request_id, organization_id, agent_integration_id, vendor, vendor_request_id)
		SELECT $1, organization_id, agent_integration_id, $2, $3
		FROM runner_profiles WHERE runner_profile_id = $4`, api.NewID(), int16(sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN), pending, w.profileID)
	if err != nil {
		t.Fatal(err)
	}
	// A silent change lets only the poll find the start.
	fake.SetSessionStatusSilently(starting, "running")
	assertStartupsWait(t, w.agentWorld, startingReq.GetRequestId())

	wait := pollHeldAtGate(t, w.agentWorld, gate)
	// The admission lookup is blocked in the vendor, yet the startup check ran.
	w.waitRequest(t, startingReq.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if n := pendingAdmissions(t, w.env, w.org.ID); n != 1 {
		t.Fatalf("pending admissions while the lookup is held = %d, want 1", n)
	}
	wait()
	assertNoPendingAdmission(t, w.env, w.org.ID)
	if phase, acceptor := fake.State(pending); phase != "claimed" || acceptor != "someone-else" || fake.ReleaseAttempts(pending) != 0 {
		t.Fatalf("after the lookup: foreign session phase %s, acceptor %q, release attempts %d", phase, acceptor, fake.ReleaseAttempts(pending))
	}
}
