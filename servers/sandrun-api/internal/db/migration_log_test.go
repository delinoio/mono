// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

var errInjectedVersionRead = errors.New("injected goose_db_version read failure")

// failingVersionConnector fails every read of the highest migration version
// after the first migration history insert. Goose makes that read once at the
// end of a run, after it has committed all migrations.
type failingVersionConnector struct {
	driver.Connector
	inserted *atomic.Bool
}

func (c failingVersionConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &failingVersionConn{Conn: conn, inserted: c.inserted}, nil
}

type failingVersionConn struct {
	driver.Conn
	inserted *atomic.Bool
}

func (c *failingVersionConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if strings.Contains(strings.ToLower(query), "insert into goose_db_version") {
		c.inserted.Store(true)
	}
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c *failingVersionConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.inserted.Load() && strings.Contains(strings.ToLower(query), "max(version_id)") {
		return nil, errInjectedVersionRead
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *failingVersionConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

func (c *failingVersionConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c *failingVersionConn) Ping(ctx context.Context) error {
	return c.Conn.(driver.Pinger).Ping(ctx)
}

func (c *failingVersionConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

func (c *failingVersionConn) IsValid() bool {
	// A driver connection without the method is valid.
	v, ok := c.Conn.(driver.Validator)
	return !ok || v.IsValid()
}

func (c *failingVersionConn) CheckNamedValue(v *driver.NamedValue) error {
	if ch, ok := c.Conn.(driver.NamedValueChecker); ok {
		return ch.CheckNamedValue(v)
	}
	return driver.ErrSkip
}

// embeddedMigrationVersions returns the versions of all embedded migrations.
func embeddedMigrationVersions(t *testing.T) []int64 {
	t.Helper()
	names, err := fs.Glob(db.Migrations(), "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	var versions []int64
	for _, name := range names {
		prefix, _, _ := strings.Cut(name, "_")
		v, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil {
			t.Fatalf("migration %s: %v", name, err)
		}
		versions = append(versions, v)
	}
	slices.Sort(versions)
	return versions
}

// appliedLogVersions returns the versions of the db_migration_applied records.
func appliedLogVersions(t *testing.T, logs *bytes.Buffer) []int64 {
	t.Helper()
	versions := []int64{}
	decoder := json.NewDecoder(logs)
	for decoder.More() {
		var record struct {
			Message string `json:"msg"`
			Version int64  `json:"version"`
			Name    string `json:"name"`
		}
		if err := decoder.Decode(&record); err != nil {
			t.Fatalf("decode migration log: %v", err)
		}
		if record.Message != "db_migration_applied" {
			continue
		}
		if !strings.HasSuffix(record.Name, ".sql") {
			t.Errorf("migration log name = %q, want an embedded .sql file", record.Name)
		}
		versions = append(versions, record.Version)
	}
	return versions
}

func TestMigrateLogsCommittedVersionsWhenFinalVersionReadFails(t *testing.T) {
	ctx := t.Context()
	// Start at version 9: the fixture migrates a fresh database before the
	// test can inject the failure.
	want := embeddedMigrationVersions(t)[9:]
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 9))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)

	var inserted atomic.Bool
	d.WrapMigrationConnector(func(c driver.Connector) driver.Connector {
		return failingVersionConnector{Connector: c, inserted: &inserted}
	})
	var logs bytes.Buffer
	err = d.Migrate(ctx, slog.New(slog.NewJSONHandler(&logs, nil)))
	if !errors.Is(err, errInjectedVersionRead) || !strings.HasPrefix(err.Error(), "apply migrations: ") {
		t.Fatalf("Migrate error = %v, want the injected read failure wrapped as apply migrations", err)
	}
	if got := appliedLogVersions(t, &logs); !slices.Equal(got, want) {
		t.Errorf("logged migration versions = %v, want %v", got, want)
	}

	// The database holds every migration, so a retry applies and logs nothing.
	d.WrapMigrationConnector(nil)
	logs.Reset()
	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(&logs, nil))); err != nil {
		t.Fatalf("retry Migrate error = %v", err)
	}
	if got := appliedLogVersions(t, &logs); len(got) != 0 {
		t.Errorf("retry logged migration versions %v, want none", got)
	}
}

func TestMigrateLogsEachAppliedVersionOnce(t *testing.T) {
	ctx := t.Context()
	want := embeddedMigrationVersions(t)
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 9))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)

	var logs bytes.Buffer
	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(&logs, nil))); err != nil {
		t.Fatal(err)
	}
	if got := appliedLogVersions(t, &logs); !slices.Equal(got, want[9:]) {
		t.Errorf("logged migration versions = %v, want %v", got, want[9:])
	}

	logs.Reset()
	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(&logs, nil))); err != nil {
		t.Fatal(err)
	}
	if got := appliedLogVersions(t, &logs); len(got) != 0 {
		t.Errorf("second run logged migration versions %v, want none", got)
	}
}
