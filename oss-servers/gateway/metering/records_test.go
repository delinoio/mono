// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"encoding/json"
	"testing"
	"time"
)

var start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func sample(id string) Record {
	return Record{
		ID: id, Workspace: "w", Provider: "p", ProviderKey: "k", Account: "account", Model: "m", Alias: "coding",
		User: "operator", Team: "team", Customer: "c", At: start, Tags: map[string]string{"project": "a"},
		Price: Price{InputUSD: "0.000001", OutputUSD: "0.000002"},
		Usage: Usage{Input: 10, Output: 5, Cached: 3, Reasoning: 2},
	}
}

func TestAttribution(t *testing.T) {
	t.Parallel()
	var s State
	put := func(r Record) {
		t.Helper()
		if err := s.Record(r); err != nil {
			t.Fatal(err)
		}
	}
	primary := sample("a")
	put(primary)
	put(primary)
	primary.Tags["project"] = "changed"
	if err := s.Record(primary); err != ErrConflict {
		t.Fatal(err)
	}
	second := sample("b")
	second.Customer = "another"
	second.Shadow = true
	second.Usage.ChargeUSD = "0.000030"
	second.Price.OutputUSD = "1.35"
	put(second)
	mock := sample("mock")
	mock.Mock = true
	put(mock)
	other := sample("a")
	other.Workspace = "other"
	put(other)
	estimate := sample("estimate")
	estimate.Estimated = true
	estimate.Price.InputUSD = "0.000002"
	put(estimate)
	free := sample("free")
	free.Price = Price{Free: true}
	put(free)
	wire, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var restored State
	if err := json.Unmarshal(wire, &restored); err != nil {
		t.Fatal(err)
	}
	if err := restored.Record(sample("a")); err != nil {
		t.Fatal(err)
	}
	report := func(input string) Report {
		t.Helper()
		value, err := restored.Execute("w", "usage.get", json.RawMessage(input), start)
		if err != nil {
			t.Fatal(err)
		}
		return value.(Report)
	}
	all := report(`{"GroupBy":"tag:project"}`)
	if all.MicroUSD != 80 || all.Requests != 4 || all.ShadowRequests != 1 || all.ShadowMicroUSD != 30 || all.EstimatedRequests != 1 || all.ReportedRequests != 1 || all.FreeRequests != 1 || all.Tokens != 60 || all.Cached != 12 || all.Reasoning != 8 || all.Groups["a"] != all.Totals {
		t.Fatal(all)
	}
	if r := report(`{"Customer":"c","GroupBy":"ProviderKey","Tags":{"project":"a"}}`); r.Groups["k"].MicroUSD != 50 || r.Requests != 3 {
		t.Fatal(r)
	}
	if r := report(`{"To":"2026-01-01T00:00:00Z"}`); r.Requests != 0 {
		t.Fatal(r)
	}
	rows, err := restored.Execute("w", "usage.list", json.RawMessage(`{"Customer":"another"}`), start)
	if err != nil || len(rows.([]Record)) != 1 || rows.([]Record)[0].ID != "b" {
		t.Fatal(rows, err)
	}
	for _, invalid := range []string{`{"Workspace":"other"}`, `{"GroupBy":"wrong"}`, `null`, `{"From":"bad"}`, `{}{}`} {
		if _, err := restored.Execute("w", "usage.get", json.RawMessage(invalid), start); err == nil {
			t.Fatal(invalid)
		}
	}
}

func TestReconciliation(t *testing.T) {
	t.Parallel()
	var s State
	unknown := sample("b")
	unknown.Price = Price{}
	for _, r := range []Record{sample("a"), unknown} {
		if err := s.Record(r); err != nil {
			t.Fatal(err)
		}
	}
	request := map[string]any{"Account": "account", "Currency": "USD", "From": start, "To": start.Add(time.Hour)}
	call := func(workspace, action string, wantErr bool) Reconciliation {
		t.Helper()
		body, _ := json.Marshal(request)
		out, err := s.Execute(workspace, action, body, start.Add(time.Hour))
		if (err != nil) != wantErr {
			t.Fatal(action, err)
		}
		if err != nil {
			return Reconciliation{}
		}
		return out.(Reconciliation)
	}
	check := func() Reconciliation { return call("w", "billing.get", false) }
	if r := check(); r.Statement != nil || r.DeltaMicroUSD != nil || r.Unpriced != 1 || r.MicroUSD != 20 {
		t.Fatal(r)
	}
	call("w", "billing.set", true)
	request["MicroUSD"] = 0
	call("w", "billing.set", false)
	if r := check(); r.Statement == nil || r.Statement.MicroUSD != 0 || *r.DeltaMicroUSD != -20 || !r.Statement.LastSync.Equal(start.Add(time.Hour)) {
		t.Fatal(r)
	}
	if r := call("other", "billing.get", false); r.Statement != nil || r.Requests != 0 {
		t.Fatal(r)
	}
	request["MicroUSD"] = 100
	call("w", "billing.set", false)
	if len(s.Statements["w"]) != 1 {
		t.Fatal("updated statement duplicated")
	}
	request["Currency"] = "EUR"
	call("w", "billing.set", true)
	request["Currency"] = "USD"
	if _, err := s.Resolve("other", "b", "0.00004"); err != ErrInvalid {
		t.Fatal(err)
	}
	if _, err := s.Resolve("w", "b", "-1"); err != ErrInvalid {
		t.Fatal(err)
	}
	if cost, err := s.Resolve("w", "b", "0.00004"); cost != 40 || err != nil {
		t.Fatal(cost, err)
	}
	if _, err := s.Resolve("w", "b", "0.00005"); err != ErrConflict {
		t.Fatal(err)
	}
	if r := check(); r.Unpriced != 0 || *r.DeltaMicroUSD != 40 {
		t.Fatal(r)
	}
	unknown.ID = "c"
	if err := s.Record(unknown); err != nil {
		t.Fatal(err)
	}
	s.Purge(start.Add(24 * time.Hour))
	if r := check(); r.Unpriced != 1 || r.Requests != 1 || r.Statement != nil {
		t.Fatal(r)
	}
}

func TestPurgeInvalidatesPartialStatement(t *testing.T) {
	t.Parallel()
	var s State
	cutoff := start.Add(time.Hour)
	for _, id := range []string{"early", "late"} {
		r := sample(id)
		if id == "late" {
			r.At = cutoff
		}
		if err := s.Record(r); err != nil {
			t.Fatal(err)
		}
	}
	st := Statement{Account: "account", Currency: "USD", From: start, To: start.Add(2 * time.Hour), MicroUSD: 40}
	if r, err := s.reconcile("w", st, true); err != nil || *r.DeltaMicroUSD != 0 {
		t.Fatal(r, err)
	}
	retained := st
	retained.From, retained.MicroUSD = cutoff, 20
	if _, err := s.reconcile("w", retained, true); err != nil {
		t.Fatal(err)
	}
	s.Purge(cutoff)
	if r, err := s.reconcile("w", st, false); err != nil || r.MicroUSD != 20 || r.Statement != nil || r.DeltaMicroUSD != nil {
		t.Fatal(r, err)
	}
	if r, err := s.reconcile("w", retained, false); err != nil || *r.DeltaMicroUSD != 0 {
		t.Fatal(r, err)
	}
}
