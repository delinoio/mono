// SPDX-License-Identifier: FSL-1.1-ALv2

// Package dbtest gives tests a fresh, migrated Postgres database. Tests that
// use it skip when ACCOUNTS_TEST_DATABASE_URL is unset.
package dbtest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/internal/dbtesturl"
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

// NewNumericCollationURL is like NewURL for a database whose default collation
// sorts digit runs numerically, so a text ORDER BY on an ID column diverges
// from the byte order of a uuid. It needs a Postgres server built with ICU.
func NewNumericCollationURL(t testing.TB) string {
	t.Helper()
	return fixture.NewURLWithCreateOptions(t, dbfixture.NumericCollationCreateOptions)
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

// NewNumericCollation returns an open pool on a fresh, migrated database with
// the default collation of NewNumericCollationURL.
func NewNumericCollation(t testing.TB) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), NewNumericCollationURL(t))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(d.Close)
	return d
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

// WithMinPoolConns returns url with pool_max_conns raised to at least minConns.
// A URL whose pool limit, set or default, already reaches minConns stays
// unchanged, so a higher configured limit is preserved. A minConns below one
// also leaves the URL unchanged. The error omits the URL, which can hold a
// password.
func WithMinPoolConns(url string, minConns int) (string, error) {
	if minConns < 1 {
		return url, nil
	}
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		return "", errors.New("parse test database url: invalid connection string")
	}
	if int(config.MaxConns) >= minConns {
		return url, nil
	}
	// pgx uses the last value of a repeated pool_max_conns key, so the
	// appended value overrides the one that the configured URL sets.
	return dbtesturl.AppendParams(url, fmt.Sprintf("pool_max_conns=%d", minConns)), nil
}

// NewWithMinPoolConns is New with a pool of at least minConns connections,
// for a fixture whose staged operations need that many pooled connections at
// the same time although the test URL limits the pool to fewer, for example
// with pool_max_conns=1. A higher configured limit stays in force, and the
// fixtures that do not call it keep the configured limit.
func NewWithMinPoolConns(t testing.TB, minConns int) *db.DB {
	t.Helper()
	url, err := WithMinPoolConns(NewURL(t), minConns)
	if err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(context.Background(), url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(d.Close)
	return d
}
