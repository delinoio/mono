// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// scheduledLogHook runs an armed function once, when the verifier logs that it
// scheduled a row. The verifier logs this after a claim chunk committed and
// before it starts the next one, so the function runs between two chunks.
type scheduledLogHook struct {
	slog.Handler
	armed *atomic.Pointer[func()]
}

func (h scheduledLogHook) Handle(ctx context.Context, record slog.Record) error {
	if record.Message == "export_verification_scheduled" {
		if run := h.armed.Swap(nil); run != nil {
			(*run)()
		}
	}
	return h.Handler.Handle(ctx, record)
}

func (h scheduledLogHook) WithAttrs(attrs []slog.Attr) slog.Handler {
	return scheduledLogHook{Handler: h.Handler.WithAttrs(attrs), armed: h.armed}
}

func (h scheduledLogHook) WithGroup(name string) slog.Handler {
	return scheduledLogHook{Handler: h.Handler.WithGroup(name), armed: h.armed}
}

// TestExportVerificationLaterClaimChunkKeepsCommittedJobs ends the pass at its
// second claim chunk. The jobs of the first chunk, whose rows already have new
// deadlines, must still run in the same pass while the lease period is held.
func TestExportVerificationLaterClaimChunkKeepsCommittedJobs(t *testing.T) {
	t.Parallel()
	const (
		leaseEnded = "database lease expired"
		periodLost = "lease period lost"
		claimError = "claim error"
	)
	for _, secondChunk := range []string{leaseEnded, periodLost, claimError} {
		t.Run(secondChunk, func(t *testing.T) {
			t.Parallel()
			var armed atomic.Pointer[func()]
			leaseClock := testenv.NewClock()
			f := newExportVerifyFixture(t, func(o *app.Options) {
				// Only the test moves the database lease row and the local
				// lease deadline.
				o.LeaseRenewTicks = make(chan time.Time)
				o.LeaseDeadlineNow = leaseClock.Now
				o.Logger = slog.New(scheduledLogHook{Handler: o.Logger.Handler(), armed: &armed})
			})
			// Six rows are due. The row without a deadline sorts first, so the
			// first chunk holds it and the four oldest due rows, and the second
			// chunk holds the last two: the newest seeded row and f's export.
			older := f.seedOlderExportVerifications(t, 5)
			f.env.Clock.Advance(verifyDelay)
			f.seedExportVerification(t, nil)
			committed, pending := older[1:], []*exportVerifyFixture{older[0], f}
			originals := map[string]time.Time{}
			for _, row := range pending {
				_, _, after := row.verification(t)
				originals[row.snapID] = *after
			}

			setLeaseExpiry := func(offset time.Duration) {
				if _, err := f.env.DB.Pool.Exec(context.Background(), "UPDATE instance_leases SET expire_time = clock_timestamp() + $2 * interval '1 second' WHERE lease_name = $1", lease.Name, offset.Seconds()); err != nil {
					t.Error(err)
				}
			}
			endChunk := func() {
				switch secondChunk {
				case leaseEnded:
					setLeaseExpiry(0)
				case periodLost:
					leaseClock.Advance(lease.TTL)
				case claimError:
					f.rejectVerificationUpdate(t, `
						CREATE TRIGGER reject_verification_update BEFORE UPDATE OF export_verify_after ON snapshots
						FOR EACH ROW EXECUTE FUNCTION reject_verification_update()`)
				}
			}
			armed.Store(&endChunk)
			var listed []string
			f.env.App.Service.Objects = exportVerifyStore{Store: f.env.Objects, list: func(ctx context.Context, prefix string) ([]objectstore.Object, error) {
				// The late renewal arrives while the first job lists, so the
				// result writes find a valid database lease again.
				if len(listed) == 0 && secondChunk == leaseEnded {
					setLeaseExpiry(lease.TTL)
				}
				listed = append(listed, prefix)
				// seedOlderExportVerifications records one part of one byte.
				return []objectstore.Object{{Key: prefix + "1", Size: 1}}, nil
			}}

			f.run(0)

			if armed.Load() != nil {
				t.Fatal("the first claim chunk logged no scheduled row")
			}
			verified := secondChunk != periodLost
			want := 0
			if verified {
				want = len(committed)
			}
			if len(listed) != want {
				t.Fatalf("listings = %q, want %d", listed, want)
			}
			retry := f.env.Clock.Now().Add(verifyPoll).Truncate(time.Microsecond)
			for _, row := range committed {
				wasListed := slices.ContainsFunc(listed, func(prefix string) bool { return strings.Contains(prefix, row.snapID) })
				if wasListed != verified {
					t.Fatalf("committed row %s listed = %v, want %v", row.snapID, wasListed, verified)
				}
				row.wantExported(t, verified)
				if _, _, after := row.verification(t); after == nil || !after.Equal(retry) {
					t.Fatalf("deadline of committed row %s = %v, want %v", row.snapID, after, retry)
				}
			}
			for _, row := range pending {
				row.wantExported(t, false)
				if _, _, after := row.verification(t); after == nil || !after.Equal(originals[row.snapID]) {
					t.Fatalf("deadline of unclaimed row %s = %v, want %v", row.snapID, after, originals[row.snapID])
				}
			}
			f.wantLogCount(t, "export_verified", want)
			f.wantLogCount(t, "export_verification_retry", 0)
			scanFailures := 0
			if secondChunk == claimError {
				scanFailures = 1
			}
			f.wantLogCount(t, "export_verification_scan_failed", scanFailures)
		})
	}
}
