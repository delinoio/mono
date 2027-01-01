// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/guard"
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

func TestAdmissionRequestInspection(t *testing.T) {
	t.Parallel()
	for _, changePolicy := range []bool{false, true} {
		name := "reuse mask on fallback"
		if changePolicy {
			name = "enforce updated block rule"
		}
		t.Run(name, func(t *testing.T) {
			g, person, token, _ := admissionFixture(t)
			var dispatched atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || !strings.Contains(string(body), `"content":"[REDACTED]"`) {
					t.Error("provider did not receive masked content")
				}
				if dispatched.Add(1) == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, okBody)
			}))
			defer upstream.Close()

			const mask = `{"Guard":{"Rules":[{"ID":"greeting","Pattern":"^hi$","Action":"mask"}]}}`
			configure := func(ctx context.Context, action, input string) error {
				return g.db.Update(ctx, func(s *state) error {
					_, err := g.configure(s, person.Actor, person.Workspace, action, []byte(input), time.Now())
					return err
				})
			}
			for _, setup := range []struct{ action, input string }{
				{"provider.set", `{"Name":"loop","BaseURL":"` + upstream.URL + `"}`},
				{"alias.set", `{"Name":"coding","Routes":[{"Provider":"loop","Model":"first","Context":2048,"Free":true},{"Provider":"loop","Model":"second","Context":2048,"Free":true}]}`},
				{"policy.set", mask},
			} {
				if err := configure(t.Context(), setup.action, setup.input); err != nil {
					t.Fatal(err)
				}
			}

			inspected, resume, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(resume) })
			var inspections int
			g.afterRequestInspection = func() {
				inspections++
				if inspections == 1 {
					close(inspected)
					<-resume
				}
			}
			var response *httptest.ResponseRecorder
			go func() {
				defer close(finished)
				response = completion(t.Context(), g, token)
			}()
			defer func() {
				unblock()
				<-finished
			}()
			select {
			case <-inspected:
			case <-finished:
				t.Fatalf("request finished before inspection: %d %s", response.Code, response.Body)
			case <-time.After(5 * time.Second):
				t.Fatal("request did not reach inspection")
			}

			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err := configure(ctx, "cache.invalidate", `{}`); err != nil {
				t.Fatalf("unrelated state change while inspection was paused: %v", err)
			}
			if changePolicy {
				if err := configure(ctx, "policy.set", strings.Replace(mask, `"mask"`, `"block"`, 1)); err != nil {
					t.Fatal(err)
				}
			}
			unblock()
			<-finished
			if !changePolicy {
				if response.Code != http.StatusOK || dispatched.Load() != 2 || inspections != 1 {
					t.Fatalf("status %d, dispatches %d, inspections %d", response.Code, dispatched.Load(), inspections)
				}
				return
			}
			if response.Code != http.StatusForbidden || dispatched.Load() != 0 || inspections != 2 {
				t.Fatalf("status %d, dispatches %d, inspections %d", response.Code, dispatched.Load(), inspections)
			}
			if err := g.db.View(t.Context(), func(s *state) error {
				tr := s.Requests[response.Header().Get("X-Request-ID")]
				if tr == nil || tr.Status != "denied" || len(tr.Attempts) != 0 || !slices.Equal(tr.Events, []guard.Event{{Rule: "greeting", Outcome: "blocked"}}) {
					t.Errorf("unexpected denial trace: %+v", tr)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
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

// flakyFixture serves an alias from one Mock provider with the given steps. It
// returns the sender of chat completions, the count of provider calls and the
// function that ends the cooldown of an unhealthy model.
func flakyFixture(t *testing.T, steps string) (send func() *httptest.ResponseRecorder, calls func() int, rewind func()) {
	t.Helper()
	g, person, token, _ := admissionFixture(t)
	if err := g.db.Update(t.Context(), func(s *state) error {
		for _, input := range []struct{ action, raw string }{
			{"provider.set", `{"Name":"flaky","Mock":true,"Steps":` + steps + `}`},
			{"alias.set", `{"Name":"flaky","Routes":[{"Provider":"flaky","Model":"flaky-model","Context":2048}]}`},
		} {
			if _, err := g.configure(s, person.Actor, person.Workspace, input.action, []byte(input.raw), time.Now()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send = func() *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"flaky","messages":[{"role":"user","content":"hi"}]}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
		return w
	}
	calls = func() int {
		n := 0
		_ = g.db.View(t.Context(), func(s *state) error { n = s.space(person.Workspace).Cursors["flaky"]; return nil })
		return n
	}
	rewind = func() {
		if err := g.db.Update(t.Context(), func(s *state) error {
			for key, h := range s.Routing.Providers {
				h.NextTrial, h.TrialAt = time.Now().Add(-time.Second), time.Time{}
				s.Routing.Providers[key] = h
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	return send, calls, rewind
}

// A provider model that failed three times in a row recovers without a probe.
// Nothing reaches it during the cooldown and one request tries it afterward.
func TestUnhealthyModelRecoversWithoutProbe(t *testing.T) {
	t.Parallel()
	send, calls, rewind := flakyFixture(t, `[{"Status":500},{"Status":500},{"Status":500},{"Status":200,"Body":"{\"id\":\"ok\",\"choices\":[]}","Delay":500000000}]`)
	for i := range 3 {
		if w := send(); w.Code < 500 {
			t.Fatalf("failure %d: %d %s", i, w.Code, w.Body)
		}
	}
	if calls() != 3 {
		t.Fatalf("%d provider calls", calls())
	}
	// During the cooldown the request waits and no call reaches the provider.
	w := send()
	if w.Code != http.StatusTooManyRequests || w.Header().Get("X-Delino-Gateway-Code") != "rate_limit" || w.Header().Get("Retry-After") == "" || calls() != 3 {
		t.Fatalf("cooldown: %d %s %s calls=%d", w.Code, w.Header().Get("X-Delino-Gateway-Code"), w.Header().Get("Retry-After"), calls())
	}
	// End the cooldown. Concurrent requests find exactly one trial.
	rewind()
	var wg sync.WaitGroup
	codes := make([]int, 8)
	for i := range codes {
		wg.Go(func() { codes[i] = send().Code })
	}
	wg.Wait()
	ok, waiting := 0, 0
	for _, code := range codes {
		switch code {
		case http.StatusOK:
			ok++
		case http.StatusTooManyRequests:
			waiting++
		}
	}
	if ok != 1 || waiting != len(codes)-1 || calls() != 4 {
		t.Fatalf("codes %v, calls %d", codes, calls())
	}
	// The success restored the model.
	if w := send(); w.Code != http.StatusOK {
		t.Fatalf("after recovery: %d %s", w.Code, w.Body)
	}
}

// A trial that ends without evidence about the model, here a client error of
// the provider, releases the claim, so the next request can take a new trial.
func TestUnhealthyModelTrialWithoutEvidenceReleasesClaim(t *testing.T) {
	t.Parallel()
	send, calls, rewind := flakyFixture(t, `[{"Status":500},{"Status":500},{"Status":500},{"Status":400},{"Status":200,"Body":"{\"id\":\"ok\",\"choices\":[]}"}]`)
	for range 3 {
		send()
	}
	rewind()
	if w := send(); w.Code != http.StatusBadRequest || calls() != 4 {
		t.Fatalf("trial: %d %s calls=%d", w.Code, w.Body, calls())
	}
	if w := send(); w.Code != http.StatusOK || calls() != 5 {
		t.Fatalf("second trial: %d %s calls=%d", w.Code, w.Body, calls())
	}
}

// A failed trial lengthens the wait before the next one.
func TestUnhealthyModelFailedTrialDoublesTheWait(t *testing.T) {
	t.Parallel()
	send, calls, rewind := flakyFixture(t, `[{"Status":500}]`)
	for range 3 {
		send()
	}
	rewind()
	if w := send(); w.Code < 500 || calls() != 4 {
		t.Fatalf("trial: %d calls=%d", w.Code, calls())
	}
	w := send()
	if w.Code != http.StatusTooManyRequests || calls() != 4 {
		t.Fatalf("after the failed trial: %d calls=%d", w.Code, calls())
	}
	if wait, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || wait <= 60 || wait > 120 {
		t.Fatalf("Retry-After %q, want a doubled wait", w.Header().Get("Retry-After"))
	}
}

// Links of a managed video come from the configured public origin, never from
// the Host header of the request, and only with a configured origin.
func TestVideoLinksUsePublicOrigin(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"job-1","generation_id":"raw","status":"completed","polling_url":"https://provider.test/poll","urls":["https://provider.test/a?signed","https://provider.test/b?signed"],"unsigned_urls":["https://provider.test/a"]}`)
	}))
	t.Cleanup(upstream.Close)
	for name, origin := range map[string]string{"configured": "https://gateway.example", "unset": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, person, token, _ := admissionFixture(t)
			if err := g.configurePublicOrigin(origin); err != nil {
				t.Fatal(err)
			}
			if err := g.db.Update(t.Context(), func(s *state) error {
				s.space(person.Workspace).Config.AllowUnknownPrice = true
				for _, input := range []struct{ action, raw string }{
					{"provider.set", `{"Name":"video","BaseURL":"` + upstream.URL + `","Operations":["/api/v1/videos"]}`},
					{"alias.set", `{"Name":"clip","Routes":[{"Provider":"video","Model":"video-model","Context":2048}]}`},
				} {
					if _, err := g.configure(s, person.Actor, person.Workspace, input.action, []byte(input.raw), time.Now()); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/videos", strings.NewReader(`{"model":"clip","prompt":"hi"}`))
			r.Host = "attacker.example"
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			var raw map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
				t.Fatal(err)
			}
			id, _ := raw["id"].(string)
			if id == "" {
				t.Fatal(w.Body)
			}
			path := "/api/v1/videos/" + id
			want := map[string]any{
				"polling_url":   origin + path,
				"urls":          []any{origin + path + "/content?index=0", origin + path + "/content?index=1"},
				"unsigned_urls": []any{origin + path + "/content?index=0"},
			}
			for key, value := range want {
				if !reflect.DeepEqual(raw[key], value) {
					t.Errorf("%s: got %v, want %v", key, raw[key], value)
				}
			}
			if strings.Contains(w.Body.String(), "provider.test") || strings.Contains(w.Body.String(), "attacker.example") {
				t.Errorf("an upstream or request host leaked: %s", w.Body)
			}
		})
	}
}

func TestPublicOrigin(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]string{
		"":                             "",
		"https://gateway.example":      "https://gateway.example",
		"https://gateway.example:8443": "https://gateway.example:8443",
		"http://127.0.0.1:13800":       "http://127.0.0.1:13800",
		"http://localhost:8080":        "http://localhost:8080",
		"http://[::1]:8080":            "http://[::1]:8080",
	} {
		if got, err := publicOrigin(value); err != nil || got != want {
			t.Errorf("%q: %q, %v", value, got, err)
		}
	}
	for _, value := range []string{"gateway.example", "http://gateway.example", "ftp://gateway.example", "https://", "https://u@gateway.example", "https://gateway.example/", "https://gateway.example/base", "https://gateway.example?x=1", "https://gateway.example#f", "https://gateway.example?"} {
		if got, err := publicOrigin(value); err == nil {
			t.Errorf("accepted %q as %q", value, got)
		}
	}
}
