// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway/config"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
)

func TestManagedBoundary(t *testing.T) {
	t.Parallel()
	approved := func(url string) bool { return url == "https://api.openai.com" }
	c := externalCaller{subject: "subject", approved: approved}
	for _, tc := range []struct {
		action, input string
		want          bool
	}{
		{"identity.list", "{}", true},
		{"login", "{}", false},
		{"oidc.link", "{}", false},
		{"backup.restore", "{}", false},
		{"backup.create", "{}", false},
		{"role.bind", "{}", false},
		{"invite", "{}", false},
		{"session.list", "{}", false},
		{"config.preview", "{}", true},
		{"config.apply", "{}", true},
		{"config.history", "{}", true},
		{"config.rollback", "{}", true},
		{"config.import", "{}", true},
		{"status.get", "{}", true},
		{"monitor.get", "{}", true},
		{"monitor.replay", "{}", false},
		{"monitor.configure", `{"Rules":[{"Name":"down","Kind":"incident","Threshold":2}]}`, true},
		{"monitor.configure", `{"Rules":[{"Name":"a","Kind":"incident","Threshold":2},{"Name":"b","Destination":"ops"}]}`, false},
		{"monitor.configure", `{"rules":[{"destination":"https://example.org"}]}`, false},
		{"monitor.configure", `{"Publish":[{"Label":"Assistant"}]}`, false},
		{"key.schedule", "{}", false},
		{"credential.set", `{"Ref":"local"}`, false},
		{"credential.set", `{"Secret":"provided"}`, true},
		{"provider.set", `{"Mock":true}`, true},
		{"provider.set", `{"BaseURL":"http://localhost","RequiresKey":true}`, false},
		{"provider.set", `{"BaseURL":"https://api.openai.com.example.org","RequiresKey":true}`, false},
		{"provider.set", `{"BaseURL":"https://api.openai.com","RequiresKey":true}`, true},
	} {
		for _, c := range []externalCaller{c, {token: "service", approved: approved}} {
			if c.permits(tc.action, "workspace", json.RawMessage(tc.input)) != tc.want {
				t.Errorf("unexpected permission for %s with %s", tc.action, tc.input)
			}
		}
	}
	for _, action := range []string{"team.create", "workspace.create", "service.create", "service.revoke"} {
		if !c.permits(action, "", nil) || (externalCaller{token: "service", approved: approved}).permits(action, "", nil) {
			t.Errorf("unexpected permission for %s", action)
		}
	}
	for _, c := range []externalCaller{{approved: approved}, {subject: "subject", token: "service", approved: approved}} {
		if c.permits("identity.list", "", nil) {
			t.Error("accepted an ambiguous caller")
		}
	}
	if c.permits("audit.list", "", nil) {
		t.Error("installation audit exposed")
	}
}

func TestManagedConfiguration(t *testing.T) {
	t.Parallel()
	g := gateway{key: make([]byte, 32), approved: func(url string) bool { return url == "https://api.openai.com" }}
	s := &state{}
	call := func(action string, input any) (any, error) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return g.configure(s, "actor", "ws", action, raw, time.Unix(1000, 0))
	}
	type document struct{ YAML, Confirmation string }
	denied := func(err error, field string) bool {
		var e *schema.Error
		return errors.Is(err, errDenied) && errors.As(err, &e) && e.Field == field && e.Message != ""
	}
	for doc, field := range map[string]string{
		"Providers: {p: {Name: p, BaseURL: 'https://example.org', RequiresKey: true}}":                           "/YAML/Providers/p/BaseURL",
		"Providers: {p: {Name: p, BaseURL: 'https://api.openai.com/v1', RequiresKey: true}}":                     "/YAML/Providers/p/BaseURL",
		"Providers: {p: {Name: p, BaseURL: 'https://api.openai.com'}}":                                           "/YAML/Providers/p/BaseURL",
		"Providers: {p: {Name: p, BaseURL: 'https://api.openai.com', RequiresKey: true, Local: true}}":           "/YAML/Providers/p/BaseURL",
		"Providers: {p: {Name: p, BaseURL: 'http://127.0.0.1:11434', RequiresKey: true}}":                        "/YAML/Providers/p/BaseURL",
		"Providers: {a: {Name: a, Mock: true}, p: {Name: p, BaseURL: 'https://example.org', RequiresKey: true}}": "/YAML/Providers/p/BaseURL",
		"Health: {ProbeInterval: 1}": "/YAML/Health/ProbeInterval",
	} {
		for _, action := range []string{"config.preview", "config.apply"} {
			if _, err := call(action, document{YAML: doc}); !denied(err, field) {
				t.Errorf("%s of %s returned %v", action, doc, err)
			}
		}
	}
	apply := func(doc string) {
		t.Helper()
		preview, err := call("config.preview", document{YAML: doc})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := call("config.apply", document{doc, preview.(config.Preview).Confirmation}); err != nil {
			t.Fatal(err)
		}
	}
	apply("Providers: {p: {Name: p, BaseURL: 'https://api.openai.com', RequiresKey: true}}")
	apply("Providers: {demo: {Name: demo, Mock: true}}\nHealth: {ProbeInterval: 60000000000}")
	if len(s.space("ws").Config.Providers) != 1 {
		t.Fatal("document not applied")
	}
	// Version 1 is the empty baseline. The operator can remove an origin after
	// a revision used it.
	g.approved = func(string) bool { return false }
	if _, err := call("config.rollback", map[string]any{"Version": 2}); !denied(err, "/Version") {
		t.Fatalf("rollback to an unapproved provider returned %v", err)
	}
	if _, err := call("config.rollback", map[string]any{"Version": 3}); err != nil {
		t.Fatal(err)
	}
	const source = `
model_list:
  - {model_name: a, litellm_params: {model: openai/x, api_base: "http://169.254.169.254"}}
  - {model_name: b, litellm_params: {model: openai/y}}
fallbacks: [{a: [b]}]
`
	result, err := call("config.import", document{YAML: source})
	if err != nil {
		t.Fatal(err)
	}
	report := result.(config.ImportReport)
	if len(report.Routes) != 2 || report.Routes[0].BaseURL != "" || len(report.Routes[0].Fallbacks) != 1 || len(report.Warnings) != 1 || report.Warnings[0].Path != "/Routes/0/BaseURL" {
		t.Fatalf("unexpected import %+v", report)
	}
	g.approved = nil
	if result, err := call("config.import", document{YAML: source}); err != nil || result.(config.ImportReport).Routes[0].BaseURL == "" {
		t.Fatal("standalone import lost its endpoint")
	}
}

// An anonymous caller must not grow the state that all hosted users share.
func TestUnknownServiceTokenLeavesNoAudit(t *testing.T) {
	t.Parallel()
	url := os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	g, err := openInstallation(ctx, url, newID(), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer g.db.Close()
	m := Managed{g}
	audited := func() (n int) {
		t.Helper()
		if err := g.db.View(ctx, func(s *state) error { n = len(s.Audit); return nil }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	req := connect.NewRequest(&v1.ExecuteRequest{Action: "identity.list"})
	if _, err := m.ExecuteService(ctx, identity.ServiceTokenPrefix+"unknown", req); connect.CodeOf(err) != connect.CodeUnauthenticated || audited() != 0 {
		t.Fatalf("unknown token returned %v and left %d audit entries", err, audited())
	}
	var issued identity.IssuedService
	if err := g.db.Update(ctx, func(s *state) error {
		actor, err := s.Identity.ExternalActor("alice", true, time.Now())
		if err != nil {
			return err
		}
		for id := range s.Identity.Workspaces {
			raw := json.RawMessage(`{"Name":"agent","Scope":"` + id + `","Role":"viewer","Permissions":["view"]}`)
			result, err := s.Identity.Execute(actor, "service.create", raw, time.Now())
			if err != nil {
				return err
			}
			issued = result.(identity.IssuedService)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ExecuteService(ctx, issued.Token, req); err != nil || audited() != 1 {
		t.Fatalf("service call returned %v and left %d audit entries", err, audited())
	}
}

func TestExternalDirectory(t *testing.T) {
	t.Parallel()
	var s identity.State
	now := time.Now()
	if _, err := s.ExternalActor("alice", false, now); err == nil {
		t.Fatal("provisioned on a workspace call")
	}
	a, err := s.ExternalActor("alice", true, now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.ExternalActor("bob", true, now)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.ExternalActor("alice", true, now)
	if err != nil || again != a || a == b || len(s.Workspaces) != 2 || len(s.Sessions) != 0 || s.Owner != "" {
		t.Fatal("unexpected identity state")
	}
	for id := range s.Workspaces {
		if s.Authorize(a, id, identity.Manage) == s.Authorize(b, id, identity.Manage) {
			t.Fatal("expected one owner per workspace")
		}
	}
}

func TestHybridPublisherValidation(t *testing.T) {
	t.Parallel()
	const policy = `{"ws":{"Providers":{"p":{"Name":"p","RequiresKey":true,"BaseURL":"https://example.org"}},"Aliases":{"m":{"Name":"m","Routes":[{"Provider":"p","Key":"local","Model":"test"}]}}}}`
	if err := ValidateHybridConfiguration([]byte(policy)); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"{}", `{"ws":null}`, `{"ws":{"Secret":"value"}}`, `{"ws":{"DefaultAlias":"absent"}}`} {
		if ValidateHybridConfiguration([]byte(input)) == nil {
			t.Error("accepted invalid policy")
		}
	}
}
