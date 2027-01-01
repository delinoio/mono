// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

type fakeCall struct {
	action, input string
}

// fakeGateway answers actions from a table and records the calls.
type fakeGateway struct {
	t       *testing.T
	answers map[string]func(input map[string]any) (any, error)
	calls   []fakeCall
}

func (g *fakeGateway) Call(_ context.Context, action string, input, result any) error {
	raw, err := json.Marshal(input)
	if err != nil {
		g.t.Fatal(err)
	}
	g.calls = append(g.calls, fakeCall{action, string(raw)})
	answer := g.answers[action]
	if answer == nil {
		g.t.Fatalf("unexpected action %s", action)
	}
	var fields map[string]any
	_ = json.Unmarshal(raw, &fields)
	value, err := answer(fields)
	if err != nil || result == nil {
		return err
	}
	raw, err = json.Marshal(value)
	if err != nil {
		g.t.Fatal(err)
	}
	return json.Unmarshal(raw, result)
}

func (g *fakeGateway) count(action string) int {
	n := 0
	for _, c := range g.calls {
		if c.action == action {
			n++
		}
	}
	return n
}

func always(value any) func(map[string]any) (any, error) {
	return func(map[string]any) (any, error) { return value, nil }
}

func refuse(code string) func(map[string]any) (any, error) {
	return func(map[string]any) (any, error) { return nil, &Problem{Code: code, Message: "No."} }
}

var at = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

type object = map[string]any

func newFake(t *testing.T) (*fakeGateway, *Connector) {
	g := &fakeGateway{t: t}
	g.answers = map[string]func(object) (any, error){
		"catalog.search": always([]object{
			{"ID": "opencode-go", "Name": "OpenCode Go", "BaseURL": "https://a.example/go", "RequiresKey": true, "Kind": "subscription", "Service": "opencode-go", "KeyURL": "https://a.example/keys", "References": object{"Usage": "https://a.example/usage", "Policy": "javascript:alert(1)"}},
			{"ID": "opencode-go-anthropic", "Name": "OpenCode Go", "BaseURL": "https://a.example/go2", "RequiresKey": true, "Service": "opencode-go"},
			{"ID": "plain", "Name": "Plain", "BaseURL": "https://b.example", "RequiresKey": true},
			{"ID": "openrouter", "Name": "OpenRouter", "BaseURL": "https://openrouter.ai/api", "RequiresKey": true},
			{"ID": "local", "Name": "Local", "BaseURL": "http://localhost"},
			{"ID": "listed", "Name": "Listed"},
		}),
		"account.connect": func(in object) (any, error) {
			return object{"Account": object{"Provider": in["Service"], "Status": object{"LastAttempt": at}}, "Pool": object{}}, nil
		},
		"account.usage": always(object{"Accounts": []object{}}),
		"provider.list": always([]object{}),
		"model.list":    always([]object{}),
		"alias.list":    always([]object{}),
	}
	return g, &Connector{Caller: g, pause: func(context.Context, time.Duration) error { return nil }}
}

func codes(steps []Step) []StepCode {
	out := []StepCode{}
	for _, s := range steps {
		out = append(out, s.Code)
	}
	return out
}

func TestLookup(t *testing.T) {
	t.Parallel()
	g, _ := newFake(t)
	s, err := Lookup(t.Context(), g, "opencode-go")
	if err != nil || !s.Subscription || !s.Reports || s.KeyURL != "https://a.example/keys" || s.PolicyURL != "" {
		t.Fatalf("%+v %v", s, err)
	}
	if list, err := Services(t.Context(), g, ""); err != nil || len(list) != 3 {
		t.Fatal(list, err)
	}
	for _, name := range []string{"listed", "local", "open"} {
		var p *Problem
		if _, err := Lookup(t.Context(), g, name); !errors.As(err, &p) || p.Code != "not_found" || !strings.Contains(p.Hint, "opencode-go") {
			t.Fatal(name, err)
		}
	}
}

// A login can manage keys without the permission to view the workspace.
func TestLookupWithoutViewPermission(t *testing.T) {
	t.Parallel()
	g, k := newFake(t)
	for _, action := range []string{"catalog.search", "account.usage", "provider.list", "model.list", "alias.list"} {
		g.answers[action] = refuse("permission_denied")
	}
	s, err := Lookup(t.Context(), g, "opencode-go")
	if err != nil || s.ID != "opencode-go" || !s.Subscription || s.KeyURL == "" || s.PolicyURL == "" {
		t.Fatalf("%+v %v", s, err)
	}
	// The gateway can know a service that this program does not.
	if s, err := Lookup(t.Context(), g, "newer-service"); err != nil || s.ID != "newer-service" || s.KeyURL != "" {
		t.Fatalf("%+v %v", s, err)
	}
	results := []Result{k.Connect(t.Context(), s, "p", account(g, "a"))}
	k.Check(t.Context(), results, true)
	if results[0].Status != Unverified || g.count("account.connect") != 1 {
		t.Fatalf("%+v", results[0])
	}
	g.answers["catalog.search"] = refuse("unavailable")
	if _, err := Lookup(t.Context(), g, "opencode-go"); err == nil {
		t.Fatal("hid a failure of the gateway")
	}
}

func TestModelStep(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		providers func(object) (any, error)
		sync      string
		text      string
	}{
		"indexed":           {always([]object{{"Name": "other"}, {"Name": "second", "Operations": []string{chatOperation, modelsOperation}}}), "second", "next model sync"},
		"without an index":  {always([]object{{"Name": "first", "Operations": []string{chatOperation}}, {"Name": "second"}}), "", "model.set"},
		"unknown providers": {refuse("permission_denied"), "", "model.set"},
	} {
		g, k := newFake(t)
		g.answers["account.usage"] = always(object{"Accounts": []object{{"Key": "a", "Providers": []string{"first", "second"}, "Status": "active", "Details": object{}}}})
		g.answers["provider.list"] = tc.providers
		reports, err := k.Accounts(t.Context(), "a")
		if err != nil || len(reports) != 1 {
			t.Fatal(name, err)
		}
		step := reports[0].NextSteps[0]
		if step.Code != StepModels || !strings.Contains(step.Text, tc.text) || strings.Contains(step.Text, "next model sync") != (tc.sync != "") ||
			!strings.Contains(step.Command, tc.sync) || (step.Command == "") != (tc.sync == "") {
			t.Errorf("%s: %+v", name, step)
		}
	}
}

func account(g *fakeGateway, name string) Account {
	key, err := NewSecret(testKey + name)
	if err != nil {
		g.t.Fatal(err)
	}
	return Account{Name: name, Key: key}
}

func TestConnectSendsTheKeyOnce(t *testing.T) {
	t.Parallel()
	g, k := newFake(t)
	service, _ := Lookup(t.Context(), g, "opencode-go")
	r := k.Connect(t.Context(), service, "plans", account(g, "go-1"))
	if r.Status != Unverified || !slices.Equal(r.Providers, []string{"opencode-go"}) {
		t.Fatalf("%+v", r)
	}
	polls := 0
	g.answers["account.usage"] = func(object) (any, error) {
		polls++
		row := object{"Key": "go-1", "Providers": []string{"opencode-go"}, "Pools": []string{"plans"}, "Status": "unknown",
			// The report of a plan is better evidence than its model list.
			"Details": object{"ModelListAt": at.Add(time.Second)}}
		if polls > 1 {
			row["Status"] = "active"
			row["Details"] = object{"Windows": []object{{"Kind": "monthly", "Source": "official", "ObservedAt": at.Add(time.Second)}}}
		}
		return object{"Accounts": []object{row}}, nil
	}
	g.answers["model.list"] = always([]object{
		{"ID": "it's", "Provider": "opencode-go", "InputUSD": "1"}, {"ID": "a", "Provider": "opencode-go"},
		{"ID": "old", "Provider": "opencode-go", "Stale": true}, {"ID": "b", "Provider": "other", "Review": object{"Kept": false}},
	})
	results := []Result{r}
	k.Commands = Commands{Cloud: true, Workspace: "w"}
	k.Check(t.Context(), results, true)
	r = results[0]
	if r.Status != Connected || r.CheckedBy != ByUsageReport || *r.Overview.Models != 2 || r.Overview.UnpricedModels != 1 || !slices.Equal(r.Overview.ModelNames, []string{"it's", "a"}) {
		t.Fatalf("%+v %+v", r, r.Overview)
	}
	if want := []StepCode{StepRoute, StepPrices, StepPlan}; !slices.Equal(codes(r.NextSteps), want) {
		t.Fatal(codes(r.NextSteps))
	}
	// A provider chooses the model name, so the command must quote it.
	if want := `printf '%s\n' '{"Name":"coding","Routes":[{"Model":"it'\''s","Pool":"plans"}]}' | delino-gateway cloud rpc alias.set --input - --workspace 'w'`; r.NextSteps[0].Command != want {
		t.Fatal(r.NextSteps[0].Command)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), testKey) || g.count("account.connect") != 1 {
		t.Fatal(string(raw))
	}
	for _, c := range g.calls {
		if strings.Contains(c.input, testKey) != (c.action == "account.connect") {
			t.Fatal(c.action)
		}
	}
}

func TestCheckOutcomes(t *testing.T) {
	t.Parallel()
	row := func(name, provider, status string, listed any) object {
		return object{"Key": name, "Providers": []string{provider}, "Pools": []string{}, "Status": status, "Details": object{"ModelListAt": listed}}
	}
	for _, tc := range []struct {
		name, service, status string
		listed                any
		want                  Status
		by                    Evidence
	}{
		{"model list", "plain", "unknown", at.Add(time.Second), Connected, ByModelList},
		{"old model list", "plain", "unknown", at, Unverified, Unchecked},
		{"no model list with this key", "plain", "unknown", nil, Unverified, Unchecked},
		{"public index", "openrouter", "unknown", at.Add(time.Second), Unverified, Unchecked},
		{"plan without a report", "opencode-go", "unknown", at.Add(time.Second), Connected, ByModelList},
		{"rejected", "opencode-go", "reconnect_needed", nil, Rejected, ByUsageReport},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, k := newFake(t)
			g.answers["account.usage"] = always(object{"Accounts": []object{row("a", tc.service, tc.status, tc.listed)}})
			service, _ := Lookup(t.Context(), g, tc.service)
			results := []Result{k.Connect(t.Context(), service, "p", account(g, "a"))}
			k.Check(t.Context(), results, true)
			if results[0].Status != tc.want || results[0].CheckedBy != tc.by {
				t.Fatalf("%+v", results[0])
			}
			if slices.Contains(codes(results[0].NextSteps), StepVerify) != (tc.want == Unverified) || slices.Contains(codes(results[0].NextSteps), StepReconnect) != (tc.want == Rejected) {
				t.Fatal(results[0].NextSteps)
			}
			if g.count("account.usage") > len(checkPauses)+1 {
				t.Fatal("too many audited calls")
			}
		})
	}
	// The list of another key of the same provider proves nothing.
	g, k := newFake(t)
	g.answers["account.usage"] = always(object{"Accounts": []object{row("a", "plain", "unknown", nil), row("b", "plain", "unknown", at.Add(time.Second))}})
	service, _ := Lookup(t.Context(), g, "plain")
	results := []Result{k.Connect(t.Context(), service, "p", account(g, "a")), k.Connect(t.Context(), service, "p", account(g, "b"))}
	k.Check(t.Context(), results, true)
	if results[0].Status != Unverified || results[1].Status != Connected {
		t.Fatalf("%+v", results)
	}
}

// An ended context stops the default pause before the first wait, without
// reading new evidence.
func TestCheckWithDefaultPauseStopsWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	g, k := newFake(t)
	g.answers["account.usage"] = always(object{"Accounts": []object{
		{"Key": "a", "Providers": []string{"plain"}, "Pools": []string{}, "Status": "unknown", "Details": object{"ModelListAt": at.Add(time.Second)}},
	}})
	service, _ := Lookup(t.Context(), g, "plain")
	results := []Result{k.Connect(t.Context(), service, "p", account(g, "a"))}
	k.pause = nil // The default pause is backoff.Sleep.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	k.Check(ctx, results, true)
	if elapsed := time.Since(start); elapsed >= checkPauses[0] {
		t.Fatalf("Check waited %s with an ended context", elapsed)
	}
	if results[0].Status != Unverified || results[0].CheckedBy != Unchecked {
		t.Fatalf("observed after the context ended: %+v", results[0])
	}
}

func TestConnectFailures(t *testing.T) {
	t.Parallel()
	g, k := newFake(t)
	service, _ := Lookup(t.Context(), g, "plain")
	g.answers["account.connect"] = refuse("invalid_argument")
	r := k.Connect(t.Context(), service, "p", account(g, "a"))
	if r.Status != Failed || r.Error.Code != "invalid_argument" || len(r.NextSteps) != 0 || !strings.HasPrefix(r.Failure(), "The gateway saved nothing.") {
		t.Fatalf("%+v", r)
	}
	// The outcome of a lost answer is not known.
	g.answers["account.connect"] = func(object) (any, error) { return nil, errors.New("connection lost") }
	r = k.Connect(t.Context(), service, "p", account(g, "a"))
	if r.Status != Failed || !slices.Equal(codes(r.NextSteps), []StepCode{StepRetry}) {
		t.Fatalf("%+v", r)
	}
	// Such a code also stands for an answer that was cut off after the commit.
	g.answers["account.connect"] = refuse("unknown")
	if r := k.Connect(t.Context(), service, "p", account(g, "a")); !slices.Equal(codes(r.NextSteps), []StepCode{StepRetry}) || !strings.HasPrefix(r.Failure(), "It is not known") {
		t.Fatalf("%+v", r)
	}
	// Only this process had a key from a sign-in, so somebody must delete it.
	issued := account(g, "a")
	issued.Issued = true
	if r := k.Connect(t.Context(), service, "p", issued); !slices.Equal(codes(r.NextSteps), []StepCode{StepRetry, StepCleanUp}) || !strings.Contains(r.NextSteps[1].Text, openRouterSettings) {
		t.Fatalf("%+v", r)
	}
	g.answers["account.connect"] = refuse("permission_denied")
	if r := k.Connect(t.Context(), service, "p", issued); !slices.Equal(codes(r.NextSteps), []StepCode{StepCleanUp}) {
		t.Fatalf("%+v", r)
	}
	before := len(g.calls)
	k.Check(t.Context(), []Result{r}, true)
	if len(g.calls) != before {
		t.Fatal("checked an account that does not exist")
	}
	// The account stays saved when its status is not readable.
	g.answers["account.connect"] = always(object{"Account": object{"Provider": "plain"}})
	g.answers["account.usage"] = refuse("permission_denied")
	results := []Result{k.Connect(t.Context(), service, "p", account(g, "a"))}
	k.Check(t.Context(), results, true)
	if results[0].Status != Unverified || !slices.Equal(codes(results[0].NextSteps), []StepCode{StepRetry}) {
		t.Fatalf("%+v", results[0])
	}
}

func TestReconnect(t *testing.T) {
	t.Parallel()
	g, k := newFake(t)
	k.Commands = Commands{Cloud: true, URL: "https://gateway.example.test", Workspace: "plans"}
	g.answers["account.usage"] = always(object{"Accounts": []object{
		{"Key": "go-1", "Providers": []string{"mine", "mine-2"}, "Pools": []string{"plans"}, "Status": "reconnect_needed", "Details": object{}},
		{"Key": "strange", "Providers": []string{"mine"}, "Status": "active"},
	}})
	g.answers["provider.list"] = always([]object{{"Name": "mine", "BaseURL": "https://a.example/go/"}})
	g.answers["credential.set"] = always(object{"Provider": "mine", "Endpoints": []string{"mine-2"}})
	reports, err := k.Accounts(t.Context(), "go-1")
	const command = "delino-gateway account reconnect 'go-1' --cloud --url 'https://gateway.example.test' --workspace 'plans'"
	if err != nil || len(reports) != 1 || len(reports[0].NextSteps) == 0 {
		t.Fatalf("account report = %+v, %v", reports, err)
	}
	if step := reports[0].NextSteps[0]; step.Code != StepReconnect || step.Command != command ||
		!strings.Contains(step.Text, "If the gateway asks you to confirm the account again, read the provider's policy and add --own-account yourself") {
		t.Fatalf("reconnect step = %+v", step)
	}
	target, err := k.Find(t.Context(), "go-1")
	if err != nil || target.Service.ID != "opencode-go" {
		t.Fatalf("%+v %v", target, err)
	}
	if _, err := k.Find(t.Context(), "strange"); err == nil {
		t.Fatal("found the account of another person")
	}
	r := k.Reconnect(t.Context(), target, account(g, "x"), false)
	if r.Status != Unverified || !r.Replaced || r.Name != "go-1" || !slices.Equal(r.Providers, []string{"mine", "mine-2"}) {
		t.Fatalf("%+v", r)
	}
	// The command must never add the statement of the person by itself.
	if last := g.calls[len(g.calls)-1]; last.action != "credential.set" || strings.Contains(last.input, "OwnAccount") {
		t.Fatal(last.action)
	}
	k.Reconnect(t.Context(), target, account(g, "x"), true)
	if last := g.calls[len(g.calls)-1]; !strings.Contains(last.input, `"OwnAccount":true`) {
		t.Fatal("lost the statement")
	}
}

func TestProbeOfARejectedKey(t *testing.T) {
	t.Parallel()
	g, k := newFake(t)
	k.Commands = Commands{URL: "http://127.0.0.1:8080", Workspace: "test"}
	status, answer := "active", 401
	g.answers["account.usage"] = func(object) (any, error) {
		return object{"Accounts": []object{{"Key": "a", "Providers": []string{"plain"}, "Pools": []string{}, "Status": status, "Details": object{}}}}, nil
	}
	g.answers["provider.list"] = always([]object{{"Name": "plain", "BaseURL": "https://b.example"}})
	g.answers["model.list"] = always([]object{{"ID": "m", "Provider": "plain", "InputUSD": "1", "OutputUSD": "1"}})
	g.answers["alias.set"], g.answers["alias.delete"], g.answers["key.revoke"] = always(true), always(true), always(true)
	g.answers["key.issue"] = always(object{"KeyID": "k", "Token": "dgv_t"})
	g.answers["playground"] = func(object) (any, error) {
		if answer != 200 {
			status = "reconnect_needed"
		} else {
			status = "active"
		}
		return []object{{"Status": answer}}, nil
	}
	service, _ := Lookup(t.Context(), g, "plain")
	results := []Result{k.Connect(t.Context(), service, "p", account(g, "a"))}
	k.Check(t.Context(), results, true)
	k.Test(t.Context(), &results[0], "")
	r := results[0]
	const command = "delino-gateway account reconnect 'a' --url 'http://127.0.0.1:8080' --workspace 'test'"
	if r.Status != Rejected || r.CheckedBy != ByTestRequest || r.Overview.Status != "reconnect_needed" || len(r.NextSteps) == 0 ||
		r.NextSteps[0].Code != StepReconnect || r.NextSteps[0].Command != command || slices.Contains(codes(r.NextSteps), StepVerify) {
		t.Fatalf("%+v %+v", r, r.Overview)
	}
	// The next test of the account agrees with the recorded rejection.
	if r, err := k.TestAccount(t.Context(), "a", ""); err != nil || r.Status != Rejected || slices.Contains(codes(r.NextSteps), StepVerify) || strings.Count(fmt.Sprint(codes(r.NextSteps)), string(StepReconnect)) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	answer = 200
	if r, err := k.TestAccount(t.Context(), "a", ""); err != nil || r.Status != Connected || r.Overview.Status != "active" || slices.Contains(codes(r.NextSteps), StepReconnect) {
		t.Fatalf("%+v %v", r, err)
	}
}

// Without a test request, the usage report is the evidence of a rejection. A
// sent test request names itself.
func TestTestAccountEvidenceOfARejection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		priced bool
		by     Evidence
	}{
		{"usage report", false, ByUsageReport},
		{"test request", true, ByTestRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, k := newFake(t)
			g.answers["account.usage"] = always(object{"Accounts": []object{{"Key": "a", "Providers": []string{"mine"}, "Pools": []string{}, "Status": "reconnect_needed", "Details": object{}}}})
			g.answers["provider.list"] = always([]object{{"Name": "mine", "BaseURL": "https://a.example/go"}})
			if tc.priced {
				g.answers["model.list"] = always([]object{{"ID": "m", "Provider": "mine", "InputUSD": "1", "OutputUSD": "1"}})
				g.answers["alias.set"], g.answers["alias.delete"], g.answers["key.revoke"] = always(true), always(true), always(true)
				g.answers["key.issue"] = always(object{"KeyID": "k", "Token": "dgv_t"})
				g.answers["playground"] = always([]object{{"Status": 401}})
			}
			r, err := k.TestAccount(t.Context(), "a", "")
			if err != nil || r.Status != Rejected || r.CheckedBy != tc.by || (g.count("playground") == 1) != tc.priced ||
				strings.Count(fmt.Sprint(codes(r.NextSteps)), string(StepReconnect)) != 1 {
				t.Fatalf("%+v %v", r, err)
			}
		})
	}
}

func TestCheapestModel(t *testing.T) {
	t.Parallel()
	text := []string{"streaming", "tools"}
	past := time.Now().Add(-time.Hour)
	embed := object{"ID": "embed", "InputUSD": "0", "OutputUSD": "0"}
	free := object{"ID": "free", "InputUSD": "0", "OutputUSD": "0", "Features": text}
	for _, tc := range []struct {
		name, want string
		models     []object
	}{
		{"zero rates of a plan", "free", []object{embed, free}},
		{"a price before zero rates", "paid", []object{free, {"ID": "paid", "InputUSD": "1", "OutputUSD": "1"}, {"ID": "more", "InputUSD": "2", "OutputUSD": "1"}}},
		{"an unknown price", "", []object{embed, {"ID": "unknown", "Features": text}}},
		{"models that no request can use", "", []object{
			{"ID": "stale", "InputUSD": "1", "OutputUSD": "1", "Stale": true},
			{"ID": "old", "InputUSD": "1", "OutputUSD": "1", "Deprecated": true},
			{"ID": "gone", "InputUSD": "1", "OutputUSD": "1", "RetiresAt": past},
		}},
	} {
		g, k := newFake(t)
		g.answers["model.list"] = always(tc.models)
		if got, err := k.cheapest(t.Context(), "plain"); got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s: %q %v", tc.name, got, err)
		}
	}
}

func TestProbeReportsALeftAlias(t *testing.T) {
	t.Parallel()
	missing := func(object) (any, error) {
		return nil, &Problem{Code: "invalid_argument", Field: "/Name", Message: "This alias does not exist in the workspace."}
	}
	for _, tc := range []struct {
		name        string
		set, remove func(object) (any, error)
		deletes     int
		reported    bool
	}{
		{"deleted", always(true), always(true), 1, false},
		{"unavailable", always(true), refuse("unavailable"), 1, true},
		{"signed out", always(true), refuse("unauthenticated"), 1, true},
		{"another refusal", always(true), refuse("invalid_argument"), 1, true},
		{"no connection", always(true), func(object) (any, error) { return nil, errors.New("no connection") }, 1, true},
		{"unknown creation", refuse("unavailable"), missing, 1, false},
		{"unknown creation and deletion", refuse("internal"), refuse("internal"), 1, true},
		{"never created", refuse("permission_denied"), nil, 0, false},
	} {
		g, k := newFake(t)
		g.answers["provider.list"] = always([]object{{"Name": "plain"}})
		g.answers["alias.set"], g.answers["alias.delete"] = tc.set, tc.remove
		g.answers["key.issue"] = refuse("permission_denied")
		r := Result{Name: "a", Providers: []string{"plain"}, Status: Unverified, CheckedBy: Unchecked}
		k.Test(t.Context(), &r, "m")
		if got := slices.Contains(codes(r.NextSteps), StepCleanUp); got != tc.reported || g.count("alias.delete") != tc.deletes || r.Status != Unverified {
			t.Errorf("%s: %+v", tc.name, r)
		}
	}
}

func TestProbeWithAnUnknownKey(t *testing.T) {
	t.Parallel()
	lost := func(object) (any, error) { return nil, errors.New("the answer was lost") }
	listed := func(revoked bool) func(string) (any, error) {
		return func(name string) (any, error) {
			key := object{"ID": "k", "Name": name}
			if revoked {
				key["RevokedAt"] = at
			}
			return []object{{"ID": "other", "Name": "client"}, key}, nil
		}
	}
	none := func(string) (any, error) { return []object{{"ID": "other", "Name": "client"}}, nil }
	failed := func(string) (any, error) { return nil, &Problem{Code: "unavailable"} }
	for _, tc := range []struct {
		name          string
		issue, revoke func(object) (any, error)
		list          func(name string) (any, error)
		revoked       int
		step          string // Text of the step clean_up, or empty.
	}{
		{"lost answer", lost, always(true), listed(false), 1, ""},
		{"unavailable", refuse("unavailable"), always(true), listed(false), 1, ""},
		{"never issued", lost, nil, none, 0, ""},
		{"already revoked", lost, nil, listed(true), 0, ""},
		{"no list", lost, nil, failed, 0, "key.list"},
		{"no revocation", lost, refuse("internal"), listed(false), 1, "key.revoke"},
		{"answer without an ID", always(object{"Token": "dgv_t"}), always(true), listed(false), 1, ""},
		{"answer without a token", always(object{"KeyID": "k"}), always(true), nil, 1, ""},
		{"empty answer", always(object{}), always(true), failed, 0, "key.list"},
		{"refused", refuse("permission_denied"), nil, nil, 0, ""},
	} {
		g, k := newFake(t)
		g.answers["provider.list"] = always([]object{{"Name": "plain"}})
		g.answers["alias.set"], g.answers["alias.delete"] = always(true), always(true)
		name := ""
		g.answers["key.issue"] = func(in object) (any, error) {
			name = in["Name"].(string)
			return tc.issue(in)
		}
		if tc.list != nil {
			g.answers["key.list"] = func(object) (any, error) { return tc.list(name) }
		}
		if tc.revoke != nil {
			g.answers["key.revoke"] = func(in object) (any, error) {
				if in["KeyID"] != "k" {
					t.Errorf("%s: revoked %v", tc.name, in)
				}
				return tc.revoke(in)
			}
		}
		r := Result{Name: "a", Providers: []string{"plain"}, Status: Unverified, CheckedBy: Unchecked}
		k.Test(t.Context(), &r, "m")
		i := slices.IndexFunc(r.NextSteps, func(s Step) bool { return s.Code == StepCleanUp })
		if g.count("key.revoke") != tc.revoked || g.count("alias.delete") != 1 || g.count("playground") != 0 || r.Status != Unverified || (i >= 0) != (tc.step != "") {
			t.Errorf("%s: %+v", tc.name, r)
		} else if i >= 0 && (!strings.Contains(r.NextSteps[i].Text, name) || !strings.Contains(r.NextSteps[i].Command, tc.step)) {
			t.Errorf("%s: %+v", tc.name, r.NextSteps[i])
		}
	}
}

func TestProbeCleansUp(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		issue func(object) (any, error)
		play  func(object) (any, error)
		want  Status
		undo  []string
	}{
		{"success", always(object{"KeyID": "k", "Token": "dgv_t"}), always([]object{{"Status": 200}}), Connected, []string{"key.revoke", "alias.delete"}},
		{"no answer", always(object{"KeyID": "k", "Token": "dgv_t"}), always([]object{{"Status": 502, "Code": "provider\nfailed"}}), Unverified, []string{"key.revoke", "alias.delete"}},
		{"no key", refuse("permission_denied"), nil, Unverified, []string{"alias.delete"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, k := newFake(t)
			g.answers["provider.list"] = always([]object{{"Name": "other"}, {"Name": "plain", "Operations": []string{chatOperation}}})
			g.answers["model.list"] = always([]object{{"ID": "big", "InputUSD": "2", "OutputUSD": "2"}, {"ID": "small", "InputUSD": "1", "OutputUSD": "1"}, {"ID": "embed", "InputUSD": "0.1", "OutputUSD": "0"}})
			alias := ""
			g.answers["alias.set"] = func(in object) (any, error) {
				alias = in["Name"].(string)
				if route := in["Routes"].([]any)[0].(object); route["Key"] != "a" || route["Provider"] != "plain" || route["Model"] != "small" {
					t.Errorf("%+v", route)
				}
				return in, nil
			}
			g.answers["key.issue"], g.answers["playground"] = tc.issue, tc.play
			g.answers["key.revoke"], g.answers["alias.delete"] = always(true), func(in object) (any, error) {
				if in["Name"] != alias {
					t.Error("deleted another alias")
				}
				return true, nil
			}
			r := Result{Name: "a", Providers: []string{"plain"}, Status: Unverified, CheckedBy: Unchecked}
			k.Test(t.Context(), &r, "")
			var undone []string
			for _, c := range g.calls {
				if c.action == "key.revoke" || c.action == "alias.delete" {
					undone = append(undone, c.action)
				}
			}
			if r.Status != tc.want || !slices.Equal(undone, tc.undo) {
				t.Fatalf("%+v %v", r, undone)
			}
			if raw, _ := json.Marshal(r); strings.Contains(string(raw), "dgv_t") || strings.Contains(string(raw), `\n`) {
				t.Fatal(string(raw))
			}
		})
	}
}
