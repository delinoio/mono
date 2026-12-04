// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
)

// TestExportVerificationLostCommitReply drops the connection after the
// PostgreSQL server finished the verifier's COMMIT (or, for the rollback
// cases, rolled the transaction back instead), so the verifier only sees an
// ambiguous commit error. A committed outcome must produce its event once,
// and a rollback must keep the retry warning without any outcome event.
func TestExportVerificationLostCommitReply(t *testing.T) {
	t.Parallel()
	const (
		schedule = "schedule"
		verify   = "verify"
		fail     = "fail"
	)
	for _, tc := range []struct {
		name, kind string
		rollback   bool
	}{
		{"schedule committed", schedule, false},
		{"schedule rolled back", schedule, true},
		{"verified committed", verify, false},
		{"verified rolled back", verify, true},
		{"failed committed", fail, false},
		{"failed rolled back", fail, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := newTransactionCommitFault(t, false, tc.rollback, func(query string) bool {
				switch tc.kind {
				case schedule:
					return strings.HasPrefix(query, "UPDATE snapshots SET export_verify_after = $2")
				case verify:
					return strings.HasPrefix(query, "UPDATE snapshots SET export_verified = true")
				}
				return strings.HasPrefix(query, "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1")
			})
			fault.release() // Drop the connection as soon as the server replied.
			f := newExportVerifyFixture(t, func(o *app.Options) { fault.install(t, o) })
			snapshotField := `"snapshot_id":"` + f.snapID + `"`
			command, _ := exportColumns(t, f.env, f.snapID)
			commandField := `"command_id":"` + command + `"`
			if tc.kind == schedule {
				if _, err := f.env.DB.Pool.Exec(t.Context(), "UPDATE snapshots SET export_verify_after = NULL WHERE snapshot_id = $1", f.snapID); err != nil {
					t.Fatal(err)
				}
			}
			if tc.kind == fail {
				f.env.Objects.RemoveObject(f.part2)
			}
			// PostgreSQL stores the deadline with microsecond precision.
			f.run(verifyDelay + time.Nanosecond)
			want := "COMMIT"
			if tc.rollback {
				want = "ROLLBACK"
			}
			fault.wantOutcome(t, want)

			event, other := "export_verification_scheduled", []string{"export_verified", "export_verification_failed"}
			switch tc.kind {
			case verify:
				event, other = "export_verified", []string{"export_verification_scheduled", "export_verification_failed"}
			case fail:
				event, other = "export_verification_failed", []string{"export_verification_scheduled", "export_verified"}
			}
			for _, name := range other {
				f.wantLogCount(t, name, 0)
			}
			if tc.rollback {
				f.wantLogCount(t, event, 0)
				state, verified, after := f.verification(t)
				if state != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED || verified {
					t.Fatalf("rolled-back row: state %v, verified %v; want EXPORTED, unverified", state, verified)
				}
				if tc.kind == schedule {
					if after != nil {
						t.Fatalf("rolled-back deadline = %v, want NULL", after)
					}
					f.wantLogCount(t, "export_verification_scan_failed", 1)
				} else {
					// The claim committed earlier, so the row keeps its retry deadline.
					if retry := f.env.Clock.Now().Add(verifyPoll).Truncate(time.Microsecond); after == nil || !after.Equal(retry) {
						t.Fatalf("rolled-back apply left deadline %v, want the retry deadline %v", after, retry)
					}
					f.wantLogCount(t, "export_verification_retry", 1, snapshotField, commandField, `"reason":"database_error"`)
				}
				return
			}
			f.wantLogCount(t, "export_verification_scan_failed", 0)
			f.wantLogCount(t, "export_verification_retry", 0)
			switch tc.kind {
			case schedule:
				f.wantExported(t, false)
				_, _, after := f.verification(t)
				if after == nil {
					t.Fatal("committed schedule left no deadline")
				}
				f.wantLogCount(t, event, 1, snapshotField, `"verify_after":"`+after.UTC().Format(time.RFC3339Nano)+`"`)
			case verify:
				f.wantExported(t, true)
				f.wantLogCount(t, event, 1, snapshotField, commandField, `"parts":2`)
			case fail:
				f.wantFailed(t, "missing_part", f.part2)
				f.wantLogCount(t, event, 1, snapshotField, commandField)
			}
			// Later passes must not repeat the event.
			f.run(verifyPoll)
			f.wantLogCount(t, event, 1)
		})
	}
}
