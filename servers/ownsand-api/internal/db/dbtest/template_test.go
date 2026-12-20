// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io/fs"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

const templateTestPrefix = "ownsand_tpltest_"

// newTemplateFixture returns a fixture with its own template key, so the
// tests neither depend on nor disturb the template of the other tests, and
// the number of migration runs it makes. The template database is dropped
// after the databases of the test.
func newTemplateFixture(t *testing.T) (dbfixture.Fixture, string, *atomic.Int32) {
	t.Helper()
	admin := URL(t)
	var suffix [4]byte
	_, _ = rand.Read(suffix[:])
	key := hex.EncodeToString(suffix[:])
	var runs atomic.Int32
	f := dbfixture.Fixture{
		EnvVar:     EnvTestDatabaseURL,
		NamePrefix: templateTestPrefix,
		Migrate: func(ctx context.Context, url string, maxVersion int64) error {
			runs.Add(1)
			return migrate(ctx, url, maxVersion)
		},
		TemplateKey: key,
	}
	name := templateTestPrefix + "tpl_" + key
	t.Cleanup(func() {
		conn := connectURL(t, admin)
		if _, err := conn.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("drop template database %s failed", name)
		}
	})
	return f, name, &runs
}

func connectURL(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal("parse database configuration failed")
	}
	conn, err := pgx.ConnectConfig(context.Background(), cfg.ConnConfig)
	if err != nil {
		t.Fatal("connect to the database failed")
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// lastMigrationVersion returns the highest version of the embedded
// migrations, which are numbered without gaps from 1.
func lastMigrationVersion(t *testing.T) int64 {
	t.Helper()
	entries, err := fs.ReadDir(db.Migrations(), ".")
	if err != nil {
		t.Fatalf("list the embedded migrations: %v", err)
	}
	return int64(len(entries))
}

func requireTemplateReady(t *testing.T, admin, name string) {
	t.Helper()
	var comment *string
	err := connectURL(t, admin).QueryRow(context.Background(),
		"SELECT shobj_description(oid, 'pg_database') FROM pg_database WHERE datname = $1", name).Scan(&comment)
	if err != nil {
		t.Fatalf("read the comment of template database %s: %v", name, err)
	}
	if comment == nil || *comment == "" {
		t.Fatalf("template database %s has no ready mark", name)
	}
}

// TestNewURLClonesOneMigratedTemplate checks that concurrent tests share one
// migration run and still get separate, fully migrated databases.
func TestNewURLClonesOneMigratedTemplate(t *testing.T) {
	admin := URL(t)
	f, templateName, runs := newTemplateFixture(t)
	want := lastMigrationVersion(t)
	t.Run("clones", func(t *testing.T) {
		for _, name := range []string{"a", "b", "c", "d"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				conn := connectURL(t, f.NewURL(t))
				var version int64
				if err := conn.QueryRow(context.Background(), "SELECT max(version_id) FROM goose_db_version").Scan(&version); err != nil {
					t.Fatalf("read the migration version: %v", err)
				}
				if version != want {
					t.Fatalf("clone is at migration %d, want %d", version, want)
				}
				// Another clone must not see this one's change.
				var marker *string
				if err := conn.QueryRow(context.Background(), "SELECT to_regclass('clone_marker')::text").Scan(&marker); err != nil || marker != nil {
					t.Fatalf("clone has a table of another clone: %v %v", marker, err)
				}
				if _, err := conn.Exec(context.Background(), "CREATE TABLE clone_marker (id int)"); err != nil {
					t.Fatalf("change the clone: %v", err)
				}
			})
		}
	})
	if got := runs.Load(); got != 1 {
		t.Fatalf("migrations ran %d times for 4 databases, want once", got)
	}
	requireTemplateReady(t, admin, templateName)
	// The template of a finished build serves later databases without a run.
	connectURL(t, f.NewURL(t))
	if got := runs.Load(); got != 1 {
		t.Fatalf("migrations ran %d times after a fifth database, want once", got)
	}
}

// TestNewURLRebuildsUnfinishedTemplate checks that a template without a ready
// mark, the leftover of an interrupted build, is replaced.
func TestNewURLRebuildsUnfinishedTemplate(t *testing.T) {
	admin := URL(t)
	f, templateName, runs := newTemplateFixture(t)
	if _, err := connectURL(t, admin).Exec(context.Background(), "CREATE DATABASE "+templateName); err != nil {
		t.Fatalf("create the unfinished template: %v", err)
	}
	conn := connectURL(t, f.NewURL(t))
	var version int64
	if err := conn.QueryRow(context.Background(), "SELECT max(version_id) FROM goose_db_version").Scan(&version); err != nil || version != lastMigrationVersion(t) {
		t.Fatalf("database from the rebuilt template is at migration %d (%v), want %d", version, err, lastMigrationVersion(t))
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("migrations ran %d times, want once", got)
	}
	requireTemplateReady(t, admin, templateName)
}

// TestNewURLAtVersionBypassesTemplate checks that a database at an older
// version is migrated in place, because a clone of the latest schema cannot
// stand in for it.
func TestNewURLAtVersionBypassesTemplate(t *testing.T) {
	f, templateName, runs := newTemplateFixture(t)
	conn := connectURL(t, f.NewURLAtVersion(t, 1))
	var version int64
	if err := conn.QueryRow(context.Background(), "SELECT max(version_id) FROM goose_db_version").Scan(&version); err != nil || version != 1 {
		t.Fatalf("database is at migration %d (%v), want 1", version, err)
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("migrations ran %d times, want once for the database itself", got)
	}
	var exists bool
	if err := connectURL(t, URL(t)).QueryRow(context.Background(), "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", templateName).Scan(&exists); err != nil || exists {
		t.Fatalf("a template database was built for a database at an older version: %v %v", exists, err)
	}
}
