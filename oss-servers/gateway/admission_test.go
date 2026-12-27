// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/store"
	"github.com/jackc/pgx/v5"
)

// admissionFixture is an installation whose only alias is a Mock provider, so
// that an admitted request completes without a provider server.
func admissionFixture(t *testing.T) (*gateway, identity.Session, string, string) {
	t.Helper()
	installation := newID()
	g, person, token := operationTestInstallation(t, installation)
	g.idempotencyTTL = 24 * time.Hour
	if err := g.db.Update(t.Context(), func(s *state) error {
		for _, input := range []struct{ action, raw string }{
			{"provider.set", `{"Name":"mock","Mock":true}`},
			{"alias.set", `{"Name":"coding","Routes":[{"Provider":"mock","Model":"model-mock","Context":2048}]}`},
		} {
			if _, err := g.configure(s, person.Actor, person.Workspace, input.action, []byte(input.raw), time.Now()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return g, person, token, installation
}

// completion sends one chat completion. The deadline turns a request that waits
// for the installation row into a failed response instead of a stuck test.
func completion(ctx context.Context, g *gateway, token string) *httptest.ResponseRecorder {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"coding","messages":[{"role":"user","content":"hi"}]}`))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

func assertNoAdmission(t *testing.T, g *gateway) {
	t.Helper()
	if err := g.db.View(t.Context(), func(s *state) error {
		if len(s.Requests) != 0 || len(s.Ledger.Active) != 0 || len(s.Privacy.Claims) != 0 {
			t.Error("a rejected request changed the state", len(s.Requests), len(s.Ledger.Active), len(s.Privacy.Claims))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The installation row stays locked for the whole test, so a request can only
// answer if it never enters the write transaction.
func TestRejectedCredentialsSkipStateLock(t *testing.T) {
	t.Parallel()
	g, person, token, installation := admissionFixture(t)
	ctx := t.Context()
	var revoked string
	if err := g.db.Update(ctx, func(s *state) error {
		now := time.Now()
		v, err := s.Keys.Execute(person.Actor, person.Workspace, "key.issue", []byte("{}"), now)
		if err != nil {
			return err
		}
		issued := v.(keys.Issued)
		revoked = issued.Token
		_, err = s.Keys.Execute(person.Actor, person.Workspace, "key.revoke", []byte(`{"KeyID":"`+issued.KeyID+`"}`), now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, "SELECT 1 FROM delino_gateway_state WHERE installation=$1 FOR UPDATE", installation); err != nil {
		t.Fatal(err)
	}
	for name, credential := range map[string]string{
		"missing":   "",
		"malformed": "not-a-key",
		"unknown":   "dgv_" + strings.Repeat("A", 43),
		"revoked":   revoked,
	} {
		w := completion(ctx, g, credential)
		if w.Code != http.StatusUnauthorized || w.Header().Get("X-Delino-Gateway-Code") != "authentication" {
			t.Errorf("%s credential: %d %s", name, w.Code, w.Header().Get("X-Delino-Gateway-Code"))
		}
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	assertNoAdmission(t, g)
	if w := completion(ctx, g, token); w.Code != http.StatusOK {
		t.Fatalf("active credential: %d %s", w.Code, w.Body)
	}
}

// failingBody fails the test when the server reads from it. A credential that
// the gateway refuses must not cost any buffering of the request body.
type failingBody struct{ t *testing.T }

func (b failingBody) Read([]byte) (int, error) {
	b.t.Error("the server read the body of a request without a valid credential")
	return 0, io.EOF
}

// An anonymous client must not be able to make the server buffer or parse a
// request body, so each refusal comes before the body read.
func TestRejectedCredentialsSkipBodyRead(t *testing.T) {
	t.Parallel()
	g, person, token, _ := admissionFixture(t)
	var revoked string
	if err := g.db.Update(t.Context(), func(s *state) error {
		now := time.Now().UTC()
		v, err := s.Keys.Execute(person.Actor, person.Workspace, "key.issue", []byte("{}"), now)
		if err != nil {
			return err
		}
		issued := v.(keys.Issued)
		revoked = issued.Token
		_, err = s.Keys.Execute(person.Actor, person.Workspace, "key.revoke", []byte(`{"KeyID":"`+issued.KeyID+`"}`), now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for name, credential := range map[string]string{
		"missing":   "",
		"malformed": "not-a-key",
		"unknown":   "dgv_" + strings.Repeat("A", 43),
		"revoked":   revoked,
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", failingBody{t})
		r.ContentLength = 60 << 20
		if credential != "" {
			r.Header.Set("Authorization", "Bearer "+credential)
		}
		w := httptest.NewRecorder()
		g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized || w.Header().Get("X-Delino-Gateway-Code") != "authentication" {
			t.Errorf("%s credential: %d %s", name, w.Code, w.Header().Get("X-Delino-Gateway-Code"))
		}
	}
	// A body that is not JSON gets the same answer without a credential, and
	// its own error with a valid one.
	for credential, want := range map[string]int{"": http.StatusUnauthorized, token: http.StatusBadRequest} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader("{not json"))
		r.Header.Set("Content-Type", "application/json")
		if credential != "" {
			r.Header.Set("Authorization", "Bearer "+credential)
		}
		w := httptest.NewRecorder()
		g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("malformed body with credential %v: %d, want %d", credential != "", w.Code, want)
		}
	}
	assertNoAdmission(t, g)
}

// One replica revokes the key while it holds the installation row. Another
// replica passes the early check against the committed state and then waits for
// the row, so the revocation commits before its admission.
func TestRevocationBeforeAdmissionRejects(t *testing.T) {
	t.Parallel()
	for name, revoke := range map[string]bool{"revoked": true, "active": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, person, token, installation := admissionFixture(t)
			ctx := t.Context()
			// The application name identifies the connections of the replica
			// that serves the request.
			address, err := url.Parse(os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL"))
			if err != nil {
				t.Fatal(err)
			}
			query := address.Query()
			query.Set("application_name", installation)
			address.RawQuery = query.Encode()
			db, err := store.Open[state](ctx, address.String(), installation, make([]byte, 32))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(db.Close)
			replica := &gateway{db: db, key: make([]byte, 32), idempotencyTTL: g.idempotencyTTL}
			monitor, err := pgx.Connect(ctx, os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL"))
			if err != nil {
				t.Fatal(err)
			}
			defer monitor.Close(context.Background())
			response := make(chan *httptest.ResponseRecorder, 1)
			if err := g.db.Update(ctx, func(s *state) error {
				if revoke {
					for id := range s.Keys.Keys {
						if _, err := s.Keys.Execute(person.Actor, person.Workspace, "key.revoke", []byte(`{"KeyID":"`+id+`"}`), time.Now()); err != nil {
							return err
						}
					}
				}
				go func() { response <- completion(ctx, replica, token) }()
				for end, waiting := time.Now().Add(8*time.Second), 0; waiting == 0; time.Sleep(20 * time.Millisecond) {
					select {
					case w := <-response:
						t.Errorf("answered before admission: %d %s", w.Code, w.Header().Get("X-Delino-Gateway-Code"))
						response <- w
						return nil
					default:
					}
					if time.Now().After(end) {
						t.Error("admission did not wait for the installation row")
						return nil
					}
					if err := monitor.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE application_name=$1 AND wait_event_type='Lock'", installation).Scan(&waiting); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			w := await(t, response, "response")
			if !revoke {
				if w.Code != http.StatusOK {
					t.Fatalf("active credential: %d %s", w.Code, w.Body)
				}
				return
			}
			if w.Code != http.StatusUnauthorized || w.Header().Get("X-Delino-Gateway-Code") != "authentication" {
				t.Fatalf("revoked credential: %d %s", w.Code, w.Header().Get("X-Delino-Gateway-Code"))
			}
			assertNoAdmission(t, g)
		})
	}
}

// Content rules cannot inspect encoded audio, so admission refuses a request
// for audio output.
func TestContentRulesRefuseAudioOutput(t *testing.T) {
	t.Parallel()
	g, person, token, _ := admissionFixture(t)
	if err := g.db.Update(t.Context(), func(s *state) error {
		_, err := g.configure(s, person.Actor, person.Workspace, "policy.set", []byte(`{"Guard":{"Rules":[{"ID":"private","Pattern":"sensitive-input","Action":"mask"}]}}`), time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"coding","messages":[{"role":"user","content":"hi"}],"modalities":["text","audio"],"audio":{"voice":"alloy","format":"wav"}}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || w.Header().Get("X-Delino-Gateway-Code") != "permission_denied" {
		t.Fatalf("audio output: %d %s", w.Code, w.Body)
	}
	if w := completion(t.Context(), g, token); w.Code != http.StatusOK {
		t.Fatalf("text output: %d %s", w.Code, w.Body)
	}
}
