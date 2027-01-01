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
	"strconv"
	"strings"
	"sync"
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

func TestAdmissionGuardRechecksPolicyAfterInspection(t *testing.T) {
	t.Parallel()
	p := newAccountPool(t, "upstream")
	mask := guard.Rule{ID: "mask-greeting", Pattern: "hi", Action: guard.Mask}
	block := guard.Rule{ID: "block-greeting", Pattern: "hi", Action: guard.Block}
	p.configure(t, "policy.set", policy{Guard: guard.Policy{Rules: []guard.Rule{mask}}})

	entered := make(chan struct{})
	release := make(chan struct{})
	inspections := 0
	p.g.beforeRequestInspection = func() {
		inspections++
		if inspections == 1 {
			close(entered)
			<-release
		}
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- completion(t.Context(), p.g, p.token) }()
	released := false
	defer func() {
		if !released {
			close(release)
			<-done
		}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not start inspection")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	update := func(action string, input any) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.g.db.Update(ctx, func(s *state) error {
			_, err := p.g.configure(s, p.person.Actor, p.person.Workspace, action, raw, time.Now())
			return err
		}); err != nil {
			t.Fatalf("%s during inspection: %v", action, err)
		}
	}
	update("provider.set", map[string]any{"Name": "unrelated", "Mock": true})
	update("policy.set", policy{Guard: guard.Policy{Rules: []guard.Rule{mask, block}}})
	close(release)
	released = true
	w := <-done
	if w.Code != http.StatusForbidden || w.Header().Get("X-Delino-Gateway-Code") != "permission_denied" {
		t.Fatalf("response after policy change: %d %s", w.Code, w.Body)
	}
	p.mu.Lock()
	attempts := len(p.attempts)
	p.mu.Unlock()
	if inspections != 2 || attempts != 0 {
		t.Fatalf("inspected %d times, dispatched %d times", inspections, attempts)
	}
	if err := p.g.db.View(t.Context(), func(s *state) error {
		trace := s.Requests[w.Header().Get("X-Request-ID")]
		want := []guard.Event{{Rule: block.ID, Outcome: "blocked"}}
		if trace == nil || trace.Status != "denied" || len(trace.Attempts) != 0 || !reflect.DeepEqual(trace.Events, want) {
			t.Errorf("unexpected denial trace: %+v", trace)
		}
		if len(s.Ledger.Active) != 0 || len(s.Privacy.Claims) != 0 {
			t.Error("blocked request left a reservation or claim")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAdmissionGuardFallback(t *testing.T) {
	t.Parallel()
	t.Run("reuse mask", func(t *testing.T) {
		testAdmissionGuardFallback(t, false, http.StatusOK, 1, []string{"first", "second"})
	})
	t.Run("enforce new block", func(t *testing.T) {
		testAdmissionGuardFallback(t, true, http.StatusInternalServerError, 2, []string{"first"})
	})
}

func testAdmissionGuardFallback(t *testing.T, blockFallback bool, status, inspectionCount int, wantModels []string) {
	t.Helper()
	g, person, token := operationTestDB(t)
	models := make(chan string, 2)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string
			Messages []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if len(body.Messages) != 1 || body.Messages[0].Content != "[REDACTED]" {
			t.Errorf("unexpected provider messages: %+v", body.Messages)
		}
		select {
		case models <- body.Model:
		default:
			t.Errorf("unexpected provider attempt to %q", body.Model)
		}
		w.Header().Set("Content-Type", "application/json")
		if body.Model == "first" {
			if blockFallback {
				if err := g.db.Update(r.Context(), func(s *state) error {
					_, err := g.configure(s, person.Actor, person.Workspace, "policy.set", []byte(`{"Guard":{"Rules":[{"ID":"block-greeting","Pattern":"hi","Action":"block"}]}}`), time.Now())
					return err
				}); err != nil {
					t.Errorf("install fallback block rule: %v", err)
				}
			}
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, okBody)
	}))
	t.Cleanup(up.Close)
	if err := g.db.Update(t.Context(), func(s *state) error {
		for _, input := range []struct{ action, raw string }{
			{"provider.set", `{"Name":"upstream","BaseURL":"` + up.URL + `"}`},
			{"alias.set", `{"Name":"coding","Routes":[{"Provider":"upstream","Model":"first","Context":2048,"InputUSD":"0.000001","OutputUSD":"0.000001"},{"Provider":"upstream","Model":"second","Context":2048,"Priority":1,"InputUSD":"0.000001","OutputUSD":"0.000001"}]}`},
			{"policy.set", `{"Guard":{"Rules":[{"ID":"mask-greeting","Pattern":"hi","Action":"mask"}]}}`},
		} {
			if _, err := g.configure(s, person.Actor, person.Workspace, input.action, []byte(input.raw), time.Now()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	inspections := 0
	g.beforeRequestInspection = func() { inspections++ }
	w := completion(t.Context(), g, token)
	if w.Code != status {
		t.Fatalf("fallback response: %d %s", w.Code, w.Body)
	}
	if len(models) != len(wantModels) {
		t.Fatalf("dispatched %d times, want %d", len(models), len(wantModels))
	}
	for _, want := range wantModels {
		if got := <-models; got != want {
			t.Errorf("dispatched to %q, want %q", got, want)
		}
	}
	if inspections != inspectionCount {
		t.Fatalf("inspected %d times, want %d", inspections, inspectionCount)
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
