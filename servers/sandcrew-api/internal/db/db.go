// SPDX-License-Identifier: FSL-1.1-ALv2

// Package db owns the SandCrew request pool and embedded schema.
package db

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/delinoio/mono/servers/internal/migratelock"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

//go:embed migrations/*.sql
var files embed.FS

type DB struct{ Pool *pgxpool.Pool }

func Open(ctx context.Context, url string) (*DB, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &DB{Pool: pool}, nil
}
func (d *DB) Close() { d.Pool.Close() }

// commitTimeout bounds a commit that no longer follows its caller.
const commitTimeout = 5 * time.Second

// InTx runs fn in one transaction. A canceled ctx rolls the transaction back
// until the commit starts, but does not interrupt the commit. PostgreSQL can
// apply a commit whose reply the client stopped reading, and the caller would
// then skip the log record, the metrics and the notifications that follow it.
// The change notification of a commit can cancel its own caller: the worker
// stops the collector as soon as it reads the ended session.
func (d *DB) InTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	// After a commit this returns pgx.ErrTxClosed and changes nothing.
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitTimeout)
	defer cancel()
	return tx.Commit(commit)
}

func (d *DB) Migrate(ctx context.Context) error {
	migrations, err := fs.Sub(files, "migrations")
	if err != nil {
		return err
	}
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockID(0x73616e6463726577))
	if err != nil {
		return err
	}
	sqlDB := stdlib.OpenDB(*d.Pool.Config().ConnConfig)
	defer sqlDB.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations, goose.WithSessionLocker(migratelock.Wrap(locker)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}

// WithSessionLock serializes creation and recovery across transactions and
// remote calls. Closing the dedicated connection releases even an uncertain
// acquisition, without returning a session lock to the request pool.
func (d *DB) WithSessionLock(ctx context.Context, id string, fn func(*pgx.Conn) error) (bool, error) {
	conn, err := pgx.ConnectConfig(ctx, d.Pool.Config().ConnConfig)
	if err != nil {
		return false, err
	}
	defer func() {
		end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Close(end)
	}()
	var acquired bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtextextended($1, 0))", id).Scan(&acquired); err != nil || !acquired {
		return false, err
	}
	return true, fn(conn)
}
