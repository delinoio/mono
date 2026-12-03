// SPDX-License-Identifier: FSL-1.1-ALv2

package cursor

import (
	"context"
	"strings"
	"testing"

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
	<-seen
	<-seen
	cancel()
	<-done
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
	got := []PendingRequest{<-seen, <-seen}
	cancel()
	<-done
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
