// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// delayVerificationClaims makes every claim update of the seeded rows take
// delay, like a slow disk would, without making any single statement fail.
func (f *exportVerifyFixture) delayVerificationClaims(t *testing.T, delay time.Duration) {
	t.Helper()
	for _, sql := range []string{
		`CREATE FUNCTION delay_verification_claim() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_sleep(` + strconv.FormatFloat(delay.Seconds(), 'f', -1, 64) + `);
			RETURN NEW;
		END $$`,
		`CREATE TRIGGER delay_verification_claim BEFORE UPDATE OF export_verify_after ON snapshots
			FOR EACH ROW EXECUTE FUNCTION delay_verification_claim()`,
	} {
		if _, err := f.env.DB.Pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
}

// TestExportVerificationClaimKeepsLeaseLockShort stages a full batch of due
// rows whose claim updates are slow and checks that a lease renewal, which
// needs a conflicting lock on the lease row, does not wait for the whole batch.
func TestExportVerificationClaimKeepsLeaseLockShort(t *testing.T) {
	t.Parallel()
	const rowDelay = 40 * time.Millisecond
	f := newExportVerifyFixture(t)
	f.seedOlderExportVerifications(t, 49)
	f.delayVerificationClaims(t, rowDelay)
	f.env.Clock.Advance(verifyDelay)

	start := time.Now()
	done := startExportVerifyPass(t, f)
	// Renew like the lease worker does, while the claims are in progress.
	time.Sleep(10 * rowDelay)
	renewStart := time.Now()
	renewCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := f.env.DB.Pool.Exec(renewCtx, "UPDATE instance_leases SET expire_time = clock_timestamp() + interval '30 seconds' WHERE lease_name = $1", lease.Name); err != nil {
		t.Fatal(err)
	}
	renewWait := time.Since(renewStart)
	waitExportVerifySignal(t, done, "the full batch pass to exit")
	total := time.Since(start)

	// 50 delayed rows take about 2s in sequence. Each claim chunk holds the
	// lease lock for a fraction of that, so the renewal waits for one chunk.
	if total < 40*rowDelay {
		t.Fatalf("pass took %v, want the delayed claims of 50 rows to take at least %v", total, 40*rowDelay)
	}
	if renewWait > total/2 {
		t.Fatalf("lease renewal waited %v of a %v pass: the claim holds the lease lock for the whole batch", renewWait, total)
	}
	// The pass made progress: every row left its original deadline and was verified.
	f.wantExported(t, true)
	if got := f.env.Objects.ListCalls(); got != 50 {
		t.Fatalf("pass listed %d prefixes, want 50", got)
	}
	t.Logf("renewal waited %v during a %v pass over 50 delayed rows", renewWait, total)
}

// TestExportVerificationLeaseExpiryMidClaimPublishesNothing lets the
// database lease row expire while a claim chunk is updating rows. The fenced update
// of a later row must fail, so the chunk rolls back and no row is listed.
func TestExportVerificationLeaseExpiryMidClaimPublishesNothing(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t)
	older := f.seedOlderExportVerifications(t, 49)
	_, _, original := f.verification(t)
	originals := map[string]time.Time{}
	for _, job := range older {
		_, _, after := job.verification(t)
		originals[job.snapID] = *after
	}
	// Every claim update takes 150ms, and the database lease row expires
	// 350ms from now: the fence stops the chunk at its fourth update, while
	// the local period still reports the lease as held.
	f.delayVerificationClaims(t, 150*time.Millisecond)
	if _, err := f.env.DB.Pool.Exec(t.Context(), "UPDATE instance_leases SET expire_time = clock_timestamp() + interval '350 milliseconds' WHERE lease_name = $1", lease.Name); err != nil {
		t.Fatal(err)
	}
	f.env.Clock.Advance(verifyDelay)
	done := startExportVerifyPass(t, f)
	waitExportVerifySignal(t, done, "the claim with an expiring lease to exit")
	f.wantExported(t, false)
	if _, _, after := f.verification(t); after == nil || !after.Equal(*original) {
		t.Fatalf("claim deadline = %v, want %v", after, original)
	}
	for _, job := range older {
		if _, _, after := job.verification(t); after == nil || !after.Equal(originals[job.snapID]) {
			t.Fatalf("deadline of %s = %v, want %v", job.snapID, after, originals[job.snapID])
		}
	}
	if got := f.env.Objects.ListCalls(); got != 0 {
		t.Fatalf("expired claim made %d listings", got)
	}
}
