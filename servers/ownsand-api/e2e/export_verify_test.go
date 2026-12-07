// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	ownsand "github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
)

// exportVerifyWait bounds the wait for the export verifier and the R2
// clean-up worker, which poll every 30 seconds.
const exportVerifyWait = 2 * time.Minute

// databaseURL returns the DATABASE_URL of the control plane process.
func (s *stack) databaseURL() string {
	for _, kv := range s.apiEnv {
		if v, ok := strings.CutPrefix(kv, "DATABASE_URL="); ok {
			return v
		}
	}
	s.t.Fatal("the control plane has no DATABASE_URL")
	return ""
}

func directTestDatabaseConfig(databaseURL string) (*pgx.ConnConfig, error) {
	// Parse pool options here so they do not reach Postgres as session parameters.
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, errors.New("invalid test database configuration")
	}
	return config.ConnConfig, nil
}

// testDatabaseName returns the database that a test database URL selects. It
// reads the name from the same pgx configuration that connectTestDatabase
// connects with, so every URL form that pgx accepts (for example an escaped
// Unix socket authority, which net/url rejects) yields the name pgx connects
// to.
func testDatabaseName(databaseURL string) (string, error) {
	config, err := directTestDatabaseConfig(databaseURL)
	if err != nil {
		return "", err
	}
	return config.Database, nil
}

func connectTestDatabase(ctx context.Context, databaseURL string) (*pgx.Conn, error) {
	config, err := directTestDatabaseConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	return pgx.ConnectConfig(ctx, config)
}

// exportVerifyDelay is the wait between the completion of an export and its
// verification. It is the upload URL lifetime of the control plane (the
// default of Timing.ExportVerifyDelay, which the end-to-end stack keeps).
const exportVerifyDelay = 15 * time.Minute

// exportWindow bounds the instant at which one export completed: the export
// RPC was not sent before start, and the snapshot was already EXPORTED at end.
type exportWindow struct {
	start, end time.Time
}

// checkExportVerifySchedule checks the verification state that the control
// plane stored for the export of snapID right after it completed. The export
// must be unverified, and its verification deadline must lie between the
// start and the end of the export window plus delay. The bounds use the
// microsecond precision of the database column. Each export needs its own
// window: the later export takes time that the deadline of an earlier export
// does not include.
func checkExportVerifySchedule(snapID string, verified bool, after *time.Time, window exportWindow, delay time.Duration) error {
	lo := window.start.Add(delay).Truncate(time.Microsecond)
	hi := window.end.Add(delay).Truncate(time.Microsecond)
	if hi.Before(window.end.Add(delay)) {
		hi = hi.Add(time.Microsecond)
	}
	if verified {
		return fmt.Errorf("snapshot %s right after the export is already verified, want unverified", snapID)
	}
	if after == nil {
		return fmt.Errorf("snapshot %s right after the export has no export_verify_after, want a deadline in [%s, %s]", snapID, lo.UTC().Format(time.RFC3339Nano), hi.UTC().Format(time.RFC3339Nano))
	}
	if after.Before(lo) || after.After(hi) {
		return fmt.Errorf("snapshot %s export_verify_after = %s, want a deadline in [%s, %s] (its export window plus %s)", snapID, after.UTC().Format(time.RFC3339Nano), lo.UTC().Format(time.RFC3339Nano), hi.UTC().Format(time.RFC3339Nano), delay)
	}
	return nil
}

// exportOneSnapshot snapshots the sandbox sb with the real agent, exports it
// to the fake S3 store and waits until it is EXPORTED. It returns the ID of
// the snapshot, the key prefix of its only export attempt and the window in
// which the export completed.
func exportOneSnapshot(ctx context.Context, t *testing.T, s *stack, c *ownsand.Client, sb *ownsand.Sandbox) (snapID, attemptPrefix string, window exportWindow) {
	t.Helper()
	snap, err := sb.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	snapID = snap.GetSnapshotId()
	waitSnapshotReady(ctx, t, c, snapID)
	window.start = time.Now()
	if _, err := c.Snapshots().Export(ctx, &ownsandv1.ExportSnapshotRequest{SnapshotId: snapID}); err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	waitExported(ctx, t, c, snapID)
	window.end = time.Now()
	attempts, err := s.exportAttempts(snapID)
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 1 {
		t.Fatalf("export attempts %v, want one", attempts)
	}
	for id := range attempts {
		attemptPrefix = "organizations/" + s.orgID + "/snapshots/" + snapID + "/attempts/" + id + "/"
	}
	return snapID, attemptPrefix, window
}

// checkExportObjectSizes returns an error unless got holds exactly the keys
// of want with the same sizes. A missing, an extra or a resized object fails.
func checkExportObjectSizes(want, got map[string]int) error {
	if maps.Equal(want, got) {
		return nil
	}
	return fmt.Errorf("export objects changed: want %s, got %s", formatObjectSizes(want), formatObjectSizes(got))
}

// formatObjectSizes renders a key-to-size map in key order.
func formatObjectSizes(sizes map[string]int) string {
	keys := make([]string, 0, len(sizes))
	for k := range sizes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+strconv.Itoa(sizes[k]))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func waitForExportVerification(parent context.Context, deadline time.Time, readVerified func(context.Context) (bool, error), readState func(context.Context) (ownsandv1.SnapshotExportState, error)) error {
	ctx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()

	lastVerified, lastState := "unobserved", "unobserved"
	err := pollPhase(ctx, time.Second, func(ctx context.Context) (bool, error) {
		verified, err := readVerified(ctx)
		if err != nil {
			return false, fmt.Errorf("read matching export verification: %w", err)
		}
		lastVerified = strconv.FormatBool(verified)
		if err := pollPhaseContextErr(ctx); err != nil {
			return false, err
		}
		state, err := readState(ctx)
		if err != nil {
			return false, fmt.Errorf("GetSnapshot: %w", err)
		}
		lastState = state.String()
		return verified && state == ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED, nil
	})
	if err != nil {
		return fmt.Errorf("matching export verified = %s, tampered export state = %s (want verified and EXPORT_FAILED): %w", lastVerified, lastState, err)
	}
	return nil
}

func waitForExportCleanup(parent context.Context, deadline time.Time, keys func() []string) error {
	ctx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()

	var lastKeys []string
	err := pollPhase(ctx, time.Second, func(context.Context) (bool, error) {
		lastKeys = keys()
		return len(lastKeys) == 0, nil
	})
	if err != nil {
		return fmt.Errorf("wait for failed export object cleanup (last keys: %v): %w", lastKeys, err)
	}
	return nil
}

// TestSnapshotExportVerification exports two snapshots with the real agent
// and the fake S3 store. The control plane verifies the parts of the first
// against the store and keeps it EXPORTED; the second has a part replaced by
// a larger object and an extra object under its attempt prefix before the
// verification, so the control plane fails the export, deletes its manifest
// (the storage usage stops) and cleans up the attempt prefix. The wait for
// the verification (15 minutes after the export) is skipped by moving
// export_verify_after into the past in the database.
func TestSnapshotExportVerification(t *testing.T) {
	t.Parallel()
	s := newStack(t, stackOptions{agents: 1, objects: true})
	ctx := s.ctx(8 * time.Minute)
	c := s.apiKeyClient(ownsand.TransportRelay)
	p := createParams()
	p.DeviceID = s.agents[0].deviceID
	sb, err := c.CreateSandbox(ctx, p)
	if err != nil {
		t.Fatalf("CreateSandbox: %v", err)
	}
	defer sb.Close()
	if info, err := sb.WaitStable(ctx); err != nil || info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("WaitStable = (%v, %v)", info.GetState(), err)
	}
	conn, err := connectTestDatabase(ctx, s.databaseURL())
	if err != nil {
		t.Fatalf("connect to the database: %v", err)
	}
	defer conn.Close(ctx)

	good, goodPrefix, goodWindow := exportOneSnapshot(ctx, t, s, c, sb)
	bad, badPrefix, badWindow := exportOneSnapshot(ctx, t, s, c, sb)

	// Both rows wait for their verification time (the upload URL lifetime
	// after their own export).
	for _, row := range []struct {
		id     string
		window exportWindow
	}{{good, goodWindow}, {bad, badWindow}} {
		var verified bool
		var after *time.Time
		if err := conn.QueryRow(ctx, "SELECT export_verified, export_verify_after FROM snapshots WHERE snapshot_id = $1", row.id).Scan(&verified, &after); err != nil {
			t.Fatal(err)
		}
		if err := checkExportVerifySchedule(row.id, verified, after, row.window, exportVerifyDelay); err != nil {
			t.Fatal(err)
		}
	}

	// Tamper with the second export: the first part grows by one byte and an
	// object appears under the attempt prefix that the manifest does not list.
	s.objects.mu.Lock()
	var tampered string
	for k, v := range s.objects.objects {
		if strings.HasPrefix(k, badPrefix) && tampered == "" {
			tampered = k
			s.objects.objects[k] = append(append([]byte(nil), v...), 'x')
		}
	}
	s.objects.objects[badPrefix+"extra"] = []byte("unlisted")
	s.objects.mu.Unlock()
	if tampered == "" {
		t.Fatalf("no object under %s", badPrefix)
	}

	// The verified export must keep exactly these objects while the failed
	// export is verified and cleaned up.
	goodBaseline := s.objects.sizes(goodPrefix)
	if len(goodBaseline) == 0 {
		t.Fatalf("no object under the matching export prefix %s", goodPrefix)
	}

	// Skip the 15-minute wait.
	if _, err := conn.Exec(ctx, "UPDATE snapshots SET export_verify_after = now() - interval '1 minute' WHERE snapshot_id = ANY($1)", []string{good, bad}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(exportVerifyWait)
	readVerified := func(ctx context.Context) (bool, error) {
		var verified bool
		err := conn.QueryRow(ctx, "SELECT export_verified FROM snapshots WHERE snapshot_id = $1", good).Scan(&verified)
		return verified, err
	}
	readState := func(ctx context.Context) (ownsandv1.SnapshotExportState, error) {
		bs, err := c.Snapshots().Get(ctx, &ownsandv1.GetSnapshotRequest{SnapshotId: bad})
		if err != nil {
			return 0, err
		}
		return bs.GetSnapshot().GetExportState(), nil
	}
	if err := waitForExportVerification(ctx, deadline, readVerified, readState); err != nil {
		t.Fatal(err)
	}

	gs, err := c.Snapshots().Get(ctx, &ownsandv1.GetSnapshotRequest{SnapshotId: good})
	if err != nil || gs.GetSnapshot().GetExportState() != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED {
		t.Fatalf("matching export = (%v, %v), want EXPORTED", gs.GetSnapshot().GetExportState(), err)
	}
	var parts int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM snapshot_parts WHERE snapshot_id = $1", bad).Scan(&parts); err != nil {
		t.Fatal(err)
	}
	if parts != 0 {
		t.Fatalf("the failed export keeps %d manifest parts, want none (they would still be billed)", parts)
	}
	// The clean-up worker deletes the failed attempt's objects.
	if err := waitForExportCleanup(ctx, deadline.Add(exportVerifyWait), func() []string {
		return s.objects.keys(badPrefix)
	}); err != nil {
		t.Fatal(err)
	}
	// The clean-up of the failed export must not touch the verified export.
	if err := checkExportObjectSizes(goodBaseline, s.objects.sizes(goodPrefix)); err != nil {
		t.Fatalf("matching export %s after the clean-up of %s: %v", good, bad, err)
	}
}

func TestDirectTestDatabaseConfig(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test clears PGSERVICE, which t.Setenv forbids in a
	// parallel test. The subtests still run in parallel with each other.
	// Skip service lookup so the synthetic URLs reach the pool-option
	// assertions even when the caller selects an unavailable profile.
	t.Setenv("PGSERVICE", "")

	const adminURL = "postgresql://fixture@127.0.0.1:5432/postgres?sslmode=disable&application_name=ownsand-e2e"
	const poolOptions = "&pool_max_conns=4&pool_min_conns=1"
	const generatedDatabase = "ownsand_test_fixture"

	for _, test := range []struct {
		name     string
		url      string
		database string
	}{
		{"admin plain", adminURL, "postgres"},
		{"admin with pool options", adminURL + poolOptions, "postgres"},
		{"generated plain", adminURL + "&dbname=" + generatedDatabase, generatedDatabase},
		{"generated with pool options", adminURL + poolOptions + "&dbname=" + generatedDatabase, generatedDatabase},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			config, err := directTestDatabaseConfig(test.url)
			if err != nil {
				t.Fatal(err)
			}
			if config.Database != test.database {
				t.Errorf("database = %q, want %q", config.Database, test.database)
			}
			if name := config.RuntimeParams["application_name"]; name != "ownsand-e2e" {
				t.Errorf("application_name = %q, want ownsand-e2e", name)
			}
			for _, key := range []string{"pool_max_conns", "pool_min_conns"} {
				if _, ok := config.RuntimeParams[key]; ok {
					t.Errorf("pool option %s reached the session parameters", key)
				}
			}
		})
	}

	t.Run("invalid pool option", func(t *testing.T) {
		t.Parallel()

		const invalidURL = "postgresql://fixture:synthetic-password@127.0.0.1:5432/postgres?sslmode=disable&pool_max_conns=invalid"
		config, err := directTestDatabaseConfig(invalidURL)
		if config != nil || err == nil || err.Error() != "invalid test database configuration" {
			t.Fatal("expected only the generic configuration error and no connection config")
		}
	})
}

func TestTestDatabaseName(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test clears PGSERVICE, which t.Setenv forbids in a
	// parallel test, so synthetic URLs never read the caller's service file.
	t.Setenv("PGSERVICE", "")

	for _, test := range []struct {
		name string
		url  string
		want string
	}{
		{"tcp", "postgresql://fixture@127.0.0.1:5432/ownsand_test_fixture?sslmode=disable", "ownsand_test_fixture"},
		{"tcp with dbname override", "postgresql://fixture@127.0.0.1:5432/postgres?sslmode=disable&dbname=ownsand_test_fixture", "ownsand_test_fixture"},
		{"escaped unix socket", "postgresql://fixture@%2Fvar%2Frun%2Fpostgresql/ownsand_test_fixture?sslmode=disable", "ownsand_test_fixture"},
		{"bracketed unix socket", "postgresql://fixture@[/var/run/postgresql]/ownsand_test_fixture?sslmode=disable", "ownsand_test_fixture"},
		{"unix socket with dbname override", "postgresql://fixture@[/var/run/postgresql]/postgres?sslmode=disable&dbname=ownsand_test_fixture", "ownsand_test_fixture"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, err := testDatabaseName(test.url)
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Errorf("database name = %q, want %q", got, test.want)
			}
		})
	}

	t.Run("invalid url", func(t *testing.T) {
		t.Parallel()

		if got, err := testDatabaseName("postgresql://fixture@127.0.0.1:5432/postgres?pool_max_conns=invalid"); err == nil || got != "" {
			t.Fatalf("testDatabaseName = (%q, %v), want a configuration error", got, err)
		}
	})
}

func TestWaitForExportVerificationCancelsPostgresQuery(t *testing.T) {
	t.Parallel()
	// Use a generated, migrated database so the test takes the shared database
	// slot budget. The drop runs in t.Cleanup, after the deferred Close below.
	databaseURL := dbtest.NewURL(t)
	generatedName, err := testDatabaseName(databaseURL)
	if err != nil {
		t.Fatalf("read the generated test database name: %v", err)
	}
	// Start the operation deadline only after the allocation returns: waiting
	// for a database slot can take longer than the deadline and must not
	// consume it.
	parent, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	conn, err := connectTestDatabase(parent, databaseURL)
	if err != nil {
		t.Fatalf("connect to the test database: %v", err)
	}
	defer conn.Close(parent)

	var currentDatabase string
	if err := conn.QueryRow(parent, "SELECT current_database()").Scan(&currentDatabase); err != nil {
		t.Fatalf("read the current database: %v", err)
	}
	if generatedName == "" || currentDatabase != generatedName {
		t.Fatalf("connected to database %q, want the generated database %q", currentDatabase, generatedName)
	}

	err = waitForExportVerification(parent, time.Now().Add(time.Second), func(ctx context.Context) (bool, error) {
		var verified bool
		err := conn.QueryRow(ctx, "SELECT true FROM pg_sleep(10)").Scan(&verified)
		return verified, err
	}, func(context.Context) (ownsandv1.SnapshotExportState, error) {
		t.Fatal("snapshot RPC started after the stalled database query")
		return 0, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "read matching export verification") {
		t.Fatalf("wait returned %v, want deadline and database query error", err)
	}
}
