// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"
)

// seedExportVerification adds an EXPORTED, unverified copy of f's snapshot with
// the given deadline; a nil deadline is a legacy row without one.
func (f *exportVerifyFixture) seedExportVerification(t *testing.T, after *time.Time) string {
	t.Helper()
	var id string
	err := f.env.DB.Pool.QueryRow(context.Background(), `
		INSERT INTO snapshots (
			snapshot_id, organization_id, source_sandbox_id, state, export_state, guest_os,
			host_os, arch, vcpu_count, memory_mib, disk_gib, network_mode, created_by_kind,
			created_by_id, create_time, export_command_id, export_verify_after
		)
		SELECT gen_random_uuid(), organization_id, source_sandbox_id, state, export_state,
			guest_os, host_os, arch, vcpu_count, memory_mib, disk_gib, network_mode,
			created_by_kind, 'first-sight', create_time, gen_random_uuid(), $2
		FROM snapshots WHERE snapshot_id = $1
		RETURNING snapshot_id::text`, f.snapID, after).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *exportVerifyFixture) deadlineOf(t *testing.T, snapshotID string) *time.Time {
	t.Helper()
	var after *time.Time
	if err := f.env.DB.Pool.QueryRow(context.Background(), "SELECT export_verify_after FROM snapshots WHERE snapshot_id = $1", snapshotID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	return after
}

// TestExportVerificationFirstSightDelayStartsAtObservation commits a legacy
// row without a deadline while a pass is already running. The later claim chunk
// that first sees the row must give it the full delay from its own clock
// sample, not from the pass cutoff, while the cutoff still selects due rows,
// skips rows that are not due and leaves scheduled deadlines alone.
func TestExportVerificationFirstSightDelayStartsAtObservation(t *testing.T) {
	t.Parallel()
	const gateKey = 4872
	ctx := t.Context()
	f := newExportVerifyFixture(t)
	f.seedOlderExportVerifications(t, 5)
	f.env.Clock.Advance(verifyDelay)
	passStart := f.env.Clock.Now()
	earlyLegacy := f.seedExportVerification(t, nil)
	notDue := passStart.Add(30 * time.Minute)
	future := f.seedExportVerification(t, &notDue)

	// Hold every claim update at an advisory lock, so the first chunk stops
	// after it read its rows and the test can act between two chunks.
	gate, err := f.env.DB.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Release()
	if _, err := gate.Exec(ctx, "SELECT pg_advisory_lock($1)", gateKey); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`CREATE FUNCTION gate_verification_claim() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_advisory_xact_lock(4872);
			RETURN NEW;
		END $$`,
		`CREATE TRIGGER gate_verification_claim BEFORE UPDATE OF export_verify_after ON snapshots
			FOR EACH ROW EXECUTE FUNCTION gate_verification_claim()`,
	} {
		if _, err := f.env.DB.Pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}

	done := startExportVerifyPass(t, f)
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := f.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND objid = $1 AND NOT granted", gateKey).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the first claim chunk did not reach its update")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The first chunk read its rows before this point. Time passes and a legacy
	// writer commits another row without a deadline; a later chunk reads it.
	f.env.Clock.Advance(time.Hour)
	observed := f.env.Clock.Now()
	lateLegacy := f.seedExportVerification(t, nil)
	if _, err := gate.Exec(ctx, "SELECT pg_advisory_unlock($1)", gateKey); err != nil {
		t.Fatal(err)
	}
	waitExportVerifySignal(t, done, "the verifier pass to finish")

	if got := f.deadlineOf(t, earlyLegacy); got == nil || !got.Equal(passStart.Add(verifyDelay)) {
		t.Fatalf("legacy row of the first chunk: deadline %v, want %v", got, passStart.Add(verifyDelay))
	}
	if got, want := f.deadlineOf(t, lateLegacy), observed.Add(verifyDelay); got == nil || !got.Equal(want) {
		t.Fatalf("legacy row first seen later: deadline %v, want the full delay from its first observation %v", got, want)
	}
	if got := f.deadlineOf(t, future); got == nil || !got.Equal(notDue) {
		t.Fatalf("row that is not due: deadline %v, want unchanged %v", got, notDue)
	}
	// The fixed cutoff still selects due work: the seeded and the fixture rows
	// were listed and verified in this pass.
	f.wantExported(t, true)
	if got := f.env.Objects.ListCalls(); got != 6 {
		t.Fatalf("pass listed %d prefixes, want 6 (the five seeded rows and the fixture)", got)
	}
}
