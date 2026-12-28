// SPDX-License-Identifier: Apache-2.0

package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

func TestParseRejectsAmbiguousAndSensitiveDocuments(t *testing.T) {
	for _, source := range []string{
		"invalid: [", "a: 1\n---\nb: 2", "A: true\na: false",
		"x: &x [1,2]\ny: *x", "x: !my-tag hi", "x: {<<: {a: 1}}", "[a,b]",
		"provider: {API_KEY: do-not-print}", "auth: [{client-secret: do-not-print}]",
		"url: https://foo:do-not-print@example.com", "url: https://example.com?key=do-not-print",
		"a: " + strings.Repeat("x", 1<<20),
	} {
		if b, err := Parse(source); !errors.Is(err, ErrInvalid) || b != nil {
			t.Errorf("unexpected result %v", err)
		}
	}
	b, err := Parse("keyID: registered\namount: 9007199254740993\nenabled: true")
	if err != nil || string(b) != `{"amount":9007199254740993,"enabled":true,"keyID":"registered"}` {
		t.Fatalf("parse %s, %v", b, err)
	}
}

func TestParseRejectsFoldedDuplicateKeys(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source string
	}{
		{"keys", "Keys: {}\nKeyſ: {}"},
		{"customers", "Cuſtomers: {}\nCustomers: {}"},
		{"providers", "providers: {}\nProviderſ: {}"},
		{"nested provider fields", "Providers:\n  p:\n    BaseURL: 'https://example.com'\n    BaſeURL: 'https://example.test'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := Parse(tc.source)
			var problem *schema.Error
			const diagnostic = "This mapping has the same key more than once. Upper and lower case do not differ. See line "
			if b != nil || !errors.Is(err, ErrInvalid) || !errors.As(err, &problem) || problem.Field != "/YAML" || !strings.HasPrefix(problem.Message, diagnostic) {
				t.Fatalf("expected duplicate-key diagnostic, got %v (%+v)", err, problem)
			}
		})
	}
}

func TestParseAcceptsNamesAndPatterns(t *testing.T) {
	for _, source := range []string{
		`Policy: {Guard: {Rules: [{ID: r, Action: mask, Pattern: 'https?://\S+'}]}}`,
		`policy: {guard: {rules: [{id: r, action: block, pattern: 'https://internal\.example\.com/[^ ]*'}]}}`,
		`Keys: {k: {Guard: {Rules: [{ID: r, Action: mask, Pattern: 'https://[a-z.]+/\?key=[A-Za-z0-9]+'}]}}}`,
		"Providers: {token: {Name: token, Mock: true, Steps: [{Body: '{\"url\":\"https://example.com/?a=1\"}'}]}}",
		"Providers: {Headers: {Name: Headers, BaseURL: 'https://example.com/v1'}}",
		"Aliases: {token: {Name: token}, Password: {Name: Password}}\nDefaultAlias: token",
		"Aliaſes: {paſſword: {Name: paſſword}}\nDefaultAlias: paſſword",
		"Aliases: {api-key: {Name: api-key, Rules: [{Name: r, Keywords: ['https://example.com/?q=1']}]}}",
		"Customers: {token: {Customer: token}, api_key: {Customer: api_key}}",
		"Queue: {Priorities: {secret: 1}}",
	} {
		if _, err := Parse(source); err != nil {
			t.Errorf("rejected %s: %v", source, err)
		}
	}
}

func TestParseRejectsCredentialsInKnownSections(t *testing.T) {
	for _, source := range []string{
		"Providers: {p: {Name: p, BaseURL: 'https://user:do-not-print@example.com'}}",
		"providers: {p: {name: p, baseUrl: 'https://example.com?key=do-not-print'}}",
		"Providers: {p: {Name: p, ApiKey: do-not-print}}",
		"Aliases: {token: {Name: token, password: do-not-print}}",
		"Aliases: {named: {Name: named, paſſword: do-not-print}}",
		"Providers: {p: {Name: p, 'API ſecret': do-not-print}}",
		"Customers: {token: {Guard: {Rules: [{secret: do-not-print}]}}}",
		"Policy: {token: do-not-print}",
		"Queue: {Priorities: {a: 1}, token: do-not-print}",
		"Aliases: 'https://user:do-not-print@example.com'",
		"token: {Name: token}",
	} {
		if _, err := Parse(source); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted %s", source)
		}
	}
}

func TestConfirmedRevisions(t *testing.T) {
	var state State
	now := time.Now()
	live := json.RawMessage(`{"aliases":{"a/b":"old"},"limits":100}`)
	registered := true
	validate := func(json.RawMessage) error {
		if !registered {
			return errors.New("do-not-print")
		}
		return nil
	}
	run := func(action string, input request) (any, json.RawMessage, error) {
		b, _ := json.Marshal(input)
		return state.Execute("a", "owner", "config."+action, b, now, live, validate)
	}
	req := request{YAML: "aliases: {a/b: new}\nprovider: cloud"}
	if _, next, err := run("apply", req); !errors.Is(err, ErrConfirmation) || next != nil {
		t.Fatal("unconfirmed apply")
	}
	result, next, err := run("preview", req)
	if err != nil || next != nil || len(state.Revisions) != 0 {
		t.Fatal("preview mutated state", err)
	}
	p := result.(Preview)
	want := []Change{{"/aliases/a~1b", "replace"}, {"/limits", "remove"}, {"/provider", "add"}}
	if !reflect.DeepEqual(p.Changes, want) || p.Confirmation == "" {
		t.Fatal(p)
	}
	req.Confirmation = p.Confirmation
	old := live
	live = json.RawMessage(`{"limits":200}`)
	if _, next, err := run("apply", req); !errors.Is(err, ErrConfirmation) || next != nil {
		t.Fatal("accepted stale confirmation")
	}
	live = old
	registered = false
	if _, next, err := run("apply", req); !errors.Is(err, ErrInvalid) || next != nil || len(state.Revisions) != 0 {
		t.Fatal("accepted revoked credential", err)
	}
	registered = true
	_, next, err = run("apply", req)
	if err != nil || len(state.Revisions) != 2 || !bytes.Contains(next, []byte("new")) {
		t.Fatal(err)
	}
	live = next
	b, _ := json.Marshal(state)
	var restored State
	if err = json.Unmarshal(b, &restored); err != nil {
		t.Fatal(err)
	}
	state = restored
	rollback := request{Version: 1}
	result, next, err = run("rollback", rollback)
	if err != nil || next != nil {
		t.Fatal(err)
	}
	rollback.Confirmation = result.(Preview).Confirmation
	_, next, err = run("rollback", rollback)
	if err != nil || !bytes.Equal(next, old) || len(state.Revisions) != 3 {
		t.Fatal("rollback", err)
	}
	if _, _, err = state.Execute("b", "owner", "config.history", []byte("{}"), now, live, validate); err != ErrInvalid {
		t.Fatal("cross-tenant history")
	}
}

func TestRollbackKeepsStoredFoldedDuplicateKeys(t *testing.T) {
	old := json.RawMessage(`{"Keys":{},"Keyſ":{}}`)
	state := State{Workspace: "a", Revisions: []Revision{{Version: 1, Document: old}}}
	now := time.Now()
	validate := func(doc json.RawMessage) error {
		var settings struct{ Keys map[string]struct{} }
		return json.Unmarshal(doc, &settings)
	}
	current := json.RawMessage(`{"Keys":{}}`)
	result, next, err := state.Execute("a", "owner", "config.rollback", []byte(`{"Version":1}`), now, current, validate)
	if err != nil || next != nil || len(state.Revisions) != 1 {
		t.Fatalf("rollback preview failed: %v", err)
	}
	input, err := json.Marshal(request{Version: 1, Confirmation: result.(Preview).Confirmation})
	if err != nil {
		t.Fatal(err)
	}
	_, next, err = state.Execute("a", "owner", "config.rollback", input, now, current, validate)
	if err != nil || !bytes.Equal(next, old) || len(state.Revisions) != 2 || !bytes.Equal(state.Revisions[0].Document, old) {
		t.Fatalf("rollback did not preserve the historical document: %v", err)
	}
}

// The installation state is stored as JSON and decoded without rejecting
// unknown fields, so a revision actor must stay optional in both directions.
func TestRevisionActorIsOptionalInStoredState(t *testing.T) {
	var stored State
	if err := json.Unmarshal([]byte(`{"Workspace":"a","Revisions":[{"Version":1,"AppliedAt":"2030-01-01T00:00:00Z","Document":{}}]}`), &stored); err != nil {
		t.Fatal(err)
	}
	history, _, err := stored.Execute("a", "viewer", "config.history", []byte("{}"), time.Now(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(history)
	if err != nil || bytes.Contains(b, []byte(`"Actor"`)) {
		t.Fatal("unknown applier has an actor", string(b), err)
	}
	// An earlier version of the gateway reads the state of this version.
	stored.Revisions[0].Actor = "owner"
	if b, err = json.Marshal(stored); err != nil {
		t.Fatal(err)
	}
	var earlier struct {
		Workspace string
		Revisions []struct {
			Version   uint64
			AppliedAt time.Time
			Document  json.RawMessage
		}
	}
	if err = json.Unmarshal(b, &earlier); err != nil || len(earlier.Revisions) != 1 || earlier.Revisions[0].Version != 1 || string(earlier.Revisions[0].Document) != "{}" {
		t.Fatal("earlier version cannot read the state", err)
	}
}

func TestImportProposal(t *testing.T) {
	report, err := Import(`
model_list:
  - model_name: coding
    litellm_params:
      model: openai/gpt-4
      api_key: do-not-print
      api_base: https://example.test/v1
      rpm: 1
  - model_name: coding
    litellm_params: {model: anthropic/claude}
  - model_name: local
    litellm_params: {model: openai/org/model}
  - model_name: excluded
    litellm_params: {model: test, api_base: "https://example.test?token=do-not-print"}
router_settings:
  fallbacks:
    - coding: [local, coding, unknown]
    - local: [coding]
general_settings:
  master_key: do-not-print
`)
	if err != nil || len(report.Routes) != 3 || len(report.Warnings) < 5 {
		t.Fatal("incomplete report", err)
	}
	for _, r := range report.Routes[:2] {
		if r.Alias != "coding" || !r.RequiresKey || !reflect.DeepEqual(r.Fallbacks, []string{"local"}) {
			t.Fatal("bad route")
		}
	}
	if len(report.Routes[2].Fallbacks) != 0 {
		t.Fatal("cycle")
	}
	if report.Routes[0].Provider != "openai" || report.Routes[1].Provider != "anthropic" || report.Routes[2].Model != "org/model" {
		t.Fatal("wrong provider or model")
	}
	b, _ := json.Marshal(report)
	if bytes.Contains(b, []byte("do-not-print")) || !bytes.Contains(b, []byte("Duplicate alias")) {
		t.Fatal("unsafe or incomplete warnings")
	}
}
