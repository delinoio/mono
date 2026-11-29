// SPDX-License-Identifier: FSL-1.1-ALv2

// Package dbtest gives tests a fresh, migrated Postgres database. Tests that
// use it skip when SANDRUN_TEST_DATABASE_URL is unset.
package dbtest

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"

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

// NewURL creates a fresh database, applies the migrations and returns its
// URL. The database is dropped when the test ends.
func NewURL(t testing.TB) string {
	t.Helper()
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
	d, err := db.Open(context.Background(), u)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(d.Close)
	return d
}
