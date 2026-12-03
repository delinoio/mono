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
