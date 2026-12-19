// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/delino-gateway/servers/delino-gateway/catalog"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/identity"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/keys"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/native"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/secrets"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/store"
	"github.com/jackc/pgx/v5"
)

func operationTestDB(t *testing.T) (*gateway, identity.Session, string) {
	t.Helper()
	url := os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	name := newID()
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
		if _, err := conn.Exec(ctx, "DELETE FROM delino_gateway_state WHERE installation=$1", name); err != nil {
			t.Error(err)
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
	c, err := secrets.Seal(g.key, ws, "upstream", "fixture", "")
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
