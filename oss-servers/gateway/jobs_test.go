// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	"github.com/delinoio/mono/oss-servers/gateway/privacy"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/store"
	"github.com/jackc/pgx/v5"
)

func TestDeadlineRecovery(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	old := now.Add(-time.Hour * 48)
	s := state{
		Requests: map[string]*trace{
			"running":  {At: old, Deadline: now, Workspace: "w", Status: "running"},
			"queued":   {At: now.Add(-time.Second), Deadline: now, Workspace: "w", Status: "queued"},
			"active":   {At: old, Deadline: now.Add(time.Minute), Workspace: "w", Status: "running"},
			"finished": {At: old, Workspace: "w", Status: "finished"},
		},
		Audit: []audit{{At: old}, {At: now}},
	}
	req := ledger.Request{Workspace: "w", Queue: ledger.QueuePolicy{Enabled: true, Depth: 1, MaxWaitSeconds: 60}, Candidates: []ledger.Candidate{{Cost: 40, Scopes: []ledger.Scope{{ID: "w", Limits: ledger.Limits{Concurrency: 1, Budget: 100}}}}}}
	claim := privacy.Request{Workspace: "w", Key: "k", Method: "POST", Path: "/test", Secret: make([]byte, 32)}
	for _, id := range []string{"running", "queued"} {
		req.ID, claim.ID, claim.Idempotency = id, id, id
		if _, err := s.Privacy.Claim(claim, now); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Ledger.Admit(req, now); err != nil && !(id == "queued" && errors.Is(err, ledger.ErrQueued)) {
			t.Fatal(err)
		}
	}
	g := gateway{requestTTL: time.Hour, auditTTL: time.Hour, usageTTL: time.Hour}
	for range 2 {
		if err := g.sweep(&s, now); err != nil {
			t.Fatal(err)
		}
	}
	if s.Requests["finished"] != nil || s.Requests["active"] == nil || len(s.Audit) != 1 || len(s.Ledger.Queue) != 0 {
		t.Fatal("incorrect retention")
	}
	account := s.Ledger.Accounts["w"]
	if account.Running != 0 || account.Reserved != 40 || !s.Requests["running"].Unsettled || !s.Ledger.Active["running"].Uncertain {
		t.Fatal("lost liability or leaked slot")
	}
	for id, want := range map[string]privacy.Status{"running": privacy.Uncertain, "queued": privacy.Unavailable} {
		claim.ID, claim.Idempotency = id, id
		got, err := s.Privacy.Claim(claim, now)
		if err != nil || got.Status != want {
			t.Fatalf("%s: %v %v", id, got.Status, err)
		}
	}
}

func TestHybridPolicyAtomicity(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	var s state
	mock := map[string]provider{"mock": {Name: "mock", Mock: true}}
	for _, ws := range []string{"a", "b"} {
		s.space(ws).Config.Providers = mock
	}
	cfg := settings{Providers: mock, TimeoutSeconds: 12}
	changes := map[string]settings{"a": cfg, "b": cfg}
	apply := func(v uint64) error {
		b, err := json.Marshal(changes)
		if err != nil {
			t.Fatal(err)
		}
		_, err = applyPolicy(&s, hybrid.Revision{InstallationID: "i", Configuration: b, Version: v, Expires: now.Add(time.Minute)}, now)
		return err
	}
	for range 2 {
		if err := apply(1); err != nil {
			t.Fatal(err)
		}
	}
	cfg.TimeoutSeconds = 10
	changes["a"] = cfg
	delete(changes, "b")
	if apply(2) == nil {
		t.Fatal("partial revision renewed stale policy")
	}
	changes["b"] = settings{Providers: map[string]provider{"mock": {Name: "mock", BaseURL: "https://other.example"}}}
	if apply(2) == nil {
		t.Fatal("changed local endpoint")
	}
	if !s.Hybrid.SyncFailed || s.Hybrid.Version != 1 || s.Spaces["a"].Epoch != 1 || s.Spaces["a"].Config.TimeoutSeconds != 12 {
		t.Fatal("partial update or redundant invalidation")
	}
}

func TestJobProbeAndRetirement(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("wrong probe")
		}
		w.Header().Set("X-Ratelimit-Remaining-Requests", "123")
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}))
	defer server.Close()
	var s state
	sp := s.space("w")
	p := provider{Name: "up", BaseURL: server.URL, Operations: []string{"/v1/models"}, RequiresKey: true}
	sp.Config.Providers = map[string]provider{"up": p}
	sp.Config.Aliases = map[string]alias{"a": {Name: "a", Routes: []route{{Model: "m", Provider: "up", Key: "credential"}}}}
	sp.Config.Health.ProbeInterval = time.Minute
	g := gateway{}
	if _, ok := g.claimProbe(&s, now); ok {
		t.Fatal("missing credential")
	}
	sp.Credentials["credential"] = credential{Name: "credential", Provider: "up", Revision: "v1"}
	sp.Config.Policy.Access.Providers = []string{}
	if _, ok := g.claimProbe(&s, now); ok {
		t.Fatal("policy bypass")
	}
	sp.Config.Policy.Access.Providers = nil
	job, ok := g.claimProbe(&s, now)
	if !ok || !job.current(&s) {
		t.Fatal("expected active probe")
	}
	if _, ok := g.claimProbe(&s, now); ok {
		t.Fatal("duplicate probe")
	}
	result, h := job.check(t.Context(), "test")
	if result != routing.Success || h.Get("X-Ratelimit-Remaining-Requests") != "123" {
		t.Fatal("probe failed")
	}
	sp.Epoch++
	if job.current(&s) {
		t.Fatal("old probe still valid")
	}
	retires := now.Add(time.Hour)
	if err := s.Catalog.Sync("w", "up", []catalog.Update{{ID: "m", RetiresAt: &retires}}, now); err != nil {
		t.Fatal(err)
	}
	s.Monitor.Workspaces = map[string]*monitor.Workspace{"w": {Active: map[string]bool{}, Config: monitor.Config{Rules: []monitor.Rule{{Name: "sunset", Kind: monitor.Retirement, Threshold: 2, Destination: "ops", MaxAttempts: 1}}}}}
	for range 2 {
		if err := g.sweep(&s, now); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.Monitor.Workspaces["w"].Deliveries) != 1 {
		t.Fatal("missing or duplicate retirement alert")
	}
}

func jobsDatabase(t *testing.T) *store.DB[state] {
	t.Helper()
	url := os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	id := newID()
	db, err := store.Open[state](ctx, url, id, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, "DELETE FROM delino_gateway_state WHERE installation=$1", id); err != nil {
			t.Error(err)
		}
	})
	return db
}

func TestScheduledDeliveryFailure(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	t.Setenv("SECRET_STORES", "[]")
	db := jobsDatabase(t)
	ctx := t.Context()
	g := gateway{db: db}
	var issued keys.Issued
	if err := db.Update(ctx, func(s *state) error {
		now := time.Now().UTC().Add(-time.Hour)
		owner, err := s.Identity.Bootstrap("owner@example.com", "safe-test-password", now)
		if err != nil {
			return err
		}
		v, err := s.Keys.Execute(owner.Actor, owner.Workspace, "key.issue", json.RawMessage("{}"), now)
		if err != nil {
			return err
		}
		issued = v.(keys.Issued)
		b, _ := json.Marshal(map[string]any{"KeyID": issued.KeyID, "Destination": "absent", "At": now.Add(time.Minute)})
		_, err = s.Keys.Execute(owner.Actor, owner.Workspace, "key.schedule", b, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := g.rotate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.View(ctx, func(s *state) error {
		if len(s.Audit) != 1 || s.Keys.Keys[issued.KeyID].Rotation.Status != keys.Failed {
			t.Error("replacement failure not recorded once")
		}
		_, err := s.Keys.Authenticate(issued.Token, "", time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	g.workers(stop)
}

func TestProbeDoesNotBlockConfiguration(t *testing.T) {
	t.Parallel()
	db := jobsDatabase(t)
	g := gateway{db: db}
	ctx := t.Context()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A second replica replaces the configuration while this call is in flight.
		edit, cancel := context.WithTimeout(r.Context(), time.Second*3)
		defer cancel()
		if err := db.Update(edit, func(s *state) error {
			s.Spaces["w"].Epoch++
			return nil
		}); err != nil {
			t.Error(err)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}))
	defer server.Close()
	if err := db.Update(ctx, func(s *state) error {
		sp := s.space("w")
		sp.Config.Providers = map[string]provider{"up": {Name: "up", BaseURL: server.URL, Operations: []string{"/v1/models"}}}
		sp.Config.Aliases = map[string]alias{"alias": {Name: "alias", Routes: []route{{Model: "m", Provider: "up"}}}}
		sp.Config.Health.ProbeInterval = time.Hour
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := g.probe(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.View(ctx, func(s *state) error {
		if s.Spaces["w"].Epoch != 1 {
			t.Error("configuration did not change during probe")
		}
		if s.Routing.Health(routing.Candidate{Namespace: "w", Provider: "up", Model: "m"}).Attempts != 0 {
			t.Error("stale result applied")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
