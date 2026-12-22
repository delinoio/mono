// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor/cursorfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin/devinfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestCursorAdmissionCommitOutcome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		fault admissionFault
	}{
		{"acknowledged", admissionNoFault},
		{"acknowledgement_lost", admissionDropAck},
		{"initially_in_progress", admissionDelayCommit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proxy := newAdmissionProxy(t, tc.fault)
			var kicks atomic.Int32
			fake := cursorfake.New(t, cursorKey, "sandrun-pool")
			w := startCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, agent.Timing{}, fake, proxy.option(t, &kicks))
			eventually(t, "the Cursor stream", func() bool { return fake.Streams() == 1 })
			kicks.Store(0)
			const key = "cursor-admission"
			fake.AddRequest(key, true)
			if tc.fault == admissionDelayCommit {
				eventually(t, "admission returns with an unresolved commit", func() bool {
					return strings.Contains(w.env.Logs.String(), "agent_admit_failed")
				})
				w.assertNoRequestsOrClaims(t)
				if got := fake.ReleaseAttempts(key); got != 0 {
					t.Fatalf("release count while the transaction is open = %d", got)
				}
				if got := kicks.Load(); got != 0 {
					t.Fatalf("dispatch notifications while the transaction is open = %d", got)
				}
				proxy.finish()
			}

			req := w.requestBySource(t, key)
			eventually(t, "a dispatch notification or a vendor release", func() bool {
				return kicks.Load() > 0 || fake.ReleaseAttempts(key) > 0
			})
			if tc.fault != admissionNoFault {
				proxy.requireFaultConsumed(t)
			}
			if kicks.Load() != 1 || fake.ReleaseAttempts(key) != 0 {
				t.Fatalf("dispatch notifications = %d, vendor release attempts = %d", kicks.Load(), fake.ReleaseAttempts(key))
			}
			c, err := w.l.Agents.Claim(t.Context(), req.GetRequestId())
			if err != nil || c.State != agent.ClaimHeld {
				t.Fatalf("persisted claim = %+v, %v", c, err)
			}
			if worker, held := fake.Claim(key); !held || worker != c.WorkerID {
				t.Fatalf("Cursor claim = %q, held = %t, want %q", worker, held, c.WorkerID)
			}
			staysCtx(t, "one request and no release after commit", func(ctx context.Context) (bool, error) {
				requests, err := w.requestsCtx(ctx)
				if err != nil {
					return false, err
				}
				return len(requests) == 1 && fake.ReleaseAttempts(key) == 0 && kicks.Load() == 1, nil
			})
		})
	}
}

func TestDevinAdmissionConfirmedRollback(t *testing.T) {
	t.Parallel()
	proxy := newAdmissionProxy(t, admissionDelayRollback)
	var kicks atomic.Int32
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour // Each step runs one poll explicitly.
	opts := layers.Options{
		AgentTiming: timing,
		Devin:       devin.Options{BaseURL: fake.Server.URL, ReleaseGrace: time.Minute},
	}
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake, opts, proxy.option(t, &kicks))
	replica := w.admissionReplica(t)
	eventually(t, "the Devin stream", func() bool { return fake.Streams() == 1 })
	kicks.Store(0)
	const key = "devin-admission"
	fake.AddSession(key, true)
	eventually(t, "admission returns with an unresolved commit", func() bool {
		return strings.Contains(w.env.Logs.String(), "agent_admit_failed")
	})
	proxy.requireFaultConsumed(t)
	w.assertNoRequestsOrClaims(t)
	w.l.Agents.Poll(t.Context())
	if got := fake.ReleaseAttempts(key); got != 0 {
		t.Fatalf("release count while the transaction is open = %d", got)
	}
	// The release of a terminal session leaves no second pending entry.
	fake.SetSessionStatusSilently(key, "terminated")
	fake.FailReleases(true)
	proxy.finish()
	// Poll returns at the observation deadline, so a stalled recovery query
	// or a release round that does not end names this wait.
	eventuallyCtx(t, "failed release after rollback", func(ctx context.Context) (bool, error) {
		w.l.Agents.Poll(ctx)
		return fake.ReleaseAttempts(key) == 1, nil
	})
	if phase, _ := fake.State(key); phase != "claimed" {
		t.Fatalf("session phase after the failure = %s, want claimed", phase)
	}
	w.assertNoRequestsOrClaims(t)

	if err := deleteSandRunOrg(t.Context(), replica, w.org); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("replica DeleteOrganization while release fails = %v, want failed_precondition", err)
	}
	if attempts := fake.ReleaseAttempts(key); attempts != 1 {
		t.Fatalf("release attempts after replica deletion = %d, want only the holder's attempt", attempts)
	}
	w.assertAdmissionCredential(t, sandrunv1.AgentCredential_AGENT_CREDENTIAL_API_TOKEN, devinAPIToken)

	fake.FailReleases(false)
	w.l.Agents.Poll(t.Context())
	w.l.Agents.Poll(t.Context())
	if attempts, releases := fake.ReleaseAttempts(key), fake.Releases(key); attempts != 2 || releases != 1 {
		t.Fatalf("release attempts = %d, successes = %d, want 2 and 1", attempts, releases)
	}
	if phase, _ := fake.State(key); phase != "deleted" {
		t.Fatalf("session phase after release = %s, want deleted", phase)
	}
	if got := kicks.Load(); got != 0 {
		t.Fatalf("dispatch notifications = %d, want none", got)
	}
	w.assertNoRequestsOrClaims(t)
	if err := deleteSandRunOrg(t.Context(), replica, w.org); err != nil {
		t.Fatalf("replica DeleteOrganization after confirmed release: %v", err)
	}
	t.Log("The replica refused organization deletion during the Devin release failure. The original lease holder released the claim on its next poll. The replica then deleted the organization.")
}

func TestCursorAdmissionRecoveryAfterRestart(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name          string
		lostVendorAck bool
	}{
		{name: "before_vendor_call"},
		{name: "after_vendor_accepted", lostVendorAck: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			const key = "bc-restart-admission"
			const guest = sandrunv1.GuestOs_GUEST_OS_LINUX
			fake := cursorfake.New(t, cursorKey, "sandrun-pool")
			timing := fastAgentTiming()
			timing.PollInterval = 50 * time.Millisecond
			firstTiming := timing
			firstTiming.PollInterval = time.Hour
			opts := layers.Options{AgentTiming: firstTiming, Cursor: cursor.Options{BaseURL: fake.Server.URL}}
			var extra []testenv.Option
			if scenario.lostVendorAck {
				vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodPost && r.URL.Path == "/v0/private-workers/claim" {
						fake.Server.Config.Handler.ServeHTTP(httptest.NewRecorder(), r)
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					fake.Server.Config.Handler.ServeHTTP(w, r)
				}))
				t.Cleanup(vendor.Close)
				opts.Cursor.BaseURL = vendor.URL
			} else {
				proxy := newAdmissionProxy(t, admissionDropAck)
				proxy.commitAfterQuery = "INSERT INTO pending_agent_claims"
				extra = append(extra, proxy.option(t, &atomic.Int32{}))
			}
			w := startCursorWorldWithOptions(t, guest, opts, fake, extra...)
			eventually(t, "the original Cursor stream", func() bool { return fake.Streams() == 1 })
			fake.AddRequest(key, true)
			eventually(t, "admission to stop at the fault", func() bool {
				return strings.Contains(w.env.Logs.String(), "agent_admit_failed")
			})
			var oldID string
			if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT request_id FROM pending_agent_claims
				WHERE organization_id = $1 AND vendor_request_id = $2`, w.org.ID, key).Scan(&oldID); err != nil {
				t.Fatal(err)
			}
			wantCalls := 0
			if scenario.lostVendorAck {
				wantCalls = 1
			}
			if got := fake.ClaimCount(key); got != wantCalls {
				t.Fatalf("original instance took %d claims, want %d", got, wantCalls)
			}
			w.assertNoRequestsOrClaims(t)
			w.env.Stop()

			var next layers.Layers
			replica := w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{
				OwnSand: w.fake, AgentTiming: timing, Cursor: cursor.Options{BaseURL: fake.Server.URL, RelistInterval: time.Second},
			}, &next))
			rw := &agentWorld{workWorld: &workWorld{world: &world{env: replica, fake: w.fake, l: &next, org: w.org}, osOrg: w.osOrg}}
			req := rw.requestBySource(t, key)
			if (req.GetRequestId() == oldID) != scenario.lostVendorAck {
				t.Fatalf("recovered request %s, previous pending ID %s", req.GetRequestId(), oldID)
			}
			claim, err := next.Agents.Claim(t.Context(), req.GetRequestId())
			if err != nil || claim.State != agent.ClaimHeld {
				t.Fatalf("recovered claim = %v, error = %v", claim, err)
			}
			if worker, held := fake.Claim(key); !held || worker != claim.WorkerID {
				t.Fatalf("vendor owns %q, held = %t, want %q", worker, held, claim.WorkerID)
			}
			requests, err := rw.requestsCtx(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(requests) != 1 || fake.ClaimCount(key) != 1 || fake.ReleaseAttempts(key) != 0 {
				t.Fatalf("after recovery: %d requests, %d vendor claims, %d release attempts", len(requests), fake.ClaimCount(key), fake.ReleaseAttempts(key))
			}
			assertNoPendingAdmission(t, replica, w.org.ID)
			t.Log("The new SandRun instance settled the old marker with one live Cursor claim and one SandRun request.")
		})
	}
}

func TestDevinRenewalAfterOrganizationDeletionIntent(t *testing.T) {
	t.Parallel()
	const sid = "ses-renew-deletion"
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	timing := fastAgentTiming()
	// Keep the cross-replica watcher active long enough to see the release.
	timing.SyncInterval = 4 * time.Second
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL}})
	w.full()
	eventually(t, "the Devin stream", func() bool { return fake.Streams() == 1 })
	fake.AddSession(sid, true)
	req := w.requestBySource(t, sid)
	if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("initial request state = %s, want QUEUED", req.GetState())
	}
	fake.ExpireClaim(sid)
	eventually(t, "a normal renewal before deletion", func() bool { return fake.Claims(sid) == 2 })
	eventuallyCtx(t, "the renewal marker to settle", noPendingAdmission(w.env.DB.Pool, w.org.ID))

	prepared, finish := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(finish) })
	defer unblock()
	replica := w.env.NewReplica(t,
		testenv.WithLayerOptions(layers.Options{OwnSand: w.fake, Devin: devin.Options{BaseURL: fake.Server.URL}}, &layers.Layers{}),
		testenv.WithExtension(func(r *app.Registry) error {
			r.OnOrganizationDeletion(api.OrganizationDeletionHook{
				Name: "pause_after_vendor_release",
				Prepare: func(ctx context.Context, _ api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
					close(prepared)
					select {
					case <-finish:
						return api.OrganizationDeletionSteps{}, nil
					case <-ctx.Done():
						return api.OrganizationDeletionSteps{}, ctx.Err()
					}
				},
			})
			return nil
		}))
	if !w.env.App.Lease.Held() || replica.App.Lease.Held() {
		t.Fatal("organization deletion must run on the replica without the watcher lease")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	deleted := make(chan error, 1)
	go func() { deleted <- deleteSandRunOrg(ctx, replica, w.org) }()
	select {
	case <-prepared:
	case err := <-deleted:
		t.Fatalf("organization deletion finished before the pause: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if fake.Releases(sid) != 1 || fake.Streams() != 1 {
		t.Fatalf("at the pause, vendor releases = %d and open streams = %d, want 1 each", fake.Releases(sid), fake.Streams())
	}
	stays(t, "the released session stays pending while deletion is paused", func() bool {
		phase, _ := fake.State(sid)
		return phase == "pending" && fake.Claims(sid) == 2
	})
	unblock()
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	t.Log("The lease holder renewed before deletion. It left the vendor entry pending after the other instance committed deletion intent and released the claim.")
}

func TestDevinInFlightRenewalKeepsOrganization(t *testing.T) {
	t.Parallel()
	const sid = "ses-renew-in-flight"
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	started, finish := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(finish) })
	defer unblock()
	var calls atomic.Int32
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/"+sid+"/claim") && calls.Add(1) == 2 {
			close(started)
			select {
			case <-finish:
			case <-r.Context().Done():
				return
			}
		}
		fake.Server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(vendor.Close)
	// The replica's deletion sets the deletion intent first. When the lease
	// holder's watcher sync runs after that, it stops the watcher and
	// cancels the blocked renewal call, so the marker is probed and removed
	// and the deletion can finish instead of failing. Use a sync interval
	// that is long compared with the first deletion attempt, so the renewal
	// stays in flight until the test ends it. The watcher still starts at the
	// first sync tick, within the wait below.
	timing := fastAgentTiming()
	timing.SyncInterval = 4 * time.Second
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: vendor.URL}})
	w.full()
	replica := w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: w.fake, Devin: devin.Options{BaseURL: fake.Server.URL},
	}, &layers.Layers{}))
	eventually(t, "the original instance to start the Devin watch", func() bool {
		return w.env.App.Lease.Held() && !replica.App.Lease.Held() && fake.Streams() == 1
	})
	fake.AddSession(sid, true)
	req := w.requestBySource(t, sid)
	fake.ExpireClaim(sid)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := deleteSandRunOrg(ctx, replica, w.org); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("deletion while renewal is in flight = %v, want failed_precondition", err)
	}
	w.assertAdmissionCredential(t, sandrunv1.AgentCredential_AGENT_CREDENTIAL_API_TOKEN, devinAPIToken)
	if fake.ReleaseAttempts(sid) != 0 {
		t.Fatal("deletion called release while a renewal was in flight")
	}
	unblock()
	eventuallyCtx(t, "the admitted renewal to settle", func(ctx context.Context) (bool, error) {
		phase, acceptor := fake.State(sid)
		if phase != "claimed" || acceptor != "sandrun-"+req.GetRequestId() {
			return false, nil
		}
		return noPendingAdmission(w.env.DB.Pool, w.org.ID)(ctx)
	})
	if err := deleteSandRunOrg(ctx, replica, w.org); err != nil {
		t.Fatalf("deletion retry after renewal: %v", err)
	}
	if phase, acceptor := fake.State(sid); phase != "pending" || acceptor != "" || fake.Releases(sid) != 1 {
		t.Fatalf("after deletion: session phase %s, acceptor %q, releases %d", phase, acceptor, fake.Releases(sid))
	}
	t.Log("Deletion retained the credential while the renewal was in flight. The retry released the renewed claim before deleting the organization.")
}

func TestDevinAdmissionRecoversLegacyMarker(t *testing.T) {
	t.Parallel()
	const sid = "ses-legacy-admission"
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL}})
	eventually(t, "the original Devin stream", func() bool { return fake.Streams() == 1 })
	w.insertLegacyMarker(t, fake, sid)

	fake.FailLookups(true)
	var next layers.Layers
	replica := w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: w.fake, AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL},
	}, &next))
	eventually(t, "the restarted poller to encounter a vendor lookup error", func() bool {
		return strings.Contains(replica.Logs.String(), "agent_pending_claim_recovery_failed")
	})
	if err := deleteSandRunOrg(t.Context(), replica, w.org); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("deletion with unresolved legacy marker = %v, want failed_precondition", err)
	}
	fake.FailLookups(false)
	if err := waitLegacyMarkerRemoved(observeBudget, next.Agents, replica, w.org.ID); err != nil {
		t.Fatal(err)
	}
	if err := deleteSandRunOrg(t.Context(), replica, w.org); err != nil {
		t.Fatalf("deletion after exact ownership lookup: %v", err)
	}
	if phase, acceptor := fake.State(sid); phase != "claimed" || acceptor != "someone-else" || fake.ReleaseAttempts(sid) != 0 {
		t.Fatalf("after recovery of a foreign claim: phase %s, acceptor %q, release attempts %d", phase, acceptor, fake.ReleaseAttempts(sid))
	}
	t.Log("A vendor lookup failure kept the legacy marker. An exact lookup then resolved it without releasing the foreign claim.")
}

// TestOrganizationDeletionPendingClaimKeepsUnrelatedRunner proves that an
// organization deletion that the pending claim rule refuses does not start
// any irreversible clean-up. The work layer deletes runners in its Prepare
// step. Without the precheck phase, it deleted the sandbox of an unrelated
// dev session before the agent layer refused the deletion.
func TestOrganizationDeletionPendingClaimKeepsUnrelatedRunner(t *testing.T) {
	t.Parallel()
	const sid = "ses-pending-precheck"
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	timing := fastAgentTiming()
	// Keep the poller from recovering the marker that the test inserts.
	timing.PollInterval = time.Hour
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL}})
	eventually(t, "the Devin stream", func() bool { return fake.Streams() == 1 })

	devProfileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	session := w.createSession(t, w.env.User(w.org.Admin), devProfileID)
	session = w.waitState(t, session.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if active := w.fake.Active(w.osOrg); active != 1 {
		t.Fatalf("active sandboxes before deletion = %d, want 1", active)
	}

	_, err := w.env.DB.Pool.Exec(t.Context(), `INSERT INTO pending_agent_claims
		(request_id, organization_id, agent_integration_id, vendor, vendor_request_id)
		SELECT $1, organization_id, agent_integration_id, $2, $3
		FROM runner_profiles WHERE runner_profile_id = $4`, api.NewID(), int16(sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN), sid, w.profileID)
	if err != nil {
		t.Fatal(err)
	}
	if err := deleteSandRunOrg(t.Context(), w.env, w.org); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("deletion with a pending claim = %v, want failed_precondition", err)
	}
	if active := w.fake.Active(w.osOrg); active != 1 {
		t.Fatalf("active sandboxes after the refused deletion = %d, want the unrelated sandbox intact", active)
	}
	if got := w.session(t, session.GetDevSessionId()); got.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		t.Fatalf("dev session state after the refused deletion = %s, want RUNNING", got.GetState())
	}

	if _, err := w.env.DB.Pool.Exec(t.Context(), "DELETE FROM pending_agent_claims WHERE organization_id = $1", w.org.ID); err != nil {
		t.Fatal(err)
	}
	if err := deleteSandRunOrg(t.Context(), w.env, w.org); err != nil {
		t.Fatalf("deletion without a pending claim: %v", err)
	}
	t.Log("A pending claim refused the deletion before any runner clean-up. After the claim settled, the deletion removed the organization.")
}

// TestDevinAdmissionRecoveryWithOneConnectionPool proves that recovery reads
// the vendor credential through its own transaction. With pool_max_conns=1 a
// second pool acquisition would wait until the context ends.
func TestDevinAdmissionRecoveryWithOneConnectionPool(t *testing.T) {
	t.Parallel()
	const sid = "ses-one-connection-admission"
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL}})
	eventually(t, "the original Devin stream", func() bool { return fake.Streams() == 1 })
	w.insertLegacyMarker(t, fake, sid)

	var next layers.Layers
	replica := w.env.NewReplica(t, oneConnectionPool(t), testenv.WithLayerOptions(layers.Options{
		OwnSand: w.fake, AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL},
	}, &next))
	// The bounded wait fails instead of hanging when recovery blocks on a
	// second connection.
	if err := waitLegacyMarkerRemoved(20*time.Second, next.Agents, replica, w.org.ID); err != nil {
		t.Fatal(err)
	}
	if phase, acceptor := fake.State(sid); phase != "claimed" || acceptor != "someone-else" || fake.ReleaseAttempts(sid) != 0 {
		t.Fatalf("after recovery of a foreign claim: phase %s, acceptor %q, release attempts %d", phase, acceptor, fake.ReleaseAttempts(sid))
	}
	t.Log("A replica with a one-connection pool resolved the foreign marker without a second pool connection.")
}

// insertLegacyMarker adds the pending admission marker that an earlier version
// wrote for the Devin session sid, whose claim another acceptor holds, and then
// stops the original instance. The next replica must resolve the marker.
func (w *devinWorld) insertLegacyMarker(t *testing.T, fake *devinfake.Fake, sid string) {
	t.Helper()
	fake.AddSession(sid, false)
	fake.ClaimElsewhere(sid)
	_, err := w.env.DB.Pool.Exec(t.Context(), `INSERT INTO pending_agent_claims
		(request_id, organization_id, agent_integration_id, vendor, vendor_request_id)
		SELECT $1, organization_id, agent_integration_id, $2, $3
		FROM runner_profiles WHERE runner_profile_id = $4`, api.NewID(), int16(sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN), sid, w.profileID)
	if err != nil {
		t.Fatal(err)
	}
	w.env.Stop()
}

// waitLegacyMarkerRemoved polls hub until the organization has no pending
// admission marker, or budget ends. One poll round skips a vendor request that
// another round holds, so the return of a single poll does not show that the
// marker is gone. Each attempt reads the count through the fixture database
// of replica, under the observation context, so the read does not need an
// application pool connection.
func waitLegacyMarkerRemoved(budget time.Duration, hub *agent.Hub, replica *testenv.Env, orgID string) error {
	return waitObserved(budget, "legacy marker removal", func(ctx context.Context) (bool, error) {
		hub.Poll(ctx)
		return noPendingAdmission(replica.DB.Pool, orgID)(ctx)
	})
}

// oneConnectionPool gives a replica a pool of one connection. A second pool
// acquisition while a transaction holds that connection waits until its
// context ends.
func oneConnectionPool(t *testing.T) testenv.Option {
	t.Helper()
	return func(opts *app.Options) {
		cfg := opts.DB.Pool.Config()
		cfg.MaxConns = 1
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		opts.DB = &db.DB{Pool: pool}
	}
}

// crossIntegrationRenewal holds a QUEUED Devin request whose claim belongs to
// integration `original`. After the original instance stopped, the only
// integration with a runner profile is `watcher`, so a watcher or a recovery
// pass must reach the original integration's credential through its row.
type crossIntegrationRenewal struct {
	sid       string
	requestID string
	original  string
	watcher   string
}

// startCrossIntegrationRenewal admits sid through the original integration,
// then stops the instance and moves the only runner profile to a second
// integration with its own credentials.
func (w *devinWorld) startCrossIntegrationRenewal(t *testing.T, fake *devinfake.Fake, sid string) crossIntegrationRenewal {
	t.Helper()
	w.full()
	eventually(t, "the original Devin stream", func() bool { return fake.Streams() == 1 })
	fake.AddSession(sid, true)
	req := w.requestBySource(t, sid)
	if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("initial request state = %s, want QUEUED", req.GetState())
	}
	var original string
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT agent_integration_id::text FROM agent_claims WHERE request_id = $1",
		req.GetRequestId()).Scan(&original); err != nil {
		t.Fatal(err)
	}
	// The fake accepts the watcher's own token, so a call that used the watcher
	// client would succeed and show up in the recorded tokens.
	fake.AddToken(devinWatcherAPIToken)
	watcher := w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN, Name: "devin-watcher",
		Settings: &sandrunv1.CreateAgentIntegrationRequest_Devin{Devin: &sandrunv1.DevinSettings{OutpostName: "sandrun-outpost"}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_DevinCredentials{DevinCredentials: &sandrunv1.DevinCredentials{
			ApiToken: devinWatcherAPIToken, OutpostToken: devinOutpostToken}},
	})
	w.env.Stop()
	if _, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE runner_profiles SET agent_integration_id = $1 WHERE runner_profile_id = $2",
		watcher, w.profileID); err != nil {
		t.Fatal(err)
	}
	return crossIntegrationRenewal{sid: sid, requestID: req.GetRequestId(), original: original, watcher: watcher}
}

// TestDevinCrossIntegrationRenewalWithOneConnectionPool proves that a live
// renewal whose claim belongs to another integration than the watcher reads
// the original integration's credential through the admission transaction.
// The transaction holds the row lock of the pending marker while the vendor
// call runs. With pool_max_conns=1 a credential read through the pool would
// wait for a second connection and never finish.
func TestDevinCrossIntegrationRenewalWithOneConnectionPool(t *testing.T) {
	t.Parallel()
	const sid = "ses-one-connection-renewal"
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	timing := fastAgentTiming()
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL}})
	renewal := w.startCrossIntegrationRenewal(t, fake, sid)
	fake.ExpireClaim(sid)

	var next layers.Layers
	replica := w.env.NewReplica(t, oneConnectionPool(t), testenv.WithLayerOptions(layers.Options{
		OwnSand: w.fake, AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL},
	}, &next))
	// The wait is bounded: a stalled renewal fails the test after 15 seconds.
	eventually(t, "the cross-integration renewal on a one-connection pool", func() bool {
		phase, acceptor := fake.State(sid)
		return phase == "claimed" && acceptor == "sandrun-"+renewal.requestID && pendingAdmissions(t, replica, w.org.ID) == 0
	})
	claim, err := next.Agents.Claim(t.Context(), renewal.requestID)
	if err != nil || claim.State != agent.ClaimHeld || claim.IntegrationID != renewal.original {
		t.Fatalf("claim after the renewal = %+v, error = %v, want a held claim of integration %s", claim, err, renewal.original)
	}
	if fake.Claims(sid) != 2 || fake.ReleaseAttempts(sid) != 0 {
		t.Fatalf("vendor claims = %d and release attempts = %d, want 2 and 0", fake.Claims(sid), fake.ReleaseAttempts(sid))
	}
	// The first claim came from the original integration; the renewal must
	// carry the original integration's token, not the watcher's.
	if got, want := fake.ClaimTokens(sid), []string{devinAPIToken, devinAPIToken}; !slices.Equal(got, want) {
		t.Fatalf("claim tokens = %v, want %v: the renewal must use the original integration's credential, not the watcher's", got, want)
	}
	// The watcher integration observed the demand with its own token. The
	// watcher renews the claim from its initial listing and only then sends its
	// first watch request, so the renewal wait above does not cover the request.
	// The wait is bounded like the one above.
	eventually(t, "the watch request with the watcher's token", func() bool {
		return slices.Contains(fake.WatchTokens(), devinWatcherAPIToken)
	})
	t.Log("A replica with a one-connection pool renewed a claim of another integration without a second pool connection.")
}

// TestDevinRenewalMarkerRecoveryWithOneConnectionPool proves that recovery of
// a persisted renewal marker of another integration settles the renewal on a
// one-connection pool.
func TestDevinRenewalMarkerRecoveryWithOneConnectionPool(t *testing.T) {
	t.Parallel()
	const sid = "ses-one-connection-renewal-marker"
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL}})
	renewal := w.startCrossIntegrationRenewal(t, fake, sid)
	// The claim lapsed in SandRun's records and the call reached the vendor,
	// which holds the claim for SandRun's worker: only the marker remains.
	if _, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE agent_claims SET state = $2 WHERE request_id = $1",
		renewal.requestID, int16(agent.ClaimReleased)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.env.DB.Pool.Exec(t.Context(), `INSERT INTO pending_agent_claims
		(request_id, organization_id, agent_integration_id, vendor, vendor_request_id, phase, renewal, worker_id)
		SELECT request_id, organization_id, agent_integration_id, vendor, vendor_request_id, 2, true, worker_id
		FROM agent_claims WHERE request_id = $1`, renewal.requestID); err != nil {
		t.Fatal(err)
	}

	var next layers.Layers
	replica := w.env.NewReplica(t, oneConnectionPool(t), testenv.WithLayerOptions(layers.Options{
		OwnSand: w.fake, AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL},
	}, &next))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	next.Agents.Poll(ctx)
	assertNoPendingAdmission(t, replica, w.org.ID)
	claim, err := next.Agents.Claim(ctx, renewal.requestID)
	if err != nil || claim.State != agent.ClaimHeld || claim.IntegrationID != renewal.original {
		t.Fatalf("claim after recovery = %+v, error = %v, want a held claim of integration %s", claim, err, renewal.original)
	}
	if fake.ReleaseAttempts(sid) != 0 {
		t.Fatalf("recovery of a renewal marker released the vendor claim %d times", fake.ReleaseAttempts(sid))
	}
	t.Log("A replica with a one-connection pool settled the persisted renewal marker of another integration.")
}

// TestDevinPendingReleaseWithOneConnectionPool proves that recovery releases
// the vendor claim of a marker without a request, through its own
// transaction, on a one-connection pool.
func TestDevinPendingReleaseWithOneConnectionPool(t *testing.T) {
	t.Parallel()
	const sid = "ses-one-connection-release"
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL}})
	eventually(t, "the original Devin stream", func() bool { return fake.Streams() == 1 })
	fake.AddSession(sid, false)
	requestID := api.NewID()
	workerID := "sandrun-" + requestID
	// The vendor accepted the call of an instance that stopped before it
	// stored a request: only release remains.
	vendorClaim, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		fake.Server.URL+"/opbeta/outposts/devins/"+sid+"/claim", strings.NewReader(`{"acceptor_id":"`+workerID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	vendorClaim.Header.Set("Authorization", "Bearer "+devinAPIToken)
	resp, err := http.DefaultClient.Do(vendorClaim)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("vendor claim status = %d, want 200", resp.StatusCode)
	}
	if _, err := w.env.DB.Pool.Exec(t.Context(), `INSERT INTO pending_agent_claims
		(request_id, organization_id, agent_integration_id, vendor, vendor_request_id, phase, worker_id)
		SELECT $1, organization_id, agent_integration_id, $2, $3, 2, $4
		FROM runner_profiles WHERE runner_profile_id = $5`, requestID, int16(sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN), sid, workerID, w.profileID); err != nil {
		t.Fatal(err)
	}
	w.env.Stop()

	var next layers.Layers
	replica := w.env.NewReplica(t, oneConnectionPool(t), testenv.WithLayerOptions(layers.Options{
		OwnSand: w.fake, AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL},
	}, &next))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	next.Agents.Poll(ctx)
	assertNoPendingAdmission(t, replica, w.org.ID)
	if phase, acceptor := fake.State(sid); phase != "pending" || acceptor != "" || fake.Releases(sid) != 1 {
		t.Fatalf("after recovery: phase %s, acceptor %q, releases %d, want a pending entry released once", phase, acceptor, fake.Releases(sid))
	}
	t.Log("A replica with a one-connection pool released the unused vendor claim and cleared the marker.")
}

// pendingAdmissionCount counts the pending admission markers of an
// organization under ctx and returns the query error, so a wait that passes its
// observation context ends at the wait deadline when the checkout or the SQL
// stalls.
func pendingAdmissionCount(ctx context.Context, q db.Querier, orgID string) (int, error) {
	var count int
	err := q.QueryRow(ctx, "SELECT count(*) FROM pending_agent_claims WHERE organization_id = $1", orgID).Scan(&count)
	return count, err
}

// noPendingAdmission is an eventuallyCtx observation that holds once the
// organization has no pending admission marker.
func noPendingAdmission(q db.Querier, orgID string) observeCondition {
	return func(ctx context.Context) (bool, error) {
		count, err := pendingAdmissionCount(ctx, q, orgID)
		return count == 0, err
	}
}

// pendingAdmissions is the one-shot count for an assertion. A condition that
// polls uses pendingAdmissionCount or noPendingAdmission, so that the wait
// deadline bounds the read.
func pendingAdmissions(t *testing.T, env *testenv.Env, orgID string) int {
	t.Helper()
	count, err := pendingAdmissionCount(t.Context(), env.DB.Pool, orgID)
	if err != nil {
		t.Fatal(err)
	}
	return count
}

func assertNoPendingAdmission(t *testing.T, env *testenv.Env, orgID string) {
	t.Helper()
	if count := pendingAdmissions(t, env, orgID); count != 0 {
		t.Fatalf("pending admissions in the organization = %d, want none", count)
	}
}

func (w *agentWorld) admissionReplica(t *testing.T) *testenv.Env {
	t.Helper()
	replica := w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{OwnSand: w.fake}, &layers.Layers{}))
	if !w.env.App.Lease.Held() || replica.App.Lease.Held() {
		t.Fatal("the original instance must hold the watcher lease")
	}
	return replica
}

func (w *agentWorld) assertAdmissionCredential(t *testing.T, kind sandrunv1.AgentCredential, want string) {
	t.Helper()
	var integrationID string
	if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT agent_integration_id FROM pending_agent_claims
		WHERE organization_id = $1`, w.org.ID).Scan(&integrationID); err != nil {
		t.Fatalf("load pending admission: %v", err)
	}
	if got, err := w.l.Integrations.Credential(t.Context(), w.org.ID, integrationID, kind); err != nil || got != want {
		t.Fatalf("the claim's credential was unavailable or changed: %v", err)
	}
}

type admissionFault uint8

const (
	admissionNoFault admissionFault = iota
	admissionDropAck
	admissionDelayCommit
	admissionDelayRollback
)

// admissionProxy relays the PG wire protocol to the real database. After a
// matching statement, it can discard the query or COMMIT reply or keep the
// server transaction open after the client connection drops.
type admissionProxy struct {
	ctx              context.Context
	fault            admissionFault
	commitAfterQuery string
	dropReplyToQuery string
	onQueryReady     func()
	armed            atomic.Bool
	proceed          chan struct{}
	finish           func()
}

func newAdmissionProxy(t *testing.T, fault admissionFault) *admissionProxy {
	proceed := make(chan struct{})
	p := &admissionProxy{
		ctx: t.Context(), fault: fault, commitAfterQuery: "INSERT INTO agent_claims",
		proceed: proceed, finish: sync.OnceFunc(func() { close(proceed) }),
	}
	p.armed.Store(fault != admissionNoFault)
	return p
}

func (p *admissionProxy) requireFaultConsumed(t *testing.T) {
	t.Helper()
	if p.armed.Load() {
		t.Fatal("the PostgreSQL wire proxy did not consume the armed COMMIT fault")
	}
	t.Log("The PostgreSQL wire proxy consumed the armed COMMIT fault.")
}

func (p *admissionProxy) databaseOption(t *testing.T) testenv.Option {
	t.Helper()
	return func(opts *app.Options) {
		if p.fault == admissionNoFault {
			return
		}
		cfg := opts.DB.Pool.Config()
		if cfg.ConnConfig.TLSConfig != nil || len(cfg.ConnConfig.Fallbacks) != 0 {
			t.Skip("the PostgreSQL wire fault fixture requires sslmode=disable")
		}
		// Match parameterized statements by their Parse message. pgx sends
		// the parameterless COMMIT as a simple Query.
		cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
		cfg.ConnConfig.DialFunc = p.dial
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		opts.DB = &db.DB{Pool: pool}
	}
}

func (p *admissionProxy) option(t *testing.T, kicks *atomic.Int32) testenv.Option {
	t.Helper()
	configureDatabase := p.databaseOption(t)
	return func(opts *app.Options) {
		configureDatabase(opts)
		opts.Extensions = append(opts.Extensions, func(r *app.Registry) error {
			kick := r.Service.OnWorkChange
			r.Service.OnWorkChange = func(orgID string) {
				kicks.Add(1)
				kick(orgID)
			}
			return nil
		})
	}
}

func (p *admissionProxy) dial(ctx context.Context, network, address string) (net.Conn, error) {
	upstream, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	driver, relay := net.Pipe()
	go p.relay(relay, upstream)
	return driver, nil
}

func (p *admissionProxy) relay(driver, postgres net.Conn) {
	defer driver.Close()
	defer postgres.Close()
	startup, err := readPGFrame(driver, false)
	// Ignore pgx's CancelRequest for this disconnected socket. Only this
	// fixture decides when the original backend may finish.
	if err != nil || binary.BigEndian.Uint32(startup[4:8]) == 80877102 {
		return
	}
	if _, err := postgres.Write(startup); err != nil {
		return
	}

	var dropAck atomic.Bool
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		defer driver.Close()
		for {
			msg, err := readPGFrame(postgres, true)
			if err != nil {
				return
			}
			if dropAck.Load() {
				if msg[0] == 'Z' { // ReadyForQuery follows the transaction outcome.
					if p.onQueryReady != nil {
						p.onQueryReady()
					}
					return
				}
			} else if _, err := driver.Write(msg); err != nil {
				return
			}
		}
	}()
	matchedQuery := false
	for {
		msg, err := readPGFrame(driver, true)
		if err != nil {
			return
		}
		if msg[0] == 'P' {
			if p.dropReplyToQuery == "" {
				matchedQuery = matchedQuery || bytes.Contains(msg, []byte(p.commitAfterQuery))
			} else if bytes.Contains(msg, []byte(p.dropReplyToQuery)) && p.armed.CompareAndSwap(true, false) {
				dropAck.Store(true)
			}
		}
		if matchedQuery && msg[0] == 'Q' && string(msg[5:]) == "commit\x00" && p.armed.CompareAndSwap(true, false) {
			dropAck.Store(true)
			if p.fault != admissionDropAck {
				_ = driver.Close()
				select {
				case <-p.proceed:
				case <-p.ctx.Done():
					return
				}
				if p.fault == admissionDelayRollback {
					return // Disconnect the backend without forwarding COMMIT.
				}
			}
			if _, err := postgres.Write(msg); err == nil {
				<-serverDone
			}
			return
		}
		if _, err := postgres.Write(msg); err != nil {
			return
		}
	}
}

func readPGFrame(r io.Reader, typed bool) ([]byte, error) {
	lengthOffset := 0
	if typed {
		lengthOffset = 1
	}
	header := make([]byte, lengthOffset+4)
	if _, err := io.ReadFull(r, header); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(header[lengthOffset:])
	if length < 4 || length > 1<<24 || (!typed && length < 8) {
		return nil, errors.New("invalid PostgreSQL frame length")
	}
	msg := make([]byte, int(length)+lengthOffset)
	copy(msg, header)
	_, err := io.ReadFull(r, msg[len(header):])
	return msg, err
}

// TestCursorAdmissionAmbiguousReleaseSkipsReassignedEntry loses the response
// of the first release after it took effect. Cursor then assigns the entry
// to another worker. The cleanup retry must not release that assignment.
func TestCursorAdmissionAmbiguousReleaseSkipsReassignedEntry(t *testing.T) {
	t.Parallel()
	const key = "cursor-ambiguous-release"
	proxy := newAdmissionProxy(t, admissionDelayRollback)
	var kicks atomic.Int32
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	var loseRelease atomic.Bool
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/release") && loseRelease.CompareAndSwap(true, false) {
			fake.Server.Config.Handler.ServeHTTP(httptest.NewRecorder(), r)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fake.Server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(vendor.Close)
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour // Each step runs one poll explicitly.
	opts := layers.Options{AgentTiming: timing, Cursor: cursor.Options{BaseURL: vendor.URL}}
	w := startCursorWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, opts, fake, proxy.option(t, &kicks))
	eventually(t, "the Cursor stream", func() bool { return fake.Streams() == 1 })
	loseRelease.Store(true)
	fake.AddRequest(key, true)
	eventually(t, "admission returns with an unresolved commit", func() bool {
		return strings.Contains(w.env.Logs.String(), "agent_admit_failed")
	})
	proxy.requireFaultConsumed(t)
	proxy.finish()
	eventually(t, "the first release to take effect", func() bool {
		w.l.Agents.Poll(t.Context())
		return fake.Released(key) == 1
	})
	if pendingAdmissions(t, w.env, w.org.ID) != 1 {
		t.Fatal("the pending marker must stay until the release is confirmed")
	}
	// Cursor offers the released entry again and another worker takes it.
	fake.Reassign(key, "someone-else")
	for range 3 {
		w.l.Agents.Poll(t.Context())
	}
	if releases := fake.Released(key); releases != 1 {
		t.Fatalf("vendor releases = %d, want only the first release", releases)
	}
	if worker, held := fake.Claim(key); !held || worker != "someone-else" {
		t.Fatalf("Cursor claim = %q, held = %t, want the later assignment", worker, held)
	}
	eventually(t, "the marker to settle", func() bool {
		w.l.Agents.Poll(t.Context())
		return pendingAdmissions(t, w.env, w.org.ID) == 0
	})
	w.assertNoRequestsOrClaims(t)
}
