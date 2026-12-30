// SPDX-License-Identifier: FSL-1.1-ALv2

// Package db initializes the Hybrid control plane in a dedicated database.
package db

import (
	"context"
	"embed"
	"io/fs"

	"github.com/delinoio/mono/servers/internal/migratelock"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

//go:embed migrations/*.sql
var migrations embed.FS

func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err = migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

func migrate(ctx context.Context, pool *pgxpool.Pool) error {
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	schema, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	return migratelock.Up(ctx, sqlDB, schema, 0x67617465776179)
}
