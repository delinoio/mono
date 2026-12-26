// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestSnapshotUnrecognizedStateLeavesSnapshotPending checks that a snapshot
// state the control plane does not know, from a create result or from a state
// report, leaves a CREATING snapshot unchanged, and that a later valid report
// still settles it. 65536 and 65538 become UNSPECIFIED and READY when narrowed
// to the 16-bit database column.
func TestSnapshotUnrecognizedStateLeavesSnapshotPending(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		unknown   ownsandv1.SnapshotState
		recovered ownsandv1.SnapshotState
	}{
		{name: "next number", unknown: 5, recovered: ownsandv1.SnapshotState_SNAPSHOT_STATE_READY},
		{name: "narrows to ready", unknown: 65538, recovered: ownsandv1.SnapshotState_SNAPSHOT_STATE_READY},
		{name: "narrows to unspecified", unknown: 65536, recovered: ownsandv1.SnapshotState_SNAPSHOT_STATE_UNSPECIFIED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t)
			org, sandboxID, agent := runningSandboxOnAgent(t, env)
			answered := make(chan *ownsandv1.SnapshotStateEntry, 1)
			agent.SetOnCommand(func(fa *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
				res := fa.DefaultAnswer(cmd)
				if entry := res.GetCreateSnapshot().GetSnapshot(); entry != nil {
					entry.State = tc.unknown
					fa.AddSnapshot(entry)
					answered <- entry
				}
				return res
			})
			snapID := startSnapshot(t, org, sandboxID)
			entry := <-answered

			// The server handles the channel's messages in order, so the
			// acknowledgement of this report follows both the create result
			// and the report.
			sendStateReportAndWait(t, agent)
			assertStoredSnapshot(t, env, snapID, ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING, 0)

			entry.State = tc.recovered
			agent.AddSnapshot(entry)
			sendStateReportAndWait(t, agent)
			assertStoredSnapshot(t, env, snapID, ownsandv1.SnapshotState_SNAPSHOT_STATE_READY, entry.GetSizeBytes())
		})
	}
}

func sendStateReportAndWait(t *testing.T, agent *testenv.FakeAgent) {
	t.Helper()
	seq := agent.SendStateReport()
	agent.WaitFor("state report ack", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetStateAck().GetStateReport().GetReportSequence() == seq
	})
}

func assertStoredSnapshot(t *testing.T, env *testenv.Env, snapID string, state ownsandv1.SnapshotState, size int64) {
	t.Helper()
	var gotState int16
	var gotSize int64
	if err := env.DB.Pool.QueryRow(context.Background(), "SELECT state, size_bytes FROM snapshots WHERE snapshot_id = $1", snapID).Scan(&gotState, &gotSize); err != nil {
		t.Fatal(err)
	}
	if ownsandv1.SnapshotState(gotState) != state || gotSize != size {
		t.Fatalf("stored snapshot = %v with %d bytes, want %v with %d bytes", ownsandv1.SnapshotState(gotState), gotSize, state, size)
	}
}
