// SPDX-License-Identifier: FSL-1.1-ALv2

// Package db owns the SandFlow request pool and embedded schema.
package db

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"github.com/delinoio/mono/servers/internal/migratelock"
	"github.com/delinoio/mono/servers/internal/pgtx"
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

// InTx runs fn in one transaction whose commit, once it started, no longer
// follows the cancellation of ctx (see pgtx.Run).
func (d *DB) InTx(ctx context.Context, fn func(pgx.Tx) error) error {
	return pgtx.Run(ctx, d.Pool, fn)
}

func (d *DB) Migrate(ctx context.Context) error {
	return d.migrate(ctx, 0)
}

func (d *DB) migrate(ctx context.Context, version int64) error {
	migrations, err := fs.Sub(files, "migrations")
	if err != nil {
		return err
	}
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockID(0x73616e64666c6f77))
	if err != nil {
		return err
	}
	sqlDB := stdlib.OpenDB(*d.Pool.Config().ConnConfig)
	defer sqlDB.Close()
	// Run the backfill outside Goose's transaction so a failed or interrupted
	// upgrade can keep completed batches and retry the remaining rows.
	backfill := goose.NewGoMigration(7, &goose.GoFunc{RunDB: func(ctx context.Context, _ *sql.DB) error {
		return d.ReconcileFinishedRuns(ctx)
	}}, nil)
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations,
		goose.WithSessionLocker(migratelock.Wrap(locker)), goose.WithDisableGlobalRegistry(true),
		goose.WithGoMigrations(backfill))
	if err != nil {
		return err
	}
	if version > 0 {
		_, err = provider.UpTo(ctx, version)
	} else {
		_, err = provider.Up(ctx)
	}
	return err
}
