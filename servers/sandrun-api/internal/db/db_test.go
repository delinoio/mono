// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/internal/dbtesturl"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
)

func TestOpenInvalidDatabaseURL(t *testing.T) {
	database, err := db.Open(t.Context(), "postgres://[")
	if database != nil {
		database.Close()
		t.Fatal("Open returned a database for an invalid URL")
	}

	const want = "parse database url: invalid connection string"
	if err == nil || err.Error() != want {
		t.Fatalf("Open error = %v, want %q", err, want)
	}
	if errors.Unwrap(err) != nil {
		t.Fatal("Open error wraps the parser error")
	}
}

func TestOpenDatabaseURLSessionAffinity(t *testing.T) {
	// Unrelated PostgreSQL service settings must not change the URL checks.
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", filepath.Join(t.TempDir(), "absent-pg-service.conf"))
	const prefix = "postgres://sandrun:fixture-password@"
	const suffix = "/sandrun?sslmode=disable"
	const pooledError = "DATABASE_URL requires a session-preserving PostgreSQL endpoint unless DIRECT_DATABASE_URL is set (use the PlanetScale direct primary endpoint on port 5432)"
	const directPooledError = "DIRECT_DATABASE_URL requires a session-preserving PostgreSQL endpoint (use the PlanetScale direct primary endpoint on port 5432)"
	const pooledEndpoint = "example.horizon.psdb.cloud:6432"
	for _, tc := range []struct {
		name     string
		endpoint string
		direct   string
		want     string
	}{
		{name: "pooled primary", endpoint: pooledEndpoint, want: pooledError},
		{name: "pooled fallback", endpoint: "127.0.0.1:5432,example.horizon.psdb.cloud:6432", want: pooledError},
		{name: "uppercase absolute hostname", endpoint: "EXAMPLE.HORIZON.PSDB.CLOUD.:6432", want: pooledError},
		{name: "direct PlanetScale", endpoint: "example.horizon.psdb.cloud:5432"},
		{name: "direct loopback", endpoint: "127.0.0.1:5432"},
		{name: "different DNS label", endpoint: "example.otherpsdb.cloud:6432"},
		{name: "different DNS suffix", endpoint: "example.psdb.cloud.invalid:6432"},
		{name: "pooled primary with direct URL", endpoint: pooledEndpoint, direct: "example.horizon.psdb.cloud:5432"},
		{name: "pooled direct URL", endpoint: pooledEndpoint, direct: pooledEndpoint, want: directPooledError},
		{name: "pooled direct URL fallback", endpoint: "127.0.0.1:5432", direct: "127.0.0.1:5432,example.horizon.psdb.cloud:6432", want: directPooledError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A canceled context keeps accepted endpoints from reaching the network.
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			direct := ""
			if tc.direct != "" {
				direct = prefix + tc.direct + suffix
			}
			database, err := db.OpenWithDirect(ctx, prefix+tc.endpoint+suffix, direct)
			if database != nil {
				database.Close()
				t.Fatal("OpenWithDirect returned a database with a canceled context")
			}
			if tc.want != "" {
				if err == nil || err.Error() != tc.want {
					t.Fatalf("OpenWithDirect error = %v, want %q", err, tc.want)
				}
			} else if !errors.Is(err, context.Canceled) {
				t.Fatalf("OpenWithDirect error = %v, want context canceled", err)
			}
		})
	}
}

func TestOpenWithDirectRejectsMalformedDirectURL(t *testing.T) {
	database, err := db.OpenWithDirect(t.Context(), "postgres://sandrun@127.0.0.1:1/sandrun",
		"postgres://sandrun:fixture-password@127.0.0.1:badport/sandrun")
	if database != nil {
		database.Close()
		t.Fatal("OpenWithDirect returned a database for a malformed direct URL")
	}
	const want = "parse direct database url: invalid connection string"
	if err == nil || err.Error() != want {
		t.Fatalf("OpenWithDirect error = %v, want %q", err, want)
	}
	if errors.Unwrap(err) != nil {
		t.Fatal("OpenWithDirect error wraps the parser error")
	}
}

func TestOpenRejectsNonPositiveHealthCheckPeriod(t *testing.T) {
	// Unrelated PostgreSQL service settings must not change the URL checks.
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", filepath.Join(t.TempDir(), "absent-pg-service.conf"))

	const want = "DATABASE_URL pool_health_check_period must be greater than zero"
	for _, period := range []string{"0", "0s", "-1s", "-1m"} {
		t.Run(period, func(t *testing.T) {
			// pgxpool panics in a background goroutine when it starts the health
			// check with such a period, so a regression crashes the test binary.
			url := "postgres://sandrun:fixture-password@127.0.0.1:1/sandrun?sslmode=disable&connect_timeout=1&pool_health_check_period=" + period
			database, err := db.Open(t.Context(), url)
			if database != nil {
				database.Close()
				t.Fatal("Open returned a database for a non-positive health check period")
			}
			if err == nil || err.Error() != want {
				t.Fatalf("Open error = %v, want %q", err, want)
			}
			if errors.Unwrap(err) != nil {
				t.Error("Open error wraps the parser error")
			}
			if strings.Contains(err.Error(), "fixture-password") || strings.Contains(err.Error(), "127.0.0.1") {
				t.Errorf("error %q contains the URL", err)
			}
		})
	}
}

func TestOpenKeepsPositiveAndDefaultHealthCheckPeriod(t *testing.T) {
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", filepath.Join(t.TempDir(), "absent-pg-service.conf"))

	const base = "postgres://sandrun:fixture-password@127.0.0.1:1/sandrun?sslmode=disable&connect_timeout=1"
	for _, tc := range []struct{ name, params string }{
		{"default", ""},
		{"positive", "&pool_health_check_period=30s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Nothing listens on the port, so a valid period reaches the connection
			// check after the pool creation that the period must not block.
			database, err := db.Open(t.Context(), base+tc.params)
			if database != nil {
				database.Close()
				t.Fatal("Open returned a database for an unreachable endpoint")
			}
			if err == nil || !strings.HasPrefix(err.Error(), "ping database") {
				t.Fatalf("Open error = %v, want a ping database error", err)
			}
		})
	}
}

func TestOpenWithDirectIgnoresDirectHealthCheckPeriod(t *testing.T) {
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", filepath.Join(t.TempDir(), "absent-pg-service.conf"))

	// The direct URL opens no pool, so its pool options do not start a health
	// check; the unreachable pool endpoint fails the connection check instead.
	const base = "postgres://sandrun:fixture-password@127.0.0.1:1/sandrun?sslmode=disable&connect_timeout=1"
	database, err := db.OpenWithDirect(t.Context(), base, base+"&pool_health_check_period=0s")
	if database != nil {
		database.Close()
		t.Fatal("OpenWithDirect returned a database for an unreachable endpoint")
	}
	if err == nil || !strings.HasPrefix(err.Error(), "ping database") {
		t.Fatalf("OpenWithDirect error = %v, want a ping database error", err)
	}
}

// withApplicationName returns databaseURL with the application_name option.
func withApplicationName(databaseURL, name string) string {
	return dbtesturl.AppendParams(databaseURL, "application_name="+name)
}

func TestWithApplicationName(t *testing.T) {
	const base = "postgres://fixture@127.0.0.1:1/postgres"
	for _, tc := range []struct {
		name, url, want string
	}{
		{"no query", base, base + "?application_name=probe"},
		{"trailing question mark", base + "?", base + "?application_name=probe"},
		{"populated query", base + "?sslmode=disable", base + "?sslmode=disable&application_name=probe"},
		{"trailing ampersand", base + "?sslmode=disable&", base + "?sslmode=disable&application_name=probe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := withApplicationName(tc.url, "probe")
			if got != tc.want {
				t.Fatalf("URL = %q, want %q", got, tc.want)
			}
			config, err := pgconn.ParseConfig(got)
			if err != nil {
				t.Fatalf("parse fixture URL: %v", err)
			}
			if name := config.RuntimeParams["application_name"]; name != "probe" {
				t.Errorf("application_name = %q, want probe", name)
			}
		})
	}
}

func TestOpenWithDirectUsesDirectURLForSessionsAndMigrations(t *testing.T) {
	// Version 9 needs a quiesced upgrade from an older schema, so start after it.
	const startVersion = 9
	directURL := dbtest.NewURLAtVersion(t, startVersion)
	// The pool gets its own disposable database at the same version, so a
	// Migrate that is routed to the pool changes only a database this test
	// owns and the history assertion below fails.
	poolURL := dbtest.NewURLAtVersion(t, startVersion)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	d, err := db.OpenWithDirect(ctx, withApplicationName(poolURL, "sandrun_pool"), withApplicationName(directURL, "sandrun_direct"))
	if err != nil {
		t.Fatalf("OpenWithDirect() error = %v", err)
	}
	defer d.Close()
	conn, err := d.ConnectSession(ctx)
	if err != nil {
		t.Fatalf("ConnectSession() error = %v", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	for _, tc := range []struct {
		name string
		q    interface {
			QueryRow(context.Context, string, ...any) pgx.Row
		}
		want string
	}{{"pool", d.Pool, "sandrun_pool"}, {"session", conn, "sandrun_direct"}} {
		var got string
		if err := tc.q.QueryRow(ctx, "SELECT current_setting('application_name')").Scan(&got); err != nil {
			t.Fatalf("read %s application_name: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s application_name = %q, want %q", tc.name, got, tc.want)
		}
	}

	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil))); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	const versionQuery = "SELECT max(version_id) FROM goose_db_version WHERE is_applied"
	var directVersion, poolVersion int64
	if err := conn.QueryRow(ctx, versionQuery).Scan(&directVersion); err != nil {
		t.Fatalf("read direct migration version: %v", err)
	}
	if directVersion <= startVersion {
		t.Errorf("direct migration version = %d, want the latest migration", directVersion)
	}
	if err := d.Pool.QueryRow(ctx, versionQuery).Scan(&poolVersion); err != nil {
		t.Fatalf("read pool migration version: %v", err)
	}
	if poolVersion != startVersion {
		t.Errorf("pool migration version = %d, want it unchanged at %d", poolVersion, startVersion)
	}
}

// TestMigrationNames checks the naming convention of the embedded files.
func TestMigrationNames(t *testing.T) {
	names, err := fs.Glob(db.Migrations(), "*.sql")
	if err != nil || len(names) == 0 {
		t.Fatalf("migrations: %v %v", names, err)
	}
	pattern := regexp.MustCompile(`^[0-9]{5}_[a-z0-9_]+\.sql$`)
	for _, name := range names {
		if !pattern.MatchString(name) {
			t.Errorf("%s does not match <5-digit version>_<name>.sql", name)
		}
	}
}

// TestMigrateTwice checks that a second run on a migrated database applies
// nothing and that the core tables exist.
func TestMigrateTwice(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"organizations", "memberships", "invitations", "api_keys", "audit_events", "instance_leases"} {
		var exists bool
		if err := d.Pool.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists); err != nil || !exists {
			t.Errorf("table %s: %v %v", table, exists, err)
		}
	}
}

func TestMigrateLogsCommittedVersionsOnPartialFailure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		maxVersion int64
	}{
		{name: "up"},
		{name: "up to version 11", maxVersion: 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 9))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(d.Close)

			// Migration 10 can commit, but migration 11 tries to add this column.
			if _, err := d.Pool.Exec(ctx, "ALTER TABLE runners ADD COLUMN sponsor_request_id uuid"); err != nil {
				t.Fatalf("create conflicting column: %v", err)
			}

			for run := 1; run <= 2; run++ {
				var logs bytes.Buffer
				logger := slog.New(slog.NewJSONHandler(&logs, nil))
				if tc.maxVersion == 0 {
					err = d.Migrate(ctx, logger)
				} else {
					err = d.MigrateUpTo(ctx, logger, tc.maxVersion)
				}
				var partial *goose.PartialError
				if !errors.As(err, &partial) || errors.Unwrap(err) != partial || partial.Failed.Source.Version != 11 {
					t.Fatalf("run %d: migration error = %v, want wrapped Goose failure at version 11", run, err)
				}
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "42701" {
					t.Fatalf("run %d: migration error = %v, want PostgreSQL duplicate_column", run, err)
				}

				var version int64
				if err := d.Pool.QueryRow(ctx, "SELECT max(version_id) FROM goose_db_version WHERE is_applied").Scan(&version); err != nil {
					t.Fatalf("read migration history: %v", err)
				}
				if version != 10 {
					t.Errorf("run %d: latest committed version = %d, want 10", run, version)
				}

				var versions []int64
				decoder := json.NewDecoder(&logs)
				for decoder.More() {
					var record struct {
						Message string `json:"msg"`
						Version int64  `json:"version"`
					}
					if err := decoder.Decode(&record); err != nil {
						t.Fatalf("decode migration log: %v", err)
					}
					if record.Message == "db_migration_applied" {
						versions = append(versions, record.Version)
					}
				}
				if run == 1 && (len(versions) != 1 || versions[0] != 10) {
					t.Errorf("first run logged migration versions %v, want [10]", versions)
				}
				if run == 2 && len(versions) != 0 {
					t.Errorf("retry logged migration versions %v, want none", versions)
				}
			}
		})
	}
}

func TestMigrateRefusesBeforeAnyUpgradeDDL(t *testing.T) {
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 7))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	if err := d.Migrate(ctx, logger); !errors.Is(err, db.ErrQuiescedV9UpgradeRequired) {
		t.Fatalf("normal migration error = %v, want maintenance refusal", err)
	}
	assertWatchTransactionMigrationPending(t, d, 7)
}

// TestMigrateHistoryCheckRefusalReleasesMigrationLock verifies that the
// cleanup after a refused history check frees the session advisory lock, so
// another migrator can take it right away.
func TestMigrateHistoryCheckRefusalReleasesMigrationLock(t *testing.T) {
	ctx := t.Context()
	url := dbtest.NewURLAtVersion(t, 7)
	d, err := db.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	if err := d.Migrate(ctx, logger); !errors.Is(err, db.ErrQuiescedV9UpgradeRequired) {
		t.Fatalf("normal migration error = %v, want maintenance refusal", err)
	}

	// The test URL accepts pgx pool options such as pool_max_conns. Parse it
	// with the pool parser, which keeps those options out of the startup
	// parameters, and connect with the resulting single-connection config.
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	// Same key as migrationLockID ("sandrun-api" in the db package).
	const migrationLockID int64 = 0x746964652d617069
	var acquired bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", migrationLockID).Scan(&acquired); err != nil {
		t.Fatal(err)
	}
	if !acquired {
		t.Fatal("migration advisory lock is still held after the history check refusal")
	}
}

// TestWatchQueueTransactionMigration runs the production migration over rows
// created with the old trigger and then writes through the old SQL shape.
func TestWatchQueueTransactionMigration(t *testing.T) {
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 8))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_, err = d.Pool.Exec(ctx, `
		INSERT INTO organizations (organization_id, name, create_time)
		VALUES ('00000000-0000-0000-0000-000000000001', 'legacy', now());
		INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key,
			state, priority, queue_time, queue_deadline, create_time, update_time)
		VALUES (gen_random_uuid(), '00000000-0000-0000-0000-000000000001', gen_random_uuid(), 3, 1,
			'legacy', 3, 2, now(), now(), now(), now());
		INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
			idempotency_key, create_request, create_time, update_time)
		VALUES (gen_random_uuid(), '00000000-0000-0000-0000-000000000001', gen_random_uuid(),
			3, 1, 5, gen_random_uuid(), ''::bytea, now(), now());`)
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	// Make the last statement of v9 fail after both ALTER TABLEs, the
	// trigger function change and the first index have run.
	if _, err := d.Pool.Exec(ctx, "CREATE INDEX runners_watch_xact_idx ON organizations (organization_id)"); err != nil {
		t.Fatal(err)
	}
	var pgErr *pgconn.PgError
	if err := d.MigrateQuiescedV9(ctx, logger); !errors.As(err, &pgErr) || pgErr.Code != "42P07" {
		t.Fatalf("quiesced migration error = %v, want duplicate relation", err)
	}
	assertWatchTransactionMigrationPending(t, d, 8)
	if _, err := d.Pool.Exec(ctx, "DROP INDEX runners_watch_xact_idx"); err != nil {
		t.Fatal(err)
	}

	if err := d.MigrateQuiescedV9(ctx, logger); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, logger); err != nil {
		t.Fatal(err)
	}
	var applied int
	if err := d.Pool.QueryRow(ctx, "SELECT count(*) FROM goose_db_version WHERE version_id = 9 AND is_applied").Scan(&applied); err != nil || applied != 1 {
		t.Fatalf("applied v9 records = %d, error = %v, want one record", applied, err)
	}
	var indexed int
	if err := d.Pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema()
		AND (tablename, indexname) IN (('requests', 'requests_watch_xact_idx'), ('runners', 'runners_watch_xact_idx'))
	`).Scan(&indexed); err != nil || indexed != 2 {
		t.Fatalf("v9 watch indexes = %d, error = %v, want two indexes", indexed, err)
	}

	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var xid string
	if err := tx.QueryRow(ctx, "SELECT pg_current_xact_id()::text").Scan(&xid); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"requests", "runners"} {
		var originalSeq int64
		var unstamped bool
		if err := tx.QueryRow(ctx, fmt.Sprintf("SELECT change_seq, watch_xact_id IS NULL FROM %s", table)).Scan(&originalSeq, &unstamped); err != nil {
			t.Fatal(err)
		}
		if !unstamped || originalSeq == 0 {
			t.Fatalf("legacy %s row has sequence %d and unstamped=%t", table, originalSeq, unstamped)
		}
		var seq int64
		var stamp string
		if err := tx.QueryRow(ctx, fmt.Sprintf("UPDATE %s SET update_time = now() RETURNING change_seq, watch_xact_id::text", table)).Scan(&seq, &stamp); err != nil {
			t.Fatal(err)
		}
		if stamp != xid || seq <= originalSeq {
			t.Fatalf("%s write stamped transaction %s and sequence %d, want transaction %s and sequence greater than %d", table, stamp, seq, xid, originalSeq)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func assertWatchTransactionMigrationPending(t *testing.T, d *db.DB, wantVersion int64) {
	t.Helper()
	var version int64
	var columns, records int
	if err := d.Pool.QueryRow(t.Context(), `
		SELECT max(version_id), count(*) FILTER (WHERE version_id = 9),
			(SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
			 AND table_name IN ('requests', 'runners') AND column_name = 'watch_xact_id')
		FROM goose_db_version
	`).Scan(&version, &records, &columns); err != nil || version != wantVersion || records != 0 || columns != 0 {
		t.Fatalf("schema version = %d, v9 records = %d, columns = %d, error = %v, want version %d with v9 pending",
			version, records, columns, err, wantVersion)
	}
}

// TestOrganizationDeletionIntentMigration verifies that existing link
// removal claims keep their original owner after the forward migration.
func TestOrganizationDeletionIntentMigration(t *testing.T) {
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 11))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	const orgID = "00000000-0000-0000-0000-000000000001"
	if _, err := d.Pool.Exec(ctx, `
		INSERT INTO organizations (organization_id, name, create_time)
		VALUES ('00000000-0000-0000-0000-000000000001', 'legacy', now());
		INSERT INTO ownsand_links (organization_id, ownsand_link_id, ownsand_organization_id,
			state, removing, api_key_key_id, api_key_ciphertext, credential_set_time, create_time)
		VALUES ('00000000-0000-0000-0000-000000000001', gen_random_uuid(), gen_random_uuid(),
			1, true, 'fixture', '', now(), now());`); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	var removing bool
	var orgAttempt, linkAttempt *string
	if err := d.Pool.QueryRow(ctx, `
		SELECT l.removing, o.deletion_attempt_id::text, l.organization_deletion_attempt_id::text
		FROM organizations o JOIN ownsand_links l USING (organization_id) WHERE o.organization_id = $1`,
		orgID).Scan(&removing, &orgAttempt, &linkAttempt); err != nil {
		t.Fatal(err)
	}
	if !removing || orgAttempt != nil || linkAttempt != nil {
		t.Fatalf("migration changed a standalone link claim: removing = %v, organization attempt = %v, link attempt = %v", removing, orgAttempt, linkAttempt)
	}
	t.Log("Forward migration preserved the existing standalone link removal claim and left both attempt IDs unset.")
}

// TestRunnerCreateBillingMigration upgrades a database at version 22. A
// runner that exists before the upgrade may have an earlier create that
// committed, so it is uncertain; a runner stored afterwards is not.
func TestRunnerCreateBillingMigration(t *testing.T) {
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 22))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Pool.Exec(ctx, `
		INSERT INTO organizations (organization_id, name, create_time)
		VALUES ('00000000-0000-0000-0000-000000000001', 'legacy', now());
		INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
			idempotency_key, create_request, ownsand_sandbox_id, create_time, update_time)
		VALUES ('00000000-0000-0000-0000-0000000000a1', '00000000-0000-0000-0000-000000000001', gen_random_uuid(),
			3, 1, 1, gen_random_uuid(), ''::bytea, NULL, now(), now()),
			('00000000-0000-0000-0000-0000000000a2', '00000000-0000-0000-0000-000000000001', gen_random_uuid(),
			3, 1, 1, gen_random_uuid(), ''::bytea, gen_random_uuid(), now(), now());`); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `
		INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
			idempotency_key, create_request, create_time, update_time)
		VALUES ('00000000-0000-0000-0000-0000000000a3', '00000000-0000-0000-0000-000000000001', gen_random_uuid(),
			3, 1, 1, gen_random_uuid(), ''::bytea, now(), now())`); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{
		"00000000-0000-0000-0000-0000000000a1": true, "00000000-0000-0000-0000-0000000000a2": true, "00000000-0000-0000-0000-0000000000a3": false,
	} {
		var uncertain bool
		var failures int16
		var retryAfter *time.Time
		if err := d.Pool.QueryRow(ctx, "SELECT create_uncertain, create_billing_failures, create_billing_retry_after FROM runners WHERE runner_id = $1", id).
			Scan(&uncertain, &failures, &retryAfter); err != nil {
			t.Fatal(err)
		}
		if uncertain != want || failures != 0 || retryAfter != nil {
			t.Errorf("runner %s: uncertain = %t, failures = %d, retry after = %v, want uncertain = %t and no billing rejection", id, uncertain, failures, retryAfter, want)
		}
	}
}

// TestMigrationRecordsUTCForAnyTimeZoneOptionCasing checks that goose records
// migration times in UTC although the database URL asks for another time zone
// under a differently cased option name.
func TestMigrationRecordsUTCForAnyTimeZoneOptionCasing(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"timezone", "TimeZone", "TIMEZONE"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			// Version 9 needs a quiesced upgrade from an older schema, so start after it.
			url := dbtest.NewURLAtVersion(t, 9) + "&" + key + "=Pacific/Kiritimati"
			d, err := db.Open(ctx, url)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil))); err != nil {
				t.Fatal(err)
			}
			// goose stores tstamp without a time zone, from now() in the migration
			// session. Pacific/Kiritimati is UTC+14, so a non-UTC session shows as
			// a gap of about 14 hours.
			var gapSeconds float64
			if err := d.Pool.QueryRow(ctx, `SELECT abs(extract(epoch FROM (now() AT TIME ZONE 'UTC') - max(tstamp)))
				FROM goose_db_version WHERE version_id > 9 AND is_applied`).Scan(&gapSeconds); err != nil {
				t.Fatal(err)
			}
			if gapSeconds > 600 {
				t.Errorf("latest migration time differs from UTC now by %.0f s, want under 600 s", gapSeconds)
			}
		})
	}
}
