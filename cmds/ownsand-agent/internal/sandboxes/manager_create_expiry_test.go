// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestCreateEnforcesMaximumDeadline(t *testing.T) {
	t.Parallel()
	const (
		creating = ownsandv1.SandboxState_SANDBOX_STATE_CREATING
		running  = ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
		deleting = ownsandv1.SandboxState_SANDBOX_STATE_DELETING
		deleted  = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
		maxTTL   = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	)
	for _, tc := range []struct {
		name       string
		setup      func(*env)
		wantStates []ownsandv1.SandboxState
		wantStarts int
	}{
		{"at deadline before admission", func(e *env) {
			e.clk.Advance(time.Hour)
		}, []ownsandv1.SandboxState{deleted}, 0},
		{"deadline during runtime startup", func(e *env) {
			e.rt.onCreate = func(vmruntime.Spec) { e.clk.Advance(time.Hour) }
		}, []ownsandv1.SandboxState{creating, deleting, deleted}, 1},
		{"deadline during running record retry", func(e *env) {
			e.m.runningBackoff = time.Millisecond
			var restore func()
			e.rt.onCreate = func(vmruntime.Spec) { restore = failRevisions(e.t, e.st) }
			e.m.onRunningCommitFailed = func(_ int, _ bool) {
				restore()
				e.clk.Advance(time.Hour)
			}
		}, []ownsandv1.SandboxState{creating, deleting, deleted}, 1},
		{"on time", func(*env) {}, []ownsandv1.SandboxState{creating, running}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			cmd := e.createCmd(1, time.Hour, time.Hour)
			id := cmd.GetSandboxId()
			tc.setup(e)
			entry, err := e.m.Create(t.Context(), cmd)
			want := tc.wantStates[len(tc.wantStates)-1]
			if err != nil || entry.GetState() != want {
				t.Fatalf("create = %v, %v, want %v", entry, err, want)
			}
			requireStates(t, e.out.states(id), tc.wantStates)
			if got := e.rt.startCount(); got != tc.wantStarts {
				t.Fatalf("runtime starts = %d, want %d", got, tc.wantStarts)
			}
			rec := persistedRecord(t, e.st, id)
			if rec.State != want || rec.Revision != entry.GetRevision().GetCounter() {
				t.Fatalf("saved record = %v, want state and revision of %v", rec, entry)
			}
			if want == deleted {
				if rec.EndReason != maxTTL || entry.GetEndReason() != maxTTL {
					t.Fatalf("end reasons = %v, %v, want %v", rec.EndReason, entry.GetEndReason(), maxTTL)
				}
				if ids, _ := e.rt.Running(t.Context()); len(ids) != 0 || e.rt.hasFiles(id) {
					t.Fatalf("VM %v or its files remain", ids)
				}
			}
		})
	}
}

func TestCreateRetriesCleanupAfterMaximumDeadline(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rt.onCreate = func(vmruntime.Spec) { e.clk.Advance(time.Hour) }
	e.rt.deleteFails = 1
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	entry, err := e.m.Create(t.Context(), cmd)
	if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
		t.Fatalf("create = %v, %v, want recoverable expiry", entry, err)
	}
	if !e.rt.hasFiles(id) {
		t.Fatal("failed stop did not leave runtime files for retry")
	}
	e.tickAndWait()
	const deleted = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
	requireStates(t, e.out.states(id), []ownsandv1.SandboxState{
		ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
		ownsandv1.SandboxState_SANDBOX_STATE_DELETING,
		deleted,
	})
	rec := persistedRecord(t, e.st, id)
	if rec.State != deleted || rec.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED || e.rt.hasFiles(id) {
		t.Fatalf("after retry = %v, want DELETED with MAX_TTL_EXPIRED and no runtime files", rec)
	}
}
