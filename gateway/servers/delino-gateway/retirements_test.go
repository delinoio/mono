// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/delinoio/gateway/servers/delino-gateway/catalog"
	"github.com/delinoio/gateway/servers/delino-gateway/identity"
	"github.com/delinoio/gateway/servers/delino-gateway/keys"
	"github.com/delinoio/gateway/servers/delino-gateway/metering"
)

func TestRetirementImpact(t *testing.T) {
	var s state
	now := time.Now().UTC()
	owner, err := s.Identity.Bootstrap("owner@example.org", "example-password", now)
	if err != nil {
		t.Fatal(err)
	}
	ws := owner.Workspace
	cfg := &s.space(ws).Config
	cfg.Providers = map[string]provider{"p": {Name: "p"}}
	cfg.Aliases = map[string]alias{"coding": {Name: "coding", Routes: []route{{Provider: "p", Model: "new"}, {Provider: "p", Model: "old"}}}}
	retired := now.Add(24 * time.Hour)
	if err := s.Catalog.Sync(ws, "p", []catalog.Update{{ID: "old", Replacement: "new", RetiresAt: &retired}, {ID: "new", Context: 8192}}, now); err != nil {
		t.Fatal(err)
	}
	issue := func(input string) string {
		result, err := s.Keys.Execute(owner.Actor, ws, "key.issue", json.RawMessage(input), now)
		if err != nil {
			t.Fatal(err)
		}
		return result.(keys.Issued).KeyID
	}
	active := issue("{}")
	issue(`{"Models":["new"]}`)
	revoked := issue("{}")
	s.Keys.Keys[revoked].RevokedAt = now
	a := attempt{Provider: "p", Model: "old"}
	s.Requests = map[string]*trace{
		"r":       {Workspace: ws, Key: revoked, At: now, Attempts: []attempt{a, a}},
		"foreign": {Workspace: "other", Key: "other", At: now, Attempts: []attempt{a}},
		"early":   {Workspace: ws, Key: "early", At: now.AddDate(0, 0, -31), Attempts: []attempt{a}},
	}
	s.Usage.Records = map[string]map[string]metering.Record{ws: {"r": {Key: revoked, Provider: "p", Model: "old", At: now, MicroUSD: 20}}}
	g := gateway{}
	result, err := g.dispatchManagement(&s, owner.Actor, ws, "model.retirements", json.RawMessage(`{"Days":2}`), identity.Verified{}, now)
	if err != nil {
		t.Fatal(err)
	}
	rows := result.([]retirement)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	r := rows[0]
	if !slices.Equal(r.Aliases, []string{"coding"}) || !slices.Equal(r.PotentialKeys, []string{active}) || !slices.Equal(r.RecentKeys, []string{revoked}) || r.Usage.MicroUSD != 20 || r.AttemptedRequests != 1 || r.Suggested == nil || r.Suggested.Context != 8192 {
		t.Fatal(r)
	}
}
