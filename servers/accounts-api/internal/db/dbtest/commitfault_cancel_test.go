// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtest

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestCommitFaultCancelScope checks that CommitFaultDropAfterSend discards only
// the cancel request of the connection that it dropped: the held COMMIT
// completes, and a later query of the same pool is still cancelled on the
// server. pgx dials the cancel request differently for TCP and Unix sockets, so
// each has a case; the proxy gives a TCP test database the Unix socket path.
func TestCommitFaultCancelScope(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		route func(*testing.T, *pgxpool.Config)
	}{
		{"configured URL", func(*testing.T, *pgxpool.Config) {}},
		{"Unix socket proxy", startCancelScopeUnixProxy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, plain := cancelScopeFixture(t)
			tc.route(t, cfg)
			checkCancelScope(t, plain, cfg)
		})
	}
}

const cancelScopeMarker = "commit-fault-cancel-scope-marker"

// cancelScopeFixture creates a database and returns the pool configuration for
// the faulted pool and a pool for reads and the lock holder that never passes
// through a fault.
func cancelScopeFixture(t *testing.T) (*pgxpool.Config, *pgxpool.Pool) {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(NewEmptyURL(t))
	if err != nil {
		t.Fatal("parse the test database configuration failed")
	}
	// A test holds a lock on one connection of plain while it reads through
	// plain, so it needs a second one although the URL can set
	// pool_max_conns=1.
	plainCfg := cfg.Copy()
	plainCfg.MaxConns = max(plainCfg.MaxConns, 2)
	plain, err := pgxpool.NewWithConfig(t.Context(), plainCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(plain.Close)
	return cfg, plain
}

// insertMarked inserts a row in a transaction that makes the server send the
// fault marker as a NOTICE, and commits it.
func insertMarked(ctx context.Context, pool *pgxpool.Pool) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	for _, stmt := range []string{
		"SET LOCAL client_min_messages = notice",
		"DO $$ BEGIN RAISE NOTICE '" + cancelScopeMarker + "'; END $$",
		"INSERT INTO cancel_scope (id) VALUES (1)",
	} {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			return err
		}
	}
	return tx.Commit(ctx)
}

// checkCancelScope drops a held COMMIT of a pool of cfg and then cancels an
// independent query of that pool. plain never passes through the fault.
func checkCancelScope(t *testing.T, plain *pgxpool.Pool, cfg *pgxpool.Config) {
	t.Helper()
	const (
		lockKey = 7154
		// heldSQL is the statement that pgx sends for Tx.Commit.
		heldSQL        = "commit"
		independentSQL = "SELECT pg_sleep(60) /* commit fault cancel scope */"
	)
	for _, stmt := range []string{
		"CREATE TABLE cancel_scope (id int PRIMARY KEY)",
		`CREATE FUNCTION wait_for_cancel_scope() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_xact_lock(7154); RETURN NULL; END $$`,
		`CREATE CONSTRAINT TRIGGER wait_for_cancel_scope AFTER INSERT ON cancel_scope DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION wait_for_cancel_scope()`,
	} {
		if _, err := plain.Exec(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	holder, err := plain.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Closing the holder's session releases the lock when the test fails early.
	defer func() {
		_ = holder.Conn().Close(context.WithoutCancel(t.Context()))
		holder.Release()
	}()
	if _, err := holder.Exec(t.Context(), "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		t.Fatal(err)
	}

	fault := NewCommitFault(cancelScopeMarker)
	faulted := cfg.Copy()
	fault.Install(faulted)
	pool, err := pgxpool.NewWithConfig(t.Context(), faulted)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	// running counts the backends of this database that run sql.
	running := func(sql string) int {
		t.Helper()
		var n int
		if err := plain.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND state = 'active' AND query = $1", sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out: %s", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	fault.Arm(CommitFaultDropAfterSend)
	if err := insertMarked(t.Context(), pool); err == nil {
		t.Fatal("marked COMMIT succeeded, want a connection error")
	}
	if fault.Fired() != 1 {
		t.Fatalf("fired = %d, want 1", fault.Fired())
	}
	waitFor("the dropped COMMIT does not run", func() bool { return running(heldSQL) == 1 })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := pool.Exec(ctx, independentSQL)
		done <- err
	}()
	waitFor("the independent query does not run", func() bool { return running(independentSQL) == 1 })
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the cancelled query succeeded")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled query did not return")
	}
	waitFor("the cancel request of the independent query did not reach PostgreSQL", func() bool { return running(independentSQL) == 0 })

	// Give the cancel request of the dropped connection time to arrive, if the
	// fault had let it through.
	time.Sleep(500 * time.Millisecond)
	if n := running(heldSQL); n != 1 {
		t.Fatalf("held COMMITs before the release = %d, want 1", n)
	}
	if _, err := holder.Exec(t.Context(), "SELECT pg_advisory_unlock($1)", lockKey); err != nil {
		t.Fatal(err)
	}
	waitFor("the held COMMIT did not complete after the release", func() bool {
		var n int
		if err := plain.QueryRow(t.Context(), "SELECT count(*) FROM cancel_scope").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	})
}

// startCancelScopeUnixProxy points cfg at a Unix socket that forwards to the
// database that cfg named. It skips the test when that database accepts TLS
// only, or when the temporary directory is too long for a socket path.
func startCancelScopeUnixProxy(t *testing.T, cfg *pgxpool.Config) {
	t.Helper()
	cc := cfg.ConnConfig
	plaintext := cc.TLSConfig == nil
	for _, fallback := range cc.Fallbacks {
		plaintext = plaintext || fallback.TLSConfig == nil
	}
	if !plaintext {
		t.Skip("the test database URL requires TLS")
	}
	upNetwork, upAddr := pgconn.NetworkAddress(cc.Host, cc.Port)
	// Not t.TempDir: its path holds the test name and can pass the socket path
	// limit of the operating system.
	dir, err := os.MkdirTemp("", "cf")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	const port = 5432
	path := filepath.Join(dir, ".s.PGSQL.5432")
	// macOS allows 103 bytes, fewer than Linux.
	if len(path) > 103 {
		t.Skipf("the temporary directory is too long for a Unix socket (%d bytes)", len(path))
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { _ = client.Close() }()
				upstream, err := net.DialTimeout(upNetwork, upAddr, 10*time.Second)
				if err != nil {
					return
				}
				defer func() { _ = upstream.Close() }()
				done := make(chan struct{}, 2)
				go func() { _, _ = io.Copy(upstream, client); done <- struct{}{} }()
				go func() { _, _ = io.Copy(client, upstream); done <- struct{}{} }()
				<-done
				_ = upstream.Close()
				_ = client.Close()
				<-done
			}()
		}
	}()
	cc.Host, cc.Port = dir, port
	cc.TLSConfig, cc.Fallbacks = nil, nil
}
