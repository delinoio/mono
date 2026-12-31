// SPDX-License-Identifier: Apache-2.0

package privacy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

var start = time.Unix(1735555500, 0).UTC()

func request() Request {
	return Request{Workspace: "team-a", Key: "logical", ID: "req-1", Idempotency: "private-idempotency-key",
		Method: "POST", Path: "/v1/chat/completions", Query: "q=private-query", Variant: "application/json", Partition: "private-access",
		Provider: "p", Model: "model", Version: "1", Body: []byte(`{"messages":[{"content":"private-prompt"}]}`),
		Secret: bytes.Repeat([]byte("X"), 32), AllowStore: true, CacheTTL: time.Hour}
}

func claimAs(t *testing.T, s *State, r Request, now time.Time, want Status) Result {
	t.Helper()
	got, err := s.Claim(r, now)
	if err != nil || got.Status != want {
		t.Fatalf("status=%q error=%v want=%q", got.Status, err, want)
	}
	return got
}

func finish(t *testing.T, s *State, r Request, body string, job string, uncertain bool, now time.Time) {
	t.Helper()
	if err := s.Complete(r, []byte(body), job, uncertain, now); err != nil {
		t.Fatal(err)
	}
}

func restart(t *testing.T, s State) State {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"private-prompt", "private-query", "private-access", "private-idempotency-key", "private-response", "private-job", string(request().Secret), string(request().Body)} {
		if bytes.Contains(data, []byte(text)) || bytes.Contains(data, []byte(base64.StdEncoding.EncodeToString([]byte(text)))) {
			t.Fatal("sensitive field in serialized state")
		}
	}
	var restored State
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	return restored
}

func TestLogicalClaimRace(t *testing.T) {
	t.Parallel()
	var s State
	var transaction sync.Mutex
	var calls sync.WaitGroup
	var owner Request
	var winners, pending, conflicts int
	for i := range 24 {
		calls.Go(func() {
			r := request()
			r.ID = fmt.Sprintf("req-%d", i)
			if i%2 == 1 {
				r.Body = []byte("different request")
			}
			transaction.Lock()
			defer transaction.Unlock()
			result, err := s.Claim(r, start)
			switch {
			case errors.Is(err, ErrConflict):
				conflicts++
			case err != nil:
				t.Error(err)
			case result.Status == New:
				owner = r
				winners++
			case result.Status == Pending && result.ID == owner.ID:
				pending++
			default:
				t.Error("unexpected duplicate result")
			}
		})
	}
	calls.Wait()
	if winners != 1 || pending != 11 || conflicts != 12 {
		t.Fatalf("new %d, pending %d, conflicts %d", winners, pending, conflicts)
	}
	for _, field := range []string{"method", "path", "query", "variant", "secret"} {
		retry := owner
		switch field {
		case "method":
			retry.Method = "PUT"
		case "path":
			retry.Path += "/new"
		case "query":
			retry.Query += "&b=c"
		case "variant":
			retry.Variant += "; charset=utf8"
		case "secret":
			retry.Secret = make([]byte, 32)
		}
		if _, err := s.Claim(retry, start); !errors.Is(err, ErrConflict) {
			t.Errorf("changed %s: %v", field, err)
		}
	}
	foreign := owner
	foreign.Workspace = "another"
	claimAs(t, &s, foreign, start, New)
	foreign = owner
	foreign.Key = "another"
	claimAs(t, &s, foreign, start, New)
}

func TestUncertainUntilReconciled(t *testing.T) {
	t.Parallel()
	var s State
	r := request()
	claimAs(t, &s, r, start, New)
	muchLater := start.Add(365 * 24 * time.Hour)
	s.Purge(muchLater)
	s = restart(t, s)
	claimAs(t, &s, r, muchLater, Pending)
	finish(t, &s, r, "private-response", "private-job", true, muchLater)
	if _, ok := s.Lookup(r, muchLater); ok {
		t.Fatal("uncertain result cached")
	}
	s = restart(t, s)
	later := muchLater.Add(48 * time.Hour)
	s.Purge(later)
	claimAs(t, &s, r, later, Uncertain)
	if err := s.Recover("another", r.ID, true, time.Minute, later); err != nil {
		t.Fatal(err)
	}
	claimAs(t, &s, r, later, Uncertain)
	if err := s.Recover(r.Workspace, r.ID, true, time.Minute, later); err != nil {
		t.Fatal(err)
	}
	claimAs(t, &s, r, later.Add(time.Second), Unavailable)
	if err := s.Recover(r.Workspace, r.ID, false, 0, later); err != nil {
		t.Fatal(err)
	}
	successor := r
	successor.ID = "req-2"
	claimAs(t, &s, successor, later.Add(time.Minute), New)
	if err := s.Complete(r, nil, "", false, later.Add(time.Minute)); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale completion: %v", err)
	}
	claimAs(t, &s, successor, later.Add(time.Minute), Pending)
}

func TestMetadataOnly(t *testing.T) {
	t.Parallel()
	var s State
	r := request()
	r.AllowStore = false
	claimAs(t, &s, r, start, New)
	finish(t, &s, r, "private-response", "", false, start)
	finish(t, &s, r, "", "", true, start.Add(time.Hour))
	if len(s.Results) != 0 || len(s.Cache) != 0 {
		t.Fatal("retained disabled result")
	}
	s = restart(t, s)
	r.ID = "req-2"
	r.AllowStore = true
	if got := claimAs(t, &s, r, start.Add(time.Hour), Unavailable); got.ID != "req-1" || len(got.Body) != 0 {
		t.Fatal("lost original reference")
	}
	s.Purge(start.Add(DefaultRetention))
	if len(s.Claims) != 0 {
		t.Fatal("expired metadata not purged")
	}
	claimAs(t, &s, r, start.Add(DefaultRetention), New)
}

func TestJobWithoutBody(t *testing.T) {
	t.Parallel()
	var s State
	r := request()
	r.AllowStore = false
	claimAs(t, &s, r, start, New)
	finish(t, &s, r, "private-response", "private-job", false, start)
	s = restart(t, s)
	r.ID = "req-2"
	if got := claimAs(t, &s, r, start, Replay); got.JobID != "private-job" || got.Body != nil {
		t.Fatal("job result not preserved")
	}
	r.Partition = "different"
	if got := claimAs(t, &s, r, start, Unavailable); got.ID != "" || got.JobID != "" {
		t.Fatal("disclosed another grant's job")
	}
}

func TestCurrentRightsAndIdentity(t *testing.T) {
	t.Parallel()
	var s State
	r := request()
	claimAs(t, &s, r, start, New)
	finish(t, &s, r, "private-response", "", false, start)
	s = restart(t, s)
	if got := claimAs(t, &s, r, start, Replay); string(got.Body) != "private-response" {
		t.Fatal("lost encrypted body")
	}
	if got, ok := s.Lookup(r, start); !ok || string(got) != "private-response" {
		t.Fatal("missing hit")
	}
	for _, change := range []func(*Request){
		func(q *Request) { q.Workspace = "other" },
		func(q *Request) { q.Key = "other" },
		func(q *Request) { q.Model = "other" },
		func(q *Request) { q.Version = "2" },
		func(q *Request) { q.Provider = "other" },
		func(q *Request) { q.Partition = "other" },
		func(q *Request) { q.AllowStore = false },
		func(q *Request) { q.CacheTTL = time.Minute },
		func(q *Request) { q.Body = []byte(`{"tools":["a"]}`) },
		func(q *Request) { q.Body = []byte(`{"temperature":0}`) },
		func(q *Request) { q.Secret = make([]byte, 32) },
	} {
		retry := r
		change(&retry)
		if _, ok := s.Lookup(retry, start.Add(time.Minute)); ok {
			t.Fatal("unsafe hit")
		}
	}
	retry := r
	retry.Version = "2"
	claimAs(t, &s, retry, start, Unavailable)
	row := s.Results[r.ID]
	row.Data[len(row.Data)-1] ^= 1
	if _, ok := s.Lookup(r, start); ok {
		t.Fatal("accepted corrupt cached response")
	}
	claimAs(t, &s, r, start, Unavailable)
}

func TestReplayTracksExactAnswer(t *testing.T) {
	t.Parallel()
	var s State
	first := request()
	second := first
	second.ID, second.Idempotency = "req-2", "other"
	claimAs(t, &s, first, start, New)
	claimAs(t, &s, second, start, New)
	finish(t, &s, first, "first", "", false, start)
	finish(t, &s, second, "second", "", false, start.Add(time.Minute))
	if got := claimAs(t, &s, first, start.Add(time.Minute), Replay); string(got.Body) != "first" {
		t.Fatal("replaced previous answer")
	}
	s.Purge(start.Add(time.Hour))
	claimAs(t, &s, first, start.Add(time.Hour), Unavailable)
	if body, hit := s.Lookup(second, start.Add(time.Hour)); !hit || string(body) != "second" {
		t.Fatal("purge removed newer entry")
	}
	s.Invalidate("other")
	claimAs(t, &s, second, start.Add(time.Hour), Replay)
	s.Invalidate(second.Workspace)
	if len(s.Cache) != 0 || len(s.Results) != 0 {
		t.Fatal("invalidation left stored bytes")
	}
	claimAs(t, &s, second, start.Add(time.Hour), Unavailable)
}

func TestNoImplicitRetentionOrSlidingExpiration(t *testing.T) {
	t.Parallel()
	var s State
	r := request()
	r.Idempotency = ""
	claimAs(t, &s, r, start, New)
	disabled := r
	disabled.Version = ""
	finish(t, &s, disabled, "private-response", "", false, start)
	if len(s.Results) != 0 {
		t.Fatal("saved unversioned result")
	}
	finish(t, &s, r, "private-response", "", false, start)
	if len(s.Claims) != 0 {
		t.Fatal("implicit idempotency key")
	}
	other := r
	other.ID, other.Idempotency = "req-2", "another"
	at := start.Add(30 * time.Minute)
	claimAs(t, &s, other, at, New)
	finish(t, &s, other, "private-response", "", false, at)
	claimAs(t, &s, other, at, Replay)
	claimAs(t, &s, other, start.Add(time.Hour), Unavailable)
	if _, ok := s.Lookup(other, start.Add(time.Hour)); ok {
		t.Fatal("cache hit extended retention")
	}
}

func TestRecoverPendingWithoutRequest(t *testing.T) {
	t.Parallel()
	r := request()
	var s State
	claimAs(t, &s, r, start, New)
	s = restart(t, s)
	if err := s.Recover(r.Workspace, r.ID, false, 0, start); err != nil {
		t.Fatal(err)
	}
	s.Purge(start.Add(2 * DefaultRetention))
	claimAs(t, &s, r, start.Add(2*DefaultRetention), Uncertain)
	if err := s.Recover(r.Workspace, r.ID, true, 0, start.Add(2*DefaultRetention)); err != nil {
		t.Fatal(err)
	}
	claimAs(t, &s, r, start.Add(2*DefaultRetention), Unavailable)
	claimAs(t, &s, r, start.Add(3*DefaultRetention), New)
}

func TestRejectInvalidIdentity(t *testing.T) {
	t.Parallel()
	var s State
	for _, change := range []func(*Request){
		func(q *Request) { q.Workspace = "" },
		func(q *Request) { q.Key = "" },
		func(q *Request) { q.Method = "" },
		func(q *Request) { q.Path = "" },
		func(q *Request) { q.Retention = -1 },
		func(q *Request) { q.CacheTTL = -1 },
		func(q *Request) { q.Secret = nil },
	} {
		r := request()
		change(&r)
		if _, err := s.Claim(r, start); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid claim: %v", err)
		}
		if err := s.Complete(r, []byte("result"), "", false, start); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid completion: %v", err)
		}
	}
	if len(s.Claims) != 0 || len(s.Cache) != 0 || len(s.Results) != 0 {
		t.Fatal("mutated state on rejected input")
	}
}
