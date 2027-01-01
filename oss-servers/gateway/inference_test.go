// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/guard"
	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/privacy"
	"github.com/delinoio/mono/oss-servers/gateway/resources"
	"github.com/delinoio/mono/oss-servers/gateway/store"
	"github.com/jackc/pgx/v5"
)

func TestResponseCacheAfterWorkspaceChange(t *testing.T) {
	t.Parallel()
	const alias = `{"Name":"coding","Routes":[{"Provider":"loop","Model":"model-actual","Key":"cred","Context":2048,"Version":"v1","InputUSD":"0.000001","OutputUSD":"0.000001"}]}`
	for _, tc := range []struct {
		name, action, input string
		wantResults         int
	}{
		{name: "invalidate", action: "cache.invalidate", input: `{}`},
		{name: "alias change", action: "alias.set", input: strings.Replace(alias, `"Version":"v1"`, `"Version":"v2"`, 1)},
		{name: "unchanged", wantResults: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installation := newID()
			g, owner, token := operationTestInstallation(t, installation)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			replica, err := store.Open[state](ctx, os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL"), installation, g.key)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(replica.Close)

			const body = `{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}`
			var requests atomic.Int32
			entered, release := make(chan struct{}), make(chan struct{})
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) == 1 {
					close(entered)
					<-release
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, body)
			}))
			defer up.Close()
			if err := g.db.Update(ctx, func(s *state) error {
				cfg := &s.space(owner.Workspace).Config
				cfg.StoreResults, cfg.CacheSeconds = true, 60
				now := time.Now()
				for _, setup := range []struct{ action, input string }{
					{"provider.set", `{"Name":"loop","RequiresKey":true,"BaseURL":"` + up.URL + `"}`},
					{"credential.set", `{"Name":"cred","Provider":"loop","Secret":"provider-test"}`},
					{"alias.set", alias},
				} {
					if _, err := g.configure(s, owner.Actor, owner.Workspace, setup.action, []byte(setup.input), now); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			send := func(idempotencyKey string) *httptest.ResponseRecorder {
				r := httptest.NewRequestWithContext(ctx, http.MethodPost, chatEndpoint, strings.NewReader(`{"model":"coding","messages":[{"role":"user","content":"hello"}]}`))
				r.Header.Set("Authorization", "Bearer "+token)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Idempotency-Key", idempotencyKey)
				w := httptest.NewRecorder()
				g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
				return w
			}
			var response *httptest.ResponseRecorder
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				response = send("first")
			}()
			defer func() { <-finished }()
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			select {
			case <-entered:
			case <-finished:
				t.Fatalf("response before reaching provider: %d %s", response.Code, response.Body)
			case <-ctx.Done():
				t.Fatal("request did not reach provider", ctx.Err())
			}
			if tc.action != "" {
				if err := replica.Update(ctx, func(s *state) error {
					_, err := g.configure(s, owner.Actor, owner.Workspace, tc.action, []byte(tc.input), time.Now())
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			unblock()
			<-finished
			if response.Code != http.StatusOK || response.Body.String() != body {
				t.Fatalf("client response: %d %s", response.Code, response.Body)
			}
			id := response.Header().Get("X-Request-ID")
			if err := replica.View(ctx, func(s *state) error {
				if len(s.Privacy.Results) != tc.wantResults || len(s.Privacy.Cache) != tc.wantResults {
					t.Errorf("stored %d results and %d cache entries, want %d of each", len(s.Privacy.Results), len(s.Privacy.Cache), tc.wantResults)
				}
				if len(s.Privacy.Claims) != 1 {
					t.Errorf("stored %d idempotency claims, want one", len(s.Privacy.Claims))
				}
				for _, claim := range s.Privacy.Claims {
					if claim.ID != id || claim.Status != privacy.Unavailable || claim.Expires.IsZero() {
						t.Errorf("idempotency claim did not complete: %s %s %v", claim.ID, claim.Status, claim.Expires)
					}
				}
				if tr := s.Requests[id]; tr == nil || tr.Status != "completed" || len(s.Ledger.Active) != 0 {
					t.Error("request did not settle")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if tc.action == "" {
				if w := send(""); w.Code != http.StatusOK || w.Body.String() != body || w.Header().Get("X-Delino-Gateway-Cache") != "hit" || requests.Load() != 1 {
					t.Fatalf("expected cache hit: %d %s, %d provider requests", w.Code, w.Body, requests.Load())
				}
			}
		})
	}
}

func TestQueuePollDelay(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		base, earliest, latest time.Duration
	}{
		{50 * time.Millisecond, 45 * time.Millisecond, 55 * time.Millisecond},
		{800 * time.Millisecond, 720 * time.Millisecond, 880 * time.Millisecond},
		{time.Second, 900 * time.Millisecond, time.Second},
	} {
		first := queuePollDelay(tc.base)
		var varied bool
		for range 20 {
			delay := queuePollDelay(tc.base)
			if delay < tc.earliest || delay > tc.latest {
				t.Errorf("poll delay for %s = %s, want between %s and %s", tc.base, delay, tc.earliest, tc.latest)
			}
			varied = varied || delay != first
		}
		if !varied {
			t.Errorf("poll delay for %s did not vary", tc.base)
		}
	}
}

func TestReplicaDispatch(t *testing.T) {
	t.Parallel()
	url := os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	installation := newID()
	key := make([]byte, 32)
	open := func() *gateway {
		db, err := store.Open[state](ctx, url, installation, key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		return &gateway{db: db, key: key, idempotencyTTL: 24 * time.Hour}
	}
	a, b := open(), open()
	defer func() {
		c, err := pgx.Connect(ctx, url)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close(ctx)
		if _, err := c.Exec(ctx, "DELETE FROM delino_gateway_state WHERE installation=$1", installation); err != nil {
			t.Error(err)
		}
	}()
	owners := make(chan identity.Session, 2)
	var wg sync.WaitGroup
	for _, g := range []*gateway{a, b} {
		wg.Go(func() {
			var v identity.Session
			err := g.db.Update(ctx, func(s *state) error {
				var err error
				v, err = s.Identity.Bootstrap("local@example.test", "local-owner-password", time.Now())
				return err
			})
			if err == nil {
				owners <- v
			}
		})
	}
	wg.Wait()
	if len(owners) != 1 {
		t.Fatal("expected one bootstrap")
	}
	owner := <-owners
	var requests atomic.Int32
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer provider-test" || r.Header.Get("Idempotency-Key") != "" {
			t.Error("upstream headers")
		}
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), "model-actual") || strings.Contains(string(raw), "sensitive-input") {
			t.Error("expected alias substitution and masking")
		}
		if requests.Add(1) == 1 {
			entered <- struct{}{}
			<-release
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
	}))
	defer up.Close()
	var issued keys.Issued
	setup := func(s *state) error {
		for _, input := range []struct{ action, raw string }{
			{"provider.set", `{"Name":"loop","RequiresKey":true,"BaseURL":"` + up.URL + `"}`},
			{"credential.set", `{"Name":"cred","Provider":"loop","Secret":"provider-test"}`},
			{"alias.set", `{"Name":"coding","Routes":[{"Provider":"loop","Model":"model-actual","Key":"cred","Context":2048,"InputUSD":"0.000001","OutputUSD":"0.000001"}]}`},
			{"policy.set", `{"Limits":{"Concurrency":1},"Guard":{"Rules":[{"ID":"private","Pattern":"sensitive-input","Action":"mask"}]}}`},
		} {
			if _, err := a.configure(s, owner.Actor, owner.Workspace, input.action, []byte(input.raw), time.Now()); err != nil {
				t.Errorf("%s: %v", input.action, err)
				return err
			}
		}
		v, err := s.Keys.Execute(owner.Actor, owner.Workspace, "key.issue", []byte("{}"), time.Now())
		if err != nil {
			return err
		}
		issued = v.(keys.Issued)
		return nil
	}
	if err := a.db.Update(ctx, setup); err != nil {
		t.Fatal(err)
	}
	send := func(g *gateway, idem string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"coding","messages":[{"role":"user","content":"sensitive-input-content"}]}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+issued.Token)
		r.Header.Set("Idempotency-Key", idem)
		w := httptest.NewRecorder()
		g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
		return w
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- send(a, "first") }()
	select {
	case <-entered:
	case w := <-done:
		t.Fatalf("early rejection %d %s", w.Code, w.Header().Get("X-Delino-Gateway-Code"))
	case <-time.After(8 * time.Second):
		close(release)
		t.Fatal("provider timeout")
	}
	pending := send(b, "first")
	denied := send(b, "other")
	close(release)
	w := <-done
	if pending.Code != 202 || denied.Code != 429 || w.Code != 200 || w.Header().Get("X-Request-ID") != pending.Header().Get("X-Request-ID") {
		t.Fatalf("responses %d %d %d", pending.Code, denied.Code, w.Code)
	}
	if v := send(b, "first"); v.Code != 409 || requests.Load() != 1 {
		t.Fatal("duplicate inference")
	}
	if err := b.db.View(ctx, func(s *state) error {
		id := w.Header().Get("X-Request-ID")
		if s.Requests[id].MicroUSD != 5 || s.Requests[id].Tokens != 5 || len(s.Ledger.Active) != 0 || len(s.Usage.Records[owner.Workspace]) != 1 || len(s.Attribution) != 0 {
			t.Error("settlement mismatch")
		}
		raw, _ := json.Marshal(s)
		for _, v := range []string{"provider-test", "sensitive-input-content", issued.Token, owner.Token} {
			if strings.Contains(string(raw), v) {
				t.Error("private content persisted")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A referenced resource can lapse while the credential is resolved outside
// the database. The pre-dispatch transaction must not forward its upstream
// identifier or consume provider quota.
func TestDispatchRevalidatesResourceGrants(t *testing.T) {
	t.Parallel()
	g, person, token := operationTestDB(t)
	g.idempotencyTTL = 24 * time.Hour
	ctx := t.Context()
	var requests atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), "upstream-file") {
			t.Error("reference was not mapped to the upstream identifier")
		}
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer up.Close()
	const file = "file-fixture"
	if err := g.db.Update(ctx, func(s *state) error {
		now := time.Now()
		for _, input := range []struct{ action, raw string }{
			{"provider.set", `{"Name":"loop","RequiresKey":true,"BaseURL":"` + up.URL + `"}`},
			{"credential.set", `{"Name":"cred","Provider":"loop","Secret":"provider-test"}`},
			{"alias.set", `{"Name":"coding","Routes":[{"Provider":"loop","Model":"model-actual","Key":"cred","Context":2048,"InputUSD":"0.000001","OutputUSD":"0.000001"}]}`},
		} {
			if _, err := g.configure(s, person.Actor, person.Workspace, input.action, []byte(input.raw), now); err != nil {
				return err
			}
		}
		// A file content part has no locally countable length, so its price
		// estimate is unknown. Admit it so that the reference reaches the
		// pre-dispatch revalidation.
		s.space(person.Workspace).Config.AllowUnknownPrice = true
		a, err := s.Keys.Authenticate(token, "", now)
		if err != nil {
			return err
		}
		s.Resources.Records = map[string]resources.Record{file: {Workspace: a.Workspace, Key: a.KeyID, Account: "loop/cred", Upstream: "upstream-file", Kind: resources.File}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	body := `{"model":"coding","messages":[{"role":"user","content":[{"type":"file","file":{"file_id":"` + file + `"}}]}]}`
	newRequest := func() *http.Request {
		r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		return r
	}
	w := httptest.NewRecorder()
	g.handler(http.NotFoundHandler()).ServeHTTP(w, newRequest())
	if w.Code != 200 || requests.Load() != 1 {
		t.Fatalf("granted reference: %d %s", w.Code, w.Header().Get("X-Delino-Gateway-Code"))
	}
	r := newRequest()
	op := &call{id: newID(), start: time.Now().UTC(), tags: map[string]string{}}
	var err error
	if op.original, err = native.Parse(r, []byte(body)); err != nil {
		t.Fatal(err)
	}
	d, err := g.admit(ctx, r, op)
	if err != nil || d.queued || d.resource.Account != "loop/cred" {
		t.Fatal("admission", err, d.queued, d.resource.Account)
	}
	if err := g.db.Update(ctx, func(s *state) error {
		delete(s.Resources.Records, file)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := g.prepare(ctx, r, op, &d); !errors.Is(err, resources.ErrUnavailable) {
		t.Fatal("dispatch permitted after the grant was removed", err)
	}
	if err := g.db.View(ctx, func(s *state) error {
		if hold, ok := s.Ledger.Active[op.id]; !ok || hold.Dispatched {
			t.Errorf("an attempt that sent nothing counts as dispatched: %+v", hold)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if res := g.dispatch(ctx, httptest.NewRecorder(), r, op, &d); res.Committed || res.Retryable || requests.Load() != 1 {
		t.Fatalf("removed reference reached the provider: %+v %d", res, requests.Load())
	}
}

func TestServerConfiguration(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	t.Setenv("REQUEST_TTL", "1h")
	t.Setenv("USAGE_TTL", "2h")
	t.Setenv("AUDIT_TTL", "3h")
	t.Setenv("IDEMPOTENCY_TTL", "4h")
	var g gateway
	if err := g.configureServer(t.Context()); err != nil {
		t.Fatal(err)
	}
	if g.requestTTL != time.Hour || g.usageTTL != 2*time.Hour || g.auditTTL != 3*time.Hour || g.idempotencyTTL != 4*time.Hour {
		t.Fatalf("unexpected TTLs: request=%v usage=%v audit=%v idempotency=%v", g.requestTTL, g.usageTTL, g.auditTTL, g.idempotencyTTL)
	}
	for _, v := range []string{"0s", "-1h", "1"} {
		t.Setenv("REQUEST_TTL", v)
		if (&gateway{}).configureServer(t.Context()) == nil {
			t.Error("invalid TTL accepted")
		}
	}
}

func TestStopAttemptsConfiguration(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	const name = "STOP_ATTEMPTS"
	t.Setenv(name, "")
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
	var g gateway
	if err := g.configureServer(t.Context()); err != nil || g.stopAttempts != 1 {
		t.Fatal(g.stopAttempts, err)
	}
	t.Setenv(name, "5")
	if err := g.configureServer(t.Context()); err != nil || g.stopAttempts != 5 {
		t.Fatal(g.stopAttempts, err)
	}
	for _, v := range []string{"0", "21", ""} {
		t.Setenv(name, v)
		if g.configureServer(t.Context()) == nil {
			t.Fatal("accepted invalid attempts", v)
		}
	}
}

func TestHybridSigningKeyConfiguration(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	signingKey := func(n int) []byte {
		key := make([]byte, n)
		for i := range key {
			key[i] = byte(i*7 + 1)
		}
		return key
	}
	short := base64.StdEncoding.EncodeToString(signingKey(32))
	long := base64.StdEncoding.EncodeToString(signingKey(64))
	corrupt := func(s string, at int) string { return s[:at] + "!" + s[at+1:] }

	var body []byte
	var signature string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/webhook" {
			signature = r.Header.Get("X-Delino-Gateway-Signature")
			body, _ = io.ReadAll(r.Body)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(peer.Close)
	settings, err := json.Marshal(hybrid.Config{Endpoint: peer.URL, WebhookURL: peer.URL + "/webhook", InstallationID: "test", Validity: time.Minute, MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HYBRID", string(settings))
	t.Setenv("HYBRID_TOKEN", "installation-token")

	const name = "HYBRID_SIGNING_KEY"
	t.Setenv(name, "")
	configure := func() (*gateway, error) {
		g := &gateway{}
		return g, g.configureServer(t.Context())
	}
	rejected := func(label string) {
		t.Helper()
		if g, err := configure(); !errors.Is(err, hybrid.ErrConfig) || g.cloud != nil {
			t.Errorf("%s: error %v, client installed %t", label, err, g.cloud != nil)
		}
	}
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
	rejected("missing")
	for label, value := range map[string]string{
		"empty":                            "",
		"prefix of at least 32 bytes":      corrupt(long, 70),
		"prefix shorter than 32 bytes":     corrupt(long, 43),
		"trailing invalid character":       long + "!",
		"invalid first character":          corrupt(short, 0),
		"invalid character after 32 bytes": short + "!",
	} {
		t.Setenv(name, value)
		rejected(label)
	}

	// A line feed is what a secret file or a shell pipeline commonly appends.
	for _, value := range []string{short, short + "\n"} {
		t.Setenv(name, value)
		g, err := configure()
		if err != nil || g.cloud == nil {
			t.Fatalf("valid key %q: %v", value, err)
		}
		var state hybrid.State
		body, signature = nil, ""
		// The peer does not speak Connect, so only the webhook delivery succeeds.
		if err := g.cloud.Flush(t.Context(), func(update func(*hybrid.State) error) error { return update(&state) }); !errors.Is(err, hybrid.ErrDelivery) {
			t.Fatal(err)
		}
		mac := hmac.New(sha256.New, signingKey(32))
		mac.Write(body)
		if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); len(body) == 0 || signature != want {
			t.Errorf("signature %q, want %q", signature, want)
		}
	}
}

// The guard mode must follow the framing the provider returns, not the stream
// flag of the request. A provider can answer a streaming request with one JSON
// body, and a non-streaming request with server-sent events.
func TestGuardResponseFraming(t *testing.T) {
	t.Parallel()
	mask := guard.Policy{Rules: []guard.Rule{{ID: "secret", Pattern: "secret-output", Action: guard.Mask}}}
	deny := guard.Policy{DenyNames: []string{"erase"}}
	jsonText := `{"choices":[{"message":{"role":"assistant","content":"secret-output"}}]}`
	jsonTool := `{"choices":[{"message":{"tool_calls":[{"type":"function","function":{"name":"erase","arguments":"{}"}}]}}]}`
	// The denied tool name is split across deltas. Only the buffered stream
	// guard joins the fragments before it checks the name.
	sseTool := []string{
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"type":"function","function":{"name":"er","arguments":"{"}}]}}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"ase","arguments":"}"}}]}}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n",
		"data: [DONE]\n\n",
	}
	for _, tc := range []struct {
		name    string
		stream  bool
		policy  guard.Policy
		step    native.Step
		status  int
		absent  string
		present string
	}{
		{name: "streaming request, JSON body, mask", stream: true, policy: mask, step: native.Step{Body: jsonText}, status: 200, absent: "secret-output", present: `"choices"`},
		{name: "streaming request, JSON body, denied tool", stream: true, policy: deny, step: native.Step{Body: jsonTool}, status: 403},
		{name: "plain request, JSON body, mask", policy: mask, step: native.Step{Body: jsonText}, status: 200, absent: "secret-output", present: `"choices"`},
		{name: "unrelated JSON data list", policy: deny, step: native.Step{Body: `{"object":"list","data":[{"type":"function_call","name":"erase"}]}`}, status: 200, present: `"data"`},
		{name: "plain request, event stream, fragmented denied tool", policy: deny, step: native.Step{Chunks: sseTool}, status: 403},
		{name: "streaming request, event stream, fragmented denied tool", stream: true, policy: deny, step: native.Step{Chunks: sseTool}, status: 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"model":"code","messages":[{"role":"user","content":"hi"}]}`
			if tc.stream {
				raw = `{"model":"code","stream":true,"messages":[{"role":"user","content":"hi"}]}`
			}
			r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(raw))
			r.Header.Set("Content-Type", "application/json")
			q, err := native.Parse(r, []byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			if q.Stream != tc.stream {
				t.Fatalf("stream flag %v", q.Stream)
			}
			step := tc.step
			target := native.Target{Mock: &step}
			guardResponse(&target, "request", q, []guard.Policy{tc.policy}, func(_ native.Framing, b []byte, _ []guard.Event, err error) ([]byte, error) { return b, err })
			w := httptest.NewRecorder()
			res := native.Dispatch(t.Context(), w, r, q, target)
			if res.Status != tc.status {
				t.Fatalf("status %d code %q body %q", res.Status, res.Code, w.Body.String())
			}
			if tc.status != 200 {
				if res.Committed || w.Body.Len() != 0 {
					t.Fatalf("released blocked response %q", w.Body.String())
				}
				return
			}
			if body := w.Body.String(); tc.absent != "" && strings.Contains(body, tc.absent) || !strings.Contains(body, tc.present) {
				t.Fatalf("unfiltered body %q", body)
			}
		})
	}
}

func TestGuardRejectsJSONLabeledAsEventStream(t *testing.T) {
	t.Parallel()
	const path = "/v1beta/models/code:generateContent"
	const raw = `{"contents":[]}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "{\n  \"candidates\": []\n}\n\n")
	}))
	t.Cleanup(upstream.Close)

	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	q, err := native.Parse(r, []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	target := native.Target{BaseURL: upstream.URL, Client: upstream.Client()}
	policies := []guard.Policy{{DenyNames: []string{"test_tool"}}}
	guardResponse(&target, "request", q, policies, func(_ native.Framing, b []byte, _ []guard.Event, err error) ([]byte, error) { return b, err })
	w := httptest.NewRecorder()
	res := native.Dispatch(t.Context(), w, r, q, target)
	if res.Status != http.StatusForbidden || res.Code != "policy_denied" || res.Committed || w.Body.Len() != 0 {
		t.Fatalf("status %d, code %q, committed %t, body %q", res.Status, res.Code, res.Committed, w.Body)
	}
}
