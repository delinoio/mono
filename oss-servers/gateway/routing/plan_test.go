// SPDX-License-Identifier: Apache-2.0

package routing

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var start = time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)

func fixture() (Request, Alias) {
	req := Request{
		Workspace: "team", Key: "vk", User: "member", ID: "request", Session: "private-session",
		Model: "coding", IP: "192.0.2.23", Input: 5, Output: 5, Features: []string{"tools", "image"},
	}
	return req, Alias{
		Workspace: "team", Name: "coding",
		Candidates: []Candidate{
			{Provider: "local", Key: "k", Account: "org", Model: "small", Local: true, Context: 10, Cost: 4,
				Region: "us", Features: []string{"tools", "image"}, RetentionDays: new(0)},
			{Provider: "remote", Key: "k", Account: "org2", Model: "large", Context: 100, Cost: 2,
				Region: "eu", Features: []string{"tools", "image"}, RetentionDays: new(7)},
		},
	}
}

func TestPolicyIntersection(t *testing.T) {
	t.Parallel()
	scopes := []Policy{
		{Models: []string{"small", "large"}, Providers: []string{"local", "remote"}, CIDRs: []string{"192.0.2.0/24", "2001:db8::/32"}, MaxRetentionDays: new(30)},
		{Models: []string{"small"}, CIDRs: []string{"192.0.2.16/28", "2001:db8::1"}, MaxRetentionDays: new(0)},
		{Providers: []string{"local"}, Regions: []string{"us"}, LocalOnly: true},
	}
	got, err := Intersect(scopes...)
	want := Policy{Models: []string{"small"}, Providers: []string{"local"}, Regions: []string{"us"}, LocalOnly: true,
		CIDRs: []string{"192.0.2.16/28", "2001:db8::1/128"}, MaxRetentionDays: new(0)}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("intersection %+v, %v", got, err)
	}
	if !got.permitsIP("::ffff:192.0.2.20") || !got.permitsIP("2001:db8::1") || got.permitsIP("2001:db8::2") || got.permitsIP("192.0.2.1") || got.permitsIP("bad") {
		t.Fatal("incorrect CIDR check")
	}
	for _, bad := range []Policy{{CIDRs: []string{"192.0.2.7/44"}}, {CIDRs: []string{"fe80::1%lo"}}, {MaxRetentionDays: new(-1)}, {Providers: []string{""}}} {
		if p, err := Intersect(bad); err == nil || allows(p.Providers, "any") {
			t.Fatalf("invalid policy %+v granted", bad)
		}
	}
	for _, deny := range []Policy{{Models: []string{}}, {Providers: []string{"other"}}, {Regions: []string{}}, {CIDRs: []string{"198.51.100.0/24"}}} {
		got, err := Intersect(want, deny, Policy{})
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var restored Policy
		if err = json.Unmarshal(b, &restored); err != nil {
			t.Fatal(err)
		}
		req, a := fixture()
		if _, err := new(State).Plan(req, a, []Policy{restored}, start); !errors.Is(err, ErrNoRoute) {
			t.Fatalf("empty policy became unrestricted: %s", b)
		}
	}
}

func TestRejectsBeforeSelection(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		change func(*Candidate)
	}{
		{"credential_unavailable", func(c *Candidate) { c.Unverified = true }},
		{"credential_unavailable", func(c *Candidate) { c.Disabled = true }},
		{"credential_grant_denied", func(c *Candidate) { c.Keys = []string{"other"} }},
		{"credential_grant_denied", func(c *Candidate) { c.Users = []string{"other"} }},
		{"credential_grant_denied", func(c *Candidate) { c.Models = []string{"other"} }},
		{"local_only", func(c *Candidate) { c.Local = false }},
		{"region_denied", func(c *Candidate) { c.Region = "" }},
		{"retention_denied", func(c *Candidate) { c.RetentionDays = nil }},
		{"retention_denied", func(c *Candidate) { c.RetentionDays = new(1) }},
		{"account_mismatch", func(c *Candidate) { c.Account = "new" }},
		{"context_limit", func(c *Candidate) { c.Context = 9 }},
		{"unsupported:image", func(c *Candidate) { c.Features = []string{"tools"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, a := fixture()
			req.Account = "org"
			a.LocalOnly = true
			tc.change(&a.Candidates[0])
			p, err := new(State).Plan(req, a, []Policy{{Regions: []string{"us"}, MaxRetentionDays: new(0)}}, start)
			if !errors.Is(err, ErrNoRoute) || len(p.Routes) != 0 || len(p.Denied) != 2 || !slices.Contains(p.Denied[0].Reasons, tc.name) || !slices.Contains(p.Denied[1].Reasons, "local_only") {
				t.Fatalf("%+v %v", p, err)
			}
		})
	}
	req, a := fixture()
	req.Workspace = "other"
	p, err := new(State).Plan(req, a, nil, start)
	if !errors.Is(err, ErrNoRoute) || len(p.Denied) != 0 {
		t.Fatalf("cross-workspace disclosure %+v", p)
	}
	req.Workspace = a.Workspace
	req.Input = math.MaxInt64
	if _, err := new(State).Plan(req, a, nil, start); err == nil {
		t.Fatal("token overflow admitted")
	}
	a.Candidates[0].Mock = true
	if !errors.Is(a.Validate(), ErrInvalidAlias) {
		t.Fatal("Mock route can leave Mock")
	}
	a.Candidates[1] = a.Candidates[0]
	if !errors.Is(a.Validate(), ErrInvalidAlias) {
		t.Fatal("duplicate candidate")
	}
}

func TestAffinityAndRules(t *testing.T) {
	t.Parallel()
	req, a := fixture()
	req.Task = "review"
	req.Text = "private text with KEYWORD"
	req.Complexity = 9
	a.Rules = []Rule{{Name: "analysis", Task: "review", Keywords: []string{"keyword"}, MinComplexity: 9, Model: "large"}}
	var s State
	plan, err := s.Plan(req, a, nil, start)
	if err != nil || plan.Rule != "analysis" || plan.Routes[0].Model != "large" || !reflect.DeepEqual(s, State{}) {
		t.Fatalf("simulation %+v %v", plan, err)
	}
	s.Success(req, plan.Routes[0], start)
	data, err := json.Marshal(s)
	if err != nil || strings.Contains(string(data), req.Session) || strings.Contains(string(data), "private") {
		t.Fatal("persisted raw inputs")
	}
	var restored State
	if err = json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	req.Complexity--
	plan, err = restored.Plan(req, a, nil, start)
	if err != nil || !plan.Affinity || plan.Rule != "" || plan.Routes[0].Model != "large" {
		t.Fatalf("missed affinity %+v", plan)
	}
	plan, err = restored.Plan(req, a, []Policy{{Providers: []string{"local"}}}, start)
	if err != nil || plan.Affinity || len(plan.Routes) != 1 || plan.Routes[0].Model != "small" {
		t.Fatalf("grant bypass %+v", plan)
	}
	req.Key = "other"
	plan, err = restored.Plan(req, a, nil, start)
	if err != nil || plan.Affinity || plan.Routes[0].Model != "small" {
		t.Fatalf("affinity crossed key %+v", plan)
	}
	restored.Prune(start.Add(time.Second))
	if len(restored.Sessions) != 0 {
		t.Fatal("session retained")
	}
}

func TestOrdering(t *testing.T) {
	t.Parallel()
	req, a := fixture()
	var s State
	s.Observe(a.Candidates[0], Failure, time.Second, start, HealthConfig{})
	s.Observe(a.Candidates[1], Success, time.Millisecond, start, HealthConfig{})
	for _, strategy := range []Strategy{ByCost, ByLatency, ByAvailability} {
		a.Strategy = strategy
		p, err := s.Plan(req, a, nil, start)
		if err != nil || p.Routes[0].Model != "large" {
			t.Fatalf("strategy %q %+v %v", strategy, p, err)
		}
	}
	a.Candidates[1].KeyPriority = 1
	p, err := s.Plan(req, a, nil, start)
	if err != nil || p.Routes[0].Model != "small" {
		t.Fatalf("priority %+v %v", p, err)
	}
	a.Strategy = ByPriority
	a.Candidates[1].KeyPriority = 0
	a.Candidates[1].Weight = 3
	a.Candidates[0].Weight = 1
	var large int
	for i := range 1000 {
		req.ID = strconv.Itoa(i)
		p, err := s.Plan(req, a, nil, start)
		if err != nil || len(p.Routes) != 2 || p.Routes[0].Model == p.Routes[1].Model {
			t.Fatalf("weighted order %+v %v", p, err)
		}
		if p.Routes[0].Model == "large" {
			large++
		}
	}
	if large < 690 || large > 810 {
		t.Errorf("weighted selection chose large %d of 1000", large)
	}
}
