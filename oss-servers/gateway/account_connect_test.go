// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
)

func TestConnectAccount(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.g.reference.current = catalog.EmbeddedReference()
	in := func(extra map[string]any) map[string]any {
		out := map[string]any{"Service": "opencode-go", "Name": "go-1", "Pool": "plans", "Secret": "secret-one", "OwnAccount": true}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	// A person can already use the endpoint under another name.
	p.must(p.bob, "provider.set", provider{Name: "my-go", BaseURL: "https://opencode.ai/inference/go/openai/", RequiresKey: true})
	// A prior release could leave an index after removing a provider.
	if err := p.s.Catalog.Sync(p.ws, "opencode-go-anthropic", []catalog.Update{{ID: "old"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	out := p.must(p.alice, "account.connect", in(nil)).(connectResult)
	if !reflect.DeepEqual(out.Providers, []connectedProvider{{"my-go", false}, {"opencode-go-anthropic", true}}) || out.Replaced ||
		out.Account.Owner != p.alice || out.Account.Provider != "my-go" || !slices.Equal(out.Account.Endpoints, []string{"opencode-go-anthropic"}) ||
		!slices.Equal(out.Pool.Members, members("go-1")) || out.Pool.Owner != p.alice {
		t.Fatalf("%+v", out)
	}
	if raw, _ := json.Marshal(out); strings.Contains(string(raw), "secret-one") {
		t.Fatal("disclosed the key")
	}
	if made := p.s.space(p.ws).Config.Providers["opencode-go-anthropic"]; made.Auth == "" || made.SessionHeader == "" || !made.ForwardUserAgent {
		t.Fatalf("%+v", made)
	}
	if _, ok := p.s.Catalog.Lookup(p.ws, "opencode-go-anthropic", "old"); ok {
		t.Fatal("a new provider inherited the removed provider's index")
	}
	// Another account serves the same alias without a change of the alias.
	p.alias(route{Pool: "plans", Model: "glm-5.3"})
	p.must(p.alice, "account.connect", in(map[string]any{"Name": "go-2"}))
	p.must(p.alice, "account.connect", in(map[string]any{"Service": "openai", "Name": "metered"}))
	if got := p.s.space(p.ws).Config.Pools["plans"].Members; !slices.Equal(got, []poolMember{{Key: "go-1"}, {Key: "go-2"}, {Key: "metered", Tier: 1}}) {
		t.Fatalf("%+v", got)
	}
	d, err := p.planToken(p.issue(p.alice, "").Token, chatOp, nil)
	if err != nil || !slices.Equal(names(d), []string{"go-1", "go-2"}) {
		t.Fatal(err, names(d), reasons(d))
	}
	if d, err := p.planToken(p.issue(p.alice, "").Token, messagesOp, nil); err != nil || d.Plan.Routes[0].Provider != "opencode-go-anthropic" {
		t.Fatal(err, reasons(d))
	}

	// The same name reconnects the account.
	before := p.s.space(p.ws).Credentials["go-1"]
	out = p.must(p.alice, "account.connect", in(map[string]any{"Service": "opencode-go-anthropic", "Secret": "new", "Tier": 2})).(connectResult)
	after := p.s.space(p.ws).Credentials["go-1"]
	if !out.Replaced || after.Revision == before.Revision || after.Provider != "my-go" || out.Pool.Members[0].Tier != 2 || len(out.Pool.Members) != 3 {
		t.Fatalf("%+v", out)
	}

	p.must(p.alice, "credential.set", map[string]any{"Name": "shared", "Provider": "my-go", "Secret": "s"})
	p.must(p.alice, "provider.set", provider{Name: "synthetic", BaseURL: "https://example.org", RequiresKey: true})
	snapshot, _ := json.Marshal(p.s)
	for _, tc := range []struct {
		actor, field string
		extra        map[string]any
	}{
		{p.alice, "/Service", map[string]any{"Service": "unknown"}},
		{p.alice, "/Service", map[string]any{"Service": "ollama"}},
		{p.alice, "/Service", map[string]any{"Service": "synthetic"}},
		{p.alice, "/OwnAccount", map[string]any{"OwnAccount": false}},
		{p.alice, "/Pool", map[string]any{"Pool": ""}},
		{p.alice, "/Tier", map[string]any{"Tier": -1}},
		{p.alice, "/Tier", map[string]any{"Tier": 101}},
		{p.alice, "/Plan/FeeUSD", map[string]any{"Plan": map[string]any{"FeeUSD": "-1"}}},
		{p.alice, "/Name", map[string]any{"Name": ""}},
		{p.alice, "/Name", map[string]any{"Name": "shared"}},
		{p.alice, "/Name", map[string]any{"Service": "groq"}},
		{p.alice, "/Secret", map[string]any{"Service": "groq", "Name": "x", "Secret": ""}},
		{p.alice, "/Ref", map[string]any{"Service": "groq", "Name": "x", "Secret": "", "Ref": "absent"}},
		{p.bob, "/Name", map[string]any{"Pool": "bobs"}},
		{p.bob, "/Pool", map[string]any{"Name": "x"}},
	} {
		if _, err := p.call(tc.actor, "account.connect", in(tc.extra)); located(err).Field != tc.field {
			t.Errorf("%v: %v %+v", tc.extra, err, located(err))
		}
		if now, _ := json.Marshal(p.s); string(now) != string(snapshot) {
			t.Fatalf("%v left a partial setup", tc.extra)
		}
	}
}

// More than one provider can have the base URL of a preset. A new one must not
// move an account or prevent a new key for it.
func TestReconnectKeepsTheProviders(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	in := func(service, name string) map[string]any {
		return map[string]any{"Service": service, "Name": name, "Pool": "mine", "Secret": "secret", "OwnAccount": true}
	}
	copied := func(from, name string) {
		next := p.s.space(p.ws).Config.Providers[from]
		next.Name = name
		p.must(p.alice, "provider.set", next)
	}
	p.must(p.alice, "account.connect", in("openai", "metered"))
	p.must(p.alice, "account.connect", in("opencode-go", "go"))
	copied("openai", "a-openai")
	copied("opencode-go", "a-go")
	copied("opencode-go-anthropic", "a-go-anthropic")
	for service, name := range map[string]string{"openai": "metered", "opencode-go": "go", "opencode-go-anthropic": "go"} {
		before := p.s.space(p.ws).Credentials[name]
		out := p.must(p.alice, "account.connect", in(service, name)).(connectResult)
		after := p.s.space(p.ws).Credentials[name]
		if !out.Replaced || after.Revision == before.Revision || !slices.Equal(after.providers(), before.providers()) {
			t.Errorf("%s: %v, want %v", service, after.providers(), before.providers())
		}
	}
	// A new account uses the same providers as the others.
	out := p.must(p.alice, "account.connect", in("opencode-go", "go-2")).(connectResult)
	if want := p.s.space(p.ws).Credentials["go"].providers(); !slices.Equal(append([]string{out.Account.Provider}, out.Account.Endpoints...), want) {
		t.Fatalf("%+v, want %v", out.Account, want)
	}
	// A new key does not remove a further provider that a direct route uses.
	p.must(p.alice, "credential.set", map[string]any{"Name": "go", "Provider": "opencode-go", "Secret": "s", "OwnAccount": true, "Endpoints": []string{"a-go", "a-go-anthropic"}})
	p.alias(route{Provider: "a-go", Key: "go", Model: "glm-5.3"})
	p.must(p.alice, "account.connect", in("opencode-go", "go"))
	if got := p.s.space(p.ws).Credentials["go"].Endpoints; !slices.Equal(got, []string{"a-go", "a-go-anthropic"}) {
		t.Fatal(got)
	}
	// An account of another service stays separate.
	if _, err := p.call(p.alice, "account.connect", in("openai", "go")); located(err).Field != "/Name" {
		t.Fatal(err, located(err))
	}
}

func TestManagedAccounts(t *testing.T) {
	t.Parallel()
	approved := func(url string) bool { return strings.HasPrefix(url, "https://opencode.ai/") }
	p := newPeople(t)
	p.g.approved = approved
	in := map[string]any{"Service": "opencode-go", "Name": "a", "Pool": "plans", "Secret": "s", "OwnAccount": true}
	p.must(p.alice, "account.connect", in)
	in["Service"], in["Name"] = "groq", "b"
	if _, err := p.call(p.alice, "account.connect", in); !errors.Is(err, errDenied) || located(err).Field != "/Service" {
		t.Fatal("registered an unapproved provider", err)
	}
	c := externalCaller{member: testMember("subject"), token: "service", approved: approved}
	for _, action := range []string{"account.connect", "pool.set", "pool.list", "pool.delete"} {
		if !c.permits(action, "w", json.RawMessage(`{"Secret":"s"}`)) || !p.g.available(action) {
			t.Error("missing on a hosted deployment", action)
		}
	}
	if raw := json.RawMessage(`{"Service":"openai","Name":"n","Pool":"p","OwnAccount":true,"Ref":"r"}`); c.permits("account.connect", "w", raw) || located(c.denial("account.connect", "w", raw)).Field != "/Ref" {
		t.Fatal("accepted a secret reference")
	}
}

// planVendor is one upstream with an OpenAI and an Anthropic base.
type planVendor struct {
	*httptest.Server
	mu      sync.Mutex
	refused map[string]int
	calls   []string
}

func newPlanVendor(t *testing.T) *planVendor {
	v := &planVendor{refused: map[string]int{}}
	v.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization")+r.Header.Get("X-Api-Key"), "Bearer ")
		v.mu.Lock()
		v.calls = append(v.calls, key+" "+r.URL.Path)
		status := v.refused[key]
		v.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if status != 0 {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(status)
		}
		if strings.HasSuffix(r.URL.Path, "/api/v1/videos") {
			_, _ = io.WriteString(w, `{"id":"upstream-`+key+`","status":"pending"}`)
			return
		}
		if strings.Contains(r.URL.Path, "/v1/responses") {
			_, _ = io.WriteString(w, `{"id":"upstream","object":"response","status":"completed","output":[]}`)
			return
		}
		_, _ = io.WriteString(w, okBody)
	}))
	t.Cleanup(v.Close)
	return v
}

func (v *planVendor) refuse(key string, status int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.refused[key] = status
}

func (v *planVendor) take() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	calls := v.calls
	v.calls = nil
	return calls
}

// ownedPool configures accounts of one person at a vendor with two bases.
func ownedPool(t *testing.T, accounts ...string) (*accountPool, *planVendor) {
	t.Helper()
	p, v := &accountPool{}, newPlanVendor(t)
	p.g, p.person, _ = operationTestDB(t)
	p.g.idempotencyTTL = 24 * time.Hour
	p.manage(t, "provider.set", map[string]any{"Name": "chat", "RequiresKey": true, "BaseURL": v.URL + "/openai", "Operations": []string{chatOp}})
	p.manage(t, "provider.set", map[string]any{"Name": "messages", "RequiresKey": true, "BaseURL": v.URL + "/anthropic", "Operations": []string{messagesOp}})
	for _, name := range []string{"chat", "messages"} {
		p.manage(t, "model.set", map[string]any{"Provider": name, "ID": "m", "Context": 100000, "InputUSD": "0.000001", "OutputUSD": "0.000001"})
	}
	for _, name := range accounts {
		p.connect(t, name)
	}
	p.manage(t, "pool.set", pool{Name: "mine", Strategy: ordered, Members: members(accounts...)})
	p.manage(t, "alias.set", alias{Name: "coding", Routes: []route{{Pool: "mine", Model: "m"}}})
	var issued struct{ Token string }
	if err := json.Unmarshal([]byte(p.manage(t, "key.issue", struct{}{})), &issued); err != nil {
		t.Fatal(err)
	}
	p.token = issued.Token
	return p, v
}

func (p *accountPool) connect(t *testing.T, name string) {
	t.Helper()
	p.manage(t, "credential.set", map[string]any{"Name": name, "Provider": "chat", "Endpoints": []string{"messages"}, "Secret": name, "OwnAccount": true})
}

func (p *accountPool) execute(t *testing.T, action string, in any) (string, error) {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req := connect.NewRequest(&v1.ExecuteRequest{Action: action, Workspace: p.person.Workspace, InputJson: string(raw)})
	req.Header().Set("Authorization", "Bearer "+p.person.Token)
	out, err := p.g.Execute(t.Context(), req)
	if err != nil {
		return "", err
	}
	return out.Msg.ResultJson, nil
}

func (p *accountPool) manage(t *testing.T, action string, in any) string {
	t.Helper()
	out, err := p.execute(t, action, in)
	if err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	return out
}

func TestPooledRequests(t *testing.T) {
	t.Parallel()
	p, v := ownedPool(t, "one", "two")
	v.refuse("one", http.StatusTooManyRequests)
	if w, _ := p.chat(t); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if got := v.take(); !slices.Equal(got, []string{"one /openai" + chatOp, "two /openai" + chatOp}) {
		t.Fatal(got)
	}
	// The limit of the account also applies to the other format of the vendor.
	body := `{"model":"coding","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
	if w, _ := p.send(t, messagesOp, body); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if got := v.take(); !slices.Equal(got, []string{"two /anthropic" + messagesOp}) {
		t.Fatal(got)
	}
	// After a refused key, the request never tries the account at its other base.
	v.refuse("two", http.StatusUnauthorized)
	w, _ := p.chat(t)
	if got := v.take(); w.Code == 200 || !slices.Equal(got, []string{"two /openai" + chatOp}) {
		t.Fatal(w.Code, got)
	}
	var list []poolInfo
	if err := json.Unmarshal([]byte(p.manage(t, "pool.list", struct{}{})), &list); err != nil {
		t.Fatal(err)
	}
	if list[0].Available != 0 || list[0].Accounts[0].Reason != "throttled" || list[0].Accounts[1].Reason != "unauthorized" || list[0].Accounts[1].LastUsed == nil || list[0].RetryAt == nil {
		t.Fatalf("%+v", list)
	}
	// A new account serves the alias at once.
	p.connect(t, "three")
	p.manage(t, "pool.set", pool{Name: "mine", Members: members("one", "two", "three")})
	if w, _ := p.chat(t); w.Code != 200 || !slices.Equal(v.take(), []string{"three /openai" + chatOp}) {
		t.Fatal(w.Code, w.Body)
	}
}

// The strategy of a pool prefers another account for the repeated request.
func TestPooledJobReplay(t *testing.T) {
	t.Parallel()
	p, v := ownedPool(t, "one", "two")
	const op = "/api/v1/videos"
	p.manage(t, "provider.set", map[string]any{"Name": "chat", "RequiresKey": true, "BaseURL": v.URL + "/openai", "Operations": []string{op}})
	p.manage(t, "pool.set", pool{Name: "mine", Strategy: balanced, Members: members("one", "two")})
	p.update(t, func(s *state) error { s.space(p.person.Workspace).Config.AllowUnknownPrice = true; return nil })
	create := func(id string) (int, string) {
		t.Helper()
		r := httptest.NewRequest("POST", op, strings.NewReader(`{"model":"coding","prompt":"hi"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+p.token)
		r.Header.Set("Idempotency-Key", id)
		w := httptest.NewRecorder()
		p.g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
		var out struct{ ID string }
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out.ID
	}
	code, first := create("a")
	if code != 200 || first == "" || !slices.Equal(v.take(), []string{"one /openai" + op}) {
		t.Fatal(code, first)
	}
	if code, again := create("a"); code != 200 || again != first || len(v.take()) != 0 {
		t.Fatal("the repeated request lost its job", code, again)
	}
	if code, _ := create("b"); code != 200 || !slices.Equal(v.take(), []string{"two /openai" + op}) {
		t.Fatal(code)
	}
	// A limit of the account does not affect a job that exists.
	p.update(t, func(s *state) error {
		c := s.space(p.person.Workspace).Credentials["one"].candidate(p.person.Workspace)
		s.Routing.ObserveResponse(c, routing.Throttled, http.Header{"Retry-After": {"600"}}, 0, time.Now(), routing.HealthConfig{})
		return nil
	})
	if code, again := create("a"); code != 200 || again != first || len(v.take()) != 0 {
		t.Fatal("a limit hid the job", code, again)
	}
	// The account must still serve the caller.
	p.update(t, func(s *state) error {
		c := s.space(p.person.Workspace).Credentials["one"]
		c.Attestation = nil
		s.space(p.person.Workspace).Credentials["one"] = c
		return nil
	})
	if code, _ := create("a"); code != http.StatusForbidden || len(v.take()) != 0 {
		t.Fatal("replayed a job of an account without its owner", code)
	}
}

// Another API base of the same account does not have the stored response.
func TestPooledResourceStaysAtItsProvider(t *testing.T) {
	t.Parallel()
	p, v := ownedPool(t, "one")
	const op = "/v1/responses"
	for _, name := range []string{"first", "second"} {
		p.manage(t, "provider.set", map[string]any{"Name": name, "RequiresKey": true, "BaseURL": v.URL + "/" + name, "Operations": []string{op}})
		p.manage(t, "model.set", map[string]any{"Provider": name, "ID": "m", "Context": 100000, "InputUSD": "0.000001", "OutputUSD": "0.000001"})
	}
	p.manage(t, "credential.set", map[string]any{"Name": "one", "Provider": "chat", "Endpoints": []string{"first", "second"}, "Secret": "one", "OwnAccount": true})
	// The price of a request that continues a stored response is not known.
	p.update(t, func(s *state) error { s.space(p.person.Workspace).Config.AllowUnknownPrice = true; return nil })
	limit := func(rpm int) {
		p.manage(t, "provider.set", map[string]any{"Name": "first", "RequiresKey": true, "BaseURL": v.URL + "/first", "Operations": []string{op}, "Limits": map[string]int{"RPM": rpm}})
	}
	create := func() string {
		t.Helper()
		w, _ := p.send(t, op, `{"model":"coding","input":"hi"}`)
		var out struct{ ID string }
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 || out.ID == "" || out.ID == "upstream" {
			t.Fatal(w.Code, w.Body, err)
		}
		return out.ID
	}
	limit(1)
	ids := []string{create(), create()}
	if got := v.take(); !slices.Equal(got, []string{"one /first" + op, "one /second" + op}) {
		t.Fatal(got)
	}
	limit(0)
	for i, want := range []string{"/first", "/second"} {
		body, _ := json.Marshal(map[string]string{"model": "coding", "input": "more", "previous_response_id": ids[i]})
		if w, _ := p.send(t, op, string(body)); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		if got := v.take(); !slices.Equal(got, []string{"one " + want + op}) {
			t.Fatalf("a response of %s: %v", want, got)
		}
	}
}

// An owner change between admission and dispatch must stop the request. Run
// with the race detector: many requests use the pool while its accounts change.
func TestPoolChangesDuringRequests(t *testing.T) {
	t.Parallel()
	p, _ := ownedPool(t, "one", "two")
	handler := p.g.handler(http.NotFoundHandler())
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 6 {
				r := httptest.NewRequest("POST", chatOp, strings.NewReader(`{"model":"coding","messages":[{"role":"user","content":"hi"}]}`))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Authorization", "Bearer "+p.token)
				handler.ServeHTTP(httptest.NewRecorder(), r)
			}
		})
	}
	wg.Go(func() {
		for i := range 6 {
			name := []string{"one", "two"}[i%2]
			if _, err := p.execute(t, "credential.revoke", nameInput{name}); err != nil {
				t.Error(err)
			}
			if _, err := p.execute(t, "credential.set", map[string]any{"Name": name, "Provider": "chat", "Endpoints": []string{"messages"}, "Secret": name, "OwnAccount": true}); err != nil {
				t.Error(err)
			}
			if _, err := p.execute(t, "pool.set", pool{Name: "mine", Members: members("one", "two")}); err != nil {
				t.Error(err)
			}
		}
	})
	wg.Wait()
	p.update(t, func(s *state) error {
		sp := s.space(p.person.Workspace)
		if err := validateSettings(sp.Config, sp, p.person.Workspace); err != nil || len(sp.Config.Pools["mine"].Members) != 2 {
			t.Errorf("%v %+v", err, sp.Config.Pools)
		}
		for id, res := range s.Ledger.Active {
			t.Errorf("request %s kept its reservation: %+v", id, res)
		}
		return nil
	})
}
