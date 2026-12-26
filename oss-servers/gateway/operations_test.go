// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/secrets"
	"github.com/delinoio/mono/oss-servers/gateway/store"
	"github.com/jackc/pgx/v5"
)

func operationTestDB(t *testing.T) (*gateway, identity.Session, string) {
	t.Helper()
	return operationTestInstallation(t, newID())
}

// operationTestInstallation is operationTestDB with the installation name that
// the test selects, for tests that query the rows of the installation.
func operationTestInstallation(t *testing.T, name string) (*gateway, identity.Session, string) {
	t.Helper()
	url := os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	secret := make([]byte, 32)
	ctx := t.Context()
	db, err := store.Open[state](ctx, url, name, secret)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		conn, err := pgx.Connect(ctx, url)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close(ctx)
		for _, table := range []string{"delino_gateway_state", "delino_gateway_documents"} {
			if _, err := conn.Exec(ctx, "DELETE FROM "+table+" WHERE installation=$1", name); err != nil {
				t.Error(err)
			}
		}
	})
	var person identity.Session
	var token string
	err = db.Update(ctx, func(s *state) error {
		now := time.Now()
		person, err = s.Identity.Bootstrap("owner@example.test", "local fixture password", now)
		if err != nil {
			return err
		}
		value, err := s.Keys.Execute(person.Actor, person.Workspace, "key.issue", json.RawMessage("{}"), now)
		if err != nil {
			return err
		}
		token = value.(keys.Issued).Token
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return &gateway{db: db, key: secret}, person, token
}

func TestPlaygroundAuthorization(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		`{"Token":"bad","Text":"ask","Models":["one"]}`,
		`{"Confirm":true,"Token":"bad","Text":"ask","Models":["one","one"]}`,
		`{"Confirm":true,"Token":"bad","Text":"ask","Models":[]}`,
	} {
		if _, err := (&gateway{}).operation(t.Context(), "actor", "workspace", "playground", []byte(input)); !errors.Is(err, errInvalid) {
			t.Fatalf("validation: %v", err)
		}
	}
}

func TestPlaygroundCalls(t *testing.T) {
	t.Parallel()
	g, person, token := operationTestDB(t)
	ctx := withOperationPeer(t.Context(), "198.51.100.8:8443")
	input := playgroundInput{Token: token, Models: []string{"one", "two"}, Text: "ask", Confirm: true}
	count := 0
	infer := func(w http.ResponseWriter, r *http.Request) {
		count++
		if r.RemoteAddr != "198.51.100.8:8443" || native.Token(r) != token || r.URL.Path != chatEndpoint {
			t.Fatal("lost actor or peer")
		}
		data, err := io.ReadAll(r.Body)
		if err != nil || !strings.Contains(string(data), `"content":"ask"`) {
			t.Fatal("lost input")
		}
		if count == 2 {
			native.Error(w, r, 403, "permission", "second", false)
			return
		}
		if err := g.db.Update(r.Context(), func(s *state) error {
			s.Requests = map[string]*trace{"first": {Workspace: person.Workspace, Model: "actual", MicroUSD: 91, FirstMS: 12, DurationMS: 90, Tokens: 12}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("X-Request-ID", "first")
		io.WriteString(w, `{"choices":[{"message":{"content":"answer"}}]}`)
	}
	if _, err := g.playground(ctx, person.Actor, "other", input, infer); !errors.Is(err, errDenied) || count != 0 {
		t.Fatal("workspace escape")
	}
	result, err := g.playground(ctx, person.Actor, person.Workspace, input, infer)
	if err != nil || count != 2 || result[0].Model != "actual" || result[0].Text != "answer" || result[0].MicroUSD != 91 || result[1].Code != "permission" || result[1].Text != "" {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestOperationModelSync(t *testing.T) {
	t.Parallel()
	g, person, _ := operationTestDB(t)
	ctx := t.Context()
	ws := person.Workspace
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("wrong inventory request")
		}
		io.WriteString(w, `{"data":[{"id":"verified","context_length":128}]}`)
	}))
	defer server.Close()
	c, err := secrets.Seal(g.key, ws, "upstream", "", "fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.db.Update(ctx, func(s *state) error {
		sp := s.space(ws)
		sp.Config.Providers = map[string]provider{"peer": {Name: "peer", BaseURL: server.URL, RequiresKey: true}}
		sp.Credentials["upstream"] = credential{Provider: "peer", Name: "upstream", Value: c, Revision: "initial"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`{"Provider":"peer","Key":"upstream"}`)
	if _, err := g.operation(ctx, "foreign", ws, "model.sync", raw); !errors.Is(err, errDenied) {
		t.Fatal(err)
	}
	if _, err := g.operation(ctx, person.Actor, ws, "model.sync", raw); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if _, err := g.operation(ctx, person.Actor, ws, "model.sync", raw); !errors.Is(err, catalog.ErrUnavailable) {
		t.Fatal(err)
	}
	if err := g.db.View(ctx, func(s *state) error {
		m, ok := s.Catalog.Lookup(ws, "peer", "verified")
		if !ok || m.Context != 128 || !m.Stale || !s.space(ws).Credentials["upstream"].Status.Verified {
			return errors.New("stale inventory or secret refresh missing")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Plain HTTP base URLs that registration accepts must also reach the model index.
func TestLocalhostProviderSyncAndProbe(t *testing.T) {
	t.Parallel()
	g, person, _ := operationTestDB(t)
	ctx := t.Context()
	ws := person.Workspace
	var failing atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		io.WriteString(w, `{"data":[{"id":"llama3"}]}`)
	}))
	defer server.Close()
	p := provider{Name: "peer", BaseURL: strings.Replace(server.URL, "127.0.0.1", "localhost", 1), Operations: []string{"/v1/models"}}
	if validProvider(p) != nil {
		t.Fatal("registration rejected", p.BaseURL)
	}
	candidate := routing.Candidate{Namespace: ws, Provider: "peer", Model: "llama3", Account: "peer/"}
	if err := g.db.Update(ctx, func(s *state) error {
		sp := s.space(ws)
		sp.Config.Providers = map[string]provider{"peer": p}
		sp.Config.Aliases = map[string]alias{"a": {Name: "a", Routes: []route{{Model: "llama3", Provider: "peer"}}}}
		sp.Config.Health.ProbeInterval = time.Nanosecond
		for range 3 {
			s.Routing.Observe(candidate, routing.Failure, 0, time.Now(), sp.Config.Health)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// check reports the route's health and whether planning still denies it.
	check := func(unhealthy bool) {
		t.Helper()
		if err := g.db.View(ctx, func(s *state) error {
			if got := s.Routing.Health(candidate).Unhealthy; got != unhealthy {
				t.Fatalf("unhealthy = %v", got)
			}
			req := routing.Request{Workspace: ws, Key: "probe", IP: "127.0.0.1", Model: "a"}
			route := routing.Alias{Workspace: ws, Name: "a", Candidates: []routing.Candidate{candidate}}
			_, err := s.Routing.Plan(req, route, []routing.Policy{s.space(ws).Config.Policy.Access}, time.Now())
			if (err != nil) != unhealthy {
				t.Fatal("plan", err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check(true)
	for range 3 {
		if err := g.probe(ctx); err != nil {
			t.Fatal(err)
		}
		check(false)
	}
	raw := json.RawMessage(`{"Provider":"peer"}`)
	if _, err := g.operation(ctx, person.Actor, ws, "model.sync", raw); err != nil {
		t.Fatal(err)
	}
	if err := g.db.View(ctx, func(s *state) error {
		if m, ok := s.Catalog.Lookup(ws, "peer", "llama3"); !ok || m.Stale || s.Catalog.Workspaces[ws]["peer"].Status.Failed {
			return errors.New("model index was not synchronized")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	failing.Store(true)
	if _, err := g.operation(ctx, person.Actor, ws, "model.sync", raw); !errors.Is(err, catalog.ErrUnavailable) {
		t.Fatal(err)
	}
	for range 3 {
		if err := g.probe(ctx); err != nil {
			t.Fatal(err)
		}
	}
	check(true)
}

func TestRegistrationAndModelIndexAcceptSameHosts(t *testing.T) {
	t.Parallel()
	client := &http.Client{Transport: &http.Transport{Proxy: func(*http.Request) (*url.URL, error) {
		return nil, errors.New("no network in this test")
	}}}
	for _, baseURL := range []string{
		"https://example.com", "https://localhost:1", "http://localhost", "http://localhost:1", "http://127.0.0.1:1", "http://127.1.2.3", "http://[::1]:1",
		"http://example.com", "http://localhost.example.com", "http://LOCALHOST", "http://0.0.0.0", "http://10.0.0.1", "http://192.0.2.1", "http://[2001:db8::1]", "ftp://localhost",
	} {
		_, err := catalog.Fetch(t.Context(), client, baseURL, "")
		registered := validProvider(provider{Name: "peer", BaseURL: baseURL}) == nil
		if fetched := !errors.Is(err, catalog.ErrInvalid); fetched != registered {
			t.Errorf("%s: registration accepts %v, model index accepts %v", baseURL, registered, fetched)
		}
	}
}
