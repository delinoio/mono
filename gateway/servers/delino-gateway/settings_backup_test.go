// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/delinoio/gateway/servers/delino-gateway/config"
	"github.com/delinoio/gateway/servers/delino-gateway/identity"
	"github.com/delinoio/gateway/servers/delino-gateway/ledger"
)

func TestPortableBalances(t *testing.T) {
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
		result, err := restoreSettings(&s, owner.Actor, ws, "backup.restore", b, now)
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
