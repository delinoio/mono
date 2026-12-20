// SPDX-License-Identifier: FSL-1.1-ALv2

// Package dbtest gives tests a fresh, migrated Postgres database. Tests that
// use it skip when SANDRUN_TEST_DATABASE_URL is unset.
package dbtest

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

// EnvTestDatabaseURL names a Postgres URL whose user may create databases.
const EnvTestDatabaseURL = "SANDRUN_TEST_DATABASE_URL"

var fixture = dbfixture.Fixture{
	EnvVar:     EnvTestDatabaseURL,
	NamePrefix: "sandrun_test_",
	Migrate:    migrate,
}

// URL returns the admin URL or skips the test.
func URL(t testing.TB) string {
	t.Helper()
	return fixture.AdminURL(t)
}

// EnvPreparedDatabaseURL names the URL of a migrated database that a
// supervising parent test created and owns. A child test process that the
// parent starts sets it, and NewURL then returns that URL once instead of
// creating a database, so the parent can drop the database after it has killed
// and reaped a child that is stuck in its own cleanup. Nothing outside such a
// supervised child sets it.
const EnvPreparedDatabaseURL = "SANDRUN_TEST_PREPARED_DATABASE_URL"

// preparedURLTaken reports that this process has handed out the prepared URL.
var preparedURLTaken atomic.Bool

// NewURL creates a fresh database, applies the migrations and returns its
// URL. The database is dropped when the test ends. In a supervised child
// process (see EnvPreparedDatabaseURL) it returns the database of the parent,
// which the parent drops, and fails a second request for a database.
func NewURL(t testing.TB) string {
	t.Helper()
	if prepared := os.Getenv(EnvPreparedDatabaseURL); prepared != "" {
		if preparedURLTaken.Swap(true) {
			t.Fatalf("dbtest: %s holds one database and this process already used it", EnvPreparedDatabaseURL)
		}
		return prepared
	}
	return fixture.NewURL(t)
}

// NewURLAtVersion is like NewURL but applies only the migrations up to and
// including maxVersion, so an upgrade test can insert legacy data and then
// apply the later migrations with db.MigrateUpTo or db.Migrate.
func NewURLAtVersion(t testing.TB, maxVersion int64) string {
	t.Helper()
	return fixture.NewURLAtVersion(t, maxVersion)
}

func migrate(ctx context.Context, child string, maxVersion int64) error {
	d, err := db.Open(ctx, child)
	if err != nil {
		return fmt.Errorf("open test database: %w", err)
	}
	defer d.Close()
	if err := d.MigrateUpTo(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil)), maxVersion); err != nil {
		return fmt.Errorf("migrate test database: %w", err)
	}
	return nil
}

// New returns an open pool on a fresh, migrated database.
func New(t testing.TB) *db.DB {
	t.Helper()
	u := NewURL(t)
	d, err := OpenWithin(t.Context(), u, OpenTimeout)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(d.Close)
	return d
}

// OpenTimeout bounds how long a test fixture waits for the pool to connect and
// answer its readiness ping.
const OpenTimeout = 30 * time.Second

// OpenWithin opens a pool like db.Open, but fails when the connection and the
// readiness ping do not finish within timeout or when parent ends. A server
// that accepts the connection and never answers then fails the fixture setup
// instead of blocking until the package test timeout. Only test fixtures use
// it; production code keeps calling db.Open.
func OpenWithin(parent context.Context, url string, timeout time.Duration) (*db.DB, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	return db.Open(ctx, url)
}
