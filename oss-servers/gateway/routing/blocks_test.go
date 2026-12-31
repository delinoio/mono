// SPDX-License-Identifier: Apache-2.0

package routing

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestThrottleRecoveryTime(t *testing.T) {
	t.Parallel()
	_, a := fixture()
	c := a.Candidates[0]
	for _, tc := range []struct {
		name   string
		header http.Header
		want   time.Duration
	}{
		{"seconds", headers("Retry-After", "12"), 12 * time.Second},
		{"fraction", headers("Retry-After", "0.2"), time.Second},
		{"date", headers("Retry-After", start.Add(90*time.Second).Format(http.TimeFormat)), 90 * time.Second},
		{"bounded seconds", headers("Retry-After", "99999999"), maxProviderWait},
		{"bounded date", headers("Retry-After", start.Add(1000*time.Hour).Format(http.TimeFormat)), maxProviderWait},
		{"past date", headers("Retry-After", start.Add(-time.Hour).Format(http.TimeFormat)), time.Minute},
		{"invalid", headers("Retry-After", "NaN"), time.Minute},
		{"negative", headers("Retry-After", "-3"), time.Minute},
		{"missing", nil, time.Minute},
		{"empty counter", headers("X-Ratelimit-Remaining-Requests", "0", "X-Ratelimit-Reset-Requests", "20s", "X-Ratelimit-Remaining-Tokens", "5", "X-Ratelimit-Reset-Tokens", "3m"), 20 * time.Second},
		{"anthropic counter", headers("Anthropic-Ratelimit-Tokens-Remaining", "0", "Anthropic-Ratelimit-Tokens-Reset", start.Add(30*time.Second).Format(time.RFC3339)), 30 * time.Second},
		{"counter without reset", headers("X-Ratelimit-Remaining-Requests", "0"), time.Minute},
		{"epoch milliseconds", headers("X-RateLimit-Reset", strconv.FormatInt(start.Add(45*time.Second).UnixMilli(), 10)), 45 * time.Second},
		{"epoch seconds", headers("X-RateLimit-Reset", strconv.FormatInt(start.Add(45*time.Second).Unix(), 10)), time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s State
			s.ObserveResponse(c, Throttled, tc.header, time.Millisecond, start, HealthConfig{})
			b := s.Block(c, start)
			if b == nil || b.Reason != BlockThrottled || b.Until.Sub(start) != tc.want || !s.Recovery(c, 0, start).Equal(b.Until) {
				t.Fatalf("%+v want %v", b, tc.want)
			}
			if s.Block(c, start.Add(tc.want)) != nil {
				t.Fatal("block outlived its time")
			}
		})
	}
}

func TestConsecutiveRefusalsBackOff(t *testing.T) {
	t.Parallel()
	_, a := fixture()
	c := a.Candidates[0]
	for _, tc := range []struct {
		outcome Outcome
		want    []time.Duration
	}{
		{Throttled, []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour}},
		{Exhausted, []time.Duration{10 * time.Minute, 20 * time.Minute, 40 * time.Minute, 80 * time.Minute, 160 * time.Minute, 320 * time.Minute, 6 * time.Hour, 6 * time.Hour}},
		{Unauthorized, []time.Duration{time.Minute, time.Minute, time.Minute}},
	} {
		var s State
		now := start
		for i, want := range tc.want {
			// Attempts that started before the block are one episode.
			for range 5 {
				s.Observe(c, tc.outcome, time.Second, now, HealthConfig{})
			}
			b := s.Block(c, now)
			if b == nil || b.Until.Sub(now) != want {
				t.Fatalf("%s strike %d: %+v want %v", tc.outcome, i+1, b, want)
			}
			now = b.Until.Add(2 * time.Second)
		}
		s.Observe(c, Success, time.Millisecond, now, HealthConfig{})
		s.Observe(c, tc.outcome, time.Millisecond, now.Add(time.Second), HealthConfig{})
		if b := s.Block(c, now.Add(time.Second)); b == nil || b.Until.Sub(now.Add(time.Second)) != tc.want[0] {
			t.Fatalf("%s: success did not reset the backoff: %+v", tc.outcome, b)
		}
		if s.Health(c).Attempts != 1 {
			t.Fatal("key failure affected provider health")
		}
	}
	// A configured cooldown above the cap stays in force.
	var s State
	s.Observe(c, Exhausted, 0, start, HealthConfig{KeyCooldown: 48 * time.Hour})
	if b := s.Block(c, start); b.Until.Sub(start) != 48*time.Hour {
		t.Fatalf("%+v", b)
	}
}

func TestExhaustedRecovery(t *testing.T) {
	t.Parallel()
	req, a := fixture()
	c := a.Candidates[0]
	a.Candidates = a.Candidates[:1]
	blocked := func(s *State, now time.Time) bool {
		_, err := s.Plan(req, a, nil, now)
		if err != nil && !errors.Is(err, ErrNoRoute) {
			t.Fatal(err)
		}
		return err != nil
	}
	var s State
	s.Observe(c, Exhausted, time.Second, start, HealthConfig{})
	// A late throttle must not shorten or relabel the longer block, and a
	// success that started before the block must not end it.
	s.ObserveResponse(c, Throttled, headers("Retry-After", "2"), 2*time.Second, start.Add(time.Second), HealthConfig{})
	s.Observe(c, Success, 3*time.Second, start.Add(2*time.Second), HealthConfig{})
	if b := s.Block(c, start.Add(2*time.Second)); b == nil || b.Reason != BlockExhausted || !b.Until.Equal(start.Add(10*time.Minute)) {
		t.Fatalf("%+v", b)
	}
	end := start.Add(10 * time.Minute)
	if !blocked(&s, end.Add(-time.Second)) || blocked(&s, end) {
		t.Fatal("wrong trial time")
	}
	// Only one request passes until the trial has a result.
	s.BeginTrial(c, end)
	if !blocked(&s, end) || blocked(&s, end.Add(trialWindow)) {
		t.Fatal("trial did not hold back other requests")
	}
	// A model listing does not prove that the balance is back.
	s.ObserveProbe(c, Success, nil, time.Millisecond, end.Add(time.Second), HealthConfig{})
	if !blocked(&s, end.Add(time.Second)) {
		t.Fatal("probe ended an exhausted block")
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var restored State
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	restored.Observe(c, Success, 11*time.Minute, end.Add(5*time.Second), HealthConfig{})
	if !blocked(&restored, end.Add(5*time.Second)) {
		t.Fatal("a success from before the block ended the block")
	}
	restored.Observe(c, Success, 4*time.Second, end.Add(5*time.Second), HealthConfig{})
	if blocked(&restored, end.Add(5*time.Second)) || len(restored.KeyBlocks) != 0 {
		t.Fatal("trial success did not restore the credential")
	}
	s.Observe(c, Exhausted, time.Second, end.Add(2*time.Second), HealthConfig{})
	if b := s.Block(c, end.Add(2*time.Second)); b == nil || b.Until.Sub(end.Add(2*time.Second)) != 20*time.Minute {
		t.Fatalf("failed trial did not back off: %+v", b)
	}
	s.ReplaceCredential(c, end.Add(time.Minute))
	if blocked(&s, end.Add(time.Minute)) {
		t.Fatal("a new secret did not restore the credential")
	}
	// The attempt still used the previous secret.
	s.Observe(c, Unauthorized, time.Minute, end.Add(90*time.Second), HealthConfig{})
	if blocked(&s, end.Add(90*time.Second)) {
		t.Fatal("refusal of the previous secret blocked the new one")
	}
	s.Observe(c, Unauthorized, time.Second, end.Add(2*time.Minute), HealthConfig{})
	if b := s.Block(c, end.Add(2*time.Minute)); b == nil || b.Reason != BlockUnauthorized {
		t.Fatal("refusal of the new secret ignored")
	}
	s.Prune(end.Add(time.Hour))
	if len(s.KeyBlocks) != 0 || len(s.KeyBlockedUntil) != 0 {
		t.Fatal("retained obsolete blocks")
	}
}

func TestStoredCooldownRequiresReason(t *testing.T) {
	t.Parallel()
	_, a := fixture()
	c := a.Candidates[0]
	s := State{KeyBlockedUntil: map[string]time.Time{c.keyID(): start.Add(time.Minute)}}
	if s.ValidState() {
		t.Fatal("accepted an unexplained cooldown")
	}
	s.Observe(c, Throttled, 0, start, HealthConfig{})
	if !s.ValidState() {
		t.Fatal("rejected a throttle")
	}
	delete(s.KeyBlockedUntil, c.keyID())
	if s.ValidState() {
		t.Fatal("accepted a block without an end")
	}
	s.ReplaceCredential(c, start)
	if !s.ValidState() {
		t.Fatal("rejected a replacement marker")
	}
}

func TestPlanRetryAt(t *testing.T) {
	t.Parallel()
	req, a := fixture()
	near, far := a.Candidates[0], a.Candidates[1]
	var s State
	s.ObserveResponse(near, Throttled, headers("Retry-After", "30"), 0, start, HealthConfig{})
	s.ObserveResponse(far, Throttled, headers("Retry-After", "20"), 0, start, HealthConfig{})
	s.UpdateQuota(far, headers("X-Ratelimit-Remaining-Tokens", "3", "X-Ratelimit-Reset-Tokens", "50s"), start)
	p, err := s.Plan(req, a, nil, start)
	if !errors.Is(err, ErrNoRoute) || !p.RetryAt().Equal(start.Add(30*time.Second)) || !p.Denied[1].RetryAt.Equal(start.Add(50*time.Second)) {
		t.Fatalf("%+v %v", p, err)
	}
	// Time alone cannot admit a route that another rule denies.
	denied := []Policy{{Providers: []string{"other"}}, {CIDRs: []string{"198.51.100.0/24"}}}
	for _, policy := range denied {
		if p, _ := s.Plan(req, a, []Policy{policy}, start); !p.RetryAt().IsZero() {
			t.Fatalf("%+v", p)
		}
	}
	s.Observe(near, Unauthorized, 0, start.Add(time.Minute), HealthConfig{})
	a.Candidates = a.Candidates[:1]
	if p, err := s.Plan(req, a, nil, start.Add(time.Minute)); err == nil || !p.RetryAt().IsZero() {
		t.Fatal("rejected credential promised a recovery time")
	}
}

func TestRefusalKeepsReportBlock(t *testing.T) {
	t.Parallel()
	req, a := fixture()
	c := a.Candidates[0]
	a.Candidates = a.Candidates[:1]
	blocked := func(s *State, now time.Time) bool {
		_, err := s.Plan(req, a, nil, now)
		if err != nil && !errors.Is(err, ErrNoRoute) {
			t.Fatal(err)
		}
		return err != nil
	}
	finished := start.Add(time.Second)
	reset := finished.Add(10 * time.Hour)
	at := func(d time.Duration) time.Time { return finished.Add(d) }
	report := func() *State {
		s := &State{}
		s.ApplyReport(c, reset, start, finished)
		return s
	}
	paths := map[string]func(*State, Candidate, Outcome, http.Header, time.Duration, time.Time, HealthConfig){
		"probe":   (*State).ObserveProbe,
		"request": (*State).ObserveResponse,
	}
	for _, tc := range []struct {
		name    string
		outcome Outcome
		header  http.Header
		// held is how long the refusal blocks without the report, or zero
		// when a report with allowance also ends it.
		held time.Duration
	}{
		{"throttled", Throttled, nil, time.Minute},
		{"unauthorized", Unauthorized, nil, time.Minute},
		{"named exhausted", Exhausted, headers("Retry-After", "60"), time.Minute},
		{"guessed exhausted", Exhausted, nil, 0},
	} {
		for path, observe := range paths {
			t.Run(tc.name+" "+path, func(t *testing.T) {
				// The attempt started after the report finished.
				observed := at(2 * time.Second)
				s := report()
				observe(s, c, tc.outcome, tc.header, time.Millisecond, observed, HealthConfig{})
				if b := s.Block(c, at(2*time.Minute)); !blocked(s, at(2*time.Minute)) || b == nil || b.Reason != BlockExhausted || !b.Until.Equal(reset) {
					t.Fatalf("the refusal ended the report block: %+v", b)
				}
				// A report that was requested before the refusal does not end a
				// refusal that only a report can end.
				if tc.held == 0 {
					s.ApplyReport(c, time.Time{}, observed.Add(-time.Second), at(3*time.Second))
					if !blocked(s, at(2*time.Minute)) {
						t.Fatal("an older report ended the block")
					}
				}
				s.ApplyReport(c, time.Time{}, at(40*time.Second), at(41*time.Second))
				if got := blocked(s, at(41*time.Second)); got != (tc.held != 0) {
					t.Fatalf("blocked %v after the allowance report: %+v", got, s.Block(c, at(41*time.Second)))
				}
				if b := s.Block(c, at(41*time.Second)); tc.held != 0 && !b.Until.Equal(observed.Add(tc.held)) {
					t.Fatalf("the held refusal ends at another time: %+v", b)
				}
				if blocked(s, at(70*time.Second)) {
					t.Fatal("the refusal outlived its time")
				}
			})
		}
	}

	// A refusal from before the report stays beneath it.
	s := report()
	s.ObserveProbe(c, Throttled, nil, 2*time.Second, at(time.Second), HealthConfig{})
	if b := s.Block(c, at(2*time.Minute)); b == nil || !b.Until.Equal(reset) {
		t.Fatalf("%+v", b)
	}
	s.ApplyReport(c, time.Time{}, at(40*time.Second), at(41*time.Second))
	if !blocked(s, at(41*time.Second)) || blocked(s, at(70*time.Second)) {
		t.Fatal("wrong held throttle")
	}

	// A longer guess replaces the report block, and a later short refusal
	// still cannot end it before the report's reset.
	s = &State{}
	s.ApplyReport(c, at(5*time.Minute), start, finished)
	s.ObserveResponse(c, Exhausted, nil, time.Millisecond, at(2*time.Second), HealthConfig{})
	s.ObserveProbe(c, Throttled, nil, time.Millisecond, at(3*time.Second), HealthConfig{})
	if !blocked(s, at(5*time.Minute-time.Second)) {
		t.Fatalf("%+v", s.Block(c, at(2*time.Minute)))
	}

	// A longer refusal replaces the report block.
	s = report()
	s.ObserveResponse(c, Exhausted, headers("Retry-After", "86400"), time.Millisecond, at(2*time.Second), HealthConfig{})
	if b := s.Block(c, at(2*time.Second)); b == nil || !b.Until.Equal(at(2*time.Second+24*time.Hour)) {
		t.Fatalf("%+v", b)
	}

	// The trial after the reset is not the report's refusal, so its result
	// keeps the usual cooldown.
	s = report()
	s.BeginTrial(c, reset)
	s.ObserveResponse(c, Throttled, headers("Retry-After", "5"), time.Millisecond, reset.Add(time.Second), HealthConfig{})
	if b := s.Block(c, reset.Add(time.Second)); b == nil || b.Reason != BlockThrottled || !b.Until.Equal(reset.Add(6*time.Second)) {
		t.Fatalf("%+v", b)
	}

	// A new secret is not blocked by a refusal of the previous one.
	s = report()
	s.ReplaceCredential(c, at(time.Minute))
	s.ObserveResponse(c, Throttled, nil, time.Minute, at(90*time.Second), HealthConfig{})
	if blocked(s, at(90*time.Second)) {
		t.Fatal("refusal of the previous secret blocked the new one")
	}
}
