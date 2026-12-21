// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss/gateway/catalog"
	"github.com/delinoio/mono/oss/gateway/config"
	"github.com/delinoio/mono/oss/gateway/keys"
	"github.com/delinoio/mono/oss/gateway/metering"
	"github.com/delinoio/mono/oss/gateway/native"
	"github.com/delinoio/mono/oss/gateway/routing"
	"github.com/delinoio/mono/oss/gateway/secrets"
)

func settingsCall(t *testing.T, s *state, ws, action string, params any, ok bool) any {
	t.Helper()
	input, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	g := gateway{key: make([]byte, 32)}
	result, err := g.configure(s, "operator", ws, action, input, time.Unix(1000, 0))
	if (err == nil) != ok {
		t.Fatalf("%s: expected success %t, error %v", action, ok, err)
	}
	return result
}

func TestProviderPresets(t *testing.T) {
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
	value, err := secrets.Resolve(t.Context(), make([]byte, 32), "w", "k", c.Value)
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

func TestSettingsBackupRecovery(t *testing.T) {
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

func TestCreateOnlyProvider(t *testing.T) {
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
