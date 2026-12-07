// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// exportClaimGateKey is the advisory lock key that gates claim updates. Each
// test has its own database, so a constant key cannot collide across tests.
const exportClaimGateKey = 7501

// exportClaimUpdate matches the claim UPDATE of one snapshot row.
const exportClaimUpdate = "%UPDATE snapshots SET export_verify_after%"

// gateVerificationClaims installs a trigger on the claim update. Every claim
// update takes a shared transaction lock on the gate key and then sleeps for
// delay, like a slow disk would, without making any single statement fail.
// It returns a dedicated transaction that holds the exclusive gate lock: while
// the test holds it, the first claim update stops inside its trigger, after
// its lease fence passed and while the claim transaction holds the shared
// lease lock. Rolling the transaction back lets the claim go.
func (f *exportVerifyFixture) gateVerificationClaims(t *testing.T, delay time.Duration) pgx.Tx {
	t.Helper()
	for _, sql := range []string{
		`CREATE FUNCTION gate_verification_claim() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_advisory_xact_lock_shared(` + strconv.Itoa(exportClaimGateKey) + `);
			PERFORM pg_sleep(` + strconv.FormatFloat(delay.Seconds(), 'f', -1, 64) + `);
			RETURN NEW;
		END $$`,
		`CREATE TRIGGER gate_verification_claim BEFORE UPDATE OF export_verify_after ON snapshots
			FOR EACH ROW EXECUTE FUNCTION gate_verification_claim()`,
	} {
		if _, err := f.env.DB.Pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	return holdFixtureLock(t, f.env.DB.Pool, "SELECT pg_advisory_xact_lock("+strconv.Itoa(exportClaimGateKey)+")")
}

// waitForClaimGate waits until a claim update waits on the gate that gate
// holds, and returns the PID of the claim transaction. A claim that never
// reaches the gate fails the test with the observation that did not happen.
func (f *exportVerifyFixture) waitForClaimGate(t *testing.T, gate pgx.Tx) uint32 {
	t.Helper()
	return waitForBlockedFixtureQuery(t, f.env, exportClaimUpdate, gate.Conn().PgConn().PID())
}

// TestExportVerificationClaimKeepsLeaseLockShort stages a full batch of due
// rows and checks that a lease renewal, which needs a conflicting lock on the
// lease row, waits for the active claim chunk but not for the whole batch.
func TestExportVerificationClaimKeepsLeaseLockShort(t *testing.T) {
	t.Parallel()
	const rowDelay = 40 * time.Millisecond
	f := newExportVerifyFixture(t)
	f.seedOlderExportVerifications(t, 49)
	gate := f.gateVerificationClaims(t, rowDelay)
	f.env.Clock.Advance(verifyDelay)

	done := startExportVerifyPass(t, f)
	// The first claim update waits at the gate, so its transaction holds the
	// shared lease lock. Renew like the lease worker does, from this point.
	claimPID := f.waitForClaimGate(t, gate)
	renewal := startFixtureLockWorker(t, "lease renewal", func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, fixtureLockTimeout)
		defer cancel()
		_, err := f.env.DB.Pool.Exec(ctx, "UPDATE instance_leases SET expire_time = clock_timestamp() + interval '30 seconds' WHERE lease_name = $1", lease.Name)
		return err
	})
	// The renewal must wait for the transaction of the active claim chunk.
	waitForBlockedFixtureQuery(t, f.env, "UPDATE instance_leases SET expire_time%", claimPID)
	finishFixtureLock(t, "roll back", gate.Rollback)

	select {
	case err := <-renewal:
		if err != nil {
			t.Fatalf("lease renewal failed: %v", err)
		}
	case <-time.After(fixtureLockTimeout):
		t.Fatal("lease renewal did not finish after the claim chunk ended: the claim holds the lease lock for the whole batch")
	}
	// The renewal ended after one chunk, so later rows are still unclaimed.
	var unclaimed int
	if err := f.env.DB.Pool.QueryRow(t.Context(), `SELECT count(*) FROM snapshots
		WHERE export_state = $1 AND NOT export_verified AND export_verify_after <= $2`,
		int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED), f.env.Clock.Now()).Scan(&unclaimed); err != nil {
		t.Fatal(err)
	}
	if unclaimed == 0 {
		t.Fatal("lease renewal finished only after the claim of the whole batch: the claim holds the lease lock for the whole batch")
	}
	waitExportVerifySignal(t, done, "the full batch pass to exit")

	// The pass made progress: every row left its original deadline and was verified.
	f.wantExported(t, true)
	if got := f.env.Objects.ListCalls(); got != 50 {
		t.Fatalf("pass listed %d prefixes, want 50", got)
	}
	t.Logf("lease renewal finished while %d of 50 rows were still unclaimed", unclaimed)
}

// TestExportVerificationLeaseExpiryMidClaimPublishesNothing lets the
// database lease row expire after the first claim update started and before
// the second one. The fenced update of the second row must fail, so the chunk
// rolls back and no row is listed.
func TestExportVerificationLeaseExpiryMidClaimPublishesNothing(t *testing.T) {
	t.Parallel()
	// The lease row expires this long after the pass starts. The first claim
	// update must start inside this window.
	const leaseWindow = 3 * time.Second
	f := newExportVerifyFixture(t, func(o *app.Options) {
		// No renewal can extend the lease row that the test lets expire.
		o.LeaseRenewTicks = make(chan time.Time)
	})
	older := f.seedOlderExportVerifications(t, 49)
	_, _, original := f.verification(t)
	originals := map[string]time.Time{}
	for _, job := range older {
		_, _, after := job.verification(t)
		originals[job.snapID] = *after
	}
	gate := f.gateVerificationClaims(t, 0)
	f.env.Clock.Advance(verifyDelay)
	// The database lease row expires while the first claim update waits at the
	// gate, but the local period still reports the lease as held.
	if _, err := f.env.DB.Pool.Exec(t.Context(), "UPDATE instance_leases SET expire_time = clock_timestamp() + $2 * interval '1 millisecond' WHERE lease_name = $1", lease.Name, leaseWindow.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	done := startExportVerifyPass(t, f)
	f.waitForClaimGate(t, gate)

	// The first update passed its fence and started: the lease must be valid.
	var valid bool
	if err := f.env.DB.Pool.QueryRow(t.Context(), "SELECT clock_timestamp() < expire_time FROM instance_leases WHERE lease_name = $1", lease.Name).Scan(&valid); err != nil {
		t.Fatal(err)
	}
	if !valid {
		t.Fatalf("the first claim update reached the gate after the %v lease window ended, so the fixture cannot show a fence that stops a later update", leaseWindow)
	}
	// Release the claim only after the database lease row expired.
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	if err := pollFixtureLockWait(ctx, t, f.env.DB.Pool, "the database lease row to expire", func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		var expired bool
		err := conn.QueryRow(ctx, "SELECT clock_timestamp() >= expire_time FROM instance_leases WHERE lease_name = $1", lease.Name).Scan(&expired)
		return expired, err
	}); err != nil {
		t.Fatal(err)
	}
	finishFixtureLock(t, "roll back", gate.Rollback)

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
