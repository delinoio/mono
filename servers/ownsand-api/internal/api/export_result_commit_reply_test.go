// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"crypto/sha256"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// exportResultCommitFault drops the connection that carries the COMMIT of the
// transaction that applies an export result, after PostgreSQL finished the
// COMMIT (or, with rollback, rolled the transaction back instead). The server
// only sees an ambiguous commit error and retries the application.
type exportResultCommitFault struct {
	*transactionCommitFault
	armed atomic.Bool
}

func newExportResultCommitFault(t *testing.T, complete, rollback bool) *exportResultCommitFault {
	t.Helper()
	f := &exportResultCommitFault{}
	f.transactionCommitFault = newTransactionCommitFault(t, false, rollback, func(query string) bool {
		if !f.armed.Load() {
			return false
		}
		if complete {
			return strings.HasPrefix(query, "UPDATE snapshots SET export_state = $2, export_verified = false")
		}
		return query == "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1"
	})
	return f
}

// exportResultFixture starts an export of a snapshot and returns the command
// that the agent has to answer.
func exportResultFixture(t *testing.T, fault *exportResultCommitFault) (env *testenv.Env, org *testenv.Org, agent *testenv.FakeAgent, snapshotID, commandID string) {
	t.Helper()
	env = testenv.New(t, func(o *app.Options) {
		o.Timing.ExportApplyRetryWindow = 15 * time.Second
		o.Timing.ExportApplyRetryBackoff = 50 * time.Millisecond
		fault.install(t, o)
	})
	org = env.NewOrg("alice")
	snapshotID, agent = exportingSnapshot(t, env, org)
	commandID = waitExportCommands(t, agent, 1)[0]
	return env, org, agent, snapshotID, commandID
}

// sendFaultedExportResult arms the fault and answers the export command with
// a completed result (two parts of one contiguous set) or, without complete,
// a result with no parts, which fails the export with the no_parts reason.
func sendFaultedExportResult(fault *exportResultCommitFault, agent *testenv.FakeAgent, commandID string, complete bool) [32]byte {
	fault.armed.Store(true)
	var parts []*ownsandv1.SnapshotPart
	hash := sha256.Sum256([]byte("manifest after the lost commit reply"))
	if complete {
		parts = []*ownsandv1.SnapshotPart{{PartNumber: 1, SizeBytes: 1024, Sha256: hash[:]}}
	}
	sendExportResult(agent, commandID, parts)
	return hash
}

// TestExportResultLostCommitReply drops the reply of the COMMIT that applies
// an export result. A committed result must log its terminal event once on
// the retry without applying anything again and without an
// export_result_stale log, and a rolled back result must be applied by the
// retry, which logs the same event once.
func TestExportResultLostCommitReply(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		complete bool
		rollback bool
	}{
		{"completion committed", true, false},
		{"completion rolled back", true, true},
		{"failure committed", false, false},
		{"failure rolled back", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := newExportResultCommitFault(t, tc.complete, tc.rollback)
			fault.release() // Drop the connection as soon as the server replied.
			env, org, agent, snapshotID, commandID := exportResultFixture(t, fault)

			hash := sendFaultedExportResult(fault, agent, commandID, tc.complete)
			want := "COMMIT"
			if tc.rollback {
				want = "ROLLBACK"
			}
			fault.wantOutcome(t, want)

			state := ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED
			event := exportLog{Message: "export_failed", Level: "WARN", SnapshotID: snapshotID, CommandID: commandID, Reason: "no_parts"}
			if tc.complete {
				state = ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED
				event = exportLog{Message: "export_completed", Level: "INFO", SnapshotID: snapshotID, CommandID: commandID, Parts: 1}
			}
			waitExportState(t, org.OwnerClient, org.ID, snapshotID, state)
			testenv.Eventually(t, "recovery of the original result", func() bool {
				records := snapshotExportLogs(env, snapshotID, "export_result_apply_recovered")
				return len(records) == 1 && records[0].CommandID == commandID
			})
			if retries := snapshotExportLogs(env, snapshotID, "export_result_apply_retry"); len(retries) == 0 {
				t.Fatal("the lost COMMIT reply was not retried")
			}
			checkTerminalExportLogs(t, env, snapshotID, event)
			if stale := snapshotExportLogs(env, snapshotID, "export_result_stale"); len(stale) != 0 {
				t.Fatalf("export_result_stale logs = %+v, want none", stale)
			}
			if tc.complete {
				checkExportManifest(t, env, snapshotID, hash[:])
			} else if got := manifestHashes(t, env, snapshotID); len(got) != 0 {
				t.Fatalf("failed export manifest = %x, want none", got)
			}
			if _, ok := cleanupJobs(t, env)[attemptPrefixOf(org.ID, snapshotID, commandID)]; ok != !tc.complete {
				t.Fatalf("cleanup job exists = %t after %s", ok, state)
			}
			if cmd, _ := exportColumns(t, env, snapshotID); cmd != commandID {
				t.Fatalf("export command = %s, want %s", cmd, commandID)
			}
			t.Logf("the reply of the result COMMIT was lost after PostgreSQL reported %s. The retry logged one %s and no stale result", want, event.Message)
		})
	}
}

// TestExportResultLostCommitReplyStaleAttempt holds the reply of a committed
// result COMMIT while the row changes, so the retry no longer finds the
// attempt in its own terminal state. A row of a newer attempt must still log
// export_result_stale and no terminal event of the older attempt, and a
// deleted snapshot must end the retry without a terminal event.
func TestExportResultLostCommitReplyStaleAttempt(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"newer attempt", "other terminal state", "deleted snapshot"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fault := newExportResultCommitFault(t, true, false)
			env, _, agent, snapshotID, commandID := exportResultFixture(t, fault)

			sendFaultedExportResult(fault, agent, commandID, true)
			fault.wantOutcome(t, "COMMIT") // The server committed; the proxy holds its reply.

			// The held reply keeps the application blocked, so the row changes
			// before the retry reads it. The commit released the row lock.
			newer, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "newer attempt":
				if _, err := env.DB.Pool.Exec(t.Context(), "UPDATE snapshots SET export_command_id = $2 WHERE snapshot_id = $1", snapshotID, newer); err != nil {
					t.Fatal(err)
				}
			case "other terminal state":
				if _, err := env.DB.Pool.Exec(t.Context(), "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1", snapshotID,
					int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)); err != nil {
					t.Fatal(err)
				}
			case "deleted snapshot":
				if _, err := env.DB.Pool.Exec(t.Context(), "DELETE FROM snapshots WHERE snapshot_id = $1", snapshotID); err != nil {
					t.Fatal(err)
				}
			}
			fault.release()

			testenv.Eventually(t, "recovery of the original result", func() bool {
				records := snapshotExportLogs(env, snapshotID, "export_result_apply_recovered")
				return len(records) == 1 && records[0].CommandID == commandID
			})
			checkTerminalExportLogs(t, env, snapshotID)
			stale := snapshotExportLogs(env, snapshotID, "export_result_stale")
			if name == "deleted snapshot" {
				// The retry ends silently for a snapshot that no longer exists.
				if len(stale) != 0 {
					t.Fatalf("export_result_stale logs for a deleted snapshot = %+v, want none", stale)
				}
				return
			}
			if len(stale) != 1 || stale[0].CommandID != commandID {
				t.Fatalf("export_result_stale logs = %+v, want one for %s", stale, commandID)
			}
			if name == "newer attempt" && stale[0].CurrentCommandID != newer {
				t.Fatalf("stale log current command = %s, want %s", stale[0].CurrentCommandID, newer)
			}
		})
	}
}
