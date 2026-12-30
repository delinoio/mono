// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	"github.com/delinoio/mono/oss-servers/gateway/store"
	"github.com/jackc/pgx/v5"
)

// modelsDevFixture serves a local catalog. No test may contact models.dev.
type modelsDevFixture struct {
	*httptest.Server
	mu       sync.Mutex
	price    string
	status   int
	requests []http.Header
}

func newModelsDev(t *testing.T) *modelsDevFixture {
	f := &modelsDevFixture{price: "4"}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Header.Clone())
		tag := `"` + f.price + `"`
		switch {
		case f.status != 0:
			w.WriteHeader(f.status)
		case r.Header.Get("If-None-Match") == tag:
			w.WriteHeader(http.StatusNotModified)
		default:
			w.Header().Set("ETag", tag)
			w.Header().Set("Content-Type", "application/json")
			providers := map[string]any{}
			for id := range catalog.EmbeddedReference().Providers {
				providers[id] = map[string]any{"id": id, "models": map[string]any{"m": map[string]any{
					"id": "m", "tool_call": true, "modalities": map[string]any{"output": []string{"text"}}, "limit": map[string]any{"context": 9000},
					"cost": map[string]any{"input": json.Number(f.price), "output": 20},
				}}}
			}
			_ = json.NewEncoder(w).Encode(providers)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *modelsDevFixture) set(price string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.price, f.status = price, status
}

func (f *modelsDevFixture) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (g *gateway) useFixture(f *modelsDevFixture) {
	g.modelsDev, g.client = f.URL, f.Client()
	g.reference.current = catalog.EmbeddedReference()
}

func (g *gateway) must(t *testing.T, change func(*state)) {
	t.Helper()
	if err := g.db.Update(t.Context(), func(s *state) error { change(s); return nil }); err != nil {
		t.Fatal(err)
	}
}

// expire makes the next download due without waiting for a day.
func (g *gateway) expire(t *testing.T) {
	g.must(t, func(s *state) { s.Catalog.Download.NextAttempt = time.Time{} })
}

func TestReferenceSync(t *testing.T) {
	t.Parallel()
	g, person, _ := operationTestDB(t)
	f := newModelsDev(t)
	g.useFixture(f)
	ctx, ws := t.Context(), person.Workspace
	call := func(action, input string) (any, error) {
		t.Helper()
		var out any
		err := g.db.Update(ctx, func(s *state) (err error) {
			out, err = g.dispatchManagement(s, person.Actor, ws, action, json.RawMessage(input), preparation{}, time.Now().UTC())
			return err
		})
		return out, err
	}
	for action, input := range map[string]string{
		"provider.set": `{"Name":"my-openai-name","BaseURL":"https://api.anthropic.com/v1","Operations":["/v1/messages"]}`,
	} {
		if _, err := call(action, input); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := call("alias.set", `{"Name":"a","Routes":[{"Provider":"my-openai-name","Model":"m"},{"Provider":"my-openai-name","Model":"claude-haiku-5-5"}]}`); err != nil {
		t.Fatal(err)
	}
	model := func(id string) (catalog.Model, bool) {
		t.Helper()
		var m catalog.Model
		var ok bool
		g.must(t, func(s *state) { m, ok = s.Catalog.Lookup(ws, "my-openai-name", id) })
		return m, ok
	}
	// The embedded snapshot prices a route in the transaction that adds it. The
	// base URL selects the vendor, not the name of the provider.
	if m, ok := model("claude-haiku-5-5"); !ok || len(m.Tiers) != 1 || m.Fields["InputUSD"].Source != catalog.ModelsDev {
		t.Fatalf("%+v", m)
	}
	if err := g.syncReference(ctx); err != nil {
		t.Fatal(err)
	}
	m, _ := model("m")
	if m.InputUSD != "0.000004" || m.Context != 9000 || f.count() != 1 {
		t.Fatalf("%+v after %d requests", m, f.count())
	}
	if err := g.syncReference(ctx); err != nil || f.count() != 1 {
		t.Fatal("a second request on the same day", err)
	}
	// A failure keeps the last good data and waits before the retry.
	f.set("5", http.StatusBadGateway)
	g.expire(t)
	if err := g.syncReference(ctx); err != nil {
		t.Fatal(err)
	}
	if err := g.syncReference(ctx); err != nil || f.count() != 2 {
		t.Fatal("no backoff after a failure", f.count(), err)
	}
	if again, _ := model("m"); again.InputUSD != m.InputUSD {
		t.Fatalf("%+v", again)
	}
	g.must(t, func(s *state) {
		if d := s.Catalog.Download; d.Failures != 1 || d.LastSuccess.IsZero() || !d.NextAttempt.After(time.Now()) {
			t.Errorf("%+v", d)
		}
	})
	// An unchanged catalog moves only the check time.
	f.set("4", 0)
	g.expire(t)
	if err := g.syncReference(ctx); err != nil {
		t.Fatal(err)
	}
	if last := f.requests[f.count()-1]; last.Get("If-None-Match") != `"4"` {
		t.Fatal("no conditional request", last)
	}
	// Another replica reads the shared copy without a download.
	other := &gateway{db: g.db, key: g.key, modelsDev: g.modelsDev, client: g.client}
	other.reference.current = catalog.EmbeddedReference()
	requests := f.count()
	if err := other.syncReference(ctx); err != nil || f.count() != requests || other.reference.get().Providers["openai"].Models["m"].InputUSD != "0.000004" {
		t.Fatal("the replica has no shared data", err)
	}
	// A large change waits for a decision through management.
	f.set("4000", 0)
	g.expire(t)
	if err := g.syncReference(ctx); err != nil {
		t.Fatal(err)
	}
	if m, _ = model("m"); m.InputUSD != "0.000004" {
		t.Fatalf("%+v", m)
	}
	rows, err := call("model.review", "{}")
	if err != nil || len(rows.([]catalog.PriceReview)) != 1 {
		t.Fatal(rows, err)
	}
	review := rows.([]catalog.PriceReview)[0]
	if _, err := call("model.resolve", fmt.Sprintf(`{"Provider":%q,"ID":%q,"Proposal":"0000","Decision":"accept"}`, review.Provider, review.Model)); !errors.Is(err, catalog.ErrReviewChanged) {
		t.Fatal(err)
	}
	if _, err := call("model.resolve", fmt.Sprintf(`{"Provider":%q,"ID":%q,"Proposal":%q,"Decision":"accept"}`, review.Provider, review.Model, review.Proposal)); err != nil {
		t.Fatal(err)
	}
	if m, _ = model("m"); m.InputUSD != "0.004" {
		t.Fatalf("%+v", m)
	}
	// The state row holds only the routed models, and the catalog has its own row.
	g.must(t, func(s *state) {
		if n := len(s.Catalog.Workspaces[ws]["my-openai-name"].Models); n != 2 {
			t.Errorf("the state holds %d models", n)
		}
	})
}

// Replicas that start together send one request.
func TestReferenceSyncClaim(t *testing.T) {
	t.Parallel()
	g, _, _ := operationTestDB(t)
	f := newModelsDev(t)
	var wg sync.WaitGroup
	for range 4 {
		replica := &gateway{db: g.db, key: g.key}
		replica.useFixture(f)
		wg.Go(func() {
			for range 3 {
				if err := replica.syncReference(context.Background()); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if f.count() != 1 {
		t.Fatalf("%d requests", f.count())
	}
}

func TestReferenceSyncRejectsBadData(t *testing.T) {
	t.Parallel()
	g, _, _ := operationTestDB(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"openai":{"id":"openai","models":{"m":{"id":"m","cost":{"input":"free"}}}}}`)
	}))
	defer server.Close()
	g.modelsDev, g.client, g.reference.current = server.URL, server.Client(), catalog.EmbeddedReference()
	if err := g.syncReference(t.Context()); err != nil {
		t.Fatal(err)
	}
	if g.reference.get() != catalog.EmbeddedReference() {
		t.Fatal("bad data replaced the last good data")
	}
	if _, found, err := g.db.LoadDocument(t.Context(), referenceDocument, ""); found || err != nil {
		t.Fatal("stored bad data", err)
	}
}

func TestModelsDevSource(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]string{"": catalog.ModelsDevURL, "off": "", "https://mirror.example.org/api.json": "https://mirror.example.org/api.json"} {
		if got, err := modelsDevSource(value); got != want || err != nil {
			t.Error(value, got, err)
		}
	}
	for _, value := range []string{"http://mirror.example.org", "https://user@mirror.example.org", "mirror.example.org", "OFF", " "} {
		if _, err := modelsDevSource(value); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestDisabledReferenceSync(t *testing.T) {
	t.Parallel()
	g, _, _ := operationTestDB(t)
	f := newModelsDev(t)
	g.useFixture(f)
	g.modelsDev = ""
	if err := g.syncReference(t.Context()); err != nil || f.count() != 0 {
		t.Fatal("a disabled download sent a request", err)
	}
	g.must(t, func(s *state) {
		if !s.Catalog.Download.LastAttempt.IsZero() {
			t.Error("a disabled download claimed an attempt")
		}
	})
}

func TestScheduledModelSync(t *testing.T) {
	t.Parallel()
	g, person, _ := operationTestDB(t)
	var requests atomic.Int64
	var mode atomic.Value
	mode.Store(`{"data":[{"id":"m","context_length":100}]}`)
	keys := make(chan string, 16)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		keys <- r.Header.Get("Authorization")
		// A request must not hold the state lock.
		if err := g.db.Update(r.Context(), func(*state) error { return nil }); err != nil {
			t.Error(err)
		}
		if body := mode.Load().(string); body != "" {
			io.WriteString(w, body)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer up.Close()
	ctx, ws := t.Context(), person.Workspace
	configure := func(action, input string) {
		t.Helper()
		g.must(t, func(s *state) {
			if _, err := g.configure(s, person.Actor, ws, action, json.RawMessage(input), time.Now()); err != nil {
				t.Fatal(action, err)
			}
		})
	}
	run := func(want bool) {
		t.Helper()
		before := requests.Load()
		if _, err := g.syncProviderModels(ctx); err != nil {
			t.Fatal(err)
		}
		if got := requests.Load() > before; got != want {
			t.Fatalf("sent a request: %t", got)
		}
	}
	configure("provider.set", `{"Name":"chat-only","BaseURL":"`+up.URL+`","RequiresKey":true,"Operations":["/v1/chat/completions"]}`)
	configure("credential.set", `{"Name":"other","Provider":"chat-only","Secret":"other"}`)
	configure("provider.set", `{"Name":"p","BaseURL":"`+up.URL+`","RequiresKey":true,"Operations":["/v1/models"]}`)
	run(false)
	configure("credential.set", `{"Name":"people","Provider":"p","Secret":"people","Users":["u"]}`)
	configure("credential.set", `{"Name":"clients","Provider":"p","Secret":"clients","Keys":["k"]}`)
	run(false)
	configure("credential.set", `{"Name":"shared","Provider":"p","Secret":"shared"}`)
	run(true)
	if key := <-keys; key != "Bearer shared" {
		t.Fatal("used a restricted key", key)
	}
	lookup := func() (catalog.Model, catalog.SyncStatus) {
		var m catalog.Model
		var status catalog.SyncStatus
		g.must(t, func(s *state) {
			m, _ = s.Catalog.Lookup(ws, "p", "m")
			status = s.Catalog.Workspaces[ws]["p"].Status
		})
		return m, status
	}
	if m, _ := lookup(); m.Context != 100 || m.Fields["ID"].Source != catalog.Provider {
		t.Fatalf("%+v", m)
	}
	// The list is evidence only for the key that read it.
	listed := func(want bool) {
		t.Helper()
		g.must(t, func(s *state) {
			for name, c := range s.space(ws).Credentials {
				if got := !c.Usage.ModelListAt.IsZero(); got != (want && name == "shared") {
					t.Errorf("%s: %v", name, c.Usage.ModelListAt)
				}
			}
		})
	}
	listed(true)
	run(false)
	// A new secret refreshes at once. A bad answer does not stop the routes.
	for _, body := range []string{"", `{"data":[]}`, `{"data":[{"id":"m"},{"id":"m"}]}`, "not JSON"} {
		mode.Store(body)
		configure("credential.set", `{"Name":"shared","Provider":"p","Secret":"rotated"}`)
		run(true)
		if key := <-keys; key != "Bearer rotated" {
			t.Fatal(key)
		}
		if m, status := lookup(); m.Stale || m.Context != 100 || status.Failed {
			t.Fatalf("%q made the model stale: %+v %+v", body, m, status)
		}
		listed(false)
		run(false)
	}
	g.must(t, func(s *state) {
		schedule := s.Catalog.Schedules[ws]["p"]
		if schedule.Failures != 1 || schedule.LastSuccess != (time.Time{}) {
			t.Errorf("%+v", schedule)
		}
		last := s.Audit[len(s.Audit)-1]
		if last.Action != "model.sync" || last.Actor != "scheduler" || last.Outcome != "unavailable" || last.Target != ws {
			t.Errorf("%+v", last)
		}
		schedule.NextAttempt = time.Now().Add(-time.Second)
		s.Catalog.Schedules[ws]["p"] = schedule
	})
	mode.Store(`{"data":[{"id":"m","context_length":200}]}`)
	run(true)
	<-keys
	if m, _ := lookup(); m.Context != 200 {
		t.Fatalf("%+v", m)
	}
	listed(true)
	configure("credential.set", `{"Name":"shared","Provider":"p","Secret":"manual"}`)
	listed(false)
	if _, err := g.operation(ctx, person.Actor, ws, "model.sync", json.RawMessage(`{"Provider":"p","Key":"shared"}`)); err != nil || <-keys != "Bearer manual" {
		t.Fatal(err)
	}
	listed(true)
	// A key that becomes restricted no longer serves the schedule.
	configure("credential.set", `{"Name":"shared","Provider":"p","Secret":"shared","Users":["u"]}`)
	run(false)
	// An installation without a valid Hybrid policy sends nothing.
	configure("credential.set", `{"Name":"new","Provider":"p","Secret":"new"}`)
	g.cloud = &hybrid.Client{}
	run(false)
	g.cloud = nil
	configure("credential.revoke", `{"Name":"new"}`)
	configure("credential.revoke", `{"Name":"shared"}`)
	configure("credential.revoke", `{"Name":"people"}`)
	configure("credential.revoke", `{"Name":"clients"}`)
	configure("provider.delete", `{"Name":"p"}`)
	g.must(t, func(s *state) {
		s.pruneSchedules()
		if len(s.Catalog.Schedules[ws]) != 0 {
			t.Error("kept the schedule of a removed provider")
		}
	})
}

func TestProviderResetDiscardsInFlightScheduledSync(t *testing.T) {
	t.Parallel()
	g, person, _ := operationTestDB(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var requests atomic.Int64
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(started)
			select {
			case <-release:
				io.WriteString(w, `{"data":[{"id":"old"}]}`)
			case <-r.Context().Done():
			}
			return
		}
		io.WriteString(w, `{"data":[{"id":"current"}]}`)
	}))
	t.Cleanup(up.Close)
	ctx, ws := t.Context(), person.Workspace
	call := func(action, input string) {
		t.Helper()
		g.must(t, func(s *state) {
			if _, err := g.configure(s, person.Actor, ws, action, json.RawMessage(input), time.Now()); err != nil {
				t.Fatal(action, err)
			}
		})
	}
	input := `{"Name":"p","BaseURL":"` + up.URL + `","Operations":["/v1/models"]}`
	call("provider.set", input)
	result := make(chan error, 1)
	go func() {
		_, err := g.syncProviderModels(ctx)
		result <- err
	}()
	select {
	case <-started:
	case err := <-result:
		t.Fatalf("scheduled sync ended before requesting the index: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("scheduled sync did not request the index")
	}
	call("provider.delete", `{"Name":"p"}`)
	call("provider.set", input)
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	g.must(t, func(s *state) {
		if _, ok := s.Catalog.Lookup(ws, "p", "old"); ok {
			t.Error("committed an index from before the provider reset")
		}
		if _, ok := s.Catalog.Schedules[ws]["p"]; ok {
			t.Error("restored the previous sync schedule")
		}
	})
	if _, err := g.syncProviderModels(ctx); err != nil {
		t.Fatal(err)
	}
	g.must(t, func(s *state) {
		if _, ok := s.Catalog.Lookup(ws, "p", "current"); !ok {
			t.Error("missing the new registration's index")
		}
	})
}

// A change during the secret lookup stops the request that the lookup prepared.
func TestScheduledModelSyncRecheck(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	const installation = "installation"
	cloud, err := hybrid.New(hybrid.Config{Endpoint: "https://cloud.example.org", InstallationID: installation, Token: "token", SigningKey: make([]byte, 32), Validity: time.Hour, MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		change func(*state, *space)
		sent   bool
	}{
		"unchanged":          {func(*state, *space) {}, true},
		"unrelated change":   {func(_ *state, sp *space) { sp.Epoch++ }, true},
		"expired lease":      {func(s *state, _ *space) { s.Hybrid.Expires = time.Now().Add(-time.Second) }, false},
		"other installation": {func(s *state, _ *space) { s.Hybrid.InstallationID = "other" }, false},
		"restricted key":     {func(_ *state, sp *space) { c := sp.Credentials["k"]; c.Users = []string{"u"}; sp.Credentials["k"] = c }, false},
		"replaced key":       {func(_ *state, sp *space) { c := sp.Credentials["k"]; c.Revision = newID(); sp.Credentials["k"] = c }, false},
		"revoked key":        {func(_ *state, sp *space) { delete(sp.Credentials, "k") }, false},
		"other endpoint": {func(_ *state, sp *space) {
			p := sp.Config.Providers["p"]
			p.BaseURL = "https://other.example.org"
			sp.Config.Providers["p"] = p
		}, false},
		"operation withdrawn": {func(_ *state, sp *space) {
			p := sp.Config.Providers["p"]
			p.Operations = nil
			sp.Config.Providers["p"] = p
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			g, person, _ := operationTestDB(t)
			g.cloud = cloud
			ws := person.Workspace
			var lookups, requests atomic.Int64
			secretStore := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				lookups.Add(1)
				if err := g.db.Update(r.Context(), func(s *state) error { test.change(s, s.space(ws)); return nil }); err != nil {
					t.Error(err)
				}
				io.WriteString(w, `{"data":{"data":{"key":"value"}}}`)
			}))
			defer secretStore.Close()
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				io.WriteString(w, `{"data":[{"id":"m"}]}`)
			}))
			defer up.Close()
			t.Setenv("STORE_TEST_TOKEN", "store")
			t.Setenv("SECRET_STORES", fmt.Sprintf(`[{"Workspace":%q,"Ref":"read","Purpose":"provider","Origin":%q,"Backend":"vault","Secret":"source","TokenEnv":"STORE_TEST_TOKEN","Endpoint":%q,"Mount":"kv","Field":"key"}]`, ws, up.URL, secretStore.URL))
			// The secret client has no transport of its own.
			old := http.DefaultTransport
			http.DefaultTransport = secretStore.Client().Transport
			defer func() { http.DefaultTransport = old }()
			g.client = up.Client()
			g.must(t, func(s *state) {
				now := time.Now().UTC()
				s.Hybrid = hybrid.State{InstallationID: installation, Version: 1, LastSync: now, Expires: now.Add(time.Hour)}
				for _, step := range [][2]string{
					{"provider.set", fmt.Sprintf(`{"Name":"p","BaseURL":%q,"RequiresKey":true,"Operations":["/v1/models"]}`, up.URL)},
					{"credential.set", `{"Name":"k","Provider":"p","Ref":"read"}`},
				} {
					if _, err := g.configure(s, person.Actor, ws, step[0], json.RawMessage(step[1]), now); err != nil {
						t.Fatal(step[0], err)
					}
				}
			})
			if _, err := g.syncProviderModels(t.Context()); err != nil {
				t.Fatal(err)
			}
			if lookups.Load() != 1 || (requests.Load() == 1) != test.sent {
				t.Fatalf("%d secret lookups, %d provider requests", lookups.Load(), requests.Load())
			}
			g.must(t, func(s *state) {
				if _, ok := s.Catalog.Lookup(ws, "p", "m"); ok != test.sent {
					t.Errorf("stored the index: %t", ok)
				}
			})
		})
	}
}

func TestScheduledModelSyncReplicas(t *testing.T) {
	t.Parallel()
	g, person, _ := operationTestDB(t)
	var requests atomic.Int64
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		io.WriteString(w, `{"data":[{"id":"m"}]}`)
	}))
	defer up.Close()
	g.must(t, func(s *state) {
		for i := range 3 {
			if _, err := g.configure(s, person.Actor, person.Workspace, "provider.set", fmt.Appendf(nil, `{"Name":"p%d","BaseURL":"%s","Operations":["/v1/models"]}`, i, up.URL), time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for more := true; more; {
				var err error
				if more, err = g.syncProviderModels(context.Background()); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	if requests.Load() != 3 {
		t.Fatalf("%d requests for three providers", requests.Load())
	}
}

func TestSubscriptionZeroPriceRoute(t *testing.T) {
	t.Parallel()
	s, a, q, now := plannerFixture()
	g := &gateway{}
	at := time.Unix(1, 0)
	g.reference.current = &catalog.Reference{Providers: map[string]catalog.Section{
		"kimi-code-plan-global": {RefreshedAt: at, Models: map[string]catalog.Update{"m": {ID: "m", InputUSD: "0", OutputUSD: "0", Context: 9000}}},
		"openai":                {RefreshedAt: at, Models: map[string]catalog.Update{"m": {ID: "m", InputUSD: "0", OutputUSD: "0", Context: 9000}}},
	}}
	sp := s.space("w")
	sp.Config.Providers = map[string]provider{"plan": {Name: "plan", BaseURL: "https://api.kimi.ai/coding"}, "metered": {Name: "metered", BaseURL: "https://api.openai.com"}}
	for _, name := range []string{"plan", "metered"} {
		sp.Config.Aliases = map[string]alias{"coding": {Name: "coding", Routes: []route{{Provider: name, Model: "m"}}}}
		g.adoptModels(s, "w")
		d, err := plan(s, a, q, nil, "", "id", "", nil, now)
		if err != nil {
			t.Fatal(name, err)
		}
		if c := d.Admission.Candidates[0]; c.UnknownPrice != (name == "metered") || c.Cost != 0 || d.Prices[0].Free {
			t.Errorf("%s: %+v %+v", name, c, d.Prices[0])
		}
	}
}

func TestMaintenanceRefreshesEditedModels(t *testing.T) {
	t.Parallel()
	s, _, _, now := plannerFixture()
	g := &gateway{}
	sp := s.space("w")
	sp.Config.Aliases = nil
	sp.Config.Providers = map[string]provider{"p": {Name: "p", BaseURL: "https://api.openai.com"}}
	for i, price := range []string{"1", "100"} {
		g.reference.current = &catalog.Reference{Providers: map[string]catalog.Section{
			"openai": {RefreshedAt: now.Add(time.Duration(i) * time.Hour), Models: map[string]catalog.Update{"edited": {ID: "edited", InputUSD: price}, "idle": {ID: "idle", InputUSD: price}}},
		}}
		g.attachCatalog(s)
		if i == 0 {
			if _, err := s.Catalog.Execute("w", "model.set", []byte(`{"Provider":"p","ID":"edited","Context":10}`), now); err != nil {
				t.Fatal(err)
			}
		}
		g.adoptModels(s, "w")
	}
	models := s.Catalog.Workspaces["w"]["p"].Models
	if m := models["edited"]; len(models) != 1 || m.Review == nil || m.InputUSD != "1" || m.Review.Proposed.InputUSD != "100" {
		t.Fatalf("%+v", models)
	}
}

func TestManagedInstallationHasReference(t *testing.T) {
	t.Parallel()
	url := os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	name := "managed-" + newID()
	g, err := openInstallation(t.Context(), url, name, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer g.db.Close()
	m := Managed{g}
	if err := m.UseModelsDev("off"); err != nil || g.modelsDev != "" || m.UseModelsDev("http://example.org") == nil {
		t.Fatal("unexpected source", g.modelsDev, err)
	}
	if len(g.reference.get().Providers) == 0 {
		t.Fatal("no embedded reference")
	}
	doc := store.Document{Version: "1", Payload: []byte("data")}
	if err := g.db.SaveDocument(t.Context(), "test", doc); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	if _, err := conn.Exec(t.Context(), "DELETE FROM delino_gateway_state WHERE installation=$1", name); err != nil {
		t.Error(err)
	}
	if _, err := conn.Exec(t.Context(), "DELETE FROM delino_gateway_documents WHERE installation=$1", name); err != nil {
		t.Error(err)
	}
	for _, action := range []string{"model.review", "model.resolve"} {
		if !(externalCaller{member: testMember("subject")}).permits(action, "w", []byte("{}")) {
			t.Error("a hosted workspace cannot use", action)
		}
	}
}
