// SPDX-License-Identifier: FSL-1.1-ALv2

package dbfixture

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/internal/dbtestslot"
)

// templateReadyComment marks a template database whose migrations finished.
// A template without it is the leftover of a build that did not finish, and
// the next build replaces it.
const templateReadyComment = "dbfixture: migrated template, ready"

// templateIdlePoll paces and templateIdleTimeout bounds the wait for the
// sessions of the migration to leave the template. CREATE DATABASE refuses a
// template that has sessions, and a backend can outlive the client close.
const (
	templateIdlePoll    = 20 * time.Millisecond
	templateIdleTimeout = 10 * time.Second
)

var validTemplateKey = regexp.MustCompile(`^[a-z0-9_]{1,16}$`)

// errTemplateNotIdle reports that the idle budget ended while a session was
// still connected to the template.
var errTemplateNotIdle = fmt.Errorf("sessions remained after %s", templateIdleTimeout)

var (
	templateMu    sync.Mutex
	templateReady = map[string]struct{}{}
)

// templateName returns the name of the template database of the fixture.
func (f Fixture) templateName() string {
	return f.NamePrefix + "tpl_" + f.TemplateKey
}

// useTemplate reports whether a database with the given version and CREATE
// DATABASE options is a plain migrated database that a clone of the template
// can stand in for.
func (f Fixture) useTemplate(maxVersion int64, migrate func(context.Context, string, int64) error, createOptions string) bool {
	return f.TemplateKey != "" && f.Migrate != nil && migrate != nil && maxVersion == 0 && createOptions == ""
}

// ensureTemplate makes sure that the template database of the fixture
// exists on the server of admin and carries every migration. The first call of
// a test process checks the server under an advisory lock in the coordination
// database, so concurrent test processes build the template once even when
// their admin URLs name different databases, and later calls return at once.
func (f Fixture) ensureTemplate(t testing.TB, cfg *pgxpool.Config, admin string) error {
	t.Helper()
	name := f.templateName()
	key := admin + "\x00" + name
	templateMu.Lock()
	defer templateMu.Unlock()
	if _, ok := templateReady[key]; ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	lockConfig := cfg.ConnConfig.Copy()
	lockConfig.Database = dbtestslot.CoordinationDatabase
	conn, err := pgx.ConnectConfig(ctx, lockConfig)
	if err != nil {
		return fmt.Errorf("connect to build the template database: %s", redact(err, cfg.ConnConfig.Password, admin))
	}
	// Closing the session releases the advisory lock.
	defer func() { _ = conn.Close(context.Background()) }()
	// The one-key bigint form cannot collide with the two-key slot locks of
	// dbtestslot or with the creator locks, which hash a different text.
	h := fnv.New64a()
	_, _ = h.Write([]byte("dbfixture template " + name))
	lockKey := int64(h.Sum64())
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		return fmt.Errorf("lock the template database %s: %s", name, redact(err, cfg.ConnConfig.Password, admin))
	}

	ready, err := templateIsReady(ctx, conn, name)
	if err != nil {
		return fmt.Errorf("inspect the template database %s: %s", name, redact(err, cfg.ConnConfig.Password, admin))
	}
	if !ready {
		if err := f.buildTemplate(ctx, t, conn, cfg, admin, name); err != nil {
			return err
		}
	}
	templateReady[key] = struct{}{}
	return nil
}

func templateIsReady(ctx context.Context, conn *pgx.Conn, name string) (bool, error) {
	var comment *string
	err := conn.QueryRow(ctx, `SELECT shobj_description(oid, 'pg_database') FROM pg_database WHERE datname = $1`, name).Scan(&comment)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return comment != nil && *comment == templateReadyComment, nil
}

func (f Fixture) buildTemplate(ctx context.Context, t testing.TB, conn *pgx.Conn, cfg *pgxpool.Config, admin, name string) error {
	t.Helper()
	quoted := pgx.Identifier{name}.Sanitize()
	fail := func(step string, err error) error {
		return fmt.Errorf("%s the template database %s: %s", step, name, redact(err, cfg.ConnConfig.Password, admin))
	}
	// A template that is not ready is the leftover of an interrupted build.
	if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+quoted+" WITH (FORCE)"); err != nil {
		return fail("drop the unfinished", err)
	}
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		return fail("create", err)
	}
	child := childURL(t, f.EnvVar, admin, name)
	if err := f.Migrate(ctx, child, 0); err != nil {
		_, _ = conn.Exec(ctx, "DROP DATABASE IF EXISTS "+quoted+" WITH (FORCE)")
		return fail("migrate", err)
	}
	if err := waitForTemplateIdle(ctx, func(ctx context.Context) (int, error) {
		var sessions int
		err := conn.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE datname = $1", name).Scan(&sessions)
		return sessions, err
	}); err != nil {
		return fail("wait for the sessions of", err)
	}
	if _, err := conn.Exec(ctx, "COMMENT ON DATABASE "+quoted+" IS '"+templateReadyComment+"'"); err != nil {
		return fail("mark", err)
	}
	return nil
}

// waitForTemplateIdle returns when sessions reports that no session is
// connected to the template. It waits at most templateIdleTimeout, and less
// when the setup deadline of ctx is earlier.
func waitForTemplateIdle(ctx context.Context, sessions func(context.Context) (int, error)) error {
	ctx, cancel := context.WithTimeoutCause(ctx, templateIdleTimeout, errTemplateNotIdle)
	defer cancel()
	for {
		count, err := sessions(ctx)
		if err != nil {
			// A query that the deadline ends reports the deadline that ended it.
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			return err
		}
		if count == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(templateIdlePoll):
		}
	}
}
