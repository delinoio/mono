// SPDX-License-Identifier: Apache-2.0

package routing

import (
	"errors"
	"net/http"
	"testing"
	"time"
)

func headers(pairs ...string) http.Header {
	h := http.Header{}
	for i := 0; i < len(pairs); i += 2 {
		h.Set(pairs[i], pairs[i+1])
	}
	return h
}

func TestCounterWithoutUsableResetRecovers(t *testing.T) {
	t.Parallel()
	day := start.Add(24 * time.Hour)
	for _, group := range []string{"", "shared"} {
		for _, form := range []struct{ requests, requestsReset, tokens, tokensReset string }{
			{"X-Ratelimit-Remaining-Requests", "X-Ratelimit-Reset-Requests", "X-Ratelimit-Remaining-Tokens", "X-Ratelimit-Reset-Tokens"},
			{"Anthropic-Ratelimit-Requests-Remaining", "Anthropic-Ratelimit-Requests-Reset", "Anthropic-Ratelimit-Tokens-Remaining", "Anthropic-Ratelimit-Tokens-Reset"},
		} {
			for _, reset := range []string{"missing", "", "soon", "1700000000", "-5s"} {
				req, a := fixture()
				req.Input, req.Output = 300, 300
				a.Candidates = a.Candidates[:1]
				a.Candidates[0].QuotaGroup = group
				a.Candidates[0].Context = 1000
				c, twin := a.Candidates[0], a.Candidates[0]
				if group != "" {
					twin.Key = "sibling"
				}
				observe := func(counter, resetHeader, n string) *State {
					var s State
					h := headers(counter, n)
					if reset != "missing" {
						h.Set(resetHeader, reset)
					}
					s.UpdateQuota(twin, h, start)
					return &s
				}
				check := func(s *State) {
					t.Helper()
					p, err := s.Plan(req, a, nil, start)
					if !errors.Is(err, ErrNoRoute) || p.Denied[0].Reasons[0] != "quota_exhausted" {
						t.Fatalf("%q: not enforced: %+v %v", reset, p, err)
					}
					if p, err := s.Plan(req, a, nil, day); err != nil || len(p.Routes) != 1 {
						t.Fatalf("%q: route did not recover: %v", reset, err)
					}
					if err := s.Consume(c, 600, day); err != nil {
						t.Fatal(err)
					}
				}
				check(observe(form.requests, form.requestsReset, "0"))
				check(observe(form.tokens, form.tokensReset, "507"))
				s := observe(form.requests, form.requestsReset, "1")
				if s.Consume(c, 600, start) != nil || !errors.Is(s.Consume(twin, 600, start), ErrQuota) {
					t.Fatalf("%q: overbooked", reset)
				}
				check(s)
			}
		}
	}
}

func TestCounterResetForms(t *testing.T) {
	t.Parallel()
	_, a := fixture()
	c := a.Candidates[0]
	for value, want := range map[string]time.Duration{"10": 10 * time.Second, "1.5": 1500 * time.Millisecond, "300": 5 * time.Minute, "1m30s": 90 * time.Second, "20s": 20 * time.Second} {
		var s State
		s.UpdateQuota(c, headers("X-Ratelimit-Remaining-Requests", "0", "X-Ratelimit-Reset-Requests", value), start)
		q := s.Quota(c, start)
		if q.Requests == nil || q.RequestsReset.Sub(start) != want || q.RequestsResetAssumed || s.Quota(c, start.Add(want)).Requests != nil {
			t.Fatalf("%s: %+v", value, q)
		}
	}
	// A later known reset replaces an assumed one. An assumed one never
	// replaces a known one or moves the assumed end.
	var s State
	s.UpdateQuota(c, headers("X-Ratelimit-Remaining-Requests", "5"), start)
	s.UpdateQuota(c, headers("X-Ratelimit-Remaining-Requests", "4"), start.Add(30*time.Second))
	if q := s.Quota(c, start.Add(30*time.Second)); !q.RequestsResetAssumed || !q.RequestsReset.Equal(start.Add(time.Minute)) {
		t.Fatalf("%+v", q)
	}
	s.UpdateQuota(c, headers("X-Ratelimit-Remaining-Requests", "0", "X-Ratelimit-Reset-Requests", "1h"), start.Add(40*time.Second))
	s.UpdateQuota(c, headers("X-Ratelimit-Remaining-Requests", "0"), start.Add(50*time.Second))
	if q := s.Quota(c, start.Add(50*time.Second)); q.RequestsResetAssumed || !q.RequestsReset.Equal(start.Add(40*time.Second+time.Hour)) {
		t.Fatalf("%+v", q)
	}
}

func TestSteadyProviderWithUnusableReset(t *testing.T) {
	t.Parallel()
	req, a := fixture()
	a.Candidates = a.Candidates[:1]
	c := a.Candidates[0]
	for _, interval := range []time.Duration{time.Minute, 5 * time.Second} {
		var s State
		for i := range 80 {
			now := start.Add(time.Duration(i) * interval)
			if _, err := s.Plan(req, a, nil, now); err != nil {
				t.Fatalf("dispatch %d denied: %v", i, err)
			}
			if err := s.Consume(c, 10, now); err != nil {
				t.Fatal(err)
			}
			s.UpdateQuota(c, headers("X-Ratelimit-Remaining-Requests", "59", "X-Ratelimit-Reset-Requests", "soon"), now)
		}
	}
}

func TestStoredCountersRequireResets(t *testing.T) {
	t.Parallel()
	_, a := fixture()
	c := a.Candidates[0]
	for _, q := range []Quota{{Requests: new(int64(0))}, {Tokens: new(int64(0))}} {
		s := State{Quotas: map[string]Quota{c.quotaID(): q}}
		if s.ValidState() {
			t.Fatal("accepted a counter without a reset")
		}
	}
	var s State
	s.UpdateQuota(c, headers("X-Ratelimit-Remaining-Requests", "0"), start)
	if !s.ValidState() {
		t.Fatal("rejected a provider counter with an assumed reset")
	}
}

// A provider counts batch tokens apart from the token counter of its rate
// limit headers, so that counter neither orders the routes of a batch create
// nor delays its recovery.
func TestSeparateTokenQuotaIgnoresHeaderTokenCounter(t *testing.T) {
	t.Parallel()
	req, a := fixture()
	req.TokenQuota = SeparateTokenQuota
	first, second := a.Candidates[0], a.Candidates[1]
	var s State
	s.UpdateQuota(first, headers("X-Ratelimit-Remaining-Tokens", "20", "X-Ratelimit-Reset-Tokens", "50s"), start)
	s.UpdateQuota(second, headers("X-Ratelimit-Remaining-Tokens", "1000", "X-Ratelimit-Reset-Tokens", "50s"), start)
	p, err := s.Plan(req, a, nil, start)
	if err != nil || len(p.Routes) != 2 || p.Routes[0].Provider != first.Provider {
		t.Fatalf("%+v %v", p, err)
	}
	s.UpdateQuota(first, headers("X-Ratelimit-Remaining-Requests", "0", "X-Ratelimit-Reset-Requests", "30s",
		"X-Ratelimit-Remaining-Tokens", "0", "X-Ratelimit-Reset-Tokens", "50s"), start)
	a.Candidates = a.Candidates[:1]
	p, err = s.Plan(req, a, nil, start)
	if !errors.Is(err, ErrNoRoute) || !p.RetryAt().Equal(start.Add(30*time.Second)) {
		t.Fatalf("%+v %v", p, err)
	}
}
