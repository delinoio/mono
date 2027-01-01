// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/resources"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
)

type answer struct {
	status       int
	body, header string // header is the Retry-After value.
}

const okBody = `{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}`

// accountPool serves one upstream and records the credential of each attempt.
type accountPool struct {
	g        *gateway
	person   identity.Session
	token    string
	mu       sync.Mutex
	answers  map[string]answer
	attempts []string
}

// newAccountPool configures one credential for each name. A route is
// "credential" or "credential:model".
func newAccountPool(t *testing.T, routes ...string) *accountPool {
	t.Helper()
	p := &accountPool{answers: map[string]answer{}}
	p.g, p.person, p.token = operationTestDB(t)
	p.g.idempotencyTTL = 24 * time.Hour
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer secret-")
		var body struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		p.mu.Lock()
		p.attempts = append(p.attempts, key)
		a, ok := p.answers[key+":"+body.Model]
		if !ok {
			a, ok = p.answers[key]
		}
		p.mu.Unlock()
		if !ok {
			a = answer{status: 200, body: okBody}
		}
		w.Header().Set("Content-Type", "application/json")
		if a.header != "" {
			w.Header().Set("Retry-After", a.header)
		}
		w.WriteHeader(a.status)
		_, _ = io.WriteString(w, a.body)
	}))
	t.Cleanup(up.Close)
	var list []route
	seen := map[string]bool{}
	p.configure(t, "provider.set", map[string]any{"Name": "pool", "RequiresKey": true, "BaseURL": up.URL, "Operations": []string{"/v1/chat/completions", "/v1/responses", "/v1/responses/input_tokens"}})
	for i, r := range routes {
		key, model, _ := strings.Cut(r, ":")
		if model == "" {
			model = "m"
		}
		if !seen[key] {
			seen[key] = true
			p.configure(t, "credential.set", map[string]any{"Name": key, "Provider": "pool", "Secret": "secret-" + key})
		}
		entry := route{Provider: "pool", Key: key, Model: model, Context: 100000, Priority: i}
		entry.InputUSD, entry.OutputUSD = "0.000001", "0.000001"
		list = append(list, entry)
	}
	p.configure(t, "alias.set", alias{Name: "coding", Routes: list})
	return p
}

func (p *accountPool) configure(t *testing.T, action string, input any) {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	p.update(t, func(s *state) error {
		_, err := p.g.configure(s, p.person.Actor, p.person.Workspace, action, raw, time.Now())
		return err
	})
}

func (p *accountPool) update(t *testing.T, f func(*state) error) {
	t.Helper()
	if err := p.g.db.Update(t.Context(), f); err != nil {
		t.Fatal(err)
	}
}

func (p *accountPool) answer(key string, a answer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.answers[key] = a
}

func (p *accountPool) send(t *testing.T, path, body string) (*httptest.ResponseRecorder, []string) {
	t.Helper()
	p.mu.Lock()
	p.attempts = nil
	p.mu.Unlock()
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+p.token)
	w := httptest.NewRecorder()
	p.g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
	p.mu.Lock()
	defer p.mu.Unlock()
	return w, slices.Clone(p.attempts)
}

func (p *accountPool) chat(t *testing.T) (*httptest.ResponseRecorder, []string) {
	t.Helper()
	return p.send(t, "/v1/chat/completions", `{"model":"coding","messages":[{"role":"user","content":"hi"}]}`)
}

func (p *accountPool) credential(t *testing.T, name string) keyInfo {
	t.Helper()
	var info keyInfo
	if err := p.g.db.View(t.Context(), func(s *state) error {
		info = s.keyInfo(p.person.Workspace, s.space(p.person.Workspace).Credentials[name], time.Now())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return info
}

func TestAccountFailover(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		answer answer
		reason routing.BlockReason
		wait   time.Duration
	}{
		{"unauthorized", answer{status: 401}, routing.BlockUnauthorized, time.Minute},
		{"payment required", answer{status: 402}, routing.BlockExhausted, 10 * time.Minute},
		{"expired subscription", answer{status: 403, body: `{"error":{"type":"EntitlementError"}}`}, routing.BlockExhausted, 10 * time.Minute},
		{"request denial", answer{status: 403, body: `{"error":{"type":"permission_error","message":"private diagnostics"}}`}, "", 0},
		{"exhausted quota", answer{status: 429, body: `{"error":{"type":"insufficient_quota","message":"private diagnostics"}}`}, routing.BlockExhausted, 10 * time.Minute},
		{"model outside plan", answer{status: 429, body: `{"error":{"code":"1311"}}`}, "", 0},
		{"throttled", answer{status: 429, header: "120"}, routing.BlockThrottled, 2 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newAccountPool(t, "first", "second")
			p.answer("first", tc.answer)
			w, attempts := p.chat(t)
			if w.Code != 200 || !slices.Equal(attempts, []string{"first", "second"}) || w.Body.String() != okBody {
				t.Fatal(w.Code, attempts, w.Body)
			}
			info := p.credential(t, "first")
			if tc.reason == "" {
				if info.Block != nil {
					t.Fatalf("request denial blocked the credential: %+v", info.Block)
				}
			} else if info.Block == nil || info.Block.Reason != tc.reason {
				t.Fatalf("%+v", info.Block)
			} else if left := time.Until(info.Block.Until); left > tc.wait || left < tc.wait-30*time.Second {
				t.Fatalf("%+v", info.Block)
			}
			if b := p.credential(t, "second").Block; b != nil {
				t.Fatal("healthy account blocked", b)
			}
			if err := p.g.db.View(t.Context(), func(s *state) error {
				row := s.Requests[w.Header().Get("X-Request-ID")]
				if len(row.Attempts) != 2 || row.Attempts[0].Status != tc.answer.status || row.Attempts[1].Status != 200 || row.MicroUSD != 5 || len(s.Ledger.Active) != 0 {
					t.Errorf("settlement %+v", row)
				}
				if raw, _ := json.Marshal(s); strings.Contains(string(raw), "private diagnostics") {
					t.Error("provider body persisted")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			_, attempts = p.chat(t)
			if want := tc.reason == ""; slices.Contains(attempts, "first") != want {
				t.Fatal("next request used", attempts)
			}
		})
	}
}

// The provider received the first attempt, so it still counts against the rate
// limit of that account after the request moved to another one.
func TestFallbackKeepsRateOfSentAttempt(t *testing.T) {
	t.Parallel()
	p := newAccountPool(t, "first", "second")
	p.configure(t, "credential.set", map[string]any{"Name": "first", "Provider": "pool", "Secret": "secret-first", "Limits": ledger.Limits{RPM: 1}})
	p.answer("first", answer{status: 500})
	for _, want := range [][]string{{"first", "second"}, {"second"}} {
		if w, attempts := p.chat(t); w.Code != 200 || !slices.Equal(attempts, want) {
			t.Fatal(w.Code, attempts, "want", want)
		}
	}
}

// A second model on the same account cannot rescue a refused credential, but
// it can still serve a request after a plain rate limit.
func TestFallbackAvoidsRefusedCredential(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		answer answer
		want   []string
	}{
		{answer{status: 401}, []string{"first", "second"}},
		{answer{status: 402}, []string{"first", "second"}},
		{answer{status: 403}, []string{"first", "second"}},
		{answer{status: 429, body: `{"error":{"code":"credit_balance_exhausted"}}`}, []string{"first", "second"}},
		{answer{status: 429}, []string{"first", "first"}},
		{answer{status: 500}, []string{"first", "first"}},
		{answer{status: 400}, []string{"first"}},
		{answer{status: 404}, []string{"first"}},
		{answer{status: 422}, []string{"first"}},
	} {
		p := newAccountPool(t, "first:m", "first:other", "second:m")
		p.answer("first:m", tc.answer)
		w, attempts := p.chat(t)
		if !slices.Equal(attempts, tc.want) || (w.Code == 200) != (len(tc.want) > 1) {
			t.Fatal(tc.answer, w.Code, attempts)
		}
	}
}

// waits accepts the time that passes between the refusal and the response.
func waits(got, want string) bool {
	if want == "" {
		return got == ""
	}
	n, err := strconv.Atoi(got)
	limit, _ := strconv.Atoi(want)
	return err == nil && n <= limit && n > limit-15
}

func TestAllAccountsFail(t *testing.T) {
	t.Parallel()
	quota := answer{status: 429, body: `{"error":{"type":"insufficient_quota"}}`}
	for _, tc := range []struct {
		name          string
		first, second answer
		status        int
		code, after   string
		retry         string
	}{
		{"soonest throttle", answer{status: 429, header: "300"}, answer{status: 429, header: "20"}, 429, "rate_limit", "20", "true"},
		{"throttle before rejection", answer{status: 429, header: "30"}, answer{status: 401}, 429, "rate_limit", "30", "true"},
		{"outage before rejection", answer{status: 503}, answer{status: 403}, 503, "upstream_failure", "", "true"},
		{"exhausted before rejection", answer{status: 402}, answer{status: 401}, 402, "credential_exhausted", "600", "true"},
		{"exhausted quota", quota, answer{status: 403}, 429, "credential_exhausted", "600", "true"},
		{"denied", answer{status: 401}, answer{status: 403}, 403, "upstream_failure", "", "false"},
		{"rejected", answer{status: 401}, answer{status: 401}, 401, "upstream_failure", "", "false"},
		{"invalid request", answer{status: 429, header: "30"}, answer{status: 400}, 400, "upstream_failure", "", "false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newAccountPool(t, "first", "second")
			p.answer("first", tc.first)
			p.answer("second", tc.second)
			w, attempts := p.chat(t)
			h := w.Header()
			if w.Code != tc.status || h.Get("X-Delino-Gateway-Code") != tc.code || !waits(h.Get("Retry-After"), tc.after) || h.Get("X-Delino-Gateway-Retryable") != tc.retry || len(attempts) != 2 {
				t.Fatal(w.Code, h, attempts)
			}
			if err := p.g.db.View(t.Context(), func(s *state) error {
				if len(s.Ledger.Active) != 0 || len(s.Usage.Records) != 0 {
					t.Error("failed attempts kept a hold or a charge")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBlockedPoolReportsRecovery(t *testing.T) {
	t.Parallel()
	p := newAccountPool(t, "first", "second")
	p.answer("first", answer{status: 402})
	p.answer("second", answer{status: 429, header: "40"})
	p.chat(t)
	w, attempts := p.chat(t)
	if w.Code != 429 || !waits(w.Header().Get("Retry-After"), "40") || w.Header().Get("X-Delino-Gateway-Code") != "rate_limit" || len(attempts) != 0 {
		t.Fatal(w.Code, w.Header(), attempts)
	}
	// The other account becomes available again, but it rejects the request
	// credential. The remaining block still tells the client when to retry.
	p.configure(t, "credential.set", map[string]any{"Name": "second", "Provider": "pool", "Secret": "secret-second"})
	if p.credential(t, "second").Block != nil {
		t.Fatal("credential change kept the block")
	}
	p.answer("second", answer{status: 401})
	w, attempts = p.chat(t)
	if w.Code != 429 || w.Header().Get("Retry-After") == "" || !slices.Equal(attempts, []string{"second"}) {
		t.Fatal(w.Code, w.Header(), attempts)
	}
	// Rejected credentials alone need the operator, not a retry.
	p.configure(t, "credential.revoke", map[string]any{"Name": "first"})
	if w, _ := p.chat(t); w.Code != 422 || w.Header().Get("Retry-After") != "" {
		t.Fatal(w.Code, w.Header())
	}
}

// After the block ends, concurrent requests must share one trial.
func TestExhaustedAccountGetsOneTrial(t *testing.T) {
	t.Parallel()
	p := newAccountPool(t, "first", "second")
	p.answer("first", answer{status: 402})
	p.chat(t)
	expire := func() {
		p.update(t, func(s *state) error {
			for k := range s.Routing.KeyBlockedUntil {
				s.Routing.KeyBlockedUntil[k] = time.Now().Add(-time.Second)
			}
			return nil
		})
	}
	expire()
	p.mu.Lock()
	p.attempts = nil
	p.mu.Unlock()
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"coding","messages":[{"role":"user","content":"hi"}]}`))
			r.Header.Set("Authorization", "Bearer "+p.token)
			w := httptest.NewRecorder()
			p.g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
			if w.Code != 200 {
				t.Error(w.Code, w.Header())
			}
		})
	}
	wg.Wait()
	trials := 0
	for _, key := range p.attempts {
		if key == "first" {
			trials++
		}
	}
	if left := time.Until(p.credential(t, "first").Block.Until); trials != 1 || left < 19*time.Minute {
		t.Fatal(trials, left)
	}
	p.answer("first", answer{status: 200, body: okBody})
	expire()
	p.chat(t)
	if info := p.credential(t, "first"); info.Block != nil {
		t.Fatal("successful trial kept the block")
	}
}

// A response is stored at one account. Its continuation must fail there.
func TestFailoverKeepsAccountBinding(t *testing.T) {
	t.Parallel()
	p := newAccountPool(t, "first", "second")
	p.update(t, func(s *state) error {
		a, err := s.Keys.Authenticate(p.token, "", time.Now())
		if err != nil {
			return err
		}
		// The stored context has no locally countable length.
		s.space(p.person.Workspace).Config.AllowUnknownPrice = true
		s.Resources.Records = map[string]resources.Record{"resp_1": {Workspace: a.Workspace, Key: a.KeyID, Account: "pool/first", Upstream: "resp_1", Kind: resources.Response}}
		return nil
	})
	for _, a := range []answer{{status: 401}, {status: 402}, {status: 403}, {status: 429, header: "30"}} {
		p.answer("first", a)
		w, attempts := p.send(t, "/v1/responses", `{"model":"coding","input":"hi","previous_response_id":"resp_1"}`)
		if w.Code != a.status || !slices.Equal(attempts, []string{"first"}) {
			t.Fatal(a, w.Code, attempts)
		}
		p.configure(t, "credential.set", map[string]any{"Name": "first", "Provider": "pool", "Secret": "secret-first"})
	}
}

func TestFailoverRewritesReferencesOnEachAttempt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, policy, input string
	}{
		{name: "original", input: "KEYWORD"},
		{name: "guarded", policy: `{"Guard":{"Rules":[{"ID":"keyword","Pattern":"^KEYWORD$","Action":"mask"}]}}`, input: "[REDACTED]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g, person, token := operationTestDB(t)
			var mu sync.Mutex
			var attempts []string
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model    string
					Input    string
					Previous string `json:"previous_response_id"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body.Previous != "resp_upstream" || body.Input != tc.input {
					t.Errorf("provider request: %+v", body)
				}
				mu.Lock()
				attempts = append(attempts, body.Model)
				mu.Unlock()
				if body.Model == "first" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"resp_new","usage":{"input_tokens":3,"output_tokens":2}}`)
			}))
			t.Cleanup(up.Close)
			if err := g.db.Update(t.Context(), func(s *state) error {
				now := time.Now()
				type setting struct{ action, raw string }
				setup := []setting{
					{"provider.set", `{"Name":"loop","RequiresKey":true,"Operations":["/v1/responses"],"BaseURL":"` + up.URL + `"}`},
					{"credential.set", `{"Name":"cred","Provider":"loop","Secret":"provider-test"}`},
					{"alias.set", `{"Name":"coding","Rules":[{"Name":"keyword","Keywords":["keyword"],"Model":"first"}],"Routes":[{"Provider":"loop","Key":"cred","Model":"second","Context":2048,"Free":true},{"Provider":"loop","Key":"cred","Model":"first","Context":2048,"Free":true}]}`},
				}
				if tc.policy != "" {
					setup = append(setup, setting{"policy.set", tc.policy})
				}
				for _, input := range setup {
					if _, err := g.configure(s, person.Actor, person.Workspace, input.action, []byte(input.raw), now); err != nil {
						return err
					}
				}
				a, err := s.Keys.Authenticate(token, "", now)
				if err != nil {
					return err
				}
				s.Resources.Records = map[string]resources.Record{
					"resp_local": {Kind: resources.Response, Workspace: a.Workspace, Key: a.KeyID, Account: "loop/cred", Upstream: "resp_upstream"},
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"coding","input":"KEYWORD","previous_response_id":"resp_local"}`))
			r.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
			mu.Lock()
			defer mu.Unlock()
			if w.Code != http.StatusOK || !slices.Equal(attempts, []string{"first", "second"}) {
				t.Fatalf("status %d, attempts %v, body %s", w.Code, attempts, w.Body)
			}
		})
	}
}

func TestResponsesRejectsUntypedItemReferencesBeforeDispatch(t *testing.T) {
	t.Parallel()
	p := newAccountPool(t, "first")
	for _, path := range []string{"/v1/responses", "/v1/responses/input_tokens"} {
		for _, body := range []string{
			`{"model":"coding","input":[{"id":"msg_x"}]}`,
			`{"model":"coding","input":[{"id":"msg_x","type":null}]}`,
		} {
			w, attempts := p.send(t, path, body)
			if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), `"code":"resource_unavailable"`) || len(attempts) != 0 {
				t.Errorf("%s %s: status %d, response %s, provider attempts %v", path, body, w.Code, w.Body, attempts)
			}
		}
	}
}

func TestMockFailover(t *testing.T) {
	t.Parallel()
	g, person, token := operationTestDB(t)
	g.idempotencyTTL = time.Hour
	if err := g.db.Update(t.Context(), func(s *state) error {
		for _, in := range []struct{ action, raw string }{
			{"provider.set", `{"Name":"mock-a","Mock":true,"Steps":[{"Status":401}]}`},
			{"provider.set", `{"Name":"mock-b","Mock":true}`},
			{"alias.set", `{"Name":"coding","Routes":[{"Provider":"mock-a","Model":"m"},{"Provider":"mock-a","Model":"n"},{"Provider":"mock-b","Model":"m"}]}`},
		} {
			if _, err := g.configure(s, person.Actor, person.Workspace, in.action, []byte(in.raw), time.Now()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"coding","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatal(w.Code, w.Header())
	}
	if err := g.db.View(t.Context(), func(s *state) error {
		row := s.Requests[w.Header().Get("X-Request-ID")]
		if !row.Mock || len(row.Attempts) != 2 || row.Attempts[1].Provider != "mock-b" {
			t.Errorf("%+v", row)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPFailoverAfterFailedTLS(t *testing.T) {
	t.Parallel()
	p := newAccountPool(t, "up")
	down := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the server received a request with an untrusted certificate")
	}))
	defer down.Close()
	p.configure(t, "provider.set", map[string]any{"Name": "down", "RequiresKey": true, "BaseURL": down.URL, "Operations": []string{"/v1/chat/completions"}})
	p.configure(t, "credential.set", map[string]any{"Name": "down", "Provider": "down", "Secret": "secret-down"})
	price := metering.Price{InputUSD: "0.000001", OutputUSD: "0.000001"}
	p.configure(t, "alias.set", alias{Name: "coding", Routes: []route{
		{Provider: "down", Key: "down", Model: "m", Context: 2048, Price: price},
		{Provider: "pool", Key: "up", Model: "m", Context: 2048, Priority: 1, Price: price},
	}})
	w, attempts := p.chat(t)
	if w.Code != http.StatusOK || w.Body.String() != okBody || !slices.Equal(attempts, []string{"up"}) {
		t.Fatal(w.Code, w.Body, attempts)
	}
	if err := p.g.db.View(t.Context(), func(s *state) error {
		row := s.Requests[w.Header().Get("X-Request-ID")]
		if row.Status != "completed" || row.Unsettled || len(s.Ledger.Active) != 0 ||
			len(row.Attempts) != 2 || row.Attempts[0].Provider != "down" || row.Attempts[0].Status != 502 ||
			row.Attempts[0].Code != "upstream_failure" || row.Attempts[1].Status != http.StatusOK {
			t.Fatalf("settlement %+v, holds %+v", row, s.Ledger.Active)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A Realtime upstream that was never reached leaves a certain outcome. The
// session can use another route, and the attempt leaves no hold.
func TestRealtimeFailoverAfterFailedConnection(t *testing.T) {
	t.Parallel()
	for _, tls := range []bool{false, true} {
		for _, fallback := range []bool{true, false} {
			t.Run(fmt.Sprintf("TLS=%t fallback=%t", tls, fallback), func(t *testing.T) {
				t.Parallel()
				g, person, token := operationTestDB(t)
				g.idempotencyTTL = time.Hour
				// A closed test server does not keep its port, and a later
				// server can get it, also the gateway server below. No test
				// server gets port 1, so it refuses connections.
				downURL := "http://127.0.0.1:1"
				if tls {
					down := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
						t.Error("the server received a handshake with an untrusted certificate")
					}))
					defer down.Close()
					downURL = down.URL
				}
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					conn, err := websocket.Accept(w, r, nil)
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close(websocket.StatusNormalClosure, "")
				}))
				defer up.Close()
				routes := `{"Provider":"down","Model":"m","Key":"down","Context":2048,"Features":["streaming"],"InputUSD":"0.000001","OutputUSD":"0.000001"}`
				if fallback {
					routes += `,{"Provider":"up","Model":"m","Key":"up","Context":2048,"Features":["streaming"],"Priority":1,"InputUSD":"0.000001","OutputUSD":"0.000001"}`
				}
				if err := g.db.Update(t.Context(), func(s *state) error {
					for _, in := range []struct{ action, raw string }{
						{"provider.set", `{"Name":"down","RequiresKey":true,"Operations":["/v1/realtime"],"BaseURL":"` + downURL + `"}`},
						{"provider.set", `{"Name":"up","RequiresKey":true,"Operations":["/v1/realtime"],"BaseURL":"` + up.URL + `"}`},
						{"credential.set", `{"Name":"down","Provider":"down","Secret":"secret-down"}`},
						{"credential.set", `{"Name":"up","Provider":"up","Secret":"secret-up"}`},
						{"alias.set", `{"Name":"coding","Routes":[` + routes + `]}`},
					} {
						if _, err := g.configure(s, person.Actor, person.Workspace, in.action, []byte(in.raw), time.Now()); err != nil {
							return err
						}
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				done := make(chan struct{})
				handler := g.handler(http.NotFoundHandler())
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					defer close(done)
					handler.ServeHTTP(w, r)
				}))
				defer server.Close()
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				client, resp, err := websocket.Dial(ctx, server.URL+"/v1/realtime?model=coding", &websocket.DialOptions{
					HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
				})
				if fallback {
					if err != nil {
						t.Fatal(err)
					}
					defer client.CloseNow()
					if _, _, err := client.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
						t.Fatal(err)
					}
				} else if err == nil || resp == nil || resp.StatusCode != 502 || resp.Header.Get("X-Delino-Gateway-Code") != "upstream_failure" || resp.Header.Get("X-Delino-Gateway-Retryable") != "true" {
					t.Fatal(resp, err)
				}
				select {
				case <-done:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if err := g.db.View(t.Context(), func(s *state) error {
					if len(s.Requests) != 1 {
						t.Fatal("expected one request", len(s.Requests))
					}
					for _, row := range s.Requests {
						wantAttempts, wantHolds := 1, 0
						if fallback {
							wantAttempts, wantHolds = 2, 1
						}
						hold := s.Ledger.Active[row.ID]
						if len(row.Attempts) != wantAttempts || row.Attempts[0].Status != 502 || row.Attempts[0].Code != "upstream_failure" || row.Unsettled != fallback || hold.Uncertain != fallback || len(s.Ledger.Active) != wantHolds {
							t.Fatalf("settlement %+v, hold %+v", row, hold)
						}
						if fallback && (row.Attempts[1].Provider != "up" || row.Attempts[1].Status != http.StatusSwitchingProtocols || row.Status != "completed") || !fallback && row.Status != "failed" {
							t.Fatalf("settlement %+v", row)
						}
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestProviderOutcome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		result native.Result
		want   routing.Outcome
	}{
		{native.Result{Status: 401, Code: "upstream_failure"}, routing.Unauthorized},
		{native.Result{Status: 402, Code: "upstream_failure"}, routing.Exhausted},
		{native.Result{Status: 403, Code: "upstream_failure"}, ""},
		{native.Result{Status: 403, Code: "policy_denied"}, ""},
		{native.Result{Status: 403, Code: "credential_exhausted", Cause: native.CauseExhausted}, routing.Exhausted},
		{native.Result{Status: 429, Code: "credential_exhausted", Cause: native.CauseExhausted}, routing.Exhausted},
		{native.Result{Status: 429, Code: "rate_limit", Cause: native.CauseModelDenied}, ""},
		{native.Result{Status: 429, Code: "rate_limit"}, routing.Throttled},
	} {
		if got := providerOutcome(tc.result); got != tc.want {
			t.Fatal(tc.result, got)
		}
	}
	// Request denials leave the shared credential available and unmeasured.
	f := newSettlement(t)
	if err := f.finish(native.Result{Status: 403, Code: "upstream_failure"}); err != nil {
		t.Fatal(err)
	}
	if f.s.Routing.Cooldown(f.c, f.now) != nil || f.s.Routing.Health(f.c).Attempts != 0 {
		t.Fatal("request denial changed shared route health")
	}
}

func TestFailoverRequiresCertainOutcome(t *testing.T) {
	t.Parallel()
	for _, r := range []native.Result{
		{Status: 502, Retryable: true, Uncertain: true}, {Status: 200, Retryable: true, Committed: true}, {Status: 401, OtherCredential: true, Committed: true}, {Status: 400},
	} {
		if canFallBack(r) {
			t.Fatalf("%+v", r)
		}
		if got, at := finalFailure([]native.Result{{Status: 429, Retryable: true}}, r, time.Now(), time.Now()); got.Status != r.Status || !at.IsZero() {
			t.Fatal("replaced an unresolved outcome", got)
		}
	}
}

func TestProbeKeepsKeyOnPermissionDenial(t *testing.T) {
	t.Parallel()
	for status, want := range map[int]routing.Outcome{401: routing.Unauthorized, 402: routing.Exhausted, 403: "", 429: routing.Throttled, 500: routing.Failure} {
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
		probe := healthProbe{candidate: routing.Candidate{Model: "m"}, provider: provider{BaseURL: up.URL}}
		got, _ := probe.check(t.Context(), "test")
		up.Close()
		if got != want {
			t.Fatal(status, got)
		}
	}
}
