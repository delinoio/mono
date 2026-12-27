// SPDX-License-Identifier: FSL-1.1-ALv2

// Package dbfixture creates and drops isolated Postgres databases for server tests.
package dbfixture

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/internal/dbtestslot"
	"github.com/delinoio/mono/servers/internal/dbtesturl"
)

const (
	setupTimeout    = 60 * time.Second
	cleanupTimeout  = 30 * time.Second
	nameRandomBytes = 8
	// Postgres truncates longer identifiers. Leave room for the entire suffix.
	maxPrefixLength = 63 - nameRandomBytes*2
	// maxNameLength is the longest identifier that Postgres keeps.
	maxNameLength = 63
)

var validNamePrefix = regexp.MustCompile(`^[a-z][a-z0-9_]*_$`)

// Fixture configures a server's test databases. NamePrefix must start with a
// lowercase ASCII letter, end with an underscore, and contain only lowercase
// ASCII letters, digits and underscores. Its maximum length is 47 bytes.
// Migrate receives the child URL. A maxVersion of zero applies all migrations.
type Fixture struct {
	EnvVar     string
	NamePrefix string
	Migrate    func(ctx context.Context, url string, maxVersion int64) error
	// TemplateKey, when set, makes NewURL clone a migrated template database
	// instead of running Migrate for every test database. It names the
	// migration set: use a value that changes with every migration, such as a
	// hash of the embedded migration files. It contains 1 to 16 lowercase
	// ASCII letters, digits or underscores. The template database is named
	// NamePrefix + "tpl_" + TemplateKey, is built once per server by the first
	// test that needs it and is kept after the tests, so later test processes
	// and runs reuse it. Databases at an older version, without migrations
	// or with CREATE DATABASE options do not use the template.
	TemplateKey string
}

// AdminURL returns the admin URL or skips the test if the variable is unset.
func (f Fixture) AdminURL(t testing.TB) string {
	t.Helper()
	admin := os.Getenv(f.EnvVar)
	if admin == "" {
		t.Skipf("%s is not set; skipping a Postgres-backed test", f.EnvVar)
	}
	return admin
}

// NewURL creates a database, applies all migrations and returns its URL.
// The database is dropped when the test ends.
func (f Fixture) NewURL(t testing.TB) string {
	t.Helper()
	return f.NewURLAtVersion(t, 0)
}

// NewURLAtVersion creates a database and applies migrations through maxVersion.
func (f Fixture) NewURLAtVersion(t testing.TB, maxVersion int64) string {
	t.Helper()
	return f.newURL(t, maxVersion, f.Migrate, "")
}

// NumericCollationCreateOptions are the CREATE DATABASE options that give a
// database an ICU default collation sorting digit runs numerically, so a text
// ORDER BY diverges from the byte order of a uuid. The options keep the
// libc locale of template0.
const NumericCollationCreateOptions = "TEMPLATE template0 LOCALE_PROVIDER icu ICU_LOCALE 'und-u-kn-true'"

// NewURLWithCreateOptions is NewURL for a database created with extra CREATE
// DATABASE options. The options must be a trusted constant such as
// NumericCollationCreateOptions, because they are appended to the statement.
func (f Fixture) NewURLWithCreateOptions(t testing.TB, createOptions string) string {
	t.Helper()
	return f.newURL(t, 0, f.Migrate, createOptions)
}

// NewEmptyURL creates a database without applying migrations.
func (f Fixture) NewEmptyURL(t testing.TB) string {
	t.Helper()
	return f.newURL(t, 0, nil, "")
}

func (f Fixture) newURL(t testing.TB, maxVersion int64, migrate func(context.Context, string, int64) error, createOptions string) string {
	t.Helper()
	if len(f.NamePrefix) > maxPrefixLength || !validNamePrefix.MatchString(f.NamePrefix) {
		t.Fatal("dbtest: invalid test database name prefix")
	}
	// A clone of the migrated template stands in for the creation and the
	// migration of a plain migrated database.
	cloned := f.useTemplate(maxVersion, migrate, createOptions)
	if cloned && (!validTemplateKey.MatchString(f.TemplateKey) || len(f.templateName()) > maxNameLength) {
		t.Fatal("dbtest: invalid test database template key")
	}
	admin := f.AdminURL(t)
	// Parse the pool options without sending them as Postgres session settings.
	cfg, err := pgxpool.ParseConfig(admin)
	if err != nil {
		t.Fatalf("parse %s: invalid database configuration", f.EnvVar)
	}

	// Slot acquisition can take longer than setup. The slot cleanup must
	// run after the database cleanup, so acquire the slot first.
	dbtestslot.Acquire(t, admin)
	if cloned {
		if err := f.ensureTemplate(t, cfg, admin); err != nil {
			t.Fatal(err)
		}
		createOptions = "TEMPLATE " + pgx.Identifier{f.templateName()}.Sanitize()
	}
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()

	var suffix [nameRandomBytes]byte
	_, _ = rand.Read(suffix[:])
	name := f.NamePrefix + hex.EncodeToString(suffix[:])

	connectErr, createErr := onCreatorSession(ctx, cfg.ConnConfig, func(exec func(string) error, exists func(string) (bool, error)) error {
		return createDatabaseWithOptions(name, createOptions, exec, func() (bool, error) {
			return exists(name)
		}, func(waitForCreator bool) {
			t.Cleanup(func() {
				dropDatabase(t, name, waitForCreator, func(ctx context.Context) (adminConn, error) {
					return pgx.ConnectConfig(ctx, cfg.ConnConfig)
				})
			})
		})
	})
	if connectErr != nil {
		t.Fatalf("connect to test database: %s", redact(connectErr, cfg.ConnConfig.Password, admin))
	}
	if createErr != nil {
		t.Fatalf("create test database: %s", redact(createErr, cfg.ConnConfig.Password, admin))
	}

	child := childURL(t, f.EnvVar, admin, name)
	if migrate != nil && !cloned {
		if err := migrate(ctx, child, maxVersion); err != nil {
			t.Fatal(redact(err, cfg.ConnConfig.Password, admin, child))
		}
	}
	return child
}

// childURL returns the URL of the generated database. The child URL
// authenticates with the password of the admin connection, also when pgx
// resolves that password from a passfile scoped to the admin database. The
// test-owned passfile that carries it lives in the test's temporary directory,
// which the test removes when it ends.
func childURL(t testing.TB, envVar, admin, name string) string {
	t.Helper()
	child, err := dbtesturl.ChildWithPassfile(admin, name, t.TempDir())
	if err != nil {
		t.Fatalf("derive test database URL from %s: %v", envVar, err)
	}
	return child
}

// errDatabaseExists reports that the generated name is already in use. The
// create statement was never sent, so the existing database is not ours.
var errDatabaseExists = errors.New("test database already exists")

// creatorLockSQL returns the statement that takes the session advisory lock
// that orders the creator session before the cleanup of the same database.
// The one-key bigint form cannot collide with the two-key slot locks of
// dbtestslot, which share the admin database.
func creatorLockSQL(name string) string {
	return "SELECT pg_advisory_lock(hashtextextended('" + name + "', 0))"
}

// createDatabase creates the generated database through the creator session
// behind exec and exists. The session first takes the creator lock for the
// name, which only the end of that session releases, and then confirms that
// the name is free. Postgres can keep running a CREATE DATABASE after the
// client lost the connection, so a cleanup after an ambiguous result must
// wait for the lock, and the free-name check under the lock proves that any
// database with the name that exists afterwards came from this create.
// registerCleanup receives whether the cleanup must wait for the creator.
func createDatabase(name string, exec func(string) error, exists func() (bool, error), registerCleanup func(waitForCreator bool)) error {
	return createDatabaseWithOptions(name, "", exec, exists, registerCleanup)
}

// createDatabaseWithOptions is createDatabase for a statement with extra
// CREATE DATABASE options.
func createDatabaseWithOptions(name, options string, exec func(string) error, exists func() (bool, error), registerCleanup func(waitForCreator bool)) error {
	statement := "CREATE DATABASE " + name
	if options != "" {
		statement += " " + options
	}
	return createDatabaseByStatement(name, statement, exec, exists, registerCleanup)
}

// createDatabaseByStatement is createDatabase for a CREATE DATABASE statement
// that the caller built for name, for example with a quoted identifier.
func createDatabaseByStatement(name, statement string, exec func(string) error, exists func() (bool, error), registerCleanup func(waitForCreator bool)) error {
	if err := exec(creatorLockSQL(name)); err != nil {
		return err
	}
	taken, err := exists()
	if err != nil {
		return err
	}
	if taken {
		return errDatabaseExists
	}

	err = exec(statement)
	if pgconn.SafeToRetry(err) {
		return err
	}

	// A statement error confirms that this create failed. A session or
	// transport failure may hide a commit that is still in progress.
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.SeverityUnlocalized == "ERROR" {
		return err
	}
	registerCleanup(err != nil)
	return err
}

// onCreatorSession runs create on a session of its own that connects with cfg,
// and ends the session, which releases the creator lock. It passes create the
// statement runner of the session and a lookup of a database name.
func onCreatorSession(ctx context.Context, cfg *pgx.ConnConfig, create func(exec func(string) error, exists func(string) (bool, error)) error) (connectErr, createErr error) {
	createConfig := cfg.Copy()
	// This connection runs one create. Close on a server error so pgx returns
	// the error even if the connection fails before ReadyForQuery.
	createConfig.OnPgError = func(*pgconn.PgConn, *pgconn.PgError) bool { return false }
	conn, err := pgx.ConnectConfig(ctx, createConfig)
	if err != nil {
		return err, nil
	}
	defer func() { _ = conn.Close(ctx) }()
	return nil, create(func(sql string) error {
		// Read the response directly. pgx.Conn.Exec can replace a read EOF
		// with a "conn closed" error that SafeToRetry treats as before-send.
		return conn.PgConn().Exec(ctx, sql).Close()
	}, func(name string) (bool, error) {
		var exists bool
		err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists)
		return exists, err
	})
}

// cleanupReporter is the part of testing.TB that dropDatabase reports failures to.
type cleanupReporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// adminConn is the part of *pgx.Conn that dropDatabase uses.
type adminConn interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Close(ctx context.Context) error
}

// dropDatabase drops the generated database name through a fresh admin
// connection and marks the test failed when it cannot connect, cannot wait
// for the creator session or cannot drop the database, so a leaked database
// is not silent. With waitForCreator it first takes the creator lock, which
// Postgres grants only after the creator session ended and so after its
// CREATE DATABASE finished or failed. The messages name the failed operation
// and the database but never the connection error, because a pgx error can
// contain the host, the user or the connection URL.
func dropDatabase(t cleanupReporter, name string, waitForCreator bool, connect func(ctx context.Context) (adminConn, error)) {
	t.Helper()
	dropDatabaseWithin(t, name, waitForCreator, cleanupTimeout, connect)
}

// dropDatabaseWithin is dropDatabase with an explicit budget for the connect,
// the creator wait and the drop together.
func dropDatabaseWithin(t cleanupReporter, name string, waitForCreator bool, budget time.Duration, connect func(ctx context.Context) (adminConn, error)) {
	t.Helper()
	if err := dropByIdentifier(name, name, waitForCreator, budget, connect); err != nil {
		t.Errorf("dbtest: %s", err)
	}
}

// dropByIdentifier drops the database name, which the DROP DATABASE statement
// writes as identifier, within budget. Its error names the failed operation and
// the database but never the connection error.
func dropByIdentifier(name, identifier string, waitForCreator bool, budget time.Duration, connect func(ctx context.Context) (adminConn, error)) error {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	conn, err := connect(ctx)
	if err != nil {
		return fmt.Errorf("connect to drop test database %s failed", name)
	}
	defer func() { _ = conn.Close(ctx) }()
	if waitForCreator {
		if _, err := conn.Exec(ctx, creatorLockSQL(name)); err != nil {
			return fmt.Errorf("wait for the creator of test database %s failed", name)
		}
	}
	if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+identifier+" WITH (FORCE)"); err != nil {
		return fmt.Errorf("drop test database %s failed", name)
	}
	return nil
}

// redact removes the fixture URLs and the password selected by pgx.
func redact(err error, password string, urls ...string) string {
	var pairs []string
	for _, url := range urls {
		pairs = append(pairs, url, "<redacted-url>")
	}
	if password != "" {
		pairs = append(pairs, password, "<redacted>")
	}
	return strings.NewReplacer(pairs...).Replace(err.Error())
}
