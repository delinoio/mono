// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// deleteIntentRow is the persisted delete intent and end state of a sandbox.
type deleteIntentRow struct {
	state, endReason int16
	deletePending    bool
	deleteReason     int16
	deleteActorKind  int16
	deleteActorID    string
	hasEndTime       bool
}

func readDeleteIntent(t *testing.T, env *testenv.Env, sandboxID string) deleteIntentRow {
	t.Helper()
	var r deleteIntentRow
	err := env.DB.Pool.QueryRow(context.Background(), `SELECT agent_state, COALESCE(end_reason, 0), delete_pending, COALESCE(delete_end_reason, 0),
		COALESCE(delete_actor_kind, 0), COALESCE(delete_actor_id, ''), end_time IS NOT NULL FROM sandboxes WHERE sandbox_id = $1`, sandboxID).
		Scan(&r.state, &r.endReason, &r.deletePending, &r.deleteReason, &r.deleteActorKind, &r.deleteActorID, &r.hasEndTime)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// commitDeleteIntent writes the delete intent that DeleteSandbox commits
// before it dispatches the delete command, without the dispatch.
func commitDeleteIntent(t *testing.T, env *testenv.Env, sandboxID string) {
	t.Helper()
	if _, err := env.DB.Pool.Exec(context.Background(), `UPDATE sandboxes SET delete_pending = true, delete_end_reason = $2, delete_actor_kind = $3, delete_actor_id = $4
		WHERE sandbox_id = $1`, sandboxID, int16(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER), int16(ownsandv1.PrincipalKind_PRINCIPAL_KIND_USER), "user-deleter"); err != nil {
		t.Fatal(err)
	}
}

// creatingSandbox creates a sandbox on a device whose agent keeps every
// command to itself, so the committed record stays CREATING.
func creatingSandbox(t *testing.T, env *testenv.Env) string {
	t.Helper()
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, nil)
	withholdAll(agent)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	return created.Msg.GetSandbox().GetSandboxId()
}

// TestFailCreateUnsentPreservesAcceptedDelete checks the transition that
// ends a create whose command never reached the agent: a delete intent that
// committed first stays untouched for delete reconciliation, the sandbox
// without a delete intent ends FAILED with CREATE_FAILED, and a sandbox that
// already ended keeps its result.
func TestFailCreateUnsentPreservesAcceptedDelete(t *testing.T) {
	t.Parallel()
	t.Run("delete intent committed first", func(t *testing.T) {
		env := testenv.New(t)
		id := creatingSandbox(t, env)
		commitDeleteIntent(t, env, id)
		before := readDeleteIntent(t, env, id)

		if err := env.App.Service.FailCreateUnsentForTest(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		after := readDeleteIntent(t, env, id)
		if after != before {
			t.Fatalf("row after the compensation = %+v, want the unchanged %+v", after, before)
		}
		if after.state != int16(ownsandv1.SandboxState_SANDBOX_STATE_CREATING) || !after.deletePending ||
			after.deleteReason != int16(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER) || after.deleteActorID != "user-deleter" {
			t.Fatalf("the accepted delete was not preserved: %+v", after)
		}
	})
	t.Run("compensation before the delete", func(t *testing.T) {
		env := testenv.New(t)
		id := creatingSandbox(t, env)

		if err := env.App.Service.FailCreateUnsentForTest(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		got := readDeleteIntent(t, env, id)
		if got.state != int16(ownsandv1.SandboxState_SANDBOX_STATE_FAILED) || got.endReason != int16(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED) || got.deletePending || !got.hasEndTime {
			t.Fatalf("row = %+v, want FAILED / CREATE_FAILED without a delete intent", got)
		}
	})
	t.Run("terminal sandbox keeps its result", func(t *testing.T) {
		env := testenv.New(t)
		id := creatingSandbox(t, env)
		if err := env.App.Service.FailCreateUnsentForTest(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		first := readDeleteIntent(t, env, id)
		commitDeleteIntent(t, env, id)
		if err := env.App.Service.FailCreateUnsentForTest(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		// The late intent only changes the delete columns that the test wrote.
		got := readDeleteIntent(t, env, id)
		if got.state != first.state || got.endReason != first.endReason {
			t.Fatalf("terminal result changed: %+v, want state %d reason %d", got, first.state, first.endReason)
		}
	})
}

// TestFailCreateRejectedKeepsDeleteActor checks that an agent that rejected
// the create still ends the sandbox as FAILED with CREATE_FAILED when a
// delete intent is pending: the rejection is the result, not an unsent
// command.
func TestFailCreateRejectedKeepsDeleteActor(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	id := creatingSandbox(t, env)
	commitDeleteIntent(t, env, id)

	if err := env.App.Service.FailCreateRejectedForTest(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	got := readDeleteIntent(t, env, id)
	if got.state != int16(ownsandv1.SandboxState_SANDBOX_STATE_FAILED) || got.endReason != int16(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED) || got.deletePending {
		t.Fatalf("row = %+v, want FAILED / CREATE_FAILED", got)
	}
}

// TestImportTimeoutPreservesAcceptedDelete checks the end of the import wait
// through the real flow: the delete intent that committed while the import
// ran is neither overwritten by CREATE_FAILED nor lost.
func TestImportTimeoutPreservesAcceptedDelete(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, importCreateTiming(time.Second, 5*time.Second, 20*time.Millisecond))
	org := env.NewOrg("alice")
	snapID, devB, agentB := importFixture(t, env, org)
	withholdImportResult(agentB)

	created, err := org.OwnerClient.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID)))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	commitDeleteIntent(t, env, id)
	before := readDeleteIntent(t, env, id)

	waitLog(t, env, `"msg":"import_timeout_create_failed"`)
	if after := readDeleteIntent(t, env, id); after != before {
		t.Fatalf("row after the import timeout = %+v, want the unchanged %+v", after, before)
	}
}
