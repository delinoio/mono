// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/identity"
)

func TestRefusedCallsKeepBoundedAuditStorage(t *testing.T) {
	t.Parallel()
	g, owner := newInstallation(t)
	g.auditLimit = 3
	ws := owner.Workspace
	var service identity.IssuedService
	out, err := executeAction(t.Context(), g, owner.Token, ws, "service.create", map[string]any{"Name": "reader", "Scope": ws, "Role": "viewer", "Permissions": []string{"view"}})
	if err != nil || json.Unmarshal([]byte(out), &service) != nil {
		t.Fatal("no service", err)
	}
	refuse := func(token, action string, times int) {
		t.Helper()
		for range times {
			if _, err := executeAction(t.Context(), g, token, ws, action, struct{}{}); err == nil {
				t.Fatal("accepted", action)
			}
		}
	}
	// Anonymous calls after the denials must not remove them.
	refuse(service.Token, "provider.set", 5)
	refuse("", "identity.list", 7)
	refuse("", "no.such.action", 2)

	out, err = executeAction(t.Context(), g, owner.Token, "", "audit.list", struct{}{})
	var listed []audit
	if err != nil || json.Unmarshal([]byte(out), &listed) != nil {
		t.Fatal(err)
	}
	entries, totals := map[string]int{}, map[string]uint64{}
	for _, a := range listed {
		switch {
		case a.Count > 0:
			totals[a.Action+" "+a.Outcome] = a.Count
		case a.anonymous():
			entries["anonymous"]++
		case a.refused():
			entries["denied"]++
		default:
			entries[a.Action]++
		}
	}
	if entries["anonymous"] != 3 || entries["denied"] != 3 || entries["service.create"] != 1 {
		t.Fatal("unexpected entries", entries)
	}
	want := map[string]uint64{
		"provider.set permission_denied":        5,
		"identity.list authentication_required": 7,
		"unknown authentication_required":       2,
	}
	if len(totals) != len(want) {
		t.Fatal("unexpected totals", totals)
	}
	for key, count := range want {
		if totals[key] != count {
			t.Fatal("unexpected total", key, totals[key])
		}
	}
	// A workspace list has no totals of the installation.
	out, err = executeAction(t.Context(), g, owner.Token, ws, "audit.list", struct{}{})
	if err != nil || json.Unmarshal([]byte(out), &listed) != nil {
		t.Fatal(err)
	}
	for _, a := range listed {
		if a.Count > 0 || a.Workspace != ws {
			t.Fatal("unexpected workspace row", a)
		}
	}
}

func TestSweepBoundsEarlierAuditEntries(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	g := gateway{auditTTL: time.Hour, auditLimit: 2}
	s := &state{Refusals: map[string]map[string]refusalCount{
		"login": {"authentication_required": {ID: "old", At: now.Add(-2 * time.Hour), Count: 4}},
	}}
	// The limit for anonymous calls does not depend on the refusal flag.
	for _, id := range []string{"1", "2", "3", "4"} {
		s.Audit = append(s.Audit,
			audit{At: now, ID: "anonymous-" + id, Outcome: "authentication_required"},
			audit{At: now, ID: "known-" + id, Actor: "person", Outcome: "success"})
	}
	if err := g.sweep(s, now); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, a := range s.Audit {
		ids = append(ids, a.ID)
	}
	if !slices.Equal(ids, []string{"known-1", "known-2", "anonymous-3", "known-3", "anonymous-4", "known-4"}) || len(s.Refusals) != 0 {
		t.Fatal("unexpected retention", ids, s.Refusals)
	}
}
