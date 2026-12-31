// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/config"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/secrets"
)

func settingsCall(t *testing.T, s *state, ws, action string, params any, ok bool) any {
	t.Helper()
	input, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	var result any
	if action == "backup.create" || action == "backup.restore" {
		result, err = restoreSettings(s, "operator", ws, action, input, inlineArchiveKey(action, input), time.Unix(1000, 0))
	} else {
		g := gateway{key: make([]byte, 32)}
		result, err = g.configure(s, "operator", ws, action, input, time.Unix(1000, 0))
	}
	if (err == nil) != ok {
		t.Fatalf("%s: expected success %t, error %v", action, ok, err)
	}
	return result
}

func TestCatalogFollowsProviderSettings(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"provider.set", "provider.delete", "config.apply", "config.rollback", "backup.restore"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			const ws, name = "w", "peer"
			before := provider{Name: name, BaseURL: "https://api.openai.com", Operations: []string{"/v1/models"}}
			after := provider{Name: name, BaseURL: "https://new.example.org", Operations: []string{"/v1/chat/completions"}}
			s := &state{}
			call := func(action string, input any) any {
				t.Helper()
				return settingsCall(t, s, ws, action, input, true)
			}
			preview := func(action string, in map[string]any) {
				t.Helper()
				in["Confirmation"] = call(action, in).(config.Preview).Confirmation
			}
			configInput := func(p provider) map[string]any {
				raw, err := json.Marshal(settings{Providers: map[string]provider{name: p}})
				if err != nil {
					t.Fatal(err)
				}
				return map[string]any{"YAML": string(raw)}
			}
			call("provider.set", after)
			var restore map[string]any
			if action == "backup.restore" {
				const password = "synthetic backup password"
				archive := call("backup.create", map[string]string{"Password": password}).(map[string][]byte)["Archive"]
				restore = map[string]any{"Archive": archive, "Password": password}
			}
			initial := configInput(before)
			preview("config.preview", initial)
			call("config.apply", initial)

			now := time.Unix(1000, 0).UTC()
			s.Catalog.Attach(&catalog.Reference{Providers: map[string]catalog.Section{
				"openai": {RefreshedAt: now, Models: map[string]catalog.Update{"a": {ID: "a", Context: 5000}}},
			}}, func(string) map[string]catalog.Mapping { return modelsDevMappings(s.space(ws).Config) })
			if !s.Catalog.Adopt(ws, name, "a") {
				t.Fatal("old reference was not adopted")
			}
			sync := func(updates []catalog.Update, at time.Time) error {
				return s.Catalog.Sync(ws, name, updates, at)
			}
			if err := sync([]catalog.Update{{ID: "a", OutputUSD: "0.000004"}, {ID: "b", InputUSD: "0.000006"}}, now); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Catalog.Execute(ws, "model.set", json.RawMessage(`{"Provider":"peer","ID":"a","InputUSD":"0.000001"}`), now); err != nil {
				t.Fatal(err)
			}
			if err := sync([]catalog.Update{{ID: "a", OutputUSD: "0.000040"}}, now.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			if err := sync(nil, now.Add(2*time.Second)); !errors.Is(err, catalog.ErrUnavailable) {
				t.Fatal(err)
			}
			job := modelSync{workspace: ws, provider: name}
			s.claimModelSync(&job, now)
			old, _ := s.Catalog.Lookup(ws, name, "a")
			if old.Review == nil || old.ReferenceID != "openai" || old.Context != 5000 || !old.Stale {
				t.Fatalf("incomplete test catalog: %+v", old)
			}

			// Updating allowed operations alone keeps the catalog and schedule.
			inv := s.Catalog.Workspaces[ws][name]
			previousStatus, previousSchedule := inv.Status, s.Catalog.Schedules[ws][name]
			sameURL := before
			sameURL.Operations = after.Operations
			call("provider.set", sameURL)
			retained, _ := s.Catalog.Lookup(ws, name, "a")
			if current := s.Catalog.Workspaces[ws][name]; current == nil || current.Status != previousStatus ||
				!reflect.DeepEqual(retained, old) || s.Catalog.Schedules[ws][name] != previousSchedule {
				t.Fatal("same base URL did not preserve the catalog and schedule")
			}
			switch action {
			case "provider.set":
				call("provider.set", after)
			case "provider.delete":
				call("provider.delete", nameInput{Name: name})
			default:
				in := restore
				switch action {
				case "config.apply":
					in = configInput(after)
					preview("config.preview", in)
				case "config.rollback":
					in = map[string]any{"Version": 1}
					preview(action, in)
				case "backup.restore":
					preview(action, in)
				}
				if current := s.Catalog.Workspaces[ws][name]; current == nil || current.Status != previousStatus {
					t.Fatal("preview reset the catalog")
				}
				call(action, in)
			}
			assertReset := func() {
				t.Helper()
				model, found := s.Catalog.Lookup(ws, name, "a")
				if !found || model.InputUSD != "0.000001" || len(model.Fields) != 2 ||
					model.Fields["ID"].Source != catalog.Manual || model.Fields["InputUSD"] != old.Fields["InputUSD"] ||
					model.OutputUSD != "" || model.Context != 0 || model.ReferenceID != "" || !model.ReferenceAt.IsZero() ||
					model.Review != nil || len(model.History) != 0 || len(model.Hidden) != 0 || model.Stale {
					t.Fatalf("expected only the manual price, got %+v", model)
				}
				if _, found := s.Catalog.Lookup(ws, name, "b"); found {
					t.Fatal("kept the old endpoint's model")
				}
				if _, found := s.Catalog.Schedules[ws][name]; found {
					t.Fatal("kept the old endpoint's schedule")
				}
				if status := s.Catalog.Workspaces[ws][name].Status; status != (catalog.SyncStatus{}) {
					t.Fatalf("kept sync status: %+v", status)
				}
			}
			assertReset()
			if action == "provider.delete" {
				call("provider.set", after)
				assertReset()
			}
		})
	}
}

func TestProviderPresets(t *testing.T) {
	t.Parallel()
	paths := make(map[string]bool)
	for _, operation := range native.Operations() {
		_, path, _ := strings.Cut(operation, " ")
		paths[path] = true
	}
	for _, p := range catalog.Search("") {
		if p.ProviderDefaults == nil {
			continue
		}
		t.Run(p.ID, func(t *testing.T) {
			input := struct {
				Name       string
				CreateOnly bool
				*catalog.ProviderDefaults
			}{p.ID, true, p.ProviderDefaults}
			s := &state{}
			settingsCall(t, s, "w", "provider.set", input, true)
			got := s.space("w").Config.Providers[p.ID]
			if got.BaseURL != p.BaseURL || got.RequiresKey != p.RequiresKey || got.Local || !slices.Equal(got.Operations, p.Operations) {
				t.Fatalf("unexpected provider settings: %+v", got)
			}
			for _, path := range got.Operations {
				if !paths[path] {
					t.Errorf("unsupported operation: %s", path)
				}
			}
		})
	}
}

func TestSettingsCredentialScope(t *testing.T) {
	t.Parallel()
	s := &state{}
	run := func(action, input string, ok bool) any {
		t.Helper()
		return settingsCall(t, s, "w", action, json.RawMessage(input), ok)
	}
	run("provider.set", `{"Name":"a","BaseURL":"https://a.example","RequiresKey":true}`, true)
	run("provider.set", `{"Name":"b","BaseURL":"https://b.example"}`, true)
	run("provider.set", `{"Name":"unsafe","BaseURL":"https://u:secret@b.example"}`, false)
	run("provider.set", `{"Name":"unsafe","BaseURL":"http://b.example"}`, false)
	run("alias.set", `{"Name":"chat","Routes":[{"Model":"m","Provider":"a"}]}`, false)
	run("credential.set", `{"Name":"k","Provider":"a","Secret":"sample-secret","Users":["u"]}`, true)
	run("alias.set", `{"Name":"chat","Routes":[{"Model":"m","Provider":"a","Key":"k"}]}`, true)
	run("credential.set", `{"Name":"k","Provider":"b","Secret":"sample-other"}`, false)
	run("alias.set", `{"Name":"chat","Routes":[{"Model":"m","Provider":"b","Key":"k"}]}`, false)
	run("provider.set", `{"Name":"a","BaseURL":"https://b.example"}`, false)
	run("provider.delete", `{"Name":"a"}`, false)
	run("config.preview", `{"YAML":"Providers: {a: {Name: a, BaseURL: 'https://other.example'}}"}`, false)
	run("credential.set", `{"Name":"k","Provider":"a","Secret":"sample-rotated"}`, true)
	sp := s.space("w")
	c := sp.Credentials["k"]
	if !slices.Equal(c.Users, []string{"u"}) {
		t.Error("lost restrictions")
	}
	value, err := secrets.Resolve(t.Context(), make([]byte, 32), "w", "k", "", c.Value)
	if err != nil || value != "sample-rotated" {
		t.Fatal("rotation failed")
	}
	for _, op := range []string{"credential.list", "config.get", "provider.list", "alias.list"} {
		b, _ := json.Marshal(run(op, "{}", true))
		if bytes.Contains(b, []byte("sample-")) || bytes.Contains(b, []byte("Ciphertext")) {
			t.Errorf("credential disclosure in %s", op)
		}
	}
	run("credential.revoke", `{"Name":"k"}`, true)
	if len(sp.Credentials) != 0 || len(sp.Config.Aliases) != 0 {
		t.Error("active revoked route")
	}
	run("provider.delete", `{"Name":"a"}`, true)
}

func TestSettingsRevisionsAndPolicy(t *testing.T) {
	t.Parallel()
	s := &state{}
	run := func(action, input string, ok bool) any {
		t.Helper()
		return settingsCall(t, s, "w", action, json.RawMessage(input), ok)
	}
	run("provider.set", `{"Name":"local","Mock":true}`, true)
	run("alias.set", `{"Name":"chat","Routes":[{"Provider":"local","Model":"model"}]}`, true)
	run("policy.set", `{"Access":{"Models":["model","other"]},"Limits":{"Budget":10}}`, true)
	s.Keys.Keys = map[string]*keys.Key{"k": {ID: "k", Workspace: "w", Policy: keys.Policy{Models: []string{"model"}}}}
	run("policy.set", `{"Key":"foreign","Limits":{"Budget":5}}`, false)
	run("policy.set", `{"Key":"k","Limits":{"Budget":5}}`, true)
	v := run("policy.get", `{"Key":"k"}`, true).(map[string]any)
	if !slices.Equal(v["Effective"].(routing.Policy).Models, []string{"model"}) {
		t.Fatal("missing effective restriction")
	}
	for _, source := range []string{"Bogus: 0", "StoreResults: true", "ShadowPercent: 12", "Queue: {Enabled: true}", "Policy: {Access: {CIDRs: [invalid]}}", "Policy: {Guard: {Rules: [{ID: r, Action: block, Pattern: '['}]}}"} {
		settingsCall(t, s, "w", "config.preview", map[string]string{"YAML": source}, false)
	}
	p := run("config.preview", `{"YAML":"TimeoutSeconds: 42"}`, true).(config.Preview)
	settingsCall(t, s, "w", "config.apply", map[string]string{"YAML": "TimeoutSeconds: 42", "Confirmation": p.Confirmation}, true)
	if s.space("w").Config.TimeoutSeconds != 42 {
		t.Fatal("missing revision")
	}
	r := run("config.rollback", `{"Version":1}`, true).(config.Preview)
	settingsCall(t, s, "w", "config.rollback", map[string]any{"Version": 1, "Confirmation": r.Confirmation}, true)
	if s.space("w").Config.Aliases["chat"].Name != "chat" {
		t.Fatal("rollback")
	}
}

func TestRevisionHistoryRecordsActor(t *testing.T) {
	t.Parallel()
	s := &state{}
	g := gateway{key: make([]byte, 32)}
	run := func(actor, action string, params config.Request) any {
		t.Helper()
		input, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		result, err := g.configure(s, actor, "w", action, input, time.Unix(1000, 0))
		if err != nil {
			t.Fatalf("%s by %s: %v", action, actor, err)
		}
		return result
	}
	confirm := func(actor, action string, params config.Request) {
		t.Helper()
		preview := "config.preview"
		if action == "config.rollback" {
			preview = action
		}
		params.Confirmation = run(actor, preview, params).(config.Preview).Confirmation
		run(actor, action, params)
	}
	// An existing configuration becomes a baseline revision without an applier.
	settingsCall(t, s, "w", "provider.set", provider{Name: "mock", Mock: true}, true)
	confirm("first", "config.apply", config.Request{YAML: "Providers: {mock: {Name: mock, Mock: true}}\nTimeoutSeconds: 30"})
	confirm("second", "config.apply", config.Request{YAML: "Providers: {mock: {Name: mock, Mock: true}}\nTimeoutSeconds: 60"})
	confirm("third", "config.rollback", config.Request{Version: 2})

	history := run("viewer", "config.history", config.Request{}).([]config.Revision)
	var actors []string
	for _, revision := range history {
		actors = append(actors, revision.Actor)
	}
	if want := []string{"", "first", "second", "third"}; !slices.Equal(actors, want) {
		t.Fatalf("revision actors: got %q, want %q", actors, want)
	}
}

func TestSettingsBackupRecovery(t *testing.T) {
	t.Parallel()
	s := &state{}
	run := func(action, input string) any {
		t.Helper()
		return settingsCall(t, s, "w", action, json.RawMessage(input), true)
	}
	run("provider.set", `{"Name":"p","BaseURL":"https://p.example"}`)
	run("credential.set", `{"Name":"k","Provider":"p","Secret":"never-recover-this"}`)
	run("alias.set", `{"Name":"chat","Routes":[{"Provider":"p","Model":"model","Key":"k"}]}`)
	s.Usage.Records = map[string]map[string]metering.Record{"w": {"i": {ID: "i", Workspace: "w", MicroUSD: 3}}}
	in := map[string]any{"Password": strings.Repeat("t", 12)}
	archive := settingsCall(t, s, "w", "backup.create", in, true).(map[string][]byte)["Archive"]
	if bytes.Contains(archive, []byte("never-recover-this")) {
		t.Fatal("leak")
	}
	run("credential.revoke", `{"Name":"k"}`)
	s.Usage.Records["w"]["i"] = metering.Record{ID: "i", Workspace: "w", MicroUSD: 8}
	in["Archive"] = archive
	p := settingsCall(t, s, "w", "backup.restore", in, true).(config.Preview)
	in["Confirmation"] = p.Confirmation
	settingsCall(t, s, "w", "backup.restore", in, true)
	if len(s.space("w").Config.Aliases) > 0 || len(s.space("w").Credentials) > 0 || s.Usage.Records["w"]["i"].MicroUSD != 8 {
		t.Error("revived credential or lost usage")
	}
	delete(in, "Confirmation")
	in["SourceWorkspace"] = "w"
	p = settingsCall(t, s, "new", "backup.restore", in, true).(config.Preview)
	in["Confirmation"] = p.Confirmation
	settingsCall(t, s, "new", "backup.restore", in, true)
	if s.Usage.Records["new"]["i"].MicroUSD != 3 || len(s.space("new").Config.Aliases) > 0 {
		t.Fatal("new target restore")
	}
	archive[len(archive)-1] ^= 1
	settingsCall(t, s, "w", "backup.restore", in, false)
}

// The settings actions accept these values, so the revision and backup actions
// must accept a workspace that holds them.
func TestRevisionsKeepNamesAndPatterns(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ name, pattern, action string }{
		{"token", `https?://\S+`, "mask"},
		{"secret", `https://internal\.example\.com/[^ ]*`, "block"},
		{"Password", `https://[a-z.]+/\?key=[A-Za-z0-9]+`, "mask"},
		{"api-key", "secret-[0-9]+", "mask"},
		{"Headers", `https?://\S+`, "block"},
		{"https://example.com/?a=1#b", `https?://\S+`, "mask"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			s := &state{}
			run := func(ws, action string, params any) any {
				t.Helper()
				return settingsCall(t, s, ws, action, params, true)
			}
			providerName := strings.NewReplacer("/", "-", ":", "-", "?", "-", "#", "-").Replace(test.name)
			run("w", "provider.set", map[string]any{"Name": providerName, "Mock": true, "Steps": []map[string]any{{"Body": `{"url":"https://example.com/?a=1"}`}}})
			run("w", "provider.set", map[string]any{"Name": "real", "BaseURL": "https://p.example", "RequiresKey": true})
			run("w", "credential.set", map[string]any{"Name": test.name, "Provider": "real", "Secret": "sample-secret"})
			run("w", "alias.set", map[string]any{"Name": test.name, "Routes": []map[string]any{{"Provider": providerName, "Model": "m"}}})
			run("w", "policy.set", map[string]any{"Customer": test.name, "Guard": map[string]any{"Rules": []map[string]any{{"ID": "r1", "Action": test.action, "Pattern": test.pattern}}}})
			// A submitted document replaces the whole configuration, so it keeps
			// every value and changes one field.
			document := func(timeout int) string {
				t.Helper()
				cfg := s.space("w").Config
				cfg.TimeoutSeconds = timeout
				b, err := json.Marshal(cfg)
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			source := document(1)
			preview := run("w", "config.preview", map[string]string{"YAML": source}).(config.Preview)
			run("w", "config.apply", map[string]string{"YAML": source, "Confirmation": preview.Confirmation})
			source = document(42)
			preview = run("w", "config.preview", map[string]string{"YAML": source}).(config.Preview)
			if !slices.ContainsFunc(preview.Changes, func(c config.Change) bool { return c.Path == "/TimeoutSeconds" }) {
				t.Fatal("missing change", preview.Changes)
			}
			run("w", "config.apply", map[string]string{"YAML": source, "Confirmation": preview.Confirmation})
			version := len(s.space("w").Revisions.Revisions) - 1
			rollback := run("w", "config.rollback", map[string]any{"Version": version}).(config.Preview)
			run("w", "config.rollback", map[string]any{"Version": version, "Confirmation": rollback.Confirmation})
			kept := func(ws string) {
				t.Helper()
				cfg := s.space(ws).Config
				rules := cfg.Customers[test.name].Guard.Rules
				if _, ok := cfg.Aliases[test.name]; !ok || len(rules) != 1 || rules[0].Pattern != test.pattern {
					t.Fatal("changed configuration", cfg)
				}
			}
			kept("w")
			in := map[string]any{"Password": "example-password"}
			in["Archive"] = run("w", "backup.create", in).(map[string][]byte)["Archive"]
			in["SourceWorkspace"] = "w"
			preview = run("new", "backup.restore", in).(config.Preview)
			in["Confirmation"] = preview.Confirmation
			run("new", "backup.restore", in)
			kept("new")
		})
	}
}

func TestConfigRoundTripPreservesCaseDistinctProviderNames(t *testing.T) {
	t.Parallel()
	const ws = "w"
	s := &state{}
	run := func(action string, params any) any {
		t.Helper()
		return settingsCall(t, s, ws, action, params, true)
	}
	for _, name := range []string{"p", "P"} {
		run("provider.set", provider{Name: name, Mock: true})
	}
	document, err := json.Marshal(run("config.get", map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	source := map[string]any{"YAML": string(document)}
	preview := run("config.preview", source).(config.Preview)
	run("config.apply", map[string]any{"YAML": string(document), "Confirmation": preview.Confirmation})
	cfg := run("config.get", map[string]any{}).(settings)
	if len(cfg.Providers) != 2 {
		t.Fatalf("providers changed: %+v", cfg.Providers)
	}
	for _, name := range []string{"p", "P"} {
		if p, ok := cfg.Providers[name]; !ok || !p.Mock || p.Name != name {
			t.Fatalf("provider %q changed: %+v", name, p)
		}
	}
}

func TestCreateOnlyProvider(t *testing.T) {
	t.Parallel()
	s := &state{}
	input := json.RawMessage(`{"Name":"existing","BaseURL":"https://example.test","RequiresKey":true,"Operations":["/v1/messages"],"Limits":{"RPM":30},"CreateOnly":true}`)
	settingsCall(t, s, "w", "provider.set", input, true)
	for _, raw := range []string{`{"Name":"existing","BaseURL":"https://changed.test","CreateOnly":true}`, `{"Name":"existing","Mock":true,"CreateOnly":true}`} {
		settingsCall(t, s, "w", "provider.set", json.RawMessage(raw), false)
		p := s.space("w").Config.Providers["existing"]
		if p.BaseURL != "https://example.test" || !p.RequiresKey || !slices.Equal(p.Operations, []string{"/v1/messages"}) || p.Limits.RPM != 30 {
			t.Fatal(p)
		}
	}
	settingsCall(t, s, "w", "provider.set", json.RawMessage(`{"Name":"existing","BaseURL":"https://changed.test"}`), true)
	if s.space("w").Config.Providers["existing"].BaseURL != "https://changed.test" {
		t.Fatal("explicit replacement failed")
	}
}
