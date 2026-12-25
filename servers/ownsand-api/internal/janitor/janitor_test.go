// SPDX-License-Identifier: FSL-1.1-ALv2

package janitor_test

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/dbtesturl"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/janitor"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// zoneURL sets the session time zone of a test database URL. It appends the
// parameter to the raw string, because net/url rejects the escaped Unix-socket
// authority that the fixture keeps for pgx, and it preserves every other
// setting such as the child database and pool options. pgx lets the last
// duplicate parameter win, so the zone also overrides one that the fixture
// URL already carries.
func zoneURL(rawURL, zone string) string {
	return dbtesturl.AppendParams(rawURL, "timezone="+zone)
}

// openInZone opens a fresh test database whose sessions use the given time
// zone.
func openInZone(t *testing.T, zone string) *db.DB {
	t.Helper()
	d, err := db.Open(t.Context(), zoneURL(dbtest.NewURL(t), zone))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	var sessionZone string
	if err := d.Pool.QueryRow(t.Context(), "SHOW TimeZone").Scan(&sessionZone); err != nil {
		t.Fatal(err)
	}
	if sessionZone != zone {
		t.Fatalf("session time zone = %q, want %q", sessionZone, zone)
	}
	return d
}

// TestZoneURLKeepsPgxSettings checks the helper without a database for a TCP
// URL and for an escaped Unix-socket URL.
func TestZoneURLKeepsPgxSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		admin string
		host  string
	}{
		{"tcp", "postgres://user:pw@127.0.0.1:5432/postgres?pool_max_conns=3&timezone=Asia/Tokyo", "127.0.0.1"},
		{"unix socket", "postgres://user:pw@%2Ftmp%2Fpgsock/postgres?pool_max_conns=3&timezone=Asia/Tokyo", "/tmp/pgsock"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			child, err := dbtesturl.Child(tc.admin, "ownsand_test_child")
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := pgxpool.ParseConfig(zoneURL(child, "America/New_York"))
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.ConnConfig.RuntimeParams["timezone"]; got != "America/New_York" {
				t.Errorf("timezone = %q, want America/New_York", got)
			}
			if cfg.ConnConfig.Database != "ownsand_test_child" {
				t.Errorf("database = %q, want ownsand_test_child", cfg.ConnConfig.Database)
			}
			if cfg.MaxConns != 3 {
				t.Errorf("pool_max_conns = %d, want 3", cfg.MaxConns)
			}
			if cfg.ConnConfig.Host != tc.host {
				t.Errorf("host = %q, want %q", cfg.ConnConfig.Host, tc.host)
			}
		})
	}
}

func TestRetentionJobs(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO consumed_nonces VALUES ('\\x01', $1), ('\\x02', $2)", now.Add(-time.Second), now.Add(time.Minute))
	exec(`INSERT INTO audit_events (audit_event_id, organization_id, action, actor_kind, actor_id, target_kind, target_id, request_id, create_time) VALUES
		('01900000-0000-7000-8000-000000000001', '01900000-0000-7000-8000-000000000000', 1, 1, 'a', 1, 'x', 'r', $1),
		('01900000-0000-7000-8000-000000000002', '01900000-0000-7000-8000-000000000000', 1, 1, 'a', 1, 'x', 'r', $2)`,
		now.Add(-91*24*time.Hour), now.Add(-89*24*time.Hour))
	exec(`INSERT INTO devices (device_id, organization_id, public_key, name, host_os, arch, agent_version, state, create_time, tombstone_expire_time) VALUES
		('01900000-0000-7000-8000-000000000003', '01900000-0000-7000-8000-000000000000', '\x00', 'h', 1, 1, '1', 3, $1, $1),
		('01900000-0000-7000-8000-000000000004', '01900000-0000-7000-8000-000000000000', '\x00', 'h', 1, 1, '1', 3, $1, $2)`,
		now.Add(-time.Hour), now.Add(time.Hour))
	// Reported outbox rows go 35 days after the report; unreported rows of
	// any age stay.
	exec(`INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time, report_time) VALUES
		('01900000-0000-7000-8000-000000000000', 1, $1, 1, 1, $1, $1, $1),
		('01900000-0000-7000-8000-000000000000', 2, $1, 1, 1, $1, $1, $2),
		('01900000-0000-7000-8000-000000000000', 3, $1, 1, 1, $1, $1, NULL)`,
		now.Add(-36*24*time.Hour), now.Add(-34*24*time.Hour))
	exec("INSERT INTO usage_storage_samples VALUES ($1, $1), ($2, $2)", now.Add(-25*time.Hour), now.Add(-23*time.Hour))
	// A flush receipt goes after billing.FlushReceiptRetention.
	exec("INSERT INTO usage_flush_receipts VALUES ('01900000-0000-7000-8000-0000000000a1', $1), ('01900000-0000-7000-8000-0000000000a2', $2)",
		now.Add(-billing.FlushReceiptRetention-time.Hour), now.Add(-billing.FlushReceiptRetention+time.Hour))
	janitor.RunOnce(ctx, d, testenv.Discard(), now, nil)
	count := func(sql string) int {
		var n int
		if err := d.Pool.QueryRow(ctx, sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// Counts alone cannot tell which row survived, so each job also checks
	// that the expired row is gone and its fresh counterpart is present.
	exists := func(sql string, args ...any) bool {
		t.Helper()
		var ok bool
		if err := d.Pool.QueryRow(ctx, "SELECT EXISTS ("+sql+")", args...).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if n := count("SELECT count(*) FROM consumed_nonces"); n != 1 {
		t.Fatalf("nonces = %d", n)
	}
	if exists("SELECT 1 FROM consumed_nonces WHERE nonce_sha256 = '\\x01'") {
		t.Fatal("expired nonce \\x01 survived")
	}
	if !exists("SELECT 1 FROM consumed_nonces WHERE nonce_sha256 = '\\x02'") {
		t.Fatal("fresh nonce \\x02 was deleted")
	}
	if n := count("SELECT count(*) FROM audit_events"); n != 1 {
		t.Fatalf("audit events = %d", n)
	}
	if exists("SELECT 1 FROM audit_events WHERE audit_event_id = '01900000-0000-7000-8000-000000000001'") {
		t.Fatal("expired audit event ...0001 survived")
	}
	if !exists("SELECT 1 FROM audit_events WHERE audit_event_id = '01900000-0000-7000-8000-000000000002'") {
		t.Fatal("fresh audit event ...0002 was deleted")
	}
	if n := count("SELECT count(*) FROM devices"); n != 1 {
		t.Fatalf("tombstones = %d", n)
	}
	if exists("SELECT 1 FROM devices WHERE device_id = '01900000-0000-7000-8000-000000000003'") {
		t.Fatal("expired device tombstone ...0003 survived")
	}
	if !exists("SELECT 1 FROM devices WHERE device_id = '01900000-0000-7000-8000-000000000004'") {
		t.Fatal("fresh device tombstone ...0004 was deleted")
	}
	if n := count("SELECT count(*) FROM usage_outbox WHERE meter IN (2, 3)"); n != 2 || count("SELECT count(*) FROM usage_outbox") != 2 {
		t.Fatalf("usage outbox = %d", n)
	}
	if n := count("SELECT count(*) FROM usage_flush_receipts"); n != 1 || !exists("SELECT 1 FROM usage_flush_receipts WHERE batch_id = '01900000-0000-7000-8000-0000000000a2'") {
		t.Fatalf("flush receipts = %d, want only the one inside the retention", n)
	}
	if n := count("SELECT count(*) FROM usage_storage_samples"); n != 1 {
		t.Fatalf("storage samples = %d", n)
	}
	if exists("SELECT 1 FROM usage_storage_samples WHERE window_start = $1", now.Add(-25*time.Hour)) {
		t.Fatal("expired storage sample (now-25h) survived")
	}
	if !exists("SELECT 1 FROM usage_storage_samples WHERE window_start = $1", now.Add(-23*time.Hour)) {
		t.Fatal("fresh storage sample (now-23h) was deleted")
	}
}

func TestFlushReceiptRetentionUsesElapsedHours(t *testing.T) {
	t.Parallel()
	// Noon in New York on the day after the spring DST transition.
	now := time.Date(2026, time.March, 9, 16, 0, 0, 0, time.UTC)
	for _, zone := range []string{"America/New_York", "UTC"} {
		t.Run(zone, func(t *testing.T) {
			ctx := t.Context()
			d := openInZone(t, zone)

			receipts := []struct {
				id   string
				age  time.Duration
				keep bool
			}{
				{"01900000-0000-7000-8000-0000000000a1", 167*time.Hour + 30*time.Minute, true},
				{"01900000-0000-7000-8000-0000000000a2", 168 * time.Hour, true},
				{"01900000-0000-7000-8000-0000000000a3", 168*time.Hour + 30*time.Minute, false},
			}
			for _, receipt := range receipts {
				if _, err := d.Pool.Exec(ctx, "INSERT INTO usage_flush_receipts (batch_id, create_time) VALUES ($1, $2)", receipt.id, now.Add(-receipt.age)); err != nil {
					t.Fatal(err)
				}
			}

			janitor.RunOnce(ctx, d, testenv.Discard(), now, nil)

			for _, receipt := range receipts {
				var exists bool
				if err := d.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM usage_flush_receipts WHERE batch_id = $1)", receipt.id).Scan(&exists); err != nil {
					t.Fatal(err)
				}
				if exists != receipt.keep {
					t.Errorf("receipt aged %s exists = %t, want %t", receipt.age, exists, receipt.keep)
				}
			}
		})
	}
}

// dstTransitions are the 2026 America/New_York transitions. Each run time is
// 12 hours after the transition, so a calendar interval that reaches back over
// the transition in a New York session would shift the cutoff by one hour.
var dstTransitions = []struct {
	name string
	now  time.Time
}{
	{"spring forward", time.Date(2026, time.March, 8, 7, 0, 0, 0, time.UTC).Add(12 * time.Hour)},
	{"fall back", time.Date(2026, time.November, 1, 6, 0, 0, 0, time.UTC).Add(12 * time.Hour)},
}

// cutoffOffsets place a row 30 minutes before, exactly at and 30 minutes
// after a retention cutoff. Only the first is older than the retention.
var cutoffOffsets = []struct {
	name   string
	offset time.Duration
	keep   bool
}{
	{"before", -30 * time.Minute, false},
	{"at", 0, true},
	{"after", 30 * time.Minute, true},
}

// TestRetentionCutoffsUseElapsedDurations checks that the audit event (90
// days), ended sandbox (30 days), reported outbox (35 days) and storage sample
// (1 day) cutoffs are elapsed durations in a UTC and a DST session, with rows
// on either side of each cutoff around both New York transitions.
func TestRetentionCutoffsUseElapsedDurations(t *testing.T) {
	t.Parallel()
	const org = "01900000-0000-7000-8000-000000000000"
	const device = "01900000-0000-7000-8000-0000000000d2"
	for _, zone := range []string{"America/New_York", "UTC"} {
		for _, transition := range dstTransitions {
			t.Run(zone+"/"+transition.name, func(t *testing.T) {
				t.Parallel()
				d := openInZone(t, zone)
				ctx := t.Context()
				now := transition.now
				exec := func(sql string, args ...any) {
					t.Helper()
					if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
						t.Fatal(err)
					}
				}
				exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', $2)", org, now)
				exec(`INSERT INTO devices (device_id, organization_id, public_key, name, host_os, arch, agent_version, state, create_time)
					VALUES ($1, $2, '\x00', 'host', 2, 2, '1.0.0', 1, $3)`, device, org, now)

				// want maps a table to the row keys that must survive.
				want := map[string][]string{}
				audit := func(i int) string { return fmt.Sprintf("01900000-0000-7000-8000-%012x", 0xa00+i) }
				sandbox := func(i int) string { return fmt.Sprintf("01900000-0000-7000-8000-%012x", 0xb00+i) }
				for i, c := range cutoffOffsets {
					at := now.Add(-90 * 24 * time.Hour).Add(c.offset)
					exec(`INSERT INTO audit_events (audit_event_id, organization_id, action, actor_kind, actor_id, target_kind, target_id, request_id, create_time)
						VALUES ($1, $2, 1, 1, 'a', 1, 'x', 'r', $3)`, audit(i), org, at)
					if c.keep {
						want["audit_events"] = append(want["audit_events"], audit(i))
					}

					at = now.Add(-35 * 24 * time.Hour).Add(c.offset)
					exec(`INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time, report_time)
						VALUES ($1, 1, $2, 1, 1, $2, $2, $2)`, org, at.Add(-time.Duration(i+1)*time.Hour))
					// Reported rows are keyed by window start; move report_time to the cutoff offset.
					exec("UPDATE usage_outbox SET report_time = $2 WHERE window_start = $1", at.Add(-time.Duration(i+1)*time.Hour), at)
					if c.keep {
						want["usage_outbox"] = append(want["usage_outbox"], at.Add(-time.Duration(i+1)*time.Hour).UTC().Format(time.RFC3339))
					}

					at = now.Add(-24 * time.Hour).Add(c.offset)
					exec("INSERT INTO usage_storage_samples VALUES ($1, $1)", at)
					if c.keep {
						want["usage_storage_samples"] = append(want["usage_storage_samples"], at.UTC().Format(time.RFC3339))
					}

					at = now.Add(-30 * 24 * time.Hour).Add(c.offset)
					exec(`INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
						guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, max_deadline, created_by_kind, created_by_id, create_time, end_time)
						VALUES ($1, $2, $3, 5, 1, 512, 1, 2, 2, 2, 1, 90000, 3600000, $4, 1, 'alice', $4, $4)`, sandbox(i), org, device, at)
					if c.keep {
						want["sandboxes"] = append(want["sandboxes"], sandbox(i))
					}
				}
				// Rows that stay at any age: an unreported outbox row and a
				// sandbox that still reserves its machine lineage.
				ancient := now.Add(-400 * 24 * time.Hour)
				exec(`INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time, report_time)
					VALUES ($1, 2, $2, 1, 1, $2, $2, NULL)`, org, ancient)
				want["usage_outbox"] = append(want["usage_outbox"], ancient.UTC().Format(time.RFC3339))
				reserved := sandbox(9)
				exec(`INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
					guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, max_deadline, machine_lineage, created_by_kind, created_by_id, create_time, end_time)
					VALUES ($1, $2, $3, 5, 1, 512, 1, 2, 2, 2, 1, 90000, 3600000, $4, $1, 1, 'alice', $5, $5)`,
					reserved, org, device, now.Add(time.Hour), ancient)
				want["sandboxes"] = append(want["sandboxes"], reserved)

				janitor.RunOnce(ctx, d, testenv.Discard(), now, nil)

				for table, key := range map[string]string{
					"audit_events":          "audit_event_id::text",
					"usage_outbox":          "to_char(window_start AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS\"Z\"')",
					"usage_storage_samples": "to_char(window_start AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS\"Z\"')",
					"sandboxes":             "sandbox_id::text",
				} {
					rows, err := d.Pool.Query(ctx, "SELECT "+key+" FROM "+table+" ORDER BY 1")
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					for rows.Next() {
						var k string
						if err := rows.Scan(&k); err != nil {
							t.Fatal(err)
						}
						got = append(got, k)
					}
					rows.Close()
					if err := rows.Err(); err != nil {
						t.Fatal(err)
					}
					wantKeys := append([]string(nil), want[table]...)
					sort.Strings(wantKeys)
					if !slices.Equal(got, wantKeys) {
						t.Errorf("%s survivors = %v, want %v", table, got, wantKeys)
					}
				}
			})
		}
	}
}

// TestControlEventsBoundByProcessedCursor checks that the janitor deletes a
// control event only when it is older than the retention of 1 hour and the
// lease holder has processed it (delivery ID up to its cursor).
func TestControlEventsBoundByProcessedCursor(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	now := time.Now().UTC()
	// Six events in delivery order; the age is set after the insert because
	// the column defaults to the insert time.
	ages := []time.Duration{3 * time.Hour, 2 * time.Hour, 90 * time.Minute, 2 * time.Hour, 30 * time.Minute, 10 * time.Minute}
	for range ages {
		if err := events.Write(ctx, d.Pool, events.Event{Kind: events.KindDeviceConfigChanged}); err != nil {
			t.Fatal(err)
		}
	}
	all, err := events.After(ctx, d.Pool, 0, 100)
	if err != nil || len(all) != len(ages) {
		t.Fatalf("events = %d, %v", len(all), err)
	}
	for i, e := range all {
		if _, err := d.Pool.Exec(ctx, "UPDATE control_events SET create_time = $2 WHERE delivery_id = $1", e.ID, now.Add(-ages[i])); err != nil {
			t.Fatal(err)
		}
	}
	remaining := func() []int64 {
		t.Helper()
		got, err := events.After(ctx, d.Pool, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for _, e := range got {
			ids = append(ids, e.ID)
		}
		return ids
	}
	ids := func(from, to int) []int64 {
		var out []int64
		for _, e := range all[from:to] {
			out = append(out, e.ID)
		}
		return out
	}
	equal := func(a, b []int64) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}

	// Without a cursor (a nil cursor, no lease or an unset cursor) the job
	// does not run, however old the events are.
	janitor.RunOnce(ctx, d, testenv.Discard(), now, nil)
	janitor.RunOnce(ctx, d, testenv.Discard(), now, func() (int64, bool) { return 0, false })
	if got := remaining(); !equal(got, ids(0, 6)) {
		t.Fatalf("events without a cursor = %v, want all of %v", got, ids(0, 6))
	}

	// The holder processed the first three events, all older than the
	// retention: they go. The fourth is older than the retention too, but
	// the holder has not processed it, so it stays.
	janitor.RunOnce(ctx, d, testenv.Discard(), now, func() (int64, bool) { return all[2].ID, true })
	if got := remaining(); !equal(got, ids(3, 6)) {
		t.Fatalf("events after the cursor at the third event = %v, want %v", got, ids(3, 6))
	}

	// With the cursor at the newest event, the fourth event goes, and the
	// processed events that are younger than the retention stay.
	janitor.RunOnce(ctx, d, testenv.Discard(), now, func() (int64, bool) { return all[5].ID, true })
	if got := remaining(); !equal(got, ids(4, 6)) {
		t.Fatalf("events with the cursor at the newest event = %v, want %v", got, ids(4, 6))
	}
	// Processed events still expire after the retention.
	janitor.RunOnce(ctx, d, testenv.Discard(), now.Add(2*time.Hour), func() (int64, bool) { return all[5].ID, true })
	if got := remaining(); len(got) != 0 {
		t.Fatalf("events after the retention = %v, want none", got)
	}
}

// TestControlEventsWiredToLeaseHolderCursor runs the janitor with the cursor
// accessor of a running control plane: once the lease holder processed an
// event and the retention passed, the event goes.
//
// The test proves dispatch, not only the cursor value. The lease holder
// starts its cursor at the newest event when it acquires the lease, so an
// event that is committed before that point satisfies a cursor check without
// the event processor ever delivering it. The test waits for the cursor to
// exist first, then commits an event with an observable handler effect (a
// connected agent receives a new configuration) and requires that effect.
func TestControlEventsWiredToLeaseHolderCursor(t *testing.T) {
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	agent := env.NewFakeAgent(dev)
	agent.Connect()
	agent.WaitFor("initial configuration", func(e *ownsandv1.AgentEnvelope) bool { return e.GetConfiguration() != nil })

	// The lease holder initialized its cursor: from here on only the event
	// processor can move the cursor over a newer event.
	cursor := env.App.Control.ProcessedCursor
	testenv.Eventually(t, "the lease holder cursor", func() bool { _, ok := cursor(); return ok })
	initial, _ := cursor()
	configurations := func() int {
		n := 0
		for _, e := range agent.Received() {
			if e.GetConfiguration() != nil {
				n++
			}
		}
		return n
	}
	before := configurations()

	if err := events.Write(ctx, env.DB.Pool, events.Event{Kind: events.KindDeviceConfigChanged, OrganizationID: org.ID, DeviceID: dev.ID}); err != nil {
		t.Fatal(err)
	}
	newest, err := events.LatestID(ctx, env.DB.Pool)
	if err != nil || newest <= initial {
		t.Fatalf("newest event = %d (cursor at start %d), %v", newest, initial, err)
	}
	// The handler sends the configuration to the device channel, and the
	// cursor moves over the event.
	testenv.Eventually(t, "the handler to send the configuration of the new event", func() bool { return configurations() > before })
	testenv.Eventually(t, "the cursor to reach the new event", func() bool { id, ok := cursor(); return ok && id >= newest })

	// The event is processed but younger than the retention.
	janitor.RunOnce(ctx, env.DB, testenv.Discard(), env.Clock.Now(), cursor)
	if got, _ := events.LatestID(ctx, env.DB.Pool); got != newest {
		t.Fatalf("a processed event younger than the retention was deleted (newest %d)", got)
	}
	janitor.RunOnce(ctx, env.DB, testenv.Discard(), env.Clock.Now().Add(2*time.Hour), cursor)
	var n int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM control_events WHERE delivery_id = $1", newest).Scan(&n); err != nil || n != 0 {
		t.Fatalf("processed event after the retention: count %d, %v", n, err)
	}
}

func TestSandboxTTLRetentionUsesExactLineageCutoff(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx := t.Context()
	const org = "018f0000-0000-7000-8000-0000000000d1"
	const device = "018f0000-0000-7000-8000-0000000000d2"
	const id = "018f0000-0000-7000-8000-0000000000d3"
	cutoff := time.Now().UTC().Truncate(time.Microsecond)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', $2)", org, cutoff)
	exec(`INSERT INTO devices (device_id, organization_id, public_key, name, host_os, arch, agent_version, state, create_time)
		VALUES ($1, $2, '\x00', 'host', 2, 2, '1.0.0', 1, $3)`, device, org, cutoff)
	exec(`INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
		guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, max_deadline, max_deadline_ns_remainder,
		machine_lineage, created_by_kind, created_by_id, create_time, end_time)
		VALUES ($1, $2, $3, 5, 1, 512, 1, 2, 2, 2, 1, 90000, 3600000, $4, 1, $1, 1, 'alice', $5, $5)`,
		id, org, device, cutoff, cutoff.AddDate(0, 0, -31))

	for _, tc := range []struct {
		now  time.Time
		want bool
	}{
		{cutoff, true},
		{cutoff.Add(time.Nanosecond), false},
	} {
		janitor.RunOnce(ctx, d, testenv.Discard(), tc.now, nil)
		var exists bool
		if err := d.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM sandboxes WHERE sandbox_id = $1)", id).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists != tc.want {
			t.Fatalf("record exists at %v = %t, want %t", tc.now, exists, tc.want)
		}
	}
}

// TestSandboxWithoutMaxTTLRetention checks that an ended sandbox without a
// maximum lifetime keeps its record past the retention only while the removal
// of its device is unconfirmed, because its maximum deadline column holds a
// placeholder that never passes.
func TestSandboxWithoutMaxTTLRetention(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx := t.Context()
	const org = "018f0000-0000-7000-8000-0000000000d1"
	const removed = "018f0000-0000-7000-8000-0000000000d2"
	const live = "018f0000-0000-7000-8000-0000000000d3"
	now := time.Now().UTC().Truncate(time.Microsecond)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', $2)", org, now)
	exec(`INSERT INTO devices (device_id, organization_id, public_key, name, host_os, arch, agent_version, state, create_time, remove_time, tombstone_expire_time)
		VALUES ($1, $2, '\x00', '', 0, 0, '', 3, $3, $3, $4), ($5, $2, '\x00', 'host', 2, 2, '1.0.0', 1, $3, NULL, NULL)`,
		removed, org, now, now.Add(24*time.Hour), live)
	insert := func(id, device string, reason ownsandv1.SandboxEndReason, macOS bool) {
		t.Helper()
		var lineage *string
		if macOS {
			lineage = &id
		}
		exec(`INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, end_reason, vcpu_count, memory_mib, disk_gib,
			guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, no_max_ttl, max_deadline,
			machine_lineage, created_by_kind, created_by_id, create_time, end_time)
			VALUES ($1, $2, $3, 5, $4, 1, 512, 1, 2, 2, 2, 1, 90000, 3153600000000, true, $5, $6, 1, 'alice', $7, $7)`,
			id, org, device, int16(reason), now.AddDate(100, 0, 0), lineage, now.AddDate(0, 0, -31))
	}
	const (
		reserved = "018f0000-0000-7000-8000-0000000000e1"
		deleted  = "018f0000-0000-7000-8000-0000000000e2"
		linux    = "018f0000-0000-7000-8000-0000000000e3"
	)
	insert(reserved, removed, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DEVICE_REMOVED, true)
	insert(deleted, live, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER, true)
	insert(linux, removed, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DEVICE_REMOVED, false)

	for _, tc := range []struct {
		name string
		now  time.Time
		want []string
	}{
		{"unconfirmed removal", now, []string{reserved}},
		{"expired tombstone", now.Add(24 * time.Hour), nil},
	} {
		janitor.RunOnce(ctx, d, testenv.Discard(), tc.now, nil)
		rows, err := d.Pool.Query(ctx, "SELECT sandbox_id::text FROM sandboxes ORDER BY 1")
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("%s: records = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestSandboxCreateKeyRetentionUsesExactCutoff checks that the janitor deletes
// a create key at its exact expiry, including the nanosecond remainder.
func TestSandboxCreateKeyRetentionUsesExactCutoff(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx := t.Context()
	const org = "018f0000-0000-7000-8000-0000000000e1"
	const device = "018f0000-0000-7000-8000-0000000000e2"
	const id = "018f0000-0000-7000-8000-0000000000e3"
	base := time.Now().UTC().Truncate(time.Microsecond)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', $2)", org, base)
	exec(`INSERT INTO devices (device_id, organization_id, public_key, name, host_os, arch, agent_version, state, create_time)
		VALUES ($1, $2, '\x00', 'host', 2, 2, '1.0.0', 1, $3)`, device, org, base)
	exec(`INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
		guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, idle_deadline, max_deadline, created_by_kind, created_by_id, create_time)
		VALUES ($1, $2, $3, 1, 1, 512, 1, 2, 2, 2, 1, 90000, 3600000, $4, $4, 1, 'alice', $4)`, id, org, device, base)
	exec(`INSERT INTO sandbox_create_keys (organization_id, idempotency_key, request_sha256, sandbox_id, expire_time, expire_time_ns_remainder)
		VALUES ($1, '018f0000-0000-7000-8000-0000000000f1', '\x00', $2, $3, 500)`, org, id, base)

	expiry := base.Add(500 * time.Nanosecond)
	for _, tc := range []struct {
		now  time.Time
		want bool
	}{
		{expiry.Add(-time.Nanosecond), true},
		{expiry, false},
	} {
		janitor.RunOnce(ctx, d, testenv.Discard(), tc.now, nil)
		var exists bool
		if err := d.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM sandbox_create_keys WHERE idempotency_key = '018f0000-0000-7000-8000-0000000000f1')").Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists != tc.want {
			t.Fatalf("key exists at %v = %t, want %t", tc.now, exists, tc.want)
		}
	}
}
