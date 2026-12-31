// SPDX-License-Identifier: Apache-2.0

package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

func TestParseRejectsAmbiguousAndSensitiveDocuments(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	for _, tc := range []struct {
		name   string
		source string
	}{
		{"keys", "Keys: {}\nKeyſ: {}"},
		{"customers", "Cuſtomers: {}\nCustomers: {}"},
		{"providers", "providers: {}\nProviderſ: {}"},
		{"providers and providers", "Providers: {}\nproviders: {}"},
		{"provider fields", "Providers: {p: {Name: p, name: p}}"},
		{"pool fields", "Pools: {pool: {Name: pool, models: {}, Models: {}}}"},
		{"queue fields", "Queue: {Priorities: {}, priorities: {}}"},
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

func TestParseRejectsIdenticalCollectionKeys(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		source string
	}{
		{"providers", "Providers: {p: {Name: p, Mock: true}, p: {Name: p, Mock: true}}"},
		{"aliases", "Aliases: {token: {Name: token}, token: {Name: token}}"},
		{"keys", "Keys: {token: {}, token: {}}"},
		{"customers", "Customers: {token: {}, token: {}}"},
		{"pools", "Pools: {pool: {Name: pool}, pool: {Name: pool}}"},
		{"pool models", "Pools: {pool: {Name: pool, Models: {m: [a], m: [b]}}}"},
		{"queue priorities", "Queue: {Priorities: {low: 1, low: 2}}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := Parse(tc.source)
			var problem *schema.Error
			const diagnostic = "This mapping has the same key more than once. See line "
			if b != nil || !errors.Is(err, ErrInvalid) || !errors.As(err, &problem) || problem.Field != "/YAML" || !strings.HasPrefix(problem.Message, diagnostic) {
				t.Fatalf("expected duplicate-key diagnostic, got %v (%+v)", err, problem)
			}
		})
	}
}

func TestParseAcceptsCaseDistinctCollectionKeys(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		source string
		path   []string
		keys   []string
	}{
		{"providers", "Providers: {p: {Name: p, Mock: true}, P: {Name: P, Mock: true}}", []string{"Providers"}, []string{"P", "p"}},
		{"providers lowercase field", "providers: {p: {Name: p, Mock: true}, P: {Name: P, Mock: true}}", []string{"providers"}, []string{"P", "p"}},
		{"aliases", "Aliases: {token: {Name: token}, Token: {Name: Token}}", []string{"Aliases"}, []string{"Token", "token"}},
		{"keys", "Keys: {token: {}, Token: {}}", []string{"Keys"}, []string{"Token", "token"}},
		{"customers", "Customers: {token: {}, Token: {}}", []string{"Customers"}, []string{"Token", "token"}},
		{"pools", "Pools: {pool: {Name: pool}, Pool: {Name: Pool}}", []string{"Pools"}, []string{"Pool", "pool"}},
		{"pool models", "Pools: {pool: {Name: pool, Models: {m: [a], M: [b]}}}", []string{"Pools", "pool", "Models"}, []string{"M", "m"}},
		{"queue priorities", "Queue: {Depth: 1, Priorities: {low: 1, Low: 2}}", []string{"Queue", "Priorities"}, []string{"Low", "low"}},
		{"queue lowercase fields", "queue: {depth: 1, priorities: {low: 1, Low: 2}}", []string{"queue", "priorities"}, []string{"Low", "low"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := Parse(tc.source)
			if err != nil {
				t.Fatalf("Parse rejected case-distinct collection keys: %v", err)
			}
			var doc any
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			for _, part := range tc.path {
				object, ok := doc.(map[string]any)
				if !ok {
					t.Fatalf("expected an object before %q", part)
				}
				if doc, ok = object[part]; !ok {
					t.Fatalf("missing key %q", part)
				}
			}
			entries, ok := doc.(map[string]any)
			if !ok {
				t.Fatal("collection is not an object")
			}
			keys := make([]string, 0, len(entries))
			for key := range entries {
				keys = append(keys, key)
			}
			slices.Sort(keys)
			if !slices.Equal(keys, tc.keys) {
				t.Fatalf("keys %v, want %v", keys, tc.keys)
			}
		})
	}
}

func TestParseAcceptsNamesAndPatterns(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

func TestRollbackRejectsStoredFoldedDuplicateKeys(t *testing.T) {
	t.Parallel()
	old := json.RawMessage(`{"Keys":{},"Keyſ":{}}`)
	state := State{Workspace: "a", Revisions: []Revision{{Version: 1, Document: old}}}
	for _, input := range []string{`{"Version":1}`, `{"Version":1,"Confirmation":"stale"}`} {
		_, next, err := state.Execute("a", "owner", "config.rollback", []byte(input), time.Now(), json.RawMessage(`{"Keys":{}}`), func(json.RawMessage) error { return nil })
		var problem *schema.Error
		if !errors.As(err, &problem) || problem.Field != "/Version" || next != nil || len(state.Revisions) != 1 || !bytes.Equal(state.Revisions[0].Document, old) {
			t.Fatal("accepted or rewrote an ambiguous revision", err)
		}
	}
}

func TestRollbackReadsCollectionKeyRules(t *testing.T) {
	t.Parallel()
	old := json.RawMessage(`{"Providers":{"p":{"Name":"p","Mock":true},"P":{"Name":"P","Mock":true}}}`)
	state := State{Workspace: "a", Revisions: []Revision{{Version: 1, Document: old, Actor: "owner"}}}
	result, _, err := state.Execute("a", "owner", "config.rollback", []byte(`{"Version":1}`), time.Now(), json.RawMessage(`{"Providers":{}}`), func(json.RawMessage) error { return nil })
	if err != nil {
		t.Fatalf("rollback rejected a case-distinct collection: %v", err)
	}
	if _, ok := result.(Preview); !ok {
		t.Fatalf("unexpected result %T", result)
	}
}

func TestRevisionActorInStoredState(t *testing.T) {
	t.Parallel()
	original := State{Workspace: "a", Revisions: []Revision{{Version: 1, Document: json.RawMessage(`{}`)}, {Version: 2, AppliedAt: time.Now().UTC(), Actor: "owner", Document: json.RawMessage(`{}`)}}}
	b, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var stored State
	if err := json.Unmarshal(b, &stored); err != nil {
		t.Fatal(err)
	}
	history, _, err := stored.Execute("a", "viewer", "config.history", []byte("{}"), time.Now(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err = json.Marshal(history)
	if err != nil || bytes.Count(b, []byte(`"Actor"`)) != 1 || stored.Revisions[0].Actor != "" || stored.Revisions[1].Actor != "owner" {
		t.Fatal("unexpected revision actors", string(b), err)
	}
}

func TestImportProposal(t *testing.T) {
	t.Parallel()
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
