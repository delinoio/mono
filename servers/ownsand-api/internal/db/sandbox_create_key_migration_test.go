// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/janitor"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestSandboxCreateKeyNanosecondMigrationBackfill checks that migration 0025
// copies the creation nanosecond remainder of the bound sandbox into the
// existing key's expiry remainder, and keeps remainder 0 for a key without
// a sandbox row.
func TestSandboxCreateKeyNanosecondMigrationBackfill(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 24))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	org := "018f0000-0000-7000-8000-000000000011"
	device := "018f0000-0000-7000-8000-0000000000b2"
	bound := "018f0000-0000-7000-8000-0000000000d3"
	orphan := "018f0000-0000-7000-8000-0000000000d4"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", org)
	exec(`INSERT INTO devices (device_id, organization_id, public_key, name, host_os, arch, agent_version, state, create_time)
		VALUES ($1, $2, '\x00', 'host', 2, 2, '1.0.0', 1, now())`, device, org)
	exec(`INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
		guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, idle_deadline, max_deadline, created_by_kind, created_by_id, create_time, create_time_ns_remainder)
		VALUES ($1, $2, $3, 1, 1, 512, 1, 2, 2, 2, 1, 90000, 3600000, now(), now(), 1, 'alice', now(), 321)`, bound, org, device)
	exec(`INSERT INTO sandbox_create_keys (organization_id, idempotency_key, request_sha256, sandbox_id, expire_time)
		VALUES ($1, '018f0000-0000-7000-8000-0000000000f1', '\x00', $2, now()), ($1, '018f0000-0000-7000-8000-0000000000f2', '\x00', $3, now())`, org, bound, orphan)
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]int16{"018f0000-0000-7000-8000-0000000000f1": 321, "018f0000-0000-7000-8000-0000000000f2": 0} {
		var got int16
		if err := d.Pool.QueryRow(ctx, "SELECT expire_time_ns_remainder FROM sandbox_create_keys WHERE idempotency_key = $1", key).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("expire_time_ns_remainder of %s = %d, want %d", key, got, want)
		}
	}
}

// TestSandboxCreateKeyLegacyWriterGuard checks migration 0027. It repairs a
// key that a release from before migration 0025 wrote after that migration
// ran, and it keeps the expiry remainder of the key equal to the creation
// remainder of its bound sandbox for the inserts and the replacing upserts
// of that release, which do not name the column. The writes of the current
// release and a key without a sandbox row keep their values. The API lookup
// and the janitor compare the pair, so both judge the key at the exact instant.
func TestSandboxCreateKeyLegacyWriterGuard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 26))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	const (
		org      = "018f0000-0000-7000-8000-000000000011"
		device   = "018f0000-0000-7000-8000-0000000000b2"
		sbxA     = "018f0000-0000-7000-8000-0000000000d1" // creation remainder 321
		sbxB     = "018f0000-0000-7000-8000-0000000000d2" // creation remainder 0
		sbxC     = "018f0000-0000-7000-8000-0000000000d3" // creation remainder 654
		orphan   = "018f0000-0000-7000-8000-0000000000d4" // no sandbox row
		staleKey = "018f0000-0000-7000-8000-0000000000f1"
		goodKey  = "018f0000-0000-7000-8000-0000000000f2"
		orphKey  = "018f0000-0000-7000-8000-0000000000f3"
		newKeyA  = "018f0000-0000-7000-8000-0000000000f4"
		newKeyB  = "018f0000-0000-7000-8000-0000000000f5"
		newKeyO  = "018f0000-0000-7000-8000-0000000000f6"
		curKey   = "018f0000-0000-7000-8000-0000000000f7"
		probeKey = "018f0000-0000-7000-8000-0000000000f8"
	)
	base := time.Now().UTC().Truncate(time.Microsecond)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	remainder := func(key string) int16 {
		t.Helper()
		var got int16
		if err := d.Pool.QueryRow(ctx, "SELECT expire_time_ns_remainder FROM sandbox_create_keys WHERE idempotency_key = $1", key).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	check := func(what, key string, want int16) {
		t.Helper()
		if got := remainder(key); got != want {
			t.Errorf("%s: expire_time_ns_remainder of key %s = %d, want %d", what, key[len(key)-2:], got, want)
		}
	}
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', $2)", org, base)
	exec(`INSERT INTO devices (device_id, organization_id, public_key, name, host_os, arch, agent_version, state, create_time)
		VALUES ($1, $2, '\x00', 'host', 2, 2, '1.0.0', 1, $3)`, device, org, base)
	for id, rem := range map[string]int16{sbxA: 321, sbxB: 0, sbxC: 654} {
		exec(`INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
			guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, idle_deadline, max_deadline, created_by_kind, created_by_id, create_time, create_time_ns_remainder)
			VALUES ($1, $2, $3, 1, 1, 512, 1, 2, 2, 2, 1, 90000, 3600000, $4, $4, 1, 'alice', $4, $5)`, id, org, device, base, rem)
	}
	// State after migration 0025: a legacy insert stored the default 0 for a
	// sandbox with remainder 321, another key is correct, and an orphan keeps
	// its value.
	insertKey := `INSERT INTO sandbox_create_keys (organization_id, idempotency_key, request_sha256, sandbox_id, expire_time, expire_time_ns_remainder)
		VALUES ($1, $2, '\x00', $3, $4, $5)`
	exec(insertKey, org, staleKey, sbxA, base, 0)
	exec(insertKey, org, goodKey, sbxC, base, 654)
	exec(insertKey, org, orphKey, orphan, base, 7)

	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	check("repair of a stale bound key", staleKey, 321)
	check("repair keeps a correct key", goodKey, 654)
	check("repair keeps a key without a sandbox row", orphKey, 7)

	// The previous release writes the key without the column.
	legacyInsert := `INSERT INTO sandbox_create_keys (organization_id, idempotency_key, request_sha256, sandbox_id, expire_time)
		VALUES ($1, $2, '\x00', $3, $4)`
	legacyReplace := legacyInsert + ` ON CONFLICT (organization_id, idempotency_key) DO UPDATE
		SET request_sha256 = EXCLUDED.request_sha256, sandbox_id = EXCLUDED.sandbox_id, expire_time = EXCLUDED.expire_time`
	exec(legacyInsert, org, newKeyA, sbxA, base)
	check("legacy insert for a sandbox with remainder 321", newKeyA, 321)
	exec(legacyInsert, org, newKeyB, sbxB, base)
	check("legacy insert for a sandbox with remainder 0", newKeyB, 0)
	exec(legacyInsert, org, newKeyO, orphan, base)
	check("legacy insert for a missing sandbox keeps the default", newKeyO, 0)
	// Rebinding to a sandbox with remainder 0 resets a stored nonzero value.
	exec(legacyReplace, org, newKeyA, sbxB, base.Add(time.Second))
	check("legacy replace to a sandbox with remainder 0", newKeyA, 0)
	exec(legacyReplace, org, newKeyA, sbxC, base.Add(2*time.Second))
	check("legacy replace to a sandbox with remainder 654", newKeyA, 654)
	exec(legacyReplace, org, newKeyA, orphan, base.Add(3*time.Second))
	check("legacy replace to a missing sandbox keeps the stored value", newKeyA, 654)

	// The current release names the column and keeps its value, also when the
	// stored value differs from the supplied one.
	currentInsert := `INSERT INTO sandbox_create_keys (organization_id, idempotency_key, request_sha256, sandbox_id, expire_time, expire_time_ns_remainder)
		VALUES ($1, $2, '\x00', $3, $4, $5)`
	exec(currentInsert, org, curKey, sbxA, base, 321)
	check("current insert", curKey, 321)
	exec(currentInsert+` ON CONFLICT (organization_id, idempotency_key) DO UPDATE
		SET request_sha256 = EXCLUDED.request_sha256, sandbox_id = EXCLUDED.sandbox_id, expire_time = EXCLUDED.expire_time,
			expire_time_ns_remainder = EXCLUDED.expire_time_ns_remainder`, org, curKey, sbxB, base.Add(time.Second), 0)
	check("current replace to a sandbox with remainder 0", curKey, 0)
	// An update that does not rebind the key leaves the remainder alone.
	exec("UPDATE sandbox_create_keys SET request_sha256 = '\\x01' WHERE idempotency_key = $1", staleKey)
	check("update of another column", staleKey, 321)

	// Both the janitor and the lookup compare the pair, so a key that a legacy
	// write bound to a sandbox with remainder 321 expires exactly at
	// expire_time + 321 ns.
	exec(legacyInsert, org, probeKey, sbxA, base)
	expiry := base.Add(321 * time.Nanosecond)
	keyExists := func() bool {
		t.Helper()
		var exists bool
		if err := d.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM sandbox_create_keys WHERE idempotency_key = $1)", probeKey).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}
	for _, tc := range []struct {
		now  time.Time
		want bool
	}{
		{expiry.Add(-time.Nanosecond), true},
		{expiry, false},
	} {
		var live bool
		cutoff, cutoffRemainder := db.SplitTimestamp(tc.now)
		if err := d.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sandbox_create_keys
			WHERE idempotency_key = $1 AND (expire_time, expire_time_ns_remainder) > ($2, $3))`, probeKey, cutoff, cutoffRemainder).Scan(&live); err != nil {
			t.Fatal(err)
		}
		if live != tc.want {
			t.Errorf("lookup finds the key at %v = %t, want %t", tc.now, live, tc.want)
		}
	}
	janitor.RunOnce(ctx, d, testenv.Discard(), expiry.Add(-time.Nanosecond), nil)
	if got := keyExists(); !got {
		t.Error("janitor deleted the key 1 ns before its expiry")
	}
	janitor.RunOnce(ctx, d, testenv.Discard(), expiry, nil)
	if got := keyExists(); got {
		t.Error("janitor kept the key at its expiry")
	}
}
