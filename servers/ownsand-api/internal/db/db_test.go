// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/internal/dbtesturl"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestOpenRejectsMalformedDatabaseURL(t *testing.T) {
	t.Parallel()
	database, err := db.Open(t.Context(), "postgres://test:synthetic-password@127.0.0.1:badport/test")
	if database != nil {
		database.Close()
		t.Fatal("Open returned a pool for a malformed database URL")
	}
	const want = "parse database url: invalid connection string"
	if err == nil || err.Error() != want {
		t.Errorf("Open did not return %q", want)
	}
	if errors.Unwrap(err) != nil {
		t.Error("Open wrapped the parser error")
	}
}

func TestOpenRejectsSingleConnectionPool(t *testing.T) {
	// Skip service lookup so parsing reaches the pool-size check.
	t.Setenv("PGSERVICE", "")

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	databaseURL := "postgres://test:dummy-password@" + address + "/test?sslmode=disable&pool_max_conns=1"
	database, err := db.Open(ctx, databaseURL)
	if database != nil {
		database.Close()
		t.Fatal("Open returned a single-connection pool")
	}
	const want = "DATABASE_URL pool_max_conns must be at least 2"
	if err == nil || err.Error() != want {
		t.Fatalf("Open error = %v, want %q", err, want)
	}
}

// unusedLoopbackAddress returns a loopback address that refuses connections.
func unusedLoopbackAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

func TestOpenWithDirectRejectsNonPositiveHealthCheckPeriod(t *testing.T) {
	// Skip service lookup so parsing reaches the health check period check.
	t.Setenv("PGSERVICE", "")

	address := unusedLoopbackAddress(t)
	good := "postgres://test:synthetic-password@" + address + "/test?sslmode=disable&connect_timeout=1"
	for _, tc := range []struct {
		name   string
		url    string
		direct string
		want   string
	}{
		{"pool zero", good + "&pool_health_check_period=0s", "", "DATABASE_URL pool_health_check_period must be greater than zero"},
		{"pool bare zero", good + "&pool_health_check_period=0", "", "DATABASE_URL pool_health_check_period must be greater than zero"},
		{"pool negative", good + "&pool_health_check_period=-1s", "", "DATABASE_URL pool_health_check_period must be greater than zero"},
		{"direct zero", good, good + "&pool_health_check_period=0s", "DIRECT_DATABASE_URL pool_health_check_period must be greater than zero"},
		{"direct negative", good, good + "&pool_health_check_period=-1m", "DIRECT_DATABASE_URL pool_health_check_period must be greater than zero"},
		{"both", good + "&pool_health_check_period=0s", good + "&pool_health_check_period=0s", "DATABASE_URL pool_health_check_period must be greater than zero"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// pgxpool panics in a background goroutine when it starts the health
			// check with such a period, so a regression crashes the test binary.
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			database, err := db.OpenWithDirect(ctx, tc.url, tc.direct)
			if database != nil {
				database.Close()
				t.Fatal("OpenWithDirect returned a pool for a non-positive health check period")
			}
			if err == nil || err.Error() != tc.want {
				t.Fatalf("OpenWithDirect error = %v, want %q", err, tc.want)
			}
			if errors.Unwrap(err) != nil {
				t.Error("OpenWithDirect error wraps the parser error")
			}
			if strings.Contains(err.Error(), "synthetic-password") || strings.Contains(err.Error(), address) {
				t.Errorf("error %q contains the URL", err)
			}
		})
	}
}

func TestOpenWithDirectKeepsPositiveAndDefaultHealthCheckPeriod(t *testing.T) {
	t.Setenv("PGSERVICE", "")

	address := unusedLoopbackAddress(t)
	good := "postgres://test:synthetic-password@" + address + "/test?sslmode=disable&connect_timeout=1"
	for _, tc := range []struct {
		name   string
		url    string
		direct string
		want   string
	}{
		{"default", good, "", "ping database"},
		{"positive", good + "&pool_health_check_period=30s", "", "ping database"},
		{"positive direct", good, good + "&pool_health_check_period=30s", "ping database"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			// No database listens, so a valid period reaches the connection check
			// after the pool creation that the period must not block.
			database, err := db.OpenWithDirect(ctx, tc.url, tc.direct)
			if database != nil {
				database.Close()
				t.Fatal("OpenWithDirect returned a pool for an unreachable database")
			}
			if err == nil || !strings.HasPrefix(err.Error(), tc.want) {
				t.Fatalf("OpenWithDirect error = %v, want prefix %q", err, tc.want)
			}
		})
	}
}

func TestOpenWithDirectRejectsMalformedDirectURL(t *testing.T) {
	// Skip service lookup so the parser reaches the malformed direct URL.
	t.Setenv("PGSERVICE", "")

	database, err := db.OpenWithDirect(t.Context(), "postgres://test@127.0.0.1:1/test",
		"postgres://test:synthetic-password@127.0.0.1:badport/test")
	if database != nil {
		database.Close()
		t.Fatal("OpenWithDirect returned a pool for a malformed direct database URL")
	}
	const want = "parse direct database url: invalid connection string"
	if err == nil || err.Error() != want {
		t.Errorf("OpenWithDirect did not return %q", want)
	}
	if errors.Unwrap(err) != nil {
		t.Error("OpenWithDirect wrapped the parser error")
	}
}

func TestInTxUsesReadCommitted(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURL(t)+"&default_transaction_isolation=repeatable%20read")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)

	var sessionIsolation string
	if err := d.Pool.QueryRow(ctx, "SHOW default_transaction_isolation").Scan(&sessionIsolation); err != nil || sessionIsolation != string(pgx.RepeatableRead) {
		t.Fatalf("session default isolation = %q, error = %v", sessionIsolation, err)
	}
	if _, err := d.Pool.Exec(ctx, "CREATE TABLE tx_probe (id integer PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}

	var isolation string
	if err := d.InTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SHOW transaction_isolation").Scan(&isolation); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO tx_probe VALUES (1)")
		return err
	}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if isolation != string(pgx.ReadCommitted) {
		t.Errorf("InTx isolation = %q, want %q", isolation, pgx.ReadCommitted)
	}

	rollback := errors.New("roll back probe")
	if err := d.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO tx_probe VALUES (2)"); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("rollback error = %v, want %v", err, rollback)
	}

	var ids []int32
	if err := d.Pool.QueryRow(ctx, "SELECT array_agg(id ORDER BY id) FROM tx_probe").Scan(&ids); err != nil || !slices.Equal(ids, []int32{1}) {
		t.Fatalf("persisted probe IDs = %v, error = %v, want [1]", ids, err)
	}

	if err := pgx.BeginTxFunc(ctx, d.Pool, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SHOW transaction_isolation").Scan(&isolation)
	}); err != nil || isolation != string(pgx.Serializable) {
		t.Fatalf("explicit isolation = %q, error = %v, want %q", isolation, err, pgx.Serializable)
	}
}

// withApplicationName returns databaseURL with application_name set to name.
// It edits the raw query, because pgx follows libpq's URI grammar rather than
// net/url's: the authority and the other query pairs keep their bytes and
// order, and the parameter appears once, at the end.
func withApplicationName(databaseURL, name string) string {
	const key = "application_name"
	base, query, _ := dbtesturl.SplitQuery(databaseURL)
	var kept []string
	for pair := range strings.SplitSeq(query, "&") {
		rawKey, _, _ := strings.Cut(pair, "=")
		// pgx trims literal spaces and percent-decodes keys.
		if decoded, err := url.PathUnescape(strings.Trim(rawKey, " ")); err == nil && decoded == key {
			continue
		}
		kept = append(kept, pair)
	}
	// pgx does not decode '+' as a space.
	value := strings.ReplaceAll(url.QueryEscape(name), "+", "%20")
	return dbtesturl.AppendParams(base+"?"+strings.Join(kept, "&"), key+"="+value)
}

func TestOpenWithDirectUsesSessionPoolForMigrations(t *testing.T) {
	t.Parallel()
	// Both endpoints are disposable generated databases at the same start
	// version, so a migration that runs on the wrong one is observable.
	url := dbtest.NewURLAtVersion(t, 1)
	requestURL := dbtest.NewURLAtVersion(t, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	d, err := db.OpenWithDirect(ctx, withApplicationName(requestURL, "ownsand_pool"), withApplicationName(url, "ownsand_direct"))
	if err != nil {
		t.Fatalf("OpenWithDirect() error = %v", err)
	}
	defer d.Close()
	if !d.SeparateSession() {
		t.Fatal("SeparateSession() = false with a direct URL")
	}
	for _, tc := range []struct {
		pool *pgxpool.Pool
		want string
	}{{d.Pool, "ownsand_pool"}, {d.SessionPool(), "ownsand_direct"}} {
		var got string
		if err := tc.pool.QueryRow(ctx, "SELECT current_setting('application_name')").Scan(&got); err != nil {
			t.Fatalf("read application_name: %v", err)
		}
		if got != tc.want {
			t.Errorf("application_name = %q, want %q", got, tc.want)
		}
	}

	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	readVersion := func(pool *pgxpool.Pool) int64 {
		t.Helper()
		var version int64
		if err := pool.QueryRow(ctx, "SELECT max(version_id) FROM goose_db_version WHERE is_applied").Scan(&version); err != nil {
			t.Fatalf("read migration version: %v", err)
		}
		return version
	}
	if version := readVersion(d.SessionPool()); version <= 1 {
		t.Errorf("direct database migration version = %d, want the latest migration", version)
	}
	if version := readVersion(d.Pool); version != 1 {
		t.Errorf("request database migration version = %d, want it unchanged at 1", version)
	}

	shared, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer shared.Close()
	if shared.SeparateSession() {
		t.Error("SeparateSession() = true without a direct URL")
	}
}

func TestOpenWithDirectClosesPoolWhenDirectPingFails(t *testing.T) {
	t.Parallel()
	url := dbtest.NewURL(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// A name that only this test's request pool uses lets an independent
	// connection count the sessions that the failed open leaves behind.
	const applicationName = "ownsand_direct_ping_failure_pool"
	database, err := db.OpenWithDirect(ctx, withApplicationName(url, applicationName), "postgres://test@"+address+"/test?sslmode=disable&connect_timeout=2")
	if database != nil {
		database.Close()
		t.Fatal("OpenWithDirect returned a database with an unreachable direct URL")
	}
	if err == nil || !strings.HasPrefix(err.Error(), "ping direct database: ") {
		t.Fatalf("OpenWithDirect error = %v, want a direct ping error", err)
	}

	observer, err := dbfixture.Connect(ctx, dbtest.URL(t))
	if err != nil {
		t.Fatalf("connect observer: %v", err)
	}
	defer func() {
		if err := observer.Close(context.Background()); err != nil {
			t.Errorf("close observer: %v", err)
		}
	}()
	// The server ends a session shortly after the client closes its
	// connection, so poll for a bounded time instead of reading once.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var sessions int
		if err := observer.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE application_name = $1", applicationName).Scan(&sessions); err != nil {
			t.Fatalf("count request pool sessions: %v", err)
		}
		if sessions == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("request pool left %d sessions with application_name %q after the direct ping failed, want 0", sessions, applicationName)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

const insertInventoryDevice = `INSERT INTO devices (device_id, organization_id, public_key, name, host_os, arch, agent_version,
	update_state, update_target_version, pending_idle_since, capabilities, limit_vcpu_count, limit_memory_mib, limit_disk_gib,
	vcpu_overcommit_percent, state, state_epoch, create_time, last_seen_time, remove_time, tombstone_expire_time)
	VALUES ($1, $2, '\x0102', 'build-box', 2, 2, '1.2.3', 2, '1.3.0', now(), '\x0a00', 8, 4096, 100, 150, $3::smallint, 'epoch-1', now(), now(),
	CASE WHEN $3::smallint = 3 THEN now() END, CASE WHEN $3::smallint = 3 THEN now() + interval '1 year' END)`

// scrubbedRow reads the columns that the scrub trigger resets plus the ones
// it keeps, as text, so a test can compare whole rows.
const scrubbedRow = `SELECT name, host_os, arch, agent_version, update_state, update_target_version, pending_idle_since IS NULL,
	capabilities IS NULL, limit_vcpu_count, limit_memory_mib, limit_disk_gib, vcpu_overcommit_percent, state_epoch,
	last_seen_time IS NULL FROM devices WHERE device_id = $1`

type inventory struct {
	name, agentVersion, updateTarget, epoch string
	hostOS, arch, updateState               int16
	idleNull, capsNull, seenNull            bool
	vcpu, overcommit                        int32
	memory, disk                            int64
}

func readInventory(t *testing.T, ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id string) inventory {
	t.Helper()
	var v inventory
	if err := q.QueryRow(ctx, scrubbedRow, id).Scan(&v.name, &v.hostOS, &v.arch, &v.agentVersion, &v.updateState, &v.updateTarget, &v.idleNull,
		&v.capsNull, &v.vcpu, &v.memory, &v.disk, &v.overcommit, &v.epoch, &v.seenNull); err != nil {
		t.Fatal(err)
	}
	return v
}

// scrubbed is the inventory of a tombstone: empty strings, zeros, NULLs and
// the initial default of vcpu_overcommit_percent.
var scrubbed = inventory{idleNull: true, capsNull: true, seenNull: true, overcommit: 100}

// TestScrubRemovedDeviceTrigger checks that no write stores inventory on a
// removed row, while an active row keeps it and the tombstone keeps its
// identity and expiry columns.
func TestScrubRemovedDeviceTrigger(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx := t.Context()
	retained := []string{"device_id", "organization_id", "public_key", "state", "create_time", "remove_time", "tombstone_expire_time"}
	scrubbedValues := map[string]string{
		"name":                    `""`,
		"host_os":                 "0",
		"arch":                    "0",
		"agent_version":           `""`,
		"update_state":            "0",
		"update_target_version":   `""`,
		"update_offer_id":         "null",
		"pending_idle_since":      "null",
		"capabilities":            "null",
		"limit_vcpu_count":        "0",
		"limit_memory_mib":        "0",
		"limit_disk_gib":          "0",
		"vcpu_overcommit_percent": "100",
		"limits_revision":         "0",
		"state_epoch":             `""`,
		"last_seen_time":          "null",
	}
	rows, err := d.Pool.Query(ctx, `SELECT column_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'devices'`)
	if err != nil {
		t.Fatal(err)
	}
	columns, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, column := range columns {
		_, isScrubbed := scrubbedValues[column]
		if slices.Contains(retained, column) == isScrubbed {
			t.Errorf("devices.%s must be classified as either retained or scrubbed", column)
		}
	}
	checkScrubbed := func(write, id string) {
		t.Helper()
		var row map[string]json.RawMessage
		if err := d.Pool.QueryRow(ctx, "SELECT to_jsonb(d) FROM devices d WHERE device_id = $1", id).Scan(&row); err != nil {
			t.Fatal(err)
		}
		for column, want := range scrubbedValues {
			if got := string(row[column]); got != want {
				t.Errorf("%s: devices.%s = %s, want %s", write, column, got, want)
			}
		}
	}
	org := "018f0000-0000-7000-8000-000000000001"
	active, removed := "018f0000-0000-7000-8000-0000000000a1", "018f0000-0000-7000-8000-0000000000a2"
	if _, err := d.Pool.Exec(ctx, insertInventoryDevice, active, org, int16(1)); err != nil {
		t.Fatal(err)
	}
	// An insert with state REMOVED is scrubbed too.
	if _, err := d.Pool.Exec(ctx, insertInventoryDevice, removed, org, int16(3)); err != nil {
		t.Fatal(err)
	}
	checkScrubbed("inserted tombstone", removed)
	if got := readInventory(t, ctx, d.Pool, active); got.name != "build-box" || got.vcpu != 8 || got.overcommit != 150 || got.capsNull || got.epoch != "epoch-1" {
		t.Fatalf("active device inventory = %+v", got)
	}
	var revision int64
	if err := d.Pool.QueryRow(ctx, "UPDATE devices SET limits_revision = 7 WHERE device_id = $1 RETURNING limits_revision", active).Scan(&revision); err != nil || revision != 7 {
		t.Fatalf("active device revision = %d, %v, want 7", revision, err)
	}
	// Late writers: a capability report, built images merge, heartbeat
	// update fields and a last-seen update on the tombstone.
	for _, stmt := range []string{
		"UPDATE devices SET capabilities = '\\x0a00' WHERE device_id = $1",
		"UPDATE devices SET name = 'late', agent_version = '9', limit_vcpu_count = 4, vcpu_overcommit_percent = 200, limits_revision = 9 WHERE device_id = $1",
		"UPDATE devices SET update_state = 3, update_target_version = '2.0.0', update_offer_id = device_id, pending_idle_since = now(), last_seen_time = now(), state_epoch = 'late' WHERE device_id = $1",
	} {
		if _, err := d.Pool.Exec(ctx, stmt, removed); err != nil {
			t.Fatal(err)
		}
		checkScrubbed(stmt, removed)
	}
	// Removing an active device scrubs it and keeps identity and expiry.
	if _, err := d.Pool.Exec(ctx, "UPDATE devices SET state = 3, remove_time = now(), tombstone_expire_time = now() + interval '1 year' WHERE device_id = $1", active); err != nil {
		t.Fatal(err)
	}
	checkScrubbed("removed device", active)
	var kept int
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM devices WHERE state = 3 AND organization_id = $1 AND public_key = '\x0102'
		AND create_time IS NOT NULL AND remove_time IS NOT NULL AND tombstone_expire_time IS NOT NULL`, org).Scan(&kept); err != nil || kept != 2 {
		t.Fatalf("tombstones with identity columns = %d, %v", kept, err)
	}
}

func TestScrubRemovedDeviceLimitsRevisionMigration(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 38))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	const org = "018f0000-0000-7000-8000-000000000001"
	const active = "018f0000-0000-7000-8000-0000000000a1"
	const removed = "018f0000-0000-7000-8000-0000000000a2"
	const removing = "018f0000-0000-7000-8000-0000000000a3"
	for id, state := range map[string]int16{active: 1, removed: 3, removing: 1} {
		if _, err := d.Pool.Exec(ctx, insertInventoryDevice, id, org, state); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Pool.Exec(ctx, "UPDATE devices SET limits_revision = 7 WHERE organization_id = $1", org); err != nil {
		t.Fatal(err)
	}
	checkRevision := func(id string, want int64) {
		t.Helper()
		var got int64
		if err := d.Pool.QueryRow(ctx, "SELECT limits_revision FROM devices WHERE device_id = $1", id).Scan(&got); err != nil || got != want {
			t.Errorf("device %s revision = %d, %v, want %d", id, got, err, want)
		}
	}
	checkRevision(removed, 7)

	// The old trigger runs in this transaction before the migration starts.
	// The backfill must wait for this removal to commit before reading devices.
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, "UPDATE devices SET state = 3 WHERE device_id = $1", removing); err != nil {
		t.Fatal(err)
	}
	blockerPID := int32(tx.Conn().PgConn().PID())
	migrated := make(chan error, 1)
	go func() { migrated <- d.Migrate(ctx, testenv.Discard()) }()
	testenv.Eventually(t, "migration to wait for the device removal", func() bool {
		select {
		case err := <-migrated:
			t.Fatalf("migration finished before the removal committed: %v", err)
		default:
		}
		var blocked bool
		if err := d.Pool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_locks WHERE NOT granted AND locktype = 'relation'
				AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
				AND relation = 'devices'::regclass AND $1 = ANY(pg_blocking_pids(pid))
		)`, blockerPID).Scan(&blocked); err != nil {
			t.Fatalf("observe the migration waiting for devices: %v", err)
		}
		return blocked
	})
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	waitForMigrationTestWorker(t, ctx, migrated, "migration")
	checkRevision(removed, 0)
	checkRevision(removing, 0)
	checkRevision(active, 7)
}

// TestScrubRemovedDevicesMigration applies migrations 1 to 4, stores a
// legacy tombstone that holds inventory plus an active device, and then
// applies the later migrations through the runner.
func TestScrubRemovedDevicesMigration(t *testing.T) {
	t.Parallel()
	url := dbtest.NewURLAtVersion(t, 4)
	ctx := context.Background()
	d, err := db.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	org := "018f0000-0000-7000-8000-000000000001"
	active, legacy := "018f0000-0000-7000-8000-0000000000b1", "018f0000-0000-7000-8000-0000000000b2"
	if _, err := d.Pool.Exec(ctx, insertInventoryDevice, active, org, int16(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, insertInventoryDevice, legacy, org, int16(3)); err != nil {
		t.Fatal(err)
	}
	if got := readInventory(t, ctx, d.Pool, legacy); got.name != "build-box" || got.capsNull {
		t.Fatalf("legacy tombstone should hold inventory before the migration, got %+v", got)
	}
	var expire time.Time
	if err := d.Pool.QueryRow(ctx, "SELECT tombstone_expire_time FROM devices WHERE device_id = $1", legacy).Scan(&expire); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	if got := readInventory(t, ctx, d.Pool, legacy); got != scrubbed {
		t.Fatalf("legacy tombstone inventory after the migration = %+v", got)
	}
	var after time.Time
	var state int16
	var key []byte
	if err := d.Pool.QueryRow(ctx, "SELECT tombstone_expire_time, state, public_key FROM devices WHERE device_id = $1", legacy).Scan(&after, &state, &key); err != nil {
		t.Fatal(err)
	}
	if !after.Equal(expire) || state != 3 || len(key) != 2 {
		t.Fatalf("tombstone identity after the migration: expire %v (was %v), state %d, key %x", after, expire, state, key)
	}
	if got := readInventory(t, ctx, d.Pool, active); got.name != "build-box" || got.vcpu != 8 || got.capsNull {
		t.Fatalf("active device after the migration = %+v", got)
	}
}

// appliedVersions returns the applied versions in the goose version table,
// including the zero version, in insertion order.
func appliedVersions(t *testing.T, ctx context.Context, d *db.DB) []int64 {
	t.Helper()
	rows, err := d.Pool.Query(ctx, "SELECT version_id FROM goose_db_version WHERE is_applied ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	versions, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatal(err)
	}
	return versions
}

// embeddedVersions returns 0 followed by the version of every embedded
// migration file, in order.
func embeddedVersions(t *testing.T) []int64 {
	t.Helper()
	files, err := fs.Glob(db.Migrations(), "*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("embedded migrations = %v, %v", files, err)
	}
	versions := []int64{0}
	for _, f := range files {
		prefix, _, _ := strings.Cut(f, "_")
		v, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil {
			t.Fatalf("migration %s: %v", f, err)
		}
		versions = append(versions, v)
	}
	return versions
}

func TestMigrateLogsCommittedVersionsOnPartialFailure(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	// Force migration 4 to fail after migrations 2 and 3 have committed.
	if _, err := d.Pool.Exec(ctx, "ALTER TABLE snapshots ADD COLUMN export_command_id uuid"); err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	err = d.Migrate(ctx, logger)
	var partial *goose.PartialError
	if !errors.As(err, &partial) || partial.Failed.Source.Version != 4 ||
		!strings.Contains(err.Error(), "SQLSTATE 42701") {
		t.Fatalf("Migrate error = %v, want a duplicate column error for migration 4", err)
	}

	rows, err := d.Pool.Query(ctx, "SELECT version_id FROM goose_db_version WHERE is_applied ORDER BY version_id")
	if err != nil {
		t.Fatal(err)
	}
	versions, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{0, 1, 2, 3}; !slices.Equal(versions, want) {
		t.Errorf("recorded versions = %v, want %v", versions, want)
	}

	var logged []int64
	decoder := json.NewDecoder(&logs)
	for decoder.More() {
		var record struct {
			Message string `json:"msg"`
			Version int64  `json:"version"`
		}
		if err := decoder.Decode(&record); err != nil {
			t.Fatal(err)
		}
		if record.Message == "db_migration_applied" {
			logged = append(logged, record.Version)
		}
	}
	if want := []int64{2, 3}; !slices.Equal(logged, want) {
		t.Errorf("logged migration versions = %v, want %v", logged, want)
	}
}

func TestEmbeddedMigrationsLoadWithoutDatabase(t *testing.T) {
	t.Parallel()
	// Goose collects migration sources before it uses the SQL handle.
	if _, err := goose.NewProvider(goose.DialectPostgres, new(sql.DB), db.Migrations(), goose.WithDisableGlobalRegistry(true)); err != nil {
		t.Fatalf("load embedded migrations: %v", err)
	}
}

// TestMigrateIsIdempotent applies the migrations to a migrated database
// again and checks that goose records every embedded migration once.
func TestMigrateIsIdempotent(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx := context.Background()
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	if got, want := appliedVersions(t, ctx, d), embeddedVersions(t); !slices.Equal(got, want) {
		t.Fatalf("goose_db_version versions = %v, want %v", got, want)
	}
}

func TestMigrateOwnerUnlinksPreservesResumeCommand(t *testing.T) {
	t.Parallel()
	const (
		resumeVersion       = 17
		ownerUnlinksVersion = 18
		org                 = "018f0000-0000-7000-8000-0000000000d1"
		device              = "018f0000-0000-7000-8000-0000000000d2"
		sandbox             = "018f0000-0000-7000-8000-0000000000d3"
		resumeCommand       = "018f0000-0000-7000-8000-0000000000d4"
		account             = "018f0000-0000-7000-8000-0000000000d5"
	)
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, resumeVersion))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	var ownerUnlinksExists bool
	if err := d.Pool.QueryRow(ctx, "SELECT to_regclass('billing_owner_unlinks') IS NOT NULL").Scan(&ownerUnlinksExists); err != nil {
		t.Fatal(err)
	}
	if ownerUnlinksExists {
		t.Fatal("billing_owner_unlinks already exists at version 17")
	}
	if _, err := d.Pool.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", org); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, "UPDATE organization_billing SET billing_account_id = $2 WHERE organization_id = $1", org, account); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, insertInventoryDevice, device, org, int16(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
		guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, max_deadline, created_by_kind, created_by_id, create_time, billing_resume_command_id)
		VALUES ($1, $2, $3, 2, 1, 512, 1, 1, 1, 1, 1, 90000, 3600000, now() + interval '1 hour', 1, 'alice', now(), $4)`, sandbox, org, device, resumeCommand); err != nil {
		t.Fatal(err)
	}

	wantVersions := append(appliedVersions(t, ctx, d), ownerUnlinksVersion)
	wantAppliedAt := appliedAt(t, ctx, d, resumeVersion)
	wantBilling := readBilling(t, ctx, d.Pool, org)
	if wantBilling.count != 1 || wantBilling.account == nil || *wantBilling.account != account {
		t.Fatalf("version 17 has no billing row linked to account %s", account)
	}
	for range 2 {
		if err := d.MigrateUpTo(ctx, testenv.Discard(), ownerUnlinksVersion); err != nil {
			t.Fatal(err)
		}
	}
	if got := appliedVersions(t, ctx, d); !slices.Equal(got, wantVersions) {
		t.Fatalf("goose_db_version versions = %v, want %v", got, wantVersions)
	}
	if got := appliedAt(t, ctx, d, resumeVersion); !got.Equal(wantAppliedAt) {
		t.Fatalf("version 17 application time = %v, want %v", got, wantAppliedAt)
	}
	if got := readBilling(t, ctx, d.Pool, org); !reflect.DeepEqual(got, wantBilling) {
		t.Fatalf("organization billing changed: got %+v, want %+v", got, wantBilling)
	}
	var gotCommand string
	if err := d.Pool.QueryRow(ctx, "SELECT billing_resume_command_id::text FROM sandboxes WHERE sandbox_id = $1", sandbox).Scan(&gotCommand); err != nil {
		t.Fatal(err)
	}
	if gotCommand != resumeCommand {
		t.Fatalf("billing resume command ID = %q, want %q", gotCommand, resumeCommand)
	}
	var ownerUnlinkTriggerExists bool
	if err := d.Pool.QueryRow(ctx, `SELECT to_regclass('billing_owner_unlinks') IS NOT NULL,
		EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'organization_billing'::regclass AND tgname = 'clear_billing_owner_unlink')`).
		Scan(&ownerUnlinksExists, &ownerUnlinkTriggerExists); err != nil {
		t.Fatal(err)
	}
	if !ownerUnlinksExists || !ownerUnlinkTriggerExists {
		t.Fatalf("version 18 installed billing_owner_unlinks = %t, clear_billing_owner_unlink trigger = %t", ownerUnlinksExists, ownerUnlinkTriggerExists)
	}
}

// setDatabaseTimeZone sets the default time zone of new sessions of the test
// database.
func setDatabaseTimeZone(t *testing.T, ctx context.Context, d *db.DB, zone string) {
	t.Helper()
	var name string
	if err := d.Pool.QueryRow(ctx, "SELECT current_database()").Scan(&name); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, "ALTER DATABASE "+pgx.Identifier{name}.Sanitize()+" SET timezone = "+pgx.Identifier{zone}.Sanitize()); err != nil {
		t.Fatal(err)
	}
}

// deliveryIDMigration is the version of 0006_control_events_delivery_id.sql.
const deliveryIDMigration = 6

// TestDeliveryIDMigrationKeepsOldWritersWorking applies the migrations up to
// the one before the delivery ID migration, writes events the way the
// previous release does, applies the delivery ID migration and checks the
// backfill, the sequence and an event that an old instance inserts while a
// new instance polls (a rolling deployment).
func TestDeliveryIDMigrationKeepsOldWritersWorking(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, deliveryIDMigration-1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	// oldInsert is the INSERT statement of the previous release.
	oldInsert := func() {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, "INSERT INTO control_events (kind, device_id) VALUES (4, gen_random_uuid())"); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		oldInsert()
	}
	// A janitor delete leaves a gap below the newest event_id.
	if _, err := d.Pool.Exec(ctx, "DELETE FROM control_events WHERE event_id = 1"); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}

	var mismatched int
	if err := d.Pool.QueryRow(ctx, "SELECT count(*) FROM control_events WHERE delivery_id IS DISTINCT FROM event_id").Scan(&mismatched); err != nil || mismatched != 0 {
		t.Fatalf("rows with delivery_id != event_id = %d, %v", mismatched, err)
	}
	latest, err := events.LatestID(ctx, d.Pool)
	if err != nil || latest != 3 {
		t.Fatalf("LatestID = %d, %v, want 3", latest, err)
	}

	// The lease holder starts at LatestID; an old instance then inserts.
	oldInsert()
	got, err := events.After(ctx, d.Pool, latest, 500)
	if err != nil || len(got) != 1 || got[0].ID != latest+1 || got[0].Kind != events.KindDeviceConfigChanged {
		t.Fatalf("After(%d) = %+v, %v, want the event of the old instance with delivery ID %d", latest, got, err, latest+1)
	}
	// The old release keeps its event_id cursor.
	var eventID int64
	if err := d.Pool.QueryRow(ctx, "SELECT event_id FROM control_events WHERE delivery_id = $1", got[0].ID).Scan(&eventID); err != nil || eventID <= latest {
		t.Fatalf("event_id = %d, %v, want an ID above %d", eventID, err, latest)
	}
	// No replay at the next poll, and the next event follows.
	oldInsert()
	got, err = events.After(ctx, d.Pool, latest+1, 500)
	if err != nil || len(got) != 1 || got[0].ID != latest+2 {
		t.Fatalf("After(%d) = %+v, %v, want only delivery ID %d", latest+1, got, err, latest+2)
	}
}

// TestDeliveryIDMigrationOnEmptyTable checks the sequence start on a database
// without events.
func TestDeliveryIDMigrationOnEmptyTable(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx := context.Background()
	if _, err := d.Pool.Exec(ctx, "INSERT INTO control_events (kind) VALUES (4)"); err != nil {
		t.Fatal(err)
	}
	if id, err := events.LatestID(ctx, d.Pool); err != nil || id != 1 {
		t.Fatalf("LatestID = %d, %v, want 1", id, err)
	}
}

// billingStatusMigration is the version of 0008_billing_status.sql, and
// legacyWriterMigration the version of
// 0009_billing_status_legacy_writers.sql.
const (
	billingStatusMigration = 8
	legacyWriterMigration  = 9
)

// legacyOrg is the INSERT statement of the release before billing: an
// organization without a status row.
const legacyOrg = "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', $2)"

type billingRow struct {
	account               *string
	phase, reason         int16
	blockedSince, suspend *time.Time
	syncTime              *time.Time
	sequence              int64
	updateTime            time.Time
	count                 int
}

// readBilling reads the status row of an organization and the number of
// rows it has.
func readBilling(t *testing.T, ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, org string) billingRow {
	t.Helper()
	var r billingRow
	if err := q.QueryRow(ctx, "SELECT count(*) FROM organization_billing WHERE organization_id = $1", org).Scan(&r.count); err != nil {
		t.Fatal(err)
	}
	if r.count == 0 {
		return r
	}
	if err := q.QueryRow(ctx, `SELECT billing_account_id::text, phase, reason, blocked_since, suspend_time, status_sync_time, status_sequence, update_time
		FROM organization_billing WHERE organization_id = $1`, org).Scan(&r.account, &r.phase, &r.reason, &r.blockedSince, &r.suspend, &r.syncTime, &r.sequence, &r.updateTime); err != nil {
		t.Fatal(err)
	}
	return r
}

// wantBlocked checks a BLOCKED/ACCOUNT_REQUIRED row without a link whose
// block starts at start and whose suspension follows 72 hours later.
func wantBlocked(t *testing.T, r billingRow, start time.Time) {
	t.Helper()
	if r.count != 1 || r.account != nil || r.phase != 2 || r.reason != 1 || r.syncTime != nil || r.sequence != 0 {
		t.Fatalf("status row = %+v, want one unlinked BLOCKED/ACCOUNT_REQUIRED row", r)
	}
	if r.blockedSince == nil || !r.blockedSince.Equal(start) {
		t.Fatalf("blocked_since = %v, want %v", r.blockedSince, start)
	}
	if r.suspend == nil || !r.suspend.Equal(start.Add(72*time.Hour)) {
		t.Fatalf("suspend_time = %v, want %v", r.suspend, start.Add(72*time.Hour))
	}
}

// appliedAt returns the time at which goose recorded the migration. goose
// stores it as UTC without a time zone (see db.MigrateUpTo).
func appliedAt(t *testing.T, ctx context.Context, d *db.DB, version int64) time.Time {
	t.Helper()
	var at time.Time
	if err := d.Pool.QueryRow(ctx, `SELECT tstamp AT TIME ZONE 'UTC' FROM goose_db_version
		WHERE version_id = $1 AND is_applied ORDER BY id DESC LIMIT 1`, version).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}

// TestLegacyWriterMigrationBackfill upgrades a database at the schema of
// migration 0008 that holds an organization from before billing, a linked
// organization and an organization that a legacy writer created after
// migration 0008, and checks the backfill and that existing rows stay.
func TestLegacyWriterMigrationBackfill(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		key  string
	}{
		{name: "database_default"},
		{name: "lowercase", key: "timezone"},
		{name: "mixed_case", key: "TimeZone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testLegacyWriterMigrationBackfill(t, tc.key)
		})
	}
}

func testLegacyWriterMigrationBackfill(t *testing.T, timezoneKey string) {
	t.Helper()
	const requestTimeZone = "Pacific/Kiritimati"
	ctx := t.Context()
	databaseURL := withSingleTimeZone(t, dbtest.NewURLAtVersion(t, billingStatusMigration-1), timezoneKey, requestTimeZone)
	d, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	if timezoneKey != "" {
		requireSessionTimeZone(t, ctx, d, requestTimeZone)
	}
	old, linked, legacyOld, legacyNew := "018f0000-0000-7000-8000-0000000000c1", "018f0000-0000-7000-8000-0000000000c2",
		"018f0000-0000-7000-8000-0000000000c3", "018f0000-0000-7000-8000-0000000000c4"
	for _, org := range []string{old, linked} {
		if _, err := d.Pool.Exec(ctx, legacyOrg, org, time.Now().Add(-240*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if timezoneKey == "" {
		setDatabaseTimeZone(t, ctx, d, requestTimeZone)
	}
	if err := d.MigrateUpTo(ctx, testenv.Discard(), billingStatusMigration); err != nil {
		t.Fatal(err)
	}
	applied := appliedAt(t, ctx, d, billingStatusMigration)
	// Migration 0008 started the block of the existing organizations at its
	// own now(), the time that goose recorded for it.
	wantBlocked(t, readBilling(t, ctx, d.Pool, old), applied)
	// Migration 0008 backfilled the two organizations; one of them links.
	linkedAt := time.Date(2031, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := d.Pool.Exec(ctx, `UPDATE organization_billing SET billing_account_id = '01900000-0000-7000-8000-00000000b111', phase = 1, reason = 0,
		blocked_since = NULL, suspend_time = NULL, status_sync_time = $2, status_sequence = 7, update_time = $2 WHERE organization_id = $1`, linked, linkedAt); err != nil {
		t.Fatal(err)
	}
	beforeOld, beforeLinked := readBilling(t, ctx, d.Pool, old), readBilling(t, ctx, d.Pool, linked)
	// The previous release is still running: it creates organizations
	// without a status row. The first has a create time before migration
	// 0008 (the block then starts at the migration), the second after it
	// (the block starts at the creation).
	if _, err := d.Pool.Exec(ctx, legacyOrg, legacyOld, applied.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	newCreate := applied.Add(5 * time.Minute)
	if _, err := d.Pool.Exec(ctx, legacyOrg, legacyNew, newCreate); err != nil {
		t.Fatal(err)
	}
	if got := readBilling(t, ctx, d.Pool, legacyNew); got.count != 0 {
		t.Fatalf("the legacy writer's organization has a status row before migration %d: %+v", legacyWriterMigration, got)
	}
	if err := d.MigrateUpTo(ctx, testenv.Discard(), legacyWriterMigration); err != nil {
		t.Fatal(err)
	}
	backfilled := readBilling(t, ctx, d.Pool, legacyOld)
	wantBlocked(t, backfilled, applied)
	if recorded := appliedAt(t, ctx, d, legacyWriterMigration); !recorded.Equal(backfilled.updateTime) {
		t.Fatalf("migration %d recorded at %v, want backfill time %v", legacyWriterMigration, recorded, backfilled.updateTime)
	}
	wantBlocked(t, readBilling(t, ctx, d.Pool, legacyNew), newCreate)
	if got := readBilling(t, ctx, d.Pool, old); !reflect.DeepEqual(got, beforeOld) {
		t.Fatalf("existing unlinked row changed: %+v, was %+v", got, beforeOld)
	}
	if got := readBilling(t, ctx, d.Pool, linked); !reflect.DeepEqual(got, beforeLinked) || got.account == nil || got.sequence != 7 {
		t.Fatalf("linked row changed: %+v, was %+v", got, beforeLinked)
	}
	var orgs, rows int
	if err := d.Pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM organizations), (SELECT count(*) FROM organization_billing)").Scan(&orgs, &rows); err != nil || orgs != 4 || rows != 4 {
		t.Fatalf("organizations = %d, status rows = %d, %v, want 4 each", orgs, rows, err)
	}
	// Apply the remaining migrations to the upgraded database.
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	if timezoneKey != "" {
		d.Pool.Reset()
		requireSessionTimeZone(t, ctx, d, requestTimeZone)
	}
}

// withSingleTimeZone returns databaseURL with every time zone parameter
// removed, whatever its spelling, and with exactly one parameter named
// timezoneKey set to zone. An empty timezoneKey adds none. Without the
// removal, a base URL that already sets the other spelling makes pgx send
// both startup parameters in map-iteration order, and the session zone is
// not deterministic.
func withSingleTimeZone(t *testing.T, databaseURL, timezoneKey, zone string) string {
	t.Helper()
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	parsed.RawQuery = replaceTimeZoneQuery(parsed.RawQuery, timezoneKey, zone)
	return parsed.String()
}

// replaceTimeZoneQuery drops every time zone pair from rawQuery and appends
// timezoneKey=zone when timezoneKey is not empty. It splits rawQuery on "&"
// and keeps every other pair byte for byte and in order, repeated keys
// included. Decoding and re-encoding the query with url.Values would turn
// %20 into "+", and pgx sends such a startup parameter value with a literal
// plus, so a base URL with default_transaction_isolation=repeatable%20read
// would fail at db.Open.
func replaceTimeZoneQuery(rawQuery, timezoneKey, zone string) string {
	var pairs []string
	if rawQuery != "" {
		for _, pair := range strings.Split(rawQuery, "&") {
			rawKey, _, _ := strings.Cut(pair, "=")
			// A key that does not decode cannot name a time zone parameter.
			if key, err := url.QueryUnescape(rawKey); err == nil && strings.EqualFold(key, "timezone") {
				continue
			}
			pairs = append(pairs, pair)
		}
	}
	if timezoneKey != "" {
		pairs = append(pairs, url.QueryEscape(timezoneKey)+"="+url.QueryEscape(zone))
	}
	return strings.Join(pairs, "&")
}

// requireSessionTimeZone fails the test unless a session of d runs in want.
func requireSessionTimeZone(t *testing.T, ctx context.Context, d *db.DB, want string) {
	t.Helper()
	var got string
	if err := d.Pool.QueryRow(ctx, "SHOW TimeZone").Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("request session time zone = %q, want %q", got, want)
	}
}

// TestLegacyWriterTrigger checks the deferred trigger on a fully migrated
// database: a legacy writer's organization has exactly one unlinked status
// row when its transaction commits, a billing-aware writer's own row wins,
// and an organization that does not survive its transaction gets no row.
func TestLegacyWriterTrigger(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx := context.Background()
	created := time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
	const (
		legacy      = "018f0000-0000-7000-8000-0000000000d1"
		aware       = "018f0000-0000-7000-8000-0000000000d2"
		gone        = "018f0000-0000-7000-8000-0000000000d3"
		legacyTx    = "018f0000-0000-7000-8000-0000000000d4"
		awareLinked = "018f0000-0000-7000-8000-0000000000d5"
	)

	// A legacy writer in autocommit mode.
	if _, err := d.Pool.Exec(ctx, legacyOrg, legacy, created); err != nil {
		t.Fatal(err)
	}
	wantBlocked(t, readBilling(t, ctx, d.Pool, legacy), created)

	// A legacy writer in a transaction: no row inside it, one row after the
	// commit, and the membership insert that follows does not matter.
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Release the pooled connection on any exit before the commit; the pool
	// cleanup waits for checked-out connections. A no-op after the commit.
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, legacyOrg, legacyTx, created); err != nil {
		t.Fatal(err)
	}
	if got := readBilling(t, ctx, tx, legacyTx); got.count != 0 {
		t.Fatalf("status row inside the transaction: %+v", got)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	wantBlocked(t, readBilling(t, ctx, d.Pool, legacyTx), created)

	// A billing-aware writer inserts its row in the transaction; the trigger
	// keeps it (ON CONFLICT DO NOTHING).
	own := created.Add(time.Hour)
	err = d.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, legacyOrg, aware, created); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO organization_billing (organization_id, billing_account_id, phase, reason, blocked_since, suspend_time, update_time)
			VALUES ($1, NULL, 2, 1, $2, $3, $2)`, aware, own, own.Add(72*time.Hour))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	wantBlocked(t, readBilling(t, ctx, d.Pool, aware), own)

	// A billing-aware writer that also links in its transaction keeps the link.
	err = d.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, legacyOrg, awareLinked, created); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO organization_billing (organization_id, billing_account_id, phase, reason, update_time)
			VALUES ($1, '01900000-0000-7000-8000-00000000b111', 1, 0, $2)`, awareLinked, own)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := readBilling(t, ctx, d.Pool, awareLinked); got.count != 1 || got.account == nil || got.phase != 1 {
		t.Fatalf("billing-aware linked row = %+v", got)
	}

	// An organization that is deleted in its own transaction gets no row,
	// and the commit does not fail on the foreign key.
	err = d.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, legacyOrg, gone, created); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM organizations WHERE organization_id = $1", gone)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := readBilling(t, ctx, d.Pool, gone); got.count != 0 {
		t.Fatalf("status row of a deleted organization: %+v", got)
	}

	// A rolled back insert leaves nothing, and the organization delete
	// cascades to the row.
	if err := d.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, legacyOrg, gone, created); err != nil {
			return err
		}
		return context.Canceled
	}); err == nil {
		t.Fatal("the transaction was expected to roll back")
	}
	if _, err := d.Pool.Exec(ctx, "DELETE FROM organizations WHERE organization_id = $1", legacy); err != nil {
		t.Fatal(err)
	}
	if got := readBilling(t, ctx, d.Pool, legacy); got.count != 0 {
		t.Fatalf("status row after the organization was deleted: %+v", got)
	}
	var rows int
	if err := d.Pool.QueryRow(ctx, "SELECT count(*) FROM organization_billing WHERE organization_id = $1", gone).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("rows of a rolled back organization = %d, %v", rows, err)
	}
}

// waitForOrganizationLock returns the PID of the session waiting behind
// blockerPID for a lock on organizations in this database.
func waitForOrganizationLock(t *testing.T, ctx context.Context, observer *pgx.Conn, blockerPID int32, operation string) int32 {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var waiterPID int32
		err := observer.QueryRow(ctx, `SELECT pid FROM pg_locks WHERE NOT granted AND locktype = 'relation'
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND relation = 'organizations'::regclass AND $1 = ANY(pg_blocking_pids(pid))`, blockerPID).Scan(&waiterPID)
		if err == nil {
			t.Logf("observed %s (backend %d blocked by %d)", operation, waiterPID, blockerPID)
			return waiterPID
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("observe %s: %v", operation, err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("observe %s: %v", operation, ctx.Err())
		case <-tick.C:
		}
	}
}

func waitForMigrationTestWorker(t *testing.T, ctx context.Context, done <-chan error, operation string) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s: %v", operation, err)
		}
	case <-ctx.Done():
		t.Fatalf("wait for %s to finish: %v", operation, ctx.Err())
	}
}

// TestLegacyWriterMigrationWithConcurrentCreates runs migration 0009 while
// legacy writers create organizations in other sessions: one transaction
// that began before the migration and commits while it waits for its lock,
// and one insert that arrives while the migration waits. Both organizations
// end with exactly one unlinked status row.
func TestLegacyWriterMigrationWithConcurrentCreates(t *testing.T) {
	t.Parallel()
	url := dbtest.NewURLAtVersion(t, legacyWriterMigration-1)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	d, err := db.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	applied := appliedAt(t, ctx, d, billingStatusMigration)
	early, late := "018f0000-0000-7000-8000-0000000000e1", "018f0000-0000-7000-8000-0000000000e2"
	earlyCreate, lateCreate := applied.Add(-time.Hour), applied.Add(time.Hour)

	// Both writers can occupy the entire pool. Observe their locks through a
	// separate connection to the same fixture database.
	observeCtx, cancelObservation := context.WithTimeout(ctx, 20*time.Second)
	defer cancelObservation()
	observer, err := pgx.ConnectConfig(observeCtx, d.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatalf("connect observer for migration and late insert lock waits: %v", err)
	}
	defer func() {
		closeCtx, cancelClose := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelClose()
		if err := observer.Close(closeCtx); err != nil {
			t.Errorf("close lock observer: %v", err)
		}
	}()

	// Session 1: a legacy create whose transaction is still open.
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	defer func() {
		cancel()
		rollbackCtx, cancelRollback := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelRollback()
		if err := tx.Rollback(rollbackCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			t.Errorf("roll back early insert: %v", err)
		}
		// The workers use ctx. Join them before the fixture closes the pool.
		workers.Wait()
	}()
	if _, err := tx.Exec(ctx, legacyOrg, early, earlyCreate); err != nil {
		t.Fatalf("insert early organization: %v", err)
	}

	// The migration waits for the lock behind the open insert.
	migrated := make(chan error, 1)
	workers.Go(func() { migrated <- d.Migrate(ctx, testenv.Discard()) })
	migrationPID := waitForOrganizationLock(t, observeCtx, observer, int32(tx.Conn().PgConn().PID()), "migration waiting for the early insert")

	// Session 2: a legacy create that arrives while the migration waits
	// queues behind the migration's lock request.
	created := make(chan error, 1)
	workers.Go(func() {
		_, err := d.Pool.Exec(ctx, legacyOrg, late, lateCreate)
		created <- err
	})
	waitForOrganizationLock(t, observeCtx, observer, migrationPID, "late insert waiting for the migration")
	cancelObservation()

	// Session 1 commits: the migration backfills its organization, and the
	// waiting create runs after the migration with the trigger installed.
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit early insert: %v", err)
	}
	waitForMigrationTestWorker(t, ctx, migrated, "migration")
	waitForMigrationTestWorker(t, ctx, created, "late insert")
	wantBlocked(t, readBilling(t, ctx, d.Pool, early), applied)
	wantBlocked(t, readBilling(t, ctx, d.Pool, late), lateCreate)
	var orgs, rows int
	if err := d.Pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM organizations), (SELECT count(*) FROM organization_billing)").Scan(&orgs, &rows); err != nil || orgs != 2 || rows != 2 {
		t.Fatalf("organizations = %d, status rows = %d, %v, want 2 each", orgs, rows, err)
	}
}

// linkAttemptMigration is the version of 0010_billing_link_attempts.sql.
const linkAttemptMigration = 10

// TestLinkAttemptMigrationKeepsPendingUnlinks upgrades a database at the
// schema of migration 0009 that holds a pending unlink, and checks that the
// row keeps its meaning (no link attempt), that the previous release's
// column list still writes rows, and that a link attempt row with a call
// deadline is accepted while a deadline without an attempt ID is not.
func TestLinkAttemptMigrationKeepsPendingUnlinks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, linkAttemptMigration-1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const oldInsert = `INSERT INTO billing_pending_unlinks (organization_id, billing_account_id, create_time, attempts, next_attempt_time)
		VALUES ($1, '018f0000-0000-7000-8000-0000000000b1', now(), 2, now())`
	org1, org2, org3 := "018f0000-0000-7000-8000-0000000000d1", "018f0000-0000-7000-8000-0000000000d2", "018f0000-0000-7000-8000-0000000000d3"
	if _, err := d.Pool.Exec(ctx, oldInsert, org1); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	// The previous release keeps serving during a rolling deployment.
	if _, err := d.Pool.Exec(ctx, oldInsert, org2); err != nil {
		t.Fatalf("insert with the previous column list: %v", err)
	}
	for _, org := range []string{org1, org2} {
		var attempts int
		var attemptID *string
		var deadline *time.Time
		if err := d.Pool.QueryRow(ctx, "SELECT attempts, link_attempt_id::text, link_call_deadline FROM billing_pending_unlinks WHERE organization_id = $1", org).
			Scan(&attempts, &attemptID, &deadline); err != nil {
			t.Fatal(err)
		}
		if attempts != 2 || attemptID != nil || deadline != nil {
			t.Fatalf("pending unlink %s = %d %v %v, want a plain pending unlink", org, attempts, attemptID, deadline)
		}
	}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO billing_pending_unlinks (organization_id, billing_account_id, create_time, next_attempt_time, link_attempt_id, link_call_deadline)
		VALUES ($1, '018f0000-0000-7000-8000-0000000000b1', now(), now(), '018f0000-0000-7000-8000-0000000000e1', now())`, org3); err != nil {
		t.Fatalf("insert a link attempt: %v", err)
	}
	if _, err := d.Pool.Exec(ctx, "UPDATE billing_pending_unlinks SET link_attempt_id = NULL WHERE organization_id = $1", org3); err == nil {
		t.Fatal("a call deadline without an attempt ID was accepted")
	}
}

// optionalPendingUnlinkAccountMigration is the version of
// 0012_billing_pending_unlink_optional_account.sql.
const optionalPendingUnlinkAccountMigration = 12

// TestPendingUnlinkOptionalAccountMigrationKeepsRows upgrades a database at
// the schema of migration 0011 that holds pending unlinks, and checks that
// the rows keep their billing account, that a row without a billing account
// is accepted afterwards, and that the previous release's column list still
// writes rows.
func TestPendingUnlinkOptionalAccountMigrationKeepsRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, optionalPendingUnlinkAccountMigration-1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const account = "018f0000-0000-7000-8000-0000000000b1"
	const oldInsert = `INSERT INTO billing_pending_unlinks (organization_id, billing_account_id, create_time, attempts, next_attempt_time)
		VALUES ($1, '` + account + `', now(), 3, now())`
	org1, org2, org3 := "018f0000-0000-7000-8000-0000000000d1", "018f0000-0000-7000-8000-0000000000d2", "018f0000-0000-7000-8000-0000000000d3"
	if _, err := d.Pool.Exec(ctx, oldInsert, org1); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO billing_pending_unlinks (organization_id, create_time, next_attempt_time) VALUES ($1, now(), now())`, org3); err == nil {
		t.Fatal("a pending unlink without a billing account was accepted before the migration")
	}
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, oldInsert, org2); err != nil {
		t.Fatalf("insert with the previous column list: %v", err)
	}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO billing_pending_unlinks (organization_id, create_time, next_attempt_time) VALUES ($1, now(), now())`, org3); err != nil {
		t.Fatalf("insert without a billing account: %v", err)
	}
	for org, want := range map[string]string{org1: account, org2: account, org3: ""} {
		var got *string
		var attempts int
		if err := d.Pool.QueryRow(ctx, "SELECT billing_account_id::text, attempts FROM billing_pending_unlinks WHERE organization_id = $1", org).Scan(&got, &attempts); err != nil {
			t.Fatal(err)
		}
		if (want == "") != (got == nil) || (got != nil && *got != want) {
			t.Fatalf("billing account of %s = %v, want %q", org, got, want)
		}
		if want != "" && attempts != 3 {
			t.Fatalf("attempts of %s = %d, want 3", org, attempts)
		}
	}
}

// sandboxTTLMigration is the version of 0011_sandbox_ttl_nanoseconds.sql.
const sandboxTTLMigration = 11

// TestSandboxTTLMigrationKeepsMillisecondRows upgrades a database at the
// schema of migration 0010 that holds a sandbox with millisecond TTLs, and
// checks that the row keeps its values (the nanosecond columns are NULL, so
// readers use COALESCE(ns, ms * 1000000)), that the previous release's
// column list still inserts rows, and that a row can carry both columns.
func TestSandboxTTLMigrationKeepsMillisecondRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, sandboxTTLMigration-1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const org = "018f0000-0000-7000-8000-0000000000d1"
	const device = "018f0000-0000-7000-8000-0000000000d2"
	if _, err := d.Pool.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", org); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, insertInventoryDevice, device, org, int16(1)); err != nil {
		t.Fatal(err)
	}
	const oldInsert = `INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
		guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, max_deadline, created_by_kind, created_by_id, create_time)
		VALUES ($1, $2, $3, 2, 1, 512, 1, 1, 1, 1, 1, 90000, 3600500, now() + interval '1 hour', 1, 'alice', now())`
	const before, after = "018f0000-0000-7000-8000-0000000000e1", "018f0000-0000-7000-8000-0000000000e2"
	if _, err := d.Pool.Exec(ctx, oldInsert, before, org, device); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	// The previous release keeps serving during a rolling deployment.
	if _, err := d.Pool.Exec(ctx, oldInsert, after, org, device); err != nil {
		t.Fatalf("insert with the previous column list: %v", err)
	}
	if _, err := d.Pool.Exec(ctx, "UPDATE sandboxes SET idle_ttl_ns = 1500007, max_ttl_ns = 3600500000001 WHERE sandbox_id = $1", after); err != nil {
		t.Fatalf("store exact TTLs: %v", err)
	}
	const read = `SELECT COALESCE(idle_ttl_ns, idle_ttl_ms * 1000000), COALESCE(max_ttl_ns, max_ttl_ms * 1000000), idle_ttl_ns IS NULL
		FROM sandboxes WHERE sandbox_id = $1`
	for _, tc := range []struct {
		id        string
		idle, max int64
		legacy    bool
	}{
		{before, 90_000_000_000, 3_600_500_000_000, true},
		{after, 1_500_007, 3_600_500_000_001, false},
	} {
		var idle, maxTTL int64
		var legacy bool
		if err := d.Pool.QueryRow(ctx, read, tc.id).Scan(&idle, &maxTTL, &legacy); err != nil {
			t.Fatal(err)
		}
		if idle != tc.idle || maxTTL != tc.max || legacy != tc.legacy {
			t.Fatalf("sandbox %s = %d %d legacy=%v, want %d %d legacy=%v", tc.id, idle, maxTTL, legacy, tc.idle, tc.max, tc.legacy)
		}
	}
}

// exportVerificationMigration is the version of
// 0013_snapshot_export_verification.sql.
const exportVerificationMigration = 13

// TestExportVerificationMigrationKeepsExportedRows upgrades a database at the
// schema of migration 0012 that holds an EXPORTED snapshot and checks that
// the row is unverified without a verification time (the verifier schedules
// it), that the previous release's statements, which know neither column,
// still insert snapshots and mark them EXPORTED, and that the columns accept
// the values of the new release.
func TestExportVerificationMigrationKeepsExportedRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, exportVerificationMigration-1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const org = "018f0000-0000-7000-8000-0000000000d1"
	const before, after = "018f0000-0000-7000-8000-0000000000e1", "018f0000-0000-7000-8000-0000000000e2"
	if _, err := d.Pool.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", org); err != nil {
		t.Fatal(err)
	}
	const oldInsert = `INSERT INTO snapshots (snapshot_id, organization_id, source_sandbox_id, state, export_state, guest_os, host_os, arch,
		vcpu_count, memory_mib, disk_gib, network_mode, created_by_kind, created_by_id, create_time)
		VALUES ($1, $2, $1, 1, 3, 1, 1, 1, 1, 512, 8, 1, 1, 'u', now())`
	if _, err := d.Pool.Exec(ctx, oldInsert, before, org); err != nil {
		t.Fatal(err)
	}
	if err := d.MigrateUpTo(ctx, testenv.Discard(), exportVerificationMigration); err != nil {
		t.Fatalf("apply export verification migration: %v", err)
	}
	checkUnverified := func(id string) {
		t.Helper()
		var verified bool
		var verifyAfter *time.Time
		if err := d.Pool.QueryRow(ctx, "SELECT export_verified, export_verify_after FROM snapshots WHERE snapshot_id = $1", id).Scan(&verified, &verifyAfter); err != nil {
			t.Fatal(err)
		}
		if verified || verifyAfter != nil {
			t.Fatalf("snapshot %s = verified %v, verify_after %v, want unverified without a time", id, verified, verifyAfter)
		}
	}
	checkUnverified(before)

	// The previous release keeps serving during a rolling deployment: it
	// inserts and exports snapshots without the new columns.
	if _, err := d.Pool.Exec(ctx, oldInsert, after, org); err != nil {
		t.Fatalf("insert with the previous column list: %v", err)
	}
	if _, err := d.Pool.Exec(ctx, "UPDATE snapshots SET export_state = 2 WHERE snapshot_id = $1", after); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, "UPDATE snapshots SET export_state = 3 WHERE snapshot_id = $1", after); err != nil {
		t.Fatalf("export with the previous statement: %v", err)
	}
	checkUnverified(after)
	if _, err := d.Pool.Exec(ctx, "UPDATE snapshots SET export_verified = true, export_verify_after = now() WHERE snapshot_id = $1", after); err != nil {
		t.Fatalf("store the verification: %v", err)
	}
}

// pendingUnlinkGuardMigration is the version of
// 0014_billing_pending_unlink_guard.sql.
const pendingUnlinkGuardMigration = 14

// TestPendingUnlinkGuardMigrationKeepsRows upgrades a database at the schema
// of migration 0013 that holds a pending unlink, and checks that the row has
// no guard, that the previous release's column list still writes rows
// without one, and that the column accepts a guard time.
func TestPendingUnlinkGuardMigrationKeepsRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, pendingUnlinkGuardMigration-1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const oldInsert = `INSERT INTO billing_pending_unlinks (organization_id, billing_account_id, create_time, attempts, next_attempt_time)
		VALUES ($1, '018f0000-0000-7000-8000-0000000000b1', now(), 4, now())`
	org1, org2 := "018f0000-0000-7000-8000-0000000000d1", "018f0000-0000-7000-8000-0000000000d2"
	if _, err := d.Pool.Exec(ctx, oldInsert, org1); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	// The previous release keeps serving during a rolling deployment.
	if _, err := d.Pool.Exec(ctx, oldInsert, org2); err != nil {
		t.Fatalf("insert with the previous column list: %v", err)
	}
	for _, org := range []string{org1, org2} {
		var attempts int
		var guard *time.Time
		if err := d.Pool.QueryRow(ctx, "SELECT attempts, unlink_not_before FROM billing_pending_unlinks WHERE organization_id = $1", org).Scan(&attempts, &guard); err != nil {
			t.Fatal(err)
		}
		if attempts != 4 || guard != nil {
			t.Fatalf("pending unlink %s = %d attempts, guard %v, want 4 without a guard", org, attempts, guard)
		}
	}
	if _, err := d.Pool.Exec(ctx, "UPDATE billing_pending_unlinks SET unlink_not_before = now() + interval '30 seconds' WHERE organization_id = $1", org1); err != nil {
		t.Fatalf("store the guard: %v", err)
	}
}

// flushReceiptMigration is the version of
// 0015_billing_usage_flush_receipts.sql.
const flushReceiptMigration = 15

// TestFlushReceiptMigrationKeepsUsageRows upgrades a database at the schema
// of migration 0014 that holds counters and a sealed outbox row, and checks
// that they survive, that the receipt table starts empty and that the
// counter write of the previous release, which uses no receipt, still works.
func TestFlushReceiptMigrationKeepsUsageRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, flushReceiptMigration-1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const org = "018f0000-0000-7000-8000-0000000000e1"
	window := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	if _, err := d.Pool.Exec(ctx, "INSERT INTO usage_counters (organization_id, meter, window_start, quantity) VALUES ($1, 1, $2, 7)", org, window); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO usage_outbox (organization_id, meter, window_start, quantity, amount_usd_micros, seal_time, next_attempt_time)
		VALUES ($1, 1, $2, 5, 23, $2, $2)`, org, window.Add(-5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	var counter, sealed, charge, receipts int64
	if err := d.Pool.QueryRow(ctx, "SELECT quantity FROM usage_counters WHERE organization_id = $1", org).Scan(&counter); err != nil {
		t.Fatal(err)
	}
	if err := d.Pool.QueryRow(ctx, "SELECT quantity, amount_usd_micros FROM usage_outbox WHERE organization_id = $1", org).Scan(&sealed, &charge); err != nil {
		t.Fatal(err)
	}
	if err := d.Pool.QueryRow(ctx, "SELECT count(*) FROM usage_flush_receipts").Scan(&receipts); err != nil {
		t.Fatal(err)
	}
	if counter != 7 || sealed != 5 || charge != 23 || receipts != 0 {
		t.Fatalf("after the upgrade: counter %d, outbox %d, amount %d, receipts %d; want 7, 5, 23, 0", counter, sealed, charge, receipts)
	}
	// The previous release adds to the counters without a receipt.
	if _, err := d.Pool.Exec(ctx, `INSERT INTO usage_counters (organization_id, meter, window_start, quantity) VALUES ($1, 1, $2, 2)
		ON CONFLICT (organization_id, meter, window_start) DO UPDATE SET quantity = usage_counters.quantity + EXCLUDED.quantity`, org, window); err != nil {
		t.Fatalf("counter write of the previous release: %v", err)
	}
	if err := d.Pool.QueryRow(ctx, "SELECT quantity FROM usage_counters WHERE organization_id = $1", org).Scan(&counter); err != nil || counter != 9 {
		t.Fatalf("counter = %d, %v; want 9", counter, err)
	}
	// A receipt ID is unique.
	const insertReceipt = "INSERT INTO usage_flush_receipts (batch_id, create_time) VALUES ('018f0000-0000-7000-8000-0000000000f1', now())"
	if _, err := d.Pool.Exec(ctx, insertReceipt); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, insertReceipt); err == nil {
		t.Fatal("a second receipt with the same batch ID was accepted")
	}
}

func TestSandboxTTLMigrationKeepsLegacyDeadlines(t *testing.T) {
	t.Parallel()
	const previousVersion = 22
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, previousVersion))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const org = "018f0000-0000-7000-8000-0000000000d1"
	const device = "018f0000-0000-7000-8000-0000000000d2"
	const before = "018f0000-0000-7000-8000-0000000000e1"
	const after = "018f0000-0000-7000-8000-0000000000e2"
	const oldInsert = `INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
		guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, idle_ttl_ns, max_ttl_ns, idle_deadline, max_deadline, created_by_kind, created_by_id, create_time)
		VALUES ($1, $2, $3, 2, 1, 512, 1, 1, 1, 1, 1, 90000, 3600500, 90000000000, 3600500000000, $4, $5, 1, 'alice', $6)`
	created := time.Date(2026, 11, 29, 0, 0, 0, 123456000, time.UTC)
	idle, maxDeadline := created.Add(90*time.Second), created.Add(3600500*time.Millisecond)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', $2)", org, created)
	exec(insertInventoryDevice, device, org, int16(1))
	exec(oldInsert, before, org, device, idle, maxDeadline, created)
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	exec(oldInsert, after, org, device, idle, maxDeadline, created)
	for _, id := range []string{before, after} {
		var gotCreated, gotIdle, gotMax time.Time
		var createdRemainder, idleRemainder, maxRemainder int16
		if err := d.Pool.QueryRow(ctx, `SELECT create_time, create_time_ns_remainder, idle_deadline, idle_deadline_ns_remainder,
			max_deadline, max_deadline_ns_remainder FROM sandboxes WHERE sandbox_id = $1`, id).
			Scan(&gotCreated, &createdRemainder, &gotIdle, &idleRemainder, &gotMax, &maxRemainder); err != nil {
			t.Fatal(err)
		}
		if !gotCreated.Equal(created) || !gotIdle.Equal(idle) || !gotMax.Equal(maxDeadline) ||
			createdRemainder != 0 || idleRemainder != 0 || maxRemainder != 0 {
			t.Fatalf("legacy sandbox %s changed its deadlines or gained a nanosecond remainder", id)
		}
	}

	exec("UPDATE sandboxes SET idle_deadline_ns_remainder = 777 WHERE sandbox_id = $1", after)
	// The old writer reports a deadline in the same microsecond. The old
	// nanosecond remainder must not be attached to that report.
	exec("UPDATE sandboxes SET idle_deadline = COALESCE($2, idle_deadline) WHERE sandbox_id = $1", after, idle)
	var idleRemainder int16
	if err := d.Pool.QueryRow(ctx, "SELECT idle_deadline_ns_remainder FROM sandboxes WHERE sandbox_id = $1", after).Scan(&idleRemainder); err != nil {
		t.Fatal(err)
	}
	if idleRemainder != 0 {
		t.Fatalf("legacy idle update kept nanosecond remainder %d", idleRemainder)
	}
}

// TestSandboxOptionalMaxTTLMigration checks that existing rows and the inserts
// of the previous release keep their maximum lifetime.
func TestSandboxOptionalMaxTTLMigration(t *testing.T) {
	t.Parallel()
	const previousVersion = 30
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, previousVersion))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const org = "018f0000-0000-7000-8000-0000000000d1"
	const device = "018f0000-0000-7000-8000-0000000000d2"
	const before = "018f0000-0000-7000-8000-0000000000e1"
	const after = "018f0000-0000-7000-8000-0000000000e2"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	const oldInsert = `INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
		guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, idle_ttl_ns, max_ttl_ns, max_deadline, created_by_kind, created_by_id, create_time)
		VALUES ($1, $2, $3, 2, 1, 512, 1, 1, 1, 1, 1, 90000, 3600500, 90000000000, 3600500000001, now() + interval '1 hour', 1, 'alice', now())`
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", org)
	exec(insertInventoryDevice, device, org, int16(1))
	exec(oldInsert, before, org, device)
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	exec(oldInsert, after, org, device)
	for _, id := range []string{before, after} {
		var noMaxTTL bool
		var maxNs int64
		if err := d.Pool.QueryRow(ctx, "SELECT no_max_ttl, max_ttl_ns FROM sandboxes WHERE sandbox_id = $1", id).Scan(&noMaxTTL, &maxNs); err != nil {
			t.Fatal(err)
		}
		if noMaxTTL || maxNs != 3600500000001 {
			t.Fatalf("sandbox %s: no_max_ttl %v, max_ttl_ns %d, want a kept maximum lifetime", id, noMaxTTL, maxNs)
		}
	}
}

// TestMemoryStatePauseMigration checks that existing rows and the inserts of
// the previous release count as sandboxes with a VM, and that a resume command
// reserves the resources of one sandbox only.
func TestMemoryStatePauseMigration(t *testing.T) {
	t.Parallel()
	const previousVersion = 31
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, previousVersion))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const org = "018f0000-0000-7000-8000-0000000000d1"
	const device = "018f0000-0000-7000-8000-0000000000d2"
	const before = "018f0000-0000-7000-8000-0000000000e1"
	const after = "018f0000-0000-7000-8000-0000000000e2"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	const oldInsert = `INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
		guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, idle_ttl_ns, max_ttl_ns, max_deadline, created_by_kind, created_by_id, create_time)
		VALUES ($1, $2, $3, 3, 1, 512, 1, 1, 1, 1, 1, 90000, 3600500, 90000000000, 3600500000001, now() + interval '1 hour', 1, 'alice', now())`
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", org)
	exec(insertInventoryDevice, device, org, int16(1))
	exec(oldInsert, before, org, device)
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	exec(oldInsert, after, org, device)
	var saved int
	if err := d.Pool.QueryRow(ctx, "SELECT count(*) FROM sandboxes WHERE memory_state_saved OR resume_reservation_command_ids <> '{}'").Scan(&saved); err != nil || saved != 0 {
		t.Fatalf("rows with a saved state or a reservation = %d, %v, want none", saved, err)
	}
}

// exportOwnerClaimGuardMigration is the version of
// 0026_snapshot_export_owner_claim_guard.sql.
const exportOwnerClaimGuardMigration = 26

// TestExportOwnerClaimGuardMigration upgrades a database at the schema of
// migration 0025 that holds failed export attempts owned by an imported
// copy's device B, and checks the claim statements of both writers on the
// migrated schema. The statement of a release from before export_device_id
// changes the claim only, so the owner must follow the attempt to the device
// that holds the original (A). The current statement assigns the owner with
// a marker and keeps it, also when it re-selects the owner of the failed
// attempt.
func TestExportOwnerClaimGuardMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, exportOwnerClaimGuardMigration-1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const (
		org      = "018f0000-0000-7000-8000-0000000000d1"
		devA     = "018f0000-0000-7000-8000-0000000000a1"
		devB     = "018f0000-0000-7000-8000-0000000000b1"
		devC     = "018f0000-0000-7000-8000-0000000000c1"
		legacy   = "018f0000-0000-7000-8000-0000000000e1"
		control  = "018f0000-0000-7000-8000-0000000000e2"
		detached = "018f0000-0000-7000-8000-0000000000e3"
		reselect = "018f0000-0000-7000-8000-0000000000e4"
		moved    = "018f0000-0000-7000-8000-0000000000e5"
		onA      = "018f0000-0000-7000-8000-0000000000e6"
		oldCmd   = "018f0000-0000-7000-8000-0000000000f1"
		oldChan  = "018f0000-0000-7000-8000-0000000000f2"
		newCmd   = "018f0000-0000-7000-8000-0000000000f3"
		newChan  = "018f0000-0000-7000-8000-0000000000f4"
	)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", org)
	// The state after the first attempt ran on B and failed (export_state 4).
	// A NULL original device means that A was removed.
	seed := func(id, original string) {
		t.Helper()
		var originalArg any
		if original != "" {
			originalArg = original
		}
		exec(`INSERT INTO snapshots (snapshot_id, organization_id, source_sandbox_id, device_id, state, export_state, guest_os, host_os, arch,
			vcpu_count, memory_mib, disk_gib, network_mode, created_by_kind, created_by_id, create_time, export_command_id, export_channel_id, export_device_id)
			VALUES ($1, $2, $1, $3, 1, 4, 1, 1, 1, 1, 512, 8, 1, 1, 'u', now(), $4, $5, $6)`, id, org, originalArg, oldCmd, oldChan, devB)
	}
	for _, id := range []string{legacy, control, reselect, moved, onA} {
		seed(id, devA)
	}
	seed(detached, "")
	if err := d.MigrateUpTo(ctx, testenv.Discard(), exportOwnerClaimGuardMigration); err != nil {
		t.Fatalf("apply export owner claim guard migration: %v", err)
	}
	owner := func(id string) (device, marker string) {
		t.Helper()
		if err := d.Pool.QueryRow(ctx, "SELECT COALESCE(export_device_id::text, ''), COALESCE(export_owner_command_id::text, '') FROM snapshots WHERE snapshot_id = $1", id).Scan(&device, &marker); err != nil {
			t.Fatal(err)
		}
		return device, marker
	}
	wantOwner := func(id, wantDevice, wantMarker string) {
		t.Helper()
		if gotDevice, gotMarker := owner(id); gotDevice != wantDevice || gotMarker != wantMarker {
			t.Fatalf("snapshot %s owner = (%q, marker %q), want (%q, marker %q)", id, gotDevice, gotMarker, wantDevice, wantMarker)
		}
	}
	// The backfill marks the owner of an existing attempt as assigned.
	wantOwner(legacy, devB, oldCmd)

	// The claim of the previous release (879995018933d7bb6651e215c2024e9c872b5d0b):
	// it sets the state, the part size, the command and the channel only.
	const legacyClaim = `UPDATE snapshots SET export_state = $2, export_part_size_bytes = $3, export_command_id = $4, export_channel_id = $5
		WHERE snapshot_id = $1`
	// The claim of the current release: the owner and its marker.
	const currentClaim = `UPDATE snapshots SET export_state = $2, export_part_size_bytes = $3, export_command_id = $4, export_channel_id = $5, export_device_id = $6, export_owner_command_id = $4
		WHERE snapshot_id = $1`
	// The claim of the release between migrations 0024 and 0026: the owner
	// without a marker.
	const unmarkedClaim = `UPDATE snapshots SET export_state = $2, export_part_size_bytes = $3, export_command_id = $4, export_channel_id = $5, export_device_id = $6
		WHERE snapshot_id = $1`

	// The legacy claim on A moves the owner to the device that holds the
	// original, so the owner is no longer the device of the failed attempt.
	exec(legacyClaim, legacy, 2, 1<<20, newCmd, newChan)
	wantOwner(legacy, devA, oldCmd)
	// A later update that ends the attempt does not touch the owner.
	exec("UPDATE snapshots SET export_state = 4 WHERE snapshot_id = $1", legacy)
	wantOwner(legacy, devA, oldCmd)

	// A legacy claim on a snapshot whose original is gone leaves no owner:
	// the server falls back to snapshots.device_id, as it does for old rows.
	exec(legacyClaim, detached, 2, 1<<20, newCmd, newChan)
	wantOwner(detached, "", oldCmd)

	// Controls. The current claim on the surviving copy B keeps B, also
	// when the failed attempt already named B.
	exec(currentClaim, control, 2, 1<<20, newCmd, newChan, devB)
	wantOwner(control, devB, newCmd)
	exec("UPDATE snapshots SET export_state = 4 WHERE snapshot_id = $1", control)
	const secondCmd = "018f0000-0000-7000-8000-0000000000f5"
	exec(currentClaim, control, 2, 1<<20, secondCmd, newChan, devB)
	wantOwner(control, devB, secondCmd)
	exec(currentClaim, reselect, 2, 1<<20, newCmd, newChan, devB)
	wantOwner(reselect, devB, newCmd)
	// The current claim on the original's device assigns A.
	exec(currentClaim, onA, 2, 1<<20, newCmd, newChan, devA)
	wantOwner(onA, devA, newCmd)
	// A claim that changes the owner without a marker is explicit as well.
	exec(unmarkedClaim, moved, 2, 1<<20, newCmd, newChan, devC)
	wantOwner(moved, devC, oldCmd)
	// A repeat of the legacy claim after the current claim still resets.
	exec("UPDATE snapshots SET export_state = 4 WHERE snapshot_id = $1", control)
	exec(legacyClaim, control, 2, 1<<20, newCmd, "018f0000-0000-7000-8000-0000000000f6")
	wantOwner(control, devA, secondCmd)
}

// TestExportOwnerExplicitClaimMigration upgrades a database that holds failed
// export attempts owned by an imported copy's device B and checks the claim
// statements on the migrated schema. A release from between migrations 0024
// and 0026 assigns the owner device without a marker, also when it selects B
// again. That claim must keep B, although the value of export_device_id does
// not change. The upgrade starts before the marker exists (0025), where the
// backfill of migration 0026 writes it, and at the schema of migration 0026.
func TestExportOwnerExplicitClaimMigration(t *testing.T) {
	t.Parallel()
	for name, from := range map[string]int64{
		"from 0025": exportOwnerClaimGuardMigration - 1,
		"from 0026": exportOwnerClaimGuardMigration,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testExportOwnerExplicitClaimMigration(t, from)
		})
	}
}

func testExportOwnerExplicitClaimMigration(t *testing.T, from int64) {
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, from))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const (
		org       = "018f0000-0000-7000-8000-0000000000d1"
		devA      = "018f0000-0000-7000-8000-0000000000a1"
		devB      = "018f0000-0000-7000-8000-0000000000b1"
		devC      = "018f0000-0000-7000-8000-0000000000c1"
		detached  = "018f0000-0000-7000-8000-0000000000e1"
		moved     = "018f0000-0000-7000-8000-0000000000e2"
		marked    = "018f0000-0000-7000-8000-0000000000e3"
		omitted   = "018f0000-0000-7000-8000-0000000000e4"
		omittedOn = "018f0000-0000-7000-8000-0000000000e5"
		stateOnly = "018f0000-0000-7000-8000-0000000000e6"
		onA       = "018f0000-0000-7000-8000-0000000000e7"
		oldCmd    = "018f0000-0000-7000-8000-0000000000f1"
		oldChan   = "018f0000-0000-7000-8000-0000000000f2"
		newCmd    = "018f0000-0000-7000-8000-0000000000f3"
		newChan   = "018f0000-0000-7000-8000-0000000000f4"
	)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", org)
	// The state after the current release ran the first attempt on B and it
	// failed (export_state 4). A NULL original device means that A was removed.
	seed := func(id, original string) {
		t.Helper()
		var originalArg any
		if original != "" {
			originalArg = original
		}
		exec(`INSERT INTO snapshots (snapshot_id, organization_id, source_sandbox_id, device_id, state, export_state, guest_os, host_os, arch,
			vcpu_count, memory_mib, disk_gib, network_mode, created_by_kind, created_by_id, create_time, export_command_id, export_channel_id, export_device_id)
			VALUES ($1, $2, $1, $3, 1, 4, 1, 1, 1, 1, 512, 8, 1, 1, 'u', now(), $4, $5, $6)`, id, org, originalArg, oldCmd, oldChan, devB)
		if from >= exportOwnerClaimGuardMigration {
			exec("UPDATE snapshots SET export_owner_command_id = export_command_id WHERE snapshot_id = $1", id)
		}
	}
	for _, id := range []string{detached, moved, marked, omitted} {
		seed(id, "")
	}
	seed(omittedOn, devA)
	seed(onA, devA)
	seed(stateOnly, "")
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatalf("upgrade from migration %d: %v", from, err)
	}
	wantOwner := func(id, wantDevice, wantMarker string) {
		t.Helper()
		var device, marker string
		if err := d.Pool.QueryRow(ctx, "SELECT COALESCE(export_device_id::text, ''), COALESCE(export_owner_command_id::text, '') FROM snapshots WHERE snapshot_id = $1", id).Scan(&device, &marker); err != nil {
			t.Fatal(err)
		}
		if device != wantDevice || marker != wantMarker {
			t.Fatalf("snapshot %s owner = (%q, marker %q), want (%q, marker %q)", id, device, marker, wantDevice, wantMarker)
		}
	}
	// The migration does not change existing rows.
	wantOwner(detached, devB, oldCmd)

	// The claim of the release from git revision
	// 926b757925982739003b2c3b2812e89c3ad58730: the owner without a marker.
	const unmarkedClaim = `UPDATE snapshots SET export_state = $2, export_part_size_bytes = $3, export_command_id = $4, export_channel_id = $5, export_device_id = $6
		WHERE snapshot_id = $1`
	// The claim of the release from before export_device_id.
	const omittingClaim = `UPDATE snapshots SET export_state = $2, export_part_size_bytes = $3, export_command_id = $4, export_channel_id = $5
		WHERE snapshot_id = $1`
	// The claim of the current release: the owner and its marker.
	const markedClaim = `UPDATE snapshots SET export_state = $2, export_part_size_bytes = $3, export_command_id = $4, export_channel_id = $5, export_device_id = $6, export_owner_command_id = $4
		WHERE snapshot_id = $1`

	// The retry on the same copy B keeps B and marks the new attempt.
	exec(unmarkedClaim, detached, 2, 1<<20, newCmd, newChan, devB)
	wantOwner(detached, devB, newCmd)
	// The same applies while A still holds the original.
	exec(unmarkedClaim, onA, 2, 1<<20, newCmd, newChan, devB)
	wantOwner(onA, devB, newCmd)
	// A claim on another copy keeps its explicit owner, as before.
	exec(unmarkedClaim, moved, 2, 1<<20, newCmd, newChan, devC)
	wantOwner(moved, devC, oldCmd)
	exec(markedClaim, marked, 2, 1<<20, newCmd, newChan, devB)
	wantOwner(marked, devB, newCmd)
	// A claim that omits the owner column still resets to the original.
	exec(omittingClaim, omitted, 2, 1<<20, newCmd, newChan)
	wantOwner(omitted, "", oldCmd)
	exec(omittingClaim, omittedOn, 2, 1<<20, newCmd, newChan)
	wantOwner(omittedOn, devA, oldCmd)
	// An update that changes the export state only leaves the owner alone.
	exec("UPDATE snapshots SET export_state = 2 WHERE snapshot_id = $1", stateOnly)
	wantOwner(stateOnly, devB, oldCmd)
	// An assignment of the owner outside a claim does not set a marker.
	exec("UPDATE snapshots SET export_device_id = $2 WHERE snapshot_id = $1", stateOnly, devB)
	wantOwner(stateOnly, devB, oldCmd)
}
