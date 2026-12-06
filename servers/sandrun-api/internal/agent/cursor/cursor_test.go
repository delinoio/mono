// SPDX-License-Identifier: FSL-1.1-ALv2

package cursor

import (
	"context"
	"strings"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
)

func TestStartScriptPoolName(t *testing.T) {
	claim := &agent.Claim{WorkerID: "sandrun-1", Scope: "Bob’s pool"}
	for _, tt := range []struct {
		name  string
		guest sandrunv1.GuestOs
		dir   string
		want  string
	}{
		{"Windows", sandrunv1.GuestOs_GUEST_OS_WINDOWS, `C:\ProgramData\sandrun\runners\r1`, `'--pool' 'Bob’’s pool' '--worker-dir'`},
		{"Linux", sandrunv1.GuestOs_GUEST_OS_LINUX, "/tmp/sandrun-runner-r1", `'--pool' 'Bob’s pool' '--worker-dir'`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			script := agent.StartScript(tt.guest, Program(tt.dir, claim, 60))
			if !strings.Contains(script, tt.want) {
				t.Fatalf("script lacks %q:\n%s", tt.want, script)
			}
		})
	}
}

func TestAdmissionQueueReportsFailedEntries(t *testing.T) {
	t.Parallel()
	q := newAdmissionQueue(4)
	ok := PendingRequest{ID: "ok", CreatedAtMs: 1}
	bad := PendingRequest{ID: "bad", CreatedAtMs: 2}
	for _, r := range []PendingRequest{ok, bad} {
		if !q.offer(nil, r) {
			t.Fatalf("offer(%q) = false", r.ID)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	seen := make(chan string, 2)
	go func() {
		defer close(done)
		q.run(ctx, func(a pendingAdmission) bool {
			seen <- a.request.ID
			return a.request.ID != "bad"
		})
	}()
	// Bound every wait so a missing callback or a worker that exits early fails
	// with a diagnostic instead of blocking until the package timeout.
	const want = 2
	timeout := time.After(5 * time.Second)
	for received := 0; received < want; {
		select {
		case <-seen:
			received++
		case <-done:
			t.Fatalf("worker exited after %d of %d callbacks", received, want)
		case <-timeout:
			t.Fatalf("received %d of %d callbacks before the timeout", received, want)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the admission worker did not stop after cancel")
	}
	failed := q.takeFailed()
	if _, has := failed[bad.key()]; !has || len(failed) != 1 {
		t.Fatalf("failed = %v, want only %v", failed, bad.key())
	}
	if again := q.takeFailed(); len(again) != 0 {
		t.Fatalf("second takeFailed = %v, want empty", again)
	}
	if !q.offer(nil, bad) {
		t.Fatal("a failed entry was not offered again")
	}
}

// TestAdmissionQueueCoalescesByIDKeepingNewestObservation checks that an
// entry queued under an older marker is admitted with the newest observed
// marker, while an older replay does not regress it.
func TestAdmissionQueueCoalescesByIDKeepingNewestObservation(t *testing.T) {
	t.Parallel()
	q := newAdmissionQueue(4)
	for _, r := range []PendingRequest{
		{ID: "turn", CreatedAtMs: 1},
		{ID: "turn", CreatedAtMs: 3},
		{ID: "turn", CreatedAtMs: 2},
		{ID: "other", CreatedAtMs: 5},
	} {
		if !q.offer(nil, r) {
			t.Fatalf("offer(%q, %d) = false", r.ID, r.CreatedAtMs)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	seen := make(chan PendingRequest, 4)
	go func() {
		defer close(done)
		q.run(ctx, func(a pendingAdmission) bool {
			seen <- a.request
			return true
		})
	}()
	// Bound every wait so a missing callback or a worker that exits early fails
	// with a diagnostic instead of blocking until the package timeout.
	const want = 2
	timeout := time.After(5 * time.Second)
	got := make([]PendingRequest, 0, want)
	for len(got) < want {
		select {
		case r := <-seen:
			got = append(got, r)
		case <-done:
			t.Fatalf("worker exited after %d of %d observations: %+v", len(got), want, got)
		case <-timeout:
			t.Fatalf("received %d of %d observations before the timeout: %+v", len(got), want, got)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the admission worker did not stop after cancel")
	}
	if got[0] != (PendingRequest{ID: "turn", CreatedAtMs: 3}) || got[1] != (PendingRequest{ID: "other", CreatedAtMs: 5}) {
		t.Fatalf("admitted = %+v, want turn@3 then other@5", got)
	}
	if len(seen) != 0 {
		t.Fatalf("extra admissions: %d", len(seen))
	}
	// After admission the ID is free: a later turn is a new entry.
	if !q.offer(nil, PendingRequest{ID: "turn", CreatedAtMs: 9}) || len(q.pending) != 1 {
		t.Fatal("a later observation after admission was not queued")
	}
}

// TestAdmissionQueueAdmitsObservationOfferedDuringAdmission checks that a
// newer observation offered while an older one of the same ID is being
// admitted is admitted afterwards instead of being dropped.
func TestAdmissionQueueAdmitsObservationOfferedDuringAdmission(t *testing.T) {
	t.Parallel()
	q := newAdmissionQueue(4)
	if !q.offer(nil, PendingRequest{ID: "turn", CreatedAtMs: 1}) {
		t.Fatal("offer of the first observation = false")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	seen := make(chan PendingRequest, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		q.run(ctx, func(a pendingAdmission) bool {
			seen <- a.request
			if a.request.CreatedAtMs == 1 {
				close(started)
				<-release
			}
			return true
		})
	}()
	<-started
	// The older observation is mid-admission; the watcher is told that this
	// newer one is accepted, so nothing offers it again.
	if !q.offer(nil, PendingRequest{ID: "turn", CreatedAtMs: 2}) {
		t.Fatal("offer of the newer observation = false")
	}
	close(release)
	got := []PendingRequest{<-seen, <-seen}
	cancel()
	<-done
	if got[0].CreatedAtMs != 1 || got[1] != (PendingRequest{ID: "turn", CreatedAtMs: 2}) {
		t.Fatalf("admitted = %+v, want turn@1 then turn@2", got)
	}
	if len(q.active) != 0 || len(q.failed) != 0 {
		t.Fatalf("active = %v, failed = %v, want both empty", q.active, q.failed)
	}
}

// TestAdmissionQueueReportsNewerObservationWhenQueueFilled checks that a
// newer observation offered during admission is reported as failed, so the
// watcher offers it again, when other offers filled the queue meanwhile.
func TestAdmissionQueueReportsNewerObservationWhenQueueFilled(t *testing.T) {
	t.Parallel()
	q := newAdmissionQueue(1)
	if !q.offer(nil, PendingRequest{ID: "turn", CreatedAtMs: 1}) {
		t.Fatal("offer of the first observation = false")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	seen := make(chan PendingRequest, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		q.run(ctx, func(a pendingAdmission) bool {
			seen <- a.request
			if a.request.CreatedAtMs == 1 {
				close(started)
				<-release
			}
			return true
		})
	}()
	<-started
	newer := PendingRequest{ID: "turn", CreatedAtMs: 2}
	if !q.offer(nil, newer) {
		t.Fatal("offer of the newer observation = false")
	}
	// Fill the slot that the admission in progress freed.
	if !q.offer(nil, PendingRequest{ID: "other", CreatedAtMs: 3}) {
		t.Fatal("offer of another request = false")
	}
	close(release)
	got := []PendingRequest{<-seen, <-seen}
	cancel()
	<-done
	if got[0].CreatedAtMs != 1 || got[1].ID != "other" {
		t.Fatalf("admitted = %+v, want turn@1 then other@3", got)
	}
	failed := q.takeFailed()
	if _, has := failed[newer.key()]; !has || len(failed) != 1 {
		t.Fatalf("failed = %v, want only %v", failed, newer.key())
	}
	if !q.offer(nil, newer) {
		t.Fatal("the newer observation was not offered again")
	}
}
