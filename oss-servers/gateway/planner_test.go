// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/guard"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/secrets"
)

func plannerFixture() (*state, keys.Access, native.Request, time.Time) {
	s := &state{}
	a := keys.Access{Workspace: "w", KeyID: "parent", Owner: "user", Limits: []keys.Limit{{Kind: "key", ID: "parent"}}}
	sp := s.space("w")
	sp.Config = settings{
		Providers: map[string]provider{"p": {Name: "p"}},
		Aliases: map[string]alias{"coding": {Name: "coding", Strategy: routing.ByCost, Routes: []route{
			{Provider: "p", Model: "large", Context: 2000, Price: metering.Price{InputUSD: "0.00001", OutputUSD: "0.00002", BytesPerToken: 1}},
			{Provider: "p", Model: "small", Context: 1000, Price: metering.Price{InputUSD: "0.000002", OutputUSD: "0.000004", BytesPerToken: 4}},
		}}},
		Keys: map[string]policy{}, Customers: map[string]policy{},
	}
	q := native.Request{Model: "coding", Operation: "/v1/chat/completions", Body: []byte(`{"prompt":"abcdefgh"}`), MaxTokens: 500}
	return s, a, q, time.Unix(1760000000, 0)
}

func TestPlanAlignedQuotesAndFallback(t *testing.T) {
	t.Parallel()
	s, a, q, now := plannerFixture()
	d, err := plan(s, a, q, nil, "", "id", "", nil, now)
	if err != nil || len(d.Plan.Routes) != 2 || d.Plan.Routes[0].Model != "small" || d.Quotes[0].Input != 2 || d.Quotes[1].Input != 8 || d.Prices[1].BytesPerToken != 1 || d.Quotes[0].Expected != 1028 || d.Quotes[0].Maximum != 2004 {
		t.Fatalf("cost rank or quote mismatch: %+v %v", d, err)
	}
	if d.Admission.Candidates[0].Account == "" || d.Admission.Candidates[0].Account != d.Plan.Routes[0].Account || d.Admission.Candidates[0].Cost != 1028 || d.Admission.Candidates[0].Tokens != 258 {
		t.Fatal(d.Admission)
	}
	next, err := plan(s, a, q, nil, "", "id", "", d.Plan.Routes[:1], now)
	if err != nil || len(next.Plan.Routes) != 1 || next.Plan.Routes[0].Model != "large" {
		t.Fatal(next, err)
	}
	s.space("w").Config.Policy.Access.Models = []string{"small"}
	if _, err := plan(s, a, q, nil, "", "id", "", d.Plan.Routes[:1], now); !errors.Is(err, routing.ErrNoRoute) {
		t.Fatal("fallback ignored live policy", err)
	}
}

func TestPlanInheritedLimitsAndPriority(t *testing.T) {
	t.Parallel()
	s, a, q, now := plannerFixture()
	cfg := &s.space("w").Config
	a.EphemeralID = "child"
	a.RunID = "leaf"
	a.Limits = append(a.Limits, keys.Limit{Kind: "ephemeral", ID: "child", Caps: keys.Caps{Requests: 1}}, keys.Limit{Kind: "run", ID: "leaf"}, keys.Limit{Kind: "run", ID: "root", Caps: keys.Caps{MicroUSD: 1600}})
	cfg.Policy.Access.CIDRs = []string{"192.0.2.0/24"}
	cfg.Keys["parent"] = policy{Access: routing.Policy{Models: []string{"small"}}, Priorities: []string{"fast"}}
	cfg.Keys["child"] = policy{Limits: ledger.Limits{Requests: 2}, Guard: guard.Policy{DenyNames: []string{"delete"}}}
	cfg.Queue.Priorities = map[string]int{"fast": 3}
	cfg.Customers["c"] = policy{Limits: ledger.Limits{Budget: 1050}}
	h := http.Header{}
	h.Set("X-Delino-Gateway-Customer", "c")
	h.Set("X-Delino-Gateway-Priority", "fast")
	if _, err := plan(s, a, q, h, "192.0.2.1", "id", "", nil, now); !errors.Is(err, errDenied) {
		t.Fatal("untrusted customer", err)
	}
	p := cfg.Keys["parent"]
	p.TrustedCustomer = true
	cfg.Keys["parent"] = p
	if _, err := plan(s, a, q, h, "203.0.113.20", "id", "", nil, now); !errors.Is(err, routing.ErrNoRoute) {
		t.Fatal("IP bypass", err)
	}
	d, err := plan(s, a, q, h, "192.0.2.1", "id", "", nil, now)
	if err != nil || len(d.Plan.Routes) != 1 || len(d.Guards) != 1 {
		t.Fatal(d, err)
	}
	if _, err := s.Ledger.Admit(d.Admission, now); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"w/workspace/w", "w/customer/c", "w/key/parent", "w/ephemeral/child", "w/run/leaf", "w/run/root", "w/provider/p"} {
		if account := s.Ledger.Accounts[id]; account == nil || account.Reserved != 1028 {
			t.Fatal(id, account)
		}
	}
	d.Admission.ID = "second"
	d.Admission.Priority = "denied"
	if _, err := s.Ledger.Admit(d.Admission, now); !errors.Is(err, ledger.ErrPriority) {
		t.Fatal(err)
	}
	d.Admission.Priority = ""
	if _, err := s.Ledger.Admit(d.Admission, now); !errors.Is(err, ledger.ErrBudget) {
		t.Fatal(err)
	}
}

func TestPlanCredentialAndCapability(t *testing.T) {
	t.Parallel()
	s, a, q, now := plannerFixture()
	sp := s.space("w")
	sp.Credentials["blue"] = credential{Name: "blue", Provider: "p", Account: "acct", Value: secrets.Credential{Ciphertext: []byte{1}}, Keys: []string{"parent"}}
	routes := sp.Config.Aliases["coding"].Routes
	routes[0].Key = "blue"
	routes[0].Features = []string{"image", "structured", "stream", "tools", "reasoning"}
	q.Stream, q.Images, q.Structured, q.Tools, q.Reasoning = true, true, true, true, true
	choose := func(account string) (decision, error) { return plan(s, a, q, nil, "", "id", account, nil, now) }
	d, err := choose("p/acct")
	if err != nil || len(d.Plan.Routes) != 1 || d.Plan.Routes[0].Key != "blue" || len(d.Admission.Candidates[0].Scopes) != 4 {
		t.Fatal(d, err)
	}
	if _, err := choose("p/other"); !errors.Is(err, routing.ErrNoRoute) {
		t.Fatal("account mismatch", err)
	}
	k := sp.Credentials["blue"]
	k.Status.Record(now, secrets.ErrUnavailable)
	sp.Credentials["blue"] = k
	if _, err := choose(""); !errors.Is(err, routing.ErrNoRoute) {
		t.Fatal("failed key", err)
	}
	now = now.Add(time.Minute)
	routes[0].Context = 505
	if _, err := choose(""); !errors.Is(err, routing.ErrNoRoute) {
		t.Fatal("context overflow", err)
	}
	routes[0].Context = 508
	if _, err := choose(""); err != nil {
		t.Fatal(err)
	}
	s.Routing.UpdateQuota(d.Plan.Routes[0], http.Header{"X-Ratelimit-Remaining-Tokens": {"507"}}, now)
	if _, err := choose(""); !errors.Is(err, routing.ErrNoRoute) {
		t.Fatal("quota", err)
	}
}

func TestPlanModelAndOperation(t *testing.T) {
	t.Parallel()
	s, a, q, now := plannerFixture()
	sp := s.space("w")
	sp.Config.DefaultAlias = "coding"
	q.Model = ""
	q.Operation = "/v1/embeddings"
	if _, err := plan(s, a, q, nil, "", "id", "", nil, now); !errors.Is(err, routing.ErrNoRoute) {
		t.Fatal(err)
	}
	sp.Config.Providers["p"] = provider{Name: "p", Operations: []string{q.Operation}}
	sp.Config.Aliases["coding"] = alias{Name: "coding", Routes: []route{{Provider: "p", Model: "fresh"}}}
	q.MaxTokens = 0
	m := catalog.Update{ID: "fresh", InputUSD: "0.00001", Context: 1024}
	if err := s.Catalog.Sync("w", "p", []catalog.Update{m}, now); err != nil {
		t.Fatal(err)
	}
	d, err := plan(s, a, q, nil, "", "id", "", nil, now)
	if err != nil || d.Quotes[0].Expected != 20 {
		t.Fatal(d, err)
	}
	m.RetiresAt = &now
	if err := s.Catalog.Sync("w", "p", []catalog.Update{m}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := plan(s, a, q, nil, "", "id", "", nil, now); !errors.Is(err, routing.ErrNoRoute) {
		t.Fatal("retired", err)
	}
	sp.Config.Providers["p"] = provider{Name: "p", Mock: true}
	q.Stream = true
	d, err = plan(s, a, q, nil, "", "id", "", nil, now)
	if err != nil || !d.Quotes[0].Known || d.Quotes[0].Expected != 0 || !d.Plan.Routes[0].Local {
		t.Fatal(d, err)
	}
	sp.Config.Providers["p"] = provider{Name: "p"}
	q.Operation = "/v1/chat/completions"
	if _, err := plan(s, a, q, nil, "", "id", "", d.Plan.Routes, now); !errors.Is(err, routing.ErrInvalidAlias) {
		t.Fatal("mock escaped", err)
	}
}

func TestSimulationNeverDispatches(t *testing.T) {
	t.Parallel()
	s, _, _, now := plannerFixture()
	session, err := s.Identity.Bootstrap("user@example.net", "example test password", now)
	if err != nil {
		t.Fatal(err)
	}
	ws := session.Workspace
	s.Spaces[ws] = s.Spaces["w"]
	key, err := s.Keys.Execute(session.Actor, ws, "key.issue", json.RawMessage("{}"), now)
	if err != nil {
		t.Fatal(err)
	}
	g := gateway{}
	in, _ := json.Marshal(map[string]any{"Key": key.(keys.Issued).KeyID, "Model": "coding", "Text": "private content", "MaxTokens": 20})
	before, _ := json.Marshal(s)
	out, err := g.simulate(s, session.Actor, ws, "estimate", in, now)
	if err != nil || out.(routePreview).Selected != 0 {
		t.Fatal(out, err)
	}
	after, _ := json.Marshal(s)
	shown, _ := json.Marshal(out)
	if string(before) != string(after) || strings.Contains(string(shown), "private content") {
		t.Fatal("mutated state or returned content")
	}
	s.Spaces[ws].Config.Policy.Limits.Budget = 1
	out, err = g.simulate(s, session.Actor, ws, "simulate", in, now)
	if err != nil || out.(routePreview).Denial != ledger.ErrBudget.Error() {
		t.Fatal(out, err)
	}
	s.Spaces[ws].Config.Policy.Guard.Rules = []guard.Rule{{ID: "deny", Pattern: "private", Action: guard.Block}}
	out, err = g.simulate(s, session.Actor, ws, "simulate", in, now)
	if err != nil || out.(routePreview).Denial != "guard_denied" {
		t.Fatal(out, err)
	}
	// A content rule cannot inspect audio output, also when no text matches.
	s.Spaces[ws].Config.Policy.Guard.Rules = []guard.Rule{{ID: "deny", Pattern: "absent", Action: guard.Block}}
	s.Spaces[ws].Config.Policy.Limits.Budget = 0
	s.Spaces[ws].Config.AllowUnknownPrice = true
	audio, _ := json.Marshal(map[string]any{"Key": key.(keys.Issued).KeyID, "Model": "coding", "Body": map[string]any{"model": "coding", "modalities": []string{"text", "audio"}, "messages": []map[string]string{{"role": "user", "content": "hello"}}}})
	out, err = g.simulate(s, session.Actor, ws, "simulate", audio, now)
	if err != nil || out.(routePreview).Denial != "guard_denied" {
		t.Fatal(out, err)
	}
	if _, err := g.simulate(s, session.Actor, "w", "estimate", in, now); !errors.Is(err, errDenied) {
		t.Fatal("cross workspace", err)
	}
	// A native request body without a model previews the workspace default alias.
	s.Spaces[ws].Config.Policy.Guard.Rules = nil
	s.Spaces[ws].Config.DefaultAlias = "coding"
	nativeBody, _ := json.Marshal(map[string]any{
		"Key": key.(keys.Issued).KeyID, "Path": "/v1/chat/completions",
		"Body": map[string]any{"messages": []map[string]string{{"role": "user", "content": "default alias"}}},
	})
	out, err = g.simulate(s, session.Actor, ws, "estimate", nativeBody, now)
	if err != nil || out.(routePreview).Selected != 0 {
		t.Fatal(out, err)
	}
}

func TestPlanSelectionRule(t *testing.T) {
	t.Parallel()
	s, a, q, now := plannerFixture()
	cfg := &s.space("w").Config
	alias := cfg.Aliases["coding"]
	alias.Rules = []routing.Rule{{Name: "development", Model: "large", Keywords: []string{"coding"}}}
	cfg.Aliases["coding"] = alias
	q.Body = []byte(`{"model":"coding","messages":[{"role":"user","content":"ordinary"}]}`)
	d, err := plan(s, a, q, nil, "", "id", "", nil, now)
	if err != nil || d.Plan.Rule != "" || d.Plan.Routes[0].Model != "small" {
		t.Fatal(d, err)
	}
	q.Body = []byte(`{"model":"coding","messages":[{"role":"user","content":[{"type":"text","text":"coding question"}]}]}`)
	d, err = plan(s, a, q, nil, "", "id", "", nil, now)
	if err != nil || d.Plan.Rule != "development" || d.Plan.Routes[0].Model != "large" {
		t.Fatal(d, err)
	}
}

func TestPlanUnknownPriceAndDelegation(t *testing.T) {
	t.Parallel()
	s, a, q, now := plannerFixture()
	cfg := &s.space("w").Config
	cfg.Aliases["coding"] = alias{Name: "coding", Routes: []route{{Provider: "p", Model: "unknown", Context: 5000}}}
	d, err := plan(s, a, q, nil, "", "id", "", nil, now)
	if err != nil || d.Quotes[0].Known {
		t.Fatal(d, err)
	}
	if _, err = s.Ledger.Admit(d.Admission, now); !errors.Is(err, ledger.ErrUnknownPrice) {
		t.Fatal(err)
	}
	cfg.AllowUnknownPrice = true
	d, err = plan(s, a, q, nil, "", "id", "", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Ledger.Admit(d.Admission, now); err != nil {
		t.Fatal(err)
	}
	a.Models = []string{}
	if _, err = plan(s, a, q, nil, "", "id", "", nil, now); !errors.Is(err, routing.ErrNoRoute) {
		t.Fatal("allowlist bypass", err)
	}
}

func TestPlanGeminiBatchEmbedReservation(t *testing.T) {
	t.Parallel()
	s, a, q, now := plannerFixture()
	q.Operation = "/v1beta/models/{model}:batchEmbedContents"
	q.MaxTokens = 0
	q.Body = []byte(`{"requests":[{"model":"models/coding","content":{"parts":[{"text":"abcdefgh"}]}},{"content":{"parts":[{"text":"abcdefgh"}]}}]}`)
	s.space("w").Config.Providers["p"] = provider{Name: "p", Operations: []string{q.Operation}}
	d, err := plan(s, a, q, nil, "", "id", "", nil, now)
	if err != nil || d.Plan.Routes[0].Model != "small" || d.Quotes[0].Input != 4 || d.Quotes[0].Expected != 8 || d.Quotes[0].Maximum != 8 {
		t.Fatalf("batch embedding quote: %+v %v", d, err)
	}
	if c := d.Admission.Candidates[0]; c.Cost != 8 || c.Tokens != 4 {
		t.Fatalf("batch embedding reservation: %+v", c)
	}
}

// A single embedContent body reserves the same tokens and cost as its
// batch-item form, and attachment content is unpriced.
func TestPlanGeminiEmbedContentReservation(t *testing.T) {
	t.Parallel()
	s, a, _, now := plannerFixture()
	const path = "/v1beta/models/coding:embedContent"
	s.space("w").Config.Providers["p"] = provider{Name: "p", Operations: []string{"/v1beta/models/{model}:embedContent"}}
	parse := func(body string) native.Request {
		q, err := native.Parse(httptest.NewRequest("POST", path, strings.NewReader(body)), []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	q := parse(`{"model":"models/coding","content":{"parts":[{"text":"abcdefgh"}]},"title":"abcd"}`)
	d, err := plan(s, a, q, nil, "", "id", "", nil, now)
	if err != nil || d.Plan.Routes[0].Model != "small" || d.Quotes[0].Input != 3 {
		t.Fatalf("embedding quote: %+v %v", d, err)
	}
	if c := d.Admission.Candidates[0]; c.Cost != 6 || c.Tokens != 3 || c.UnknownPrice {
		t.Fatalf("embedding reservation: %+v", c)
	}
	s.space("w").Config.AllowUnknownPrice = true
	d, err = plan(s, a, parse(`{"content":{"parts":[{"inlineData":{"mimeType":"audio/mpeg","data":"AAAA"}}]}}`), nil, "", "id", "", nil, now)
	if err != nil || !d.Admission.Candidates[0].UnknownPrice {
		t.Fatalf("attachment reservation: %+v %v", d, err)
	}
}

func TestPlanGeminiBatchEmbedSelectionRule(t *testing.T) {
	t.Parallel()
	s, a, q, now := plannerFixture()
	cfg := &s.space("w").Config
	alias := cfg.Aliases["coding"]
	alias.Rules = []routing.Rule{{Name: "development", Model: "large", Keywords: []string{"coding"}}}
	cfg.Aliases["coding"] = alias
	q.Operation = "/v1beta/models/{model}:batchEmbedContents"
	q.MaxTokens = 0
	cfg.Providers["p"] = provider{Name: "p", Operations: []string{q.Operation}}
	// The item model names the alias, so the rule must not match on it.
	q.Body = []byte(`{"requests":[{"model":"models/coding","content":{"parts":[{"text":"ordinary"}]},"taskType":"RETRIEVAL_DOCUMENT"}]}`)
	d, err := plan(s, a, q, nil, "", "id", "", nil, now)
	if err != nil || d.Plan.Rule != "" || d.Plan.Routes[0].Model != "small" || d.Request.Text != "ordinary" {
		t.Fatal(d, err)
	}
	q.Body = []byte(`{"requests":[{"content":{"parts":[{"text":"ordinary"}]}},{"model":"models/coding","content":{"parts":[{"text":"coding question"}]}}]}`)
	d, err = plan(s, a, q, nil, "", "id", "", nil, now)
	if err != nil || d.Plan.Rule != "development" || d.Plan.Routes[0].Model != "large" || d.Request.Complexity == 0 {
		t.Fatal(d, err)
	}
}

func TestPlanGeminiBatchEmbedContextPerItem(t *testing.T) {
	t.Parallel()
	s, a, q, now := plannerFixture()
	q.Operation = "/v1beta/models/{model}:batchEmbedContents"
	q.MaxTokens = 0
	s.space("w").Config.Providers["p"] = provider{Name: "p", Operations: []string{q.Operation}}
	item := `{"content":{"parts":[{"text":"` + strings.Repeat("a", 2400) + `"}]}}`
	// Each item uses 600 of the 1000 small tokens and 2400 of the 2000 large
	// tokens. The 1800-token batch total must not exceed the small context.
	q.Body = []byte(`{"requests":[` + item + `,` + item + `,` + item + `]}`)
	d, err := plan(s, a, q, nil, "", "id", "", nil, now)
	if err != nil || len(d.Plan.Routes) != 1 || d.Plan.Routes[0].Model != "small" || d.Quotes[0].Input != 1800 || d.Quotes[0].ContextInput != 600 {
		t.Fatalf("batch context: %+v %v", d, err)
	}
	if c := d.Admission.Candidates[0]; c.Tokens != 1800 {
		t.Fatalf("batch reservation must keep the total: %+v", c)
	}
	if len(d.Plan.Denied) != 1 || d.Plan.Denied[0].Model != "large" || d.Plan.Denied[0].Reasons[0] != "context_limit" {
		t.Fatalf("oversized item: %+v", d.Plan.Denied)
	}
	// One item larger than every context window still denies every route.
	q.Body = []byte(`{"requests":[` + item + `,{"content":{"parts":[{"text":"` + strings.Repeat("a", 8400) + `"}]}}]}`)
	if _, err := plan(s, a, q, nil, "", "id", "", nil, now); !errors.Is(err, routing.ErrNoRoute) {
		t.Fatal("oversized batch item", err)
	}
}

func TestSelectionTextGeminiCountTokens(t *testing.T) {
	t.Parallel()
	flat := `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`
	wrapped := `{"generateContentRequest":{"model":"models/code","contents":[{"role":"user","parts":[{"text":"hello"}]}]}}`
	if got := selectionText([]byte(wrapped)); got != "hello" || got != selectionText([]byte(flat)) {
		t.Fatal(got)
	}
}
