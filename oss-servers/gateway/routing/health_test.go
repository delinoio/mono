// SPDX-License-Identifier: Apache-2.0

package routing

import (
	"net/http"
	"testing"
	"time"
)

func TestProviderRecoveryAndKeyIsolation(t *testing.T) {
	req, a := fixture()
	var s State
	c := a.Candidates[0]
	other := c
	other.Key = "spare"
	a.Candidates = []Candidate{c, other}
	cfg := HealthConfig{Failures: 2, Recoveries: 2, KeyCooldown: time.Second, ProbeInterval: time.Minute}
	if !s.ClaimProbe(c, start, cfg) || s.ClaimProbe(other, start, cfg) {
		t.Fatal("duplicate probe")
	}
	for _, outcome := range []Outcome{Unauthorized, Throttled} {
		s.Observe(c, outcome, time.Millisecond, start, cfg)
		if s.Health(c).Attempts != 0 {
			t.Fatal("key error affected provider")
		}
		p, err := s.Plan(req, a, nil, start)
		if err != nil || len(p.Routes) != 1 || p.Routes[0].Key != "spare" {
			t.Fatalf("cooldown %+v %v", p, err)
		}
		p, err = s.Plan(req, a, nil, start.Add(time.Second))
		if err != nil || len(p.Routes) != 2 {
			t.Fatal("expired cooldown still active")
		}
	}
	s.Observe(c, Failure, time.Millisecond, start, cfg)
	s.Observe(other, Timeout, 3*time.Millisecond, start.Add(time.Second), cfg)
	h := s.Health(c)
	if !h.Unhealthy || h.Timeouts != 1 || h.Latency != 2*time.Millisecond || !h.IncidentAt.Equal(start.Add(time.Second)) {
		t.Fatalf("incident %+v", h)
	}
	if _, err := s.Plan(req, a, nil, start.Add(1500*time.Millisecond)); err != ErrNoRoute {
		t.Fatal("unhealthy route admitted")
	}
	isolated := c
	isolated.Namespace = "other"
	if s.Health(isolated).Unhealthy {
		t.Fatal("health crossed provider ownership")
	}
	for i := 1; i <= 2; i++ {
		now := start.Add(time.Duration(i) * time.Minute)
		if !s.ClaimProbe(c, now, cfg) {
			t.Fatal("cannot probe unhealthy route")
		}
		s.Observe(c, Success, time.Millisecond, now, cfg)
		if s.Health(c).Unhealthy != (i == 1) {
			t.Fatal("recovery threshold ignored")
		}
	}
	h = s.Health(c)
	if !h.RecoveredAt.Equal(start.Add(2*time.Minute)) || h.SuccessRate() != 0.5 {
		t.Fatalf("recovery %+v", h)
	}
}

// An attempt admitted before a concurrent attempt established a cooldown
// can succeed afterward; that success must not lift the active cooldown.
func TestInFlightSuccessPreservesActiveCooldown(t *testing.T) {
	req, a := fixture()
	var s State
	c := a.Candidates[0]
	other := c
	other.Key = "spare"
	a.Candidates = []Candidate{c, other}
	cfg := HealthConfig{KeyCooldown: time.Minute}
	s.Observe(c, Throttled, time.Millisecond, start, cfg)
	s.Observe(c, Success, time.Second, start.Add(time.Second), cfg)
	p, err := s.Plan(req, a, nil, start.Add(time.Second))
	if err != nil || len(p.Routes) != 1 || p.Routes[0].Key != "spare" {
		t.Fatalf("in-flight success lifted cooldown %+v %v", p, err)
	}
	if h := s.Health(c); h.Successes != 1 || h.Attempts != 1 {
		t.Fatalf("success not recorded %+v", h)
	}
	s.Observe(c, Success, time.Millisecond, start.Add(time.Minute), cfg)
	if _, ok := s.KeyBlockedUntil[c.keyID()]; ok {
		t.Fatal("expired cooldown not cleared")
	}
	p, err = s.Plan(req, a, nil, start.Add(time.Minute))
	if err != nil || len(p.Routes) != 2 {
		t.Fatalf("expired cooldown still active %+v %v", p, err)
	}
}

func TestSharedQuotaAndHeadroom(t *testing.T) {
	req, a := fixture()
	var s State
	a.Candidates[1] = a.Candidates[0]
	a.Candidates[1].Key = "spare"
	a.Candidates[1].QuotaGroup = "shared"
	c := a.Candidates[1]
	twin := c
	twin.Key = "sibling"
	if q := s.Quota(c, start); q.Requests != nil || q.Tokens != nil {
		t.Fatal("unknown was not nil")
	}
	h := http.Header{}
	h.Set("x-ratelimit-remaining-requests", "1")
	h.Set("x-ratelimit-reset-requests", "20s")
	h.Set("x-ratelimit-remaining-tokens", "20")
	h.Set("x-ratelimit-reset-tokens", "1m")
	s.UpdateQuota(c, h, start)
	p, err := s.Plan(req, a, nil, start)
	if err != nil || p.Routes[0].Key != "spare" {
		t.Fatal("known headroom was not preferred")
	}
	if err = s.Consume(twin, 11, start); err != nil {
		t.Fatal(err)
	}
	if err = s.Consume(c, 1, start); err == nil {
		t.Fatal("spent shared request twice")
	}
	q := s.Quota(c, start.Add(20*time.Second))
	if q.Requests != nil || q.Tokens == nil || *q.Tokens != 9 {
		t.Fatalf("independent reset %+v", q)
	}
	p, err = s.Plan(req, a, nil, start.Add(20*time.Second))
	if err != nil || len(p.Routes) != 1 || p.Routes[0].Key != "k" {
		t.Fatalf("shared quota not enforced %+v", p)
	}
	p, err = s.Plan(req, a, nil, start.Add(time.Minute))
	if err != nil || len(p.Routes) != 2 {
		t.Fatal("quota did not recover")
	}
	h = http.Header{}
	h.Set("anthropic-ratelimit-tokens-remaining", "0")
	h.Set("anthropic-ratelimit-tokens-reset", start.Add(time.Hour).Format(time.RFC3339))
	s.UpdateQuota(c, h, start.Add(time.Minute))
	h.Set("anthropic-ratelimit-tokens-remaining", "100")
	s.UpdateQuota(c, h, start)
	s.UpdateQuota(c, http.Header{}, start.Add(2*time.Minute))
	if err = s.Consume(twin, 0, start.Add(2*time.Minute)); err == nil {
		t.Fatal("outdated or missing data reset exhausted quota")
	}
	if err = s.Consume(twin, 0, start.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
}

func TestQuotaHeadersCannotRefundConcurrentDispatch(t *testing.T) {
	_, a := fixture()
	c := a.Candidates[0]
	var s State
	h := http.Header{}
	h.Set("X-Ratelimit-Remaining-Requests", "2")
	h.Set("X-Ratelimit-Remaining-Tokens", "20")
	h.Set("X-Ratelimit-Reset-Requests", "1m")
	h.Set("X-Ratelimit-Reset-Tokens", "2m")
	s.UpdateQuota(c, h, start)
	for range 2 {
		if err := s.Consume(c, 10, start); err != nil {
			t.Fatal(err)
		}
	}
	h.Set("X-Ratelimit-Remaining-Requests", "1")
	h.Set("X-Ratelimit-Remaining-Tokens", "10")
	s.UpdateQuota(c, h, start.Add(time.Second))
	if q := s.Quota(c, start.Add(time.Second)); *q.Requests != 0 || *q.Tokens != 0 {
		t.Fatal("reservation refunded")
	}
	s.UpdateQuota(c, h, start.Add(time.Minute))
	if q := s.Quota(c, start.Add(time.Minute)); *q.Requests != 1 || *q.Tokens != 0 {
		t.Fatal("independent resets ignored")
	}
	if err := s.Consume(c, 1, start.Add(time.Minute)); err == nil {
		t.Fatal("overbooked")
	}
}

// failures puts the only route of a plan out of selection with three failures.
func unhealthy(t *testing.T, cfg HealthConfig) (*State, Candidate, Alias, Request) {
	t.Helper()
	req, a := fixture()
	a.Candidates = a.Candidates[:1]
	s := &State{}
	c := a.Candidates[0]
	for range 3 {
		s.Observe(c, Failure, time.Millisecond, start, cfg)
	}
	if !s.Health(c).Unhealthy {
		t.Fatal("not unhealthy")
	}
	return s, c, a, req
}

// A route that failed three times in a row recovers without a probe: nothing
// reaches it during the cooldown, and one request tries it afterward.
func TestUnhealthyRouteRecoversWithoutProbe(t *testing.T) {
	cfg := HealthConfig{}
	s, c, a, req := unhealthy(t, cfg)
	p, err := s.Plan(req, a, nil, start.Add(30*time.Second))
	if err != ErrNoRoute || len(p.Denied) != 1 || p.Denied[0].Reasons[0] != "provider_unhealthy" {
		t.Fatalf("before the cooldown %+v %v", p, err)
	}
	if want := start.Add(defaultCooldown); !p.RetryAt().Equal(want) {
		t.Fatalf("retry at %v, want %v", p.RetryAt(), want)
	}
	now := start.Add(defaultCooldown)
	p, err = s.Plan(req, a, nil, now)
	if err != nil || len(p.Routes) != 1 {
		t.Fatalf("after the cooldown %+v %v", p, err)
	}
	// Plan writes nothing, so a second plan sees the same trial.
	if p, err = s.Plan(req, a, nil, now); err != nil || len(p.Routes) != 1 {
		t.Fatal("Plan took the trial", err)
	}
	s.BeginTrial(c, now)
	if p, err = s.Plan(req, a, nil, now.Add(time.Second)); err != ErrNoRoute || !p.RetryAt().Equal(now.Add(trialWindow)) {
		t.Fatalf("a second request reached the model during the trial %+v %v", p, err)
	}
	s.Observe(c, Success, time.Second, now.Add(time.Second), cfg)
	h := s.Health(c)
	if h.Unhealthy || h.Strikes != 0 || !h.NextTrial.IsZero() || !h.TrialAt.IsZero() {
		t.Fatalf("not recovered %+v", h)
	}
	if p, err = s.Plan(req, a, nil, now.Add(2*time.Second)); err != nil || len(p.Routes) != 1 {
		t.Fatal("route still excluded", err)
	}
}

// A failed trial doubles the wait up to one hour.
func TestFailedTrialDoublesTheWait(t *testing.T) {
	cfg := HealthConfig{KeyCooldown: time.Minute}
	s, c, a, req := unhealthy(t, cfg)
	now := start
	for i, wait := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour} {
		if got := s.Health(c).NextTrial.Sub(now); got != wait {
			t.Fatalf("wait %d: %v, want %v", i, got, wait)
		}
		if _, err := s.Plan(req, a, nil, now.Add(wait-time.Second)); err != ErrNoRoute {
			t.Fatalf("wait %d: admitted early", i)
		}
		now = now.Add(wait)
		if p, err := s.Plan(req, a, nil, now); err != nil || len(p.Routes) != 1 {
			t.Fatalf("wait %d: no trial %v", i, err)
		}
		s.BeginTrial(c, now)
		s.Observe(c, Failure, time.Second, now.Add(time.Second), cfg)
		now = now.Add(time.Second)
	}
	// An attempt that started before the exclusion belongs to the same episode.
	before := s.Health(c)
	s.Observe(c, Failure, 2*time.Hour, now, cfg)
	if h := s.Health(c); h.Strikes != before.Strikes || !h.NextTrial.Equal(before.NextTrial) {
		t.Fatalf("a stray failure extended the wait %+v", h)
	}
	// A probe never lengthens the wait.
	s.ObserveProbe(c, Failure, nil, time.Millisecond, now.Add(time.Second), cfg)
	if h := s.Health(c); h.Strikes != before.Strikes || !h.NextTrial.Equal(before.NextTrial) {
		t.Fatalf("a probe extended the wait %+v", h)
	}
}

// A trial that ends without evidence releases the claim.
func TestEndedTrialAllowsANewTrial(t *testing.T) {
	cfg := HealthConfig{}
	s, c, a, req := unhealthy(t, cfg)
	now := start.Add(defaultCooldown)
	s.BeginTrial(c, now)
	if _, err := s.Plan(req, a, nil, now.Add(time.Second)); err != ErrNoRoute {
		t.Fatal("trial not claimed")
	}
	s.EndTrial(c)
	if p, err := s.Plan(req, a, nil, now.Add(time.Second)); err != nil || len(p.Routes) != 1 {
		t.Fatal("the cancelled trial kept the claim", err)
	}
	// Without a report the claim ends after trialWindow.
	s.BeginTrial(c, now)
	if p, err := s.Plan(req, a, nil, now.Add(trialWindow)); err != nil || len(p.Routes) != 1 {
		t.Fatal("the lost trial kept the claim", err)
	}
	// A credential refusal says nothing about the model and also ends it.
	s.BeginTrial(c, now.Add(trialWindow))
	s.Observe(c, Throttled, time.Second, now.Add(trialWindow+time.Second), cfg)
	if !s.Health(c).TrialAt.IsZero() {
		t.Fatal("a credential refusal kept the claim")
	}
}

// With several successes required, the later trials do not wait for a new cooldown.
func TestRecoveriesNeedNoNewCooldown(t *testing.T) {
	cfg := HealthConfig{Recoveries: 3}
	s, c, a, req := unhealthy(t, cfg)
	now := start.Add(defaultCooldown)
	for i := range 3 {
		if p, err := s.Plan(req, a, nil, now); err != nil || len(p.Routes) != 1 {
			t.Fatalf("trial %d not admitted: %v", i, err)
		}
		s.BeginTrial(c, now)
		s.Observe(c, Success, time.Second, now.Add(time.Second), cfg)
		now = now.Add(time.Second)
		if h := s.Health(c); h.Unhealthy != (i < 2) {
			t.Fatalf("trial %d: %+v", i, h)
		}
	}
}

// A state that an older version stored has no trial time and admits one trial at once.
func TestStoredUnhealthyStateAdmitsATrial(t *testing.T) {
	req, a := fixture()
	a.Candidates = a.Candidates[:1]
	s := &State{Providers: map[string]Health{}}
	c := a.Candidates[0]
	s.setHealth(c, Health{Unhealthy: true, IncidentAt: start.Add(-time.Hour)})
	if p, err := s.Plan(req, a, nil, start); err != nil || len(p.Routes) != 1 {
		t.Fatal("no trial for an old state", err)
	}
}

// A healthy fallback serves while the preferred model waits.
func TestFallbackServesDuringTheWait(t *testing.T) {
	cfg := HealthConfig{}
	s, c, a, req := unhealthy(t, cfg)
	a.Candidates = append(a.Candidates, Candidate{Provider: "other", Key: "k", Account: "org2", Model: "large", Context: 100, Region: "eu", Features: []string{"tools", "image"}, RetentionDays: new(7)})
	p, err := s.Plan(req, a, nil, start.Add(time.Second))
	if err != nil || len(p.Routes) != 1 || p.Routes[0].Provider != "other" || len(p.Denied) != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	if !s.Health(c).Unhealthy {
		t.Fatal("state changed")
	}
}
