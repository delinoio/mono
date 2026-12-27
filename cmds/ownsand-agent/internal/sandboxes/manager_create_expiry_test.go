// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"errors"
	"strings"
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
			requireEntryStates(t, e.out.entriesOf(id), tc.wantStates)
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

// requireExpiryAborted checks the reply of a create that Tick claimed for its
// maximum TTL end: ABORTED with the CREATING entry, and no mention of a delete.
func requireExpiryAborted(t *testing.T, entry *ownsandv1.SandboxStateEntry, err error) {
	t.Helper()
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED ||
		entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
		t.Fatalf("create = %v, %v, want CREATING and ABORTED", entry, err)
	}
	if !strings.Contains(ce.Message, "maximum lifetime") {
		t.Fatalf("message = %q, want the maximum TTL end", ce.Message)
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
	const (
		deleting = ownsandv1.SandboxState_SANDBOX_STATE_DELETING
		deleted  = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
		maxTTL   = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	)
	// The failed stop leaves the sandbox in DELETING, so the retry publishes a
	// second DELETING revision before the single terminal update.
	updates := e.out.entriesOf(id)
	requireEntryStates(t, updates, []ownsandv1.SandboxState{
		ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
		deleting,
		deleting,
		deleted,
	})
	if updates[2].GetRevision().GetCounter() <= updates[1].GetRevision().GetCounter() {
		t.Fatalf("retry DELETING revision %d is not newer than the first %d", updates[2].GetRevision().GetCounter(), updates[1].GetRevision().GetCounter())
	}
	rec := persistedRecord(t, e.st, id)
	if rec.State != deleted || rec.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED || e.rt.hasFiles(id) {
		t.Fatalf("after retry = %v, want DELETED with MAX_TTL_EXPIRED and no runtime files", rec)
	}
	if terminal := updates[3]; terminal.GetRevision().GetCounter() != rec.Revision || terminal.GetEndReason() != maxTTL {
		t.Fatalf("terminal update = %v, want revision %d with %v", terminal, rec.Revision, maxTTL)
	}
}

// TestCreateCrossingMaximumDeadlineDuringRunningSaveKeepsRecordsConsistent
// crosses the maximum deadline while the RUNNING save completes and fails the
// first DELETING commit. The unpublished RUNNING record must not stay on disk:
// the durable record, the state report and the create reply must agree, a
// restart before the retry must keep the MAX_TTL_EXPIRED outcome, and the
// retry must still end the sandbox.
func TestCreateCrossingMaximumDeadlineDuringRunningSaveKeepsRecordsConsistent(t *testing.T) {
	t.Parallel()
	const (
		creating = ownsandv1.SandboxState_SANDBOX_STATE_CREATING
		deleted  = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
		maxTTL   = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	)
	for _, restart := range []bool{false, true} {
		name := "tick retry"
		if restart {
			name = "restart before retry"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			cmd := e.createCmd(1, time.Hour, time.Hour)
			id := cmd.GetSandboxId()
			var restore func()
			e.m.afterRunningSave = func() {
				e.m.afterRunningSave = nil
				e.clk.Advance(time.Hour)
				// The next revision write, the first DELETING commit, fails.
				restore = failRevisions(e.t, e.st)
			}
			entry, err := e.m.Create(t.Context(), cmd)
			if err != nil || entry.GetState() != creating {
				t.Fatalf("create = %v, %v, want the recoverable CREATING entry", entry, err)
			}
			if restore == nil {
				t.Fatal("the running save hook did not run")
			}
			rec := persistedRecord(t, e.st, id)
			if rec.State != creating || rec.Revision != entry.GetRevision().GetCounter() {
				t.Fatalf("saved record = state %v revision %d, want the reply %v", rec.State, rec.Revision, entry)
			}
			if got, ok := e.m.State(id); !ok || got != creating {
				t.Fatalf("manager state = %v, %v, want CREATING", got, ok)
			}
			requireStates(t, e.out.states(id), []ownsandv1.SandboxState{creating})

			restore()
			if restart {
				e.restart()
			}
			e.tickAndWait()
			if restart {
				e.tickAndWait()
			}
			rec = persistedRecord(t, e.st, id)
			if rec.State != deleted || rec.EndReason != maxTTL || e.rt.hasFiles(id) {
				t.Fatalf("after retry = %v, want DELETED with MAX_TTL_EXPIRED and no runtime files", rec)
			}
		})
	}
}
