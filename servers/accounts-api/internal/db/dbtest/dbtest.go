// SPDX-License-Identifier: FSL-1.1-ALv2

// Package dbtest gives tests a fresh, migrated Postgres database. Tests that
// use it skip when ACCOUNTS_TEST_DATABASE_URL is unset.
package dbtest

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/internal/dbfixture"
)

// EnvTestDatabaseURL names a Postgres URL whose user may create databases.
const EnvTestDatabaseURL = "ACCOUNTS_TEST_DATABASE_URL"

var fixture = dbfixture.Fixture{
	EnvVar:     EnvTestDatabaseURL,
	NamePrefix: "accounts_test_",
	Migrate:    migrate,
}

// URL returns the admin URL or skips the test.
func URL(t testing.TB) string {
	t.Helper()
	return fixture.AdminURL(t)
}

// NewURL creates a fresh database with a unique name, applies every
// migration and returns its URL. The database is dropped when the test ends.
func NewURL(t testing.TB) string {
	t.Helper()
	return fixture.NewURL(t)
}

// NewURLAtVersion is like NewURL but applies only the migrations up to and
// including version, so an upgrade test can insert data in the old schema and
// then apply the later migrations with db.Migrate.
func NewURLAtVersion(t testing.TB, version int64) string {
	t.Helper()
	// Keep the existing behavior of a negative version for accounts tests.
	if version < 0 {
		return fixture.NewEmptyURL(t)
	}
	return fixture.NewURLAtVersion(t, version)
}

// NewEmptyURL creates a fresh database without migrations and returns its
// URL. The database is dropped when the test ends.
func NewEmptyURL(t testing.TB) string {
	t.Helper()
	return fixture.NewEmptyURL(t)
}

func migrate(ctx context.Context, child string, maxVersion int64) error {
	d, err := db.Open(ctx, child)
	if err != nil {
		return fmt.Errorf("open test database: %w", err)
	}
	defer d.Close()
	if err := d.MigrateTo(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil)), maxVersion); err != nil {
		return fmt.Errorf("migrate test database: %w", err)
	}
	return nil
}

// New returns an open pool on a fresh, migrated database.
func New(t testing.TB) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), NewURL(t))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(d.Close)
	return d
}
