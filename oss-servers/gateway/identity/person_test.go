// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/json"
	"testing"
	"time"
)

func TestPerson(t *testing.T) {
	t.Parallel()
	var s State
	now := time.Now()
	const password = "local fixture password"
	owner, err := s.Bootstrap("owner@example.test", password, now)
	if err != nil {
		t.Fatal(err)
	}
	call := func(actor, action string, in any) any {
		t.Helper()
		raw, _ := json.Marshal(in)
		out, err := s.Execute(actor, action, raw, now)
		if err != nil {
			t.Fatal(action, err)
		}
		return out
	}
	svc := call(owner.Actor, "service.create", map[string]any{"Name": "agent", "Scope": owner.Workspace, "Role": "admin", "Permissions": []string{"use"}}).(IssuedService)
	for actor, want := range map[string]string{owner.Actor: owner.Actor, svc.ID: owner.Actor, "": "", "absent": ""} {
		if got := s.Person(actor); got != want {
			t.Errorf("Person(%q) = %q, want %q", actor, got, want)
		}
	}
	if s.RecoveredSince(owner.Actor, time.Time{}) {
		t.Fatal("no recovery happened")
	}
	ticket := call(owner.Actor, "recover", map[string]string{"User": owner.Actor}).(Ticket)
	call("", "reset", map[string]string{"Token": ticket.Token, "Password": password})
	if !s.RecoveredSince(owner.Actor, now) || s.RecoveredSince(owner.Actor, now.Add(time.Second)) {
		t.Fatal("the recovery time is wrong")
	}
	delete(s.Accounts, owner.Actor)
	if s.Person(svc.ID) != "" {
		t.Fatal("a service outlived its person")
	}
}
