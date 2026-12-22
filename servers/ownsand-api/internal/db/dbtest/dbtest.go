// SPDX-License-Identifier: FSL-1.1-ALv2

// Package dbtest gives tests a fresh, migrated Postgres database. Tests that
// use it skip when OWNSAND_TEST_DATABASE_URL is unset.
package dbtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/internal/dbtesturl"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

// EnvTestDatabaseURL names a Postgres URL whose user may create databases.
const EnvTestDatabaseURL = "OWNSAND_TEST_DATABASE_URL"

var fixture = dbfixture.Fixture{
	EnvVar:     EnvTestDatabaseURL,
	NamePrefix: "ownsand_test_",
	Migrate:    migrate,
	// NewURL clones a template database that carries every embedded
	// migration instead of applying the migrations to each test database.
	// Its name carries a hash of the migration files, so a changed
	// migration builds a new template.
	TemplateKey: migrationSetKey(),
}

// migrationSetKey returns the TemplateKey of the embedded migrations: a hash
// of the names and contents of the migration files. The hash is computed
// once and holds for the test process.
var migrationSetKey = sync.OnceValue(func() string {
	sum := sha256.New()
	files := db.Migrations()
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		panic(fmt.Sprintf("dbtest: list the embedded migrations: %v", err))
	}
	for _, e := range entries {
		body, err := fs.ReadFile(files, e.Name())
		if err != nil {
			panic(fmt.Sprintf("dbtest: read the embedded migration %s: %v", e.Name(), err))
		}
		fmt.Fprintf(sum, "%s\x00%d\x00", e.Name(), len(body))
		sum.Write(body)
	}
	return hex.EncodeToString(sum.Sum(nil))[:16]
})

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

// testPoolMaxConns is the pool size of the connections that New opens.
const testPoolMaxConns = "32"

// New returns an open pool on a fresh, migrated database.
func New(t testing.TB) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), withTestPoolDefault(NewURL(t)))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(d.Close)
	return d
}

func withTestPoolDefault(child string) string {
	const poolKey = "pool_max_conns"
	// The query starts after the authority, so a '?' in a password or in a
	// bracketed socket directory does not hide the first query pair.
	_, query, _ := dbtesturl.SplitQuery(child)
	// pgx splits on ampersands, trims literal spaces and percent-decodes
	// keys without translating plus signs. Keep the raw pairs in order so
	// pgx can validate their values and resolve duplicates itself.
	for pair := range strings.SplitSeq(query, "&") {
		rawKey, _, _ := strings.Cut(pair, "=")
		key, err := url.PathUnescape(strings.Trim(rawKey, " "))
		if err == nil && key == poolKey {
			return child
		}
	}

	// The API serializes pauses and resumes of one sandbox with advisory
	// locks that each hold a pooled connection, and allows half of the pool
	// to hold them at once. pgx sizes the default pool by the CPU count, so a
	// small CI runner would otherwise run fewer than the 8 commands that the
	// billing worker keeps in flight.
	// NewURL always supplies a query with the generated dbname.
	return child + "&" + poolKey + "=" + testPoolMaxConns
}
