// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestCreateSnapshotCommitRecovery(t *testing.T) {
	t.Parallel()
	const (
		creating = ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING
		failed   = ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED
		ready    = ownsandv1.SnapshotState_SNAPSHOT_STATE_READY
	)
	for _, tc := range []struct {
		name           string
		early          bool
		rollback       bool
		acknowledged   bool
		blockRecovery  bool
		replaceChannel bool
		// syncBeforeCount waits for the original channel's outbound writer to
		// drain before counting create commands, because CreateSnapshot returns
		// once a command is queued, not once the agent has read it.
		syncBeforeCount bool
		beforeReplySQL  string
		wantState       ownsandv1.SnapshotState
	}{
		{name: "committed", wantState: failed},
		{name: "commit still settling", early: true, wantState: failed},
		{name: "rollback still settling", early: true, rollback: true},
		{name: "acknowledged rollback", rollback: true, acknowledged: true},
		{name: "snapshot deleted", beforeReplySQL: "DELETE FROM snapshots WHERE snapshot_id = $1"},
		{name: "snapshot already settled", beforeReplySQL: fmt.Sprintf("UPDATE snapshots SET state = %d WHERE snapshot_id = $1", ready), wantState: ready},
		{name: "source sandbox deleted", syncBeforeCount: true, beforeReplySQL: "DELETE FROM sandboxes WHERE sandbox_id = (SELECT source_sandbox_id FROM snapshots WHERE snapshot_id = $1)", wantState: failed},
		{name: "budget expires", blockRecovery: true, wantState: failed},
		{name: "budget expires after replacement", blockRecovery: true, replaceChannel: true, wantState: failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fault := newCommitReplyFault(t, func(query string) bool {
				return strings.HasPrefix(query, "INSERT INTO snapshots (snapshot_id, organization_id, source_sandbox_id,")
			}, tc.early, tc.rollback)
			fault.deliverReply = tc.acknowledged
			budget := 8 * time.Second
			if tc.blockRecovery {
				budget = 2 * time.Second
			}
			env := testenv.New(t, createFailTiming(budget, 20*time.Millisecond), func(o *app.Options) { fault.install(t, o) })
			ctx := t.Context()
			org := env.NewOrg("alice")
			client := org.OwnerClient
			dev, agent := setupAgent(t, env, org, nil)
			created, err := client.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
			if err != nil {
				t.Fatal(err)
			}
			sandboxID := created.Msg.GetSandbox().GetSandboxId()
			waitState(t, client, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
			original := env.App.Service.Hub.Live(dev.ID)
			if original == nil {
				t.Fatal("source channel is missing")
			}

			req := &ownsandv1.CreateSnapshotRequest{OrganizationId: org.ID, SandboxId: sandboxID}
			result := make(chan error, 1)
			go func() {
				_, err := client.Snapshot.CreateSnapshot(ctx, connect.NewRequest(req))
				result <- err
			}()

			var snapshotID string
			readCommitted := func() {
				t.Helper()
				var state int16
				err := env.DB.Pool.QueryRow(ctx, "SELECT snapshot_id::text, state FROM snapshots WHERE organization_id = $1", org.ID).Scan(&snapshotID, &state)
				if err != nil || ownsandv1.SnapshotState(state) != creating {
					t.Fatalf("direct database read of committed snapshot = %q/%d, err=%v, want CREATING", snapshotID, state, err)
				}
			}
			switch {
			case tc.early:
				waitForLockWaiterCount(t, env, 1)
				select {
				case err := <-result:
					t.Fatalf("CreateSnapshot returned before the source lock was released: %v", err)
				default:
				}
				var id string
				if err := env.DB.Pool.QueryRow(ctx, "SELECT snapshot_id::text FROM snapshots WHERE organization_id = $1", org.ID).Scan(&id); !errors.Is(err, pgx.ErrNoRows) {
					t.Fatalf("snapshot was visible before the insert transaction ended: id=%q, err=%v", id, err)
				}
			case tc.rollback:
				fault.wantOutcome(t, "ROLLBACK")
			default:
				fault.wantOutcome(t, "COMMIT")
				readCommitted()
			}
			if tc.beforeReplySQL != "" {
				if _, err := env.DB.Pool.Exec(ctx, tc.beforeReplySQL, snapshotID); err != nil {
					t.Fatal(err)
				}
			}

			owner := original
			retryAgent := agent
			var blocker pgx.Tx
			if tc.blockRecovery {
				blocker, err = env.DB.Pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = blocker.Rollback(ctx) }()
				if _, err := blocker.Exec(ctx, "SELECT 1 FROM sandboxes WHERE sandbox_id = $1 FOR UPDATE", sandboxID); err != nil {
					t.Fatal(err)
				}
				if tc.replaceChannel {
					retryAgent = env.NewFakeAgent(dev)
					retryAgent.SetSandbox(sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED)
					retryAgent.OpenChannel()
					testenv.Eventually(t, "successor channel registered", func() bool {
						owner = env.App.Service.Hub.Get(dev.ID)
						return owner != nil && owner != original
					})
				}
			}

			fault.release()
			if tc.early {
				outcome := "COMMIT"
				if tc.rollback {
					outcome = "ROLLBACK"
				}
				fault.wantOutcome(t, outcome)
			}
			select {
			case err := <-result:
				if connect.CodeOf(err) != connect.CodeInternal {
					t.Fatalf("CreateSnapshot error = %v, want internal", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("CreateSnapshot did not return its transaction error")
			}
			if tc.syncBeforeCount {
				// A heartbeat acknowledgement can only arrive after every command
				// queued earlier for the same channel, so an unexpected create
				// command in transit is counted below. Sequence 4001 is unused by
				// this test.
				syncAgentChannel(agent, 4001)
			}
			if n := createSnapshotCommands(agent); n != 0 {
				t.Fatalf("the original agent received %d snapshot create commands", n)
			}
			logs := env.Logs.String()
			if tc.acknowledged {
				if !strings.Contains(logs, pgx.ErrTxCommitRollback.Error()) {
					t.Fatal("pgx did not report the confirmed rollback")
				}
				if strings.Contains(logs, `"commit_error"`) {
					t.Fatal("acknowledged rollback triggered ambiguous create recovery")
				}
			}
			if tc.blockRecovery {
				waitConnClosed(t, original)
				channelClosed := !tc.replaceChannel
				if !strings.Contains(logs, fmt.Sprintf(`"channel_closed":%t`, channelClosed)) ||
					!strings.Contains(logs, `"msg":"snapshot_create_fail_transition_failed"`) ||
					!strings.Contains(logs, `"snapshot_id":"`+snapshotID+`"`) {
					t.Fatalf("recovery fallback did not log snapshot %q with channel_closed=%t", snapshotID, channelClosed)
				}
				readCommitted()
				if err := blocker.Rollback(ctx); err != nil {
					t.Fatal(err)
				}
				if channelClosed {
					reconnect(agent)
					owner = env.App.Service.Hub.Live(dev.ID)
					if owner == original {
						t.Fatal("the original channel is still live after reconnect")
					}
				}
				testenv.Eventually(t, "replacement report failed snapshot", func() bool {
					return snapshotStateOf(t, client, org.ID, snapshotID) == failed
				})
				sendReportApplied(t, retryAgent)
			} else if tc.name == "committed" {
				for _, want := range []string{`"msg":"snapshot_create_commit_failed"`, `"snapshot_id":"` + snapshotID + `"`, `"applied":true`} {
					if !strings.Contains(logs, want) {
						t.Errorf("recovery log lacks %s", want)
					}
				}
			}
			if owner == nil || env.App.Service.Hub.Live(dev.ID) != owner {
				t.Fatal("the expected agent channel is no longer live")
			}
			connStaysOpen(t, owner)

			list, err := client.Snapshot.ListSnapshots(ctx, connect.NewRequest(&ownsandv1.ListSnapshotsRequest{OrganizationId: org.ID}))
			if err != nil {
				t.Fatal(err)
			}
			snapshots := list.Msg.GetSnapshots()
			switch {
			case tc.wantState == ownsandv1.SnapshotState_SNAPSHOT_STATE_UNSPECIFIED:
				if len(snapshots) != 0 {
					t.Fatalf("ListSnapshots returned %v, want an empty list", snapshots)
				}
			case len(snapshots) != 1 || snapshots[0].GetState() != tc.wantState:
				t.Fatalf("ListSnapshots returned %v, want one %v snapshot", snapshots, tc.wantState)
			default:
				if snapshotID != "" && snapshotID != snapshots[0].GetSnapshotId() {
					t.Fatalf("ListSnapshots returned a different snapshot: %v", snapshots)
				}
				snapshotID = snapshots[0].GetSnapshotId()
			}
			if tc.name == "source sandbox deleted" {
				return
			}
			if n := createSnapshotCommands(retryAgent); n != 0 {
				t.Fatalf("the expected agent already received %d snapshot create commands", n)
			}
			retry, err := client.Snapshot.CreateSnapshot(ctx, connect.NewRequest(req))
			if err != nil {
				t.Fatal(err)
			}
			retryID := retry.Msg.GetSnapshot().GetSnapshotId()
			if retryID == "" || retryID == snapshotID {
				t.Fatalf("explicit retry returned %q, want a fresh snapshot ID", retryID)
			}
			retryAgent.WaitFor("snapshot create command for the retry", func(e *ownsandv1.AgentEnvelope) bool {
				return e.GetCommand().GetCreateSnapshot().GetSnapshotId() == retryID
			})
			testenv.Eventually(t, "retry snapshot READY", func() bool {
				return snapshotStateOf(t, client, org.ID, retryID) == ready
			})
			if n := createSnapshotCommands(retryAgent); n != 1 {
				t.Fatalf("the expected agent received %d snapshot create commands, want 1", n)
			}
		})
	}
}
