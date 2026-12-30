// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway/config"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
)

func TestBackupCreateRequiresViewAndManageKeys(t *testing.T) {
	t.Parallel()
	g, owner := newInstallation(t)
	ws := owner.Workspace
	ctx := t.Context()
	if _, err := executeAction(ctx, g, owner.Token, ws, "provider.set", provider{
		Name: "fixture", BaseURL: "https://fixture.example.test", Operations: []string{chatOp},
	}); err != nil {
		t.Fatal(err)
	}
	if err := g.db.Update(ctx, func(s *state) error {
		id := newID()
		s.Usage.Records = map[string]map[string]metering.Record{
			ws: {id: {ID: id, Workspace: ws, Provider: "fixture", At: time.Now().UTC()}},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name        string
		permissions []identity.Permission
		allowed     bool
	}{
		{"manage keys only", []identity.Permission{identity.ManageKeys}, false},
		{"view only", []identity.Permission{identity.View}, false},
		{"both permissions", []identity.Permission{identity.View, identity.ManageKeys}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := executeAction(t.Context(), g, owner.Token, ws, "service.create", identity.Input{
				Name: tc.name, Scope: ws, Role: identity.Admin, Permissions: tc.permissions,
			})
			if err != nil {
				t.Fatal(err)
			}
			var service identity.IssuedService
			if err := json.Unmarshal([]byte(out), &service); err != nil {
				t.Fatal(err)
			}
			req := connect.NewRequest(&v1.ExecuteRequest{
				Action: "backup.create", Workspace: ws, InputJson: `{"Password":"an archive password"}`,
			})
			req.Header().Set("Authorization", "Bearer "+service.Token)
			derived := false
			g.archiveKDF.run = func(work func()) {
				derived = true
				work()
			}
			res, err := g.Execute(t.Context(), req)
			if tc.allowed {
				if err != nil {
					t.Fatal(err)
				}
				var result struct{ Archive []byte }
				if err := json.Unmarshal([]byte(res.Msg.ResultJson), &result); err != nil || len(result.Archive) == 0 {
					t.Fatal("backup returned no archive", err)
				}
				return
			}
			if connect.CodeOf(err) != connect.CodePermissionDenied || res != nil || derived {
				t.Fatalf("backup refusal: code=%v response=%t derived=%t", connect.CodeOf(err), res != nil, derived)
			}
			if err := g.db.View(t.Context(), func(s *state) error {
				entry := s.Audit[len(s.Audit)-1]
				if entry.Actor != service.ID || entry.Action != "backup.create" || entry.Target != ws ||
					!entry.Rejected || entry.Outcome != "permission_denied" {
					t.Error("missing audit entry for rejected backup:", entry)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRestoreRequiresLedger(t *testing.T) {
	t.Parallel()
	var s state
	snapshot, err := snapshotSettings(&s, "src")
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Grants = json.RawMessage(`{"Workspace":{"ID":"src"}}`)
	key := &archiveKey{key: make([]byte, 32)}
	payload, err := config.Backup(key.key, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	for _, ws := range []string{"src", "dst"} {
		in, err := json.Marshal(backupInput{Password: "example-password", SourceWorkspace: "src", Archive: append(make([]byte, saltSize), payload...)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := restoreSettings(&s, "actor", ws, "backup.restore", in, key, time.Now()); !errors.Is(err, config.ErrBackup) {
			t.Fatal("accepted missing ledger", ws, err)
		}
	}
}

func TestPortableBalances(t *testing.T) {
	t.Parallel()
	var s state
	now := time.Now().UTC()
	limits := ledger.Limits{Windows: []ledger.Window{{Period: ledger.Daily, TimeZone: "UTC", Reset: "00:00", Amount: 100, Action: ledger.Block}}}
	s.space("src").Config.Policy.Limits = limits
	req := ledger.Request{ID: "r", Workspace: "src", Candidates: []ledger.Candidate{{Cost: 80, Scopes: []ledger.Scope{{ID: "src/workspace/src", Limits: limits}}}}}
	if _, err := s.Ledger.Admit(req, now); err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"Password": "example-password"}
	backup := func() []byte {
		return settingsCall(t, &s, "src", "backup.create", input, true).(map[string][]byte)["Archive"]
	}
	in := map[string]any{"Password": input["Password"], "SourceWorkspace": "src", "Archive": backup()}
	settingsCall(t, &s, "dst", "backup.restore", in, false)
	if err := s.Ledger.Settle("r", 80, 10, now); err != nil {
		t.Fatal(err)
	}
	in["Archive"] = backup()
	preview := settingsCall(t, &s, "dst", "backup.restore", in, true).(config.Preview)
	if len(s.Ledger.Accounts) != 1 {
		t.Fatal("preview wrote balances")
	}
	in["Confirmation"] = preview.Confirmation
	settingsCall(t, &s, "other", "backup.restore", in, false)
	settingsCall(t, &s, "dst", "backup.restore", in, true)
	req.Workspace = "dst"
	req.ID = "second"
	req.Candidates[0].Scopes[0].ID = "dst/workspace/dst"
	req.Candidates[0].Cost = 21
	if _, err := s.Ledger.Admit(req, now); !errors.Is(err, ledger.ErrBudget) {
		t.Fatal("forgot daily spend", err)
	}
	req.Candidates[0].Cost = 20
	if _, err := s.Ledger.Admit(req, now); err != nil {
		t.Fatal(err)
	}
	if a := s.Ledger.Accounts["dst/workspace/dst"]; a.Used != 80 || a.Requests != 2 || a.Tokens != 10 {
		t.Fatal(a)
	}
}

func TestPortableGrants(t *testing.T) {
	t.Parallel()
	var s state
	now := time.Now().UTC()
	const password = "example-password"
	owner, err := s.Identity.Bootstrap("owner@example.org", password, now)
	if err != nil {
		t.Fatal(err)
	}
	src := owner.Workspace
	team := s.Identity.Workspaces[src].Team
	call := func(action string, in any) any {
		b, _ := json.Marshal(in)
		r, err := s.Identity.Execute(owner.Actor, action, b, now)
		if err != nil {
			t.Fatal(action, err)
		}
		return r
	}
	ticket := call("invite", map[string]string{"Email": "person@example.org", "Scope": team, "Role": "member"}).(identity.Ticket)
	person := call("accept", map[string]string{"Token": ticket.Token, "Password": password}).(identity.Session)
	org := s.Identity.Teams[team].Organization
	destTeam := call("team.create", map[string]string{"Name": "Destination", "Organization": org}).(identity.Team)
	var ws string
	for id, w := range s.Identity.Workspaces {
		if w.Team == destTeam.ID {
			ws = id
		}
	}
	archive := settingsCall(t, &s, src, "backup.create", map[string]string{"Password": password}, true).(map[string][]byte)["Archive"]
	mapping := grantMapping{SourceScope: team, SourceUser: person.Actor, User: person.Actor, Role: identity.Member}
	input := map[string]any{"SourceWorkspace": src, "Password": password, "Archive": archive, "GrantMappings": []grantMapping{mapping}}
	restore := func(ok bool) config.Preview {
		t.Helper()
		b, _ := json.Marshal(input)
		result, err := restoreSettings(&s, owner.Actor, ws, "backup.restore", b, inlineArchiveKey("backup.restore", b), now)
		if (err == nil) != ok {
			t.Fatal("unexpected restore outcome", err)
		}
		if err != nil {
			return config.Preview{}
		}
		return result.(config.Preview)
	}
	p := restore(true)
	if s.Identity.Authorize(person.Actor, ws, identity.View) {
		t.Fatal("preview installed a role")
	}
	input["Confirmation"] = p.Confirmation
	delete(input, "GrantMappings")
	restore(false)
	input["GrantMappings"] = []grantMapping{mapping}
	if s.Identity.Authorize(person.Actor, ws, identity.View) {
		t.Fatal("rejected restore installed a role")
	}
	restore(true)
	if !s.Identity.Authorize(person.Actor, ws, identity.Use) || s.Identity.Authorize(person.Actor, ws, identity.Manage) || len(s.Audit) != 1 || s.Audit[0].Action != "role.bind" {
		t.Fatal("bad grant")
	}
}

// Inference records caller labels as sent, so every one of them must survive an
// archive, including those that look like inline secrets.
func TestBackupKeepsUsageLabels(t *testing.T) {
	t.Parallel()
	const page = "https://app.example.com/page"
	for name, record := range map[string]metering.Record{
		"query":         {Tags: map[string]string{"source": page + "?utm=1"}},
		"fragment":      {Tags: map[string]string{"source": page + "#a"}},
		"userinfo":      {Tags: map[string]string{"referrer": "https://u:p@example.com/"}},
		"token":         {Tags: map[string]string{"token": "x"}},
		"password":      {Tags: map[string]string{"password": "x"}},
		"secret":        {Tags: map[string]string{"secret": "x"}},
		"headers":       {Tags: map[string]string{"headers": "x"}},
		"authorization": {Tags: map[string]string{"authorization": "x"}},
		"customer":      {Customer: "https://c.example.com/?id=1"},
		"run":           {Run: page + "?run=1"},
		"plain":         {Tags: map[string]string{"project": "alpha"}},
		"untagged":      {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			record.ID, record.Workspace, record.At = "r", "src", time.Unix(900, 0).UTC()
			record.Usage = metering.Usage{Input: 10, Output: 5}
			record.Price = metering.Price{InputUSD: "0.001", OutputUSD: "0.002"}
			var s state
			if err := s.Usage.Record(record); err != nil {
				t.Fatal(err)
			}
			report := func(ws string) (any, any) {
				return settingsUsage(t, &s, ws, "usage.list", `{}`), settingsUsage(t, &s, ws, "usage.get", `{"GroupBy":"tag:project"}`)
			}
			records, groups := report("src")
			input := map[string]any{"Password": "example-password"}
			archive := settingsCall(t, &s, "src", "backup.create", input, true).(map[string][]byte)["Archive"]
			// Restore in place, first with the records live and then without them,
			// so that both the merged and the archived records are inspected.
			input["Archive"] = archive
			for _, live := range []bool{true, false} {
				if !live {
					delete(s.Usage.Records, "src")
				}
				delete(input, "Confirmation")
				input["Confirmation"] = settingsCall(t, &s, "src", "backup.restore", input, true).(config.Preview).Confirmation
				settingsCall(t, &s, "src", "backup.restore", input, true)
				if gotRecords, gotGroups := report("src"); !reflect.DeepEqual(gotRecords, records) || !reflect.DeepEqual(gotGroups, groups) {
					t.Fatal("changed usage", live, gotRecords, gotGroups)
				}
			}
			// A transfer to an empty workspace changes only the record's workspace.
			delete(input, "Confirmation")
			input["SourceWorkspace"] = "src"
			input["Confirmation"] = settingsCall(t, &s, "dst", "backup.restore", input, true).(config.Preview).Confirmation
			settingsCall(t, &s, "dst", "backup.restore", input, true)
			moved := s.Usage.Records["dst"]["r"]
			moved.Workspace = "src"
			if !reflect.DeepEqual(moved, s.Usage.Records["src"]["r"]) {
				t.Fatal("changed transferred record", moved)
			}
			if _, got := report("dst"); !reflect.DeepEqual(got, groups) {
				t.Fatal("changed transferred groups", got)
			}
		})
	}
}

func settingsUsage(t *testing.T, s *state, ws, action, input string) any {
	t.Helper()
	result, err := s.Usage.Execute(ws, action, json.RawMessage(input), time.Unix(1000, 0))
	if err != nil {
		t.Fatal(action, err)
	}
	return result
}

// inlineArchiveKey derives the key that Execute derives before its transaction.
func inlineArchiveKey(action string, raw json.RawMessage) *archiveKey {
	k := prepareArchiveKey(action, raw)
	if k != nil {
		k.derive()
	}
	return k
}
