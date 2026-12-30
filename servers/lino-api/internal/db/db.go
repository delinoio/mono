// SPDX-License-Identifier: FSL-1.1-ALv2

// Package db owns the embedded Lino schema.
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
var files embed.FS

// Migrate uses a dedicated session because a pooled connection can outlive
// the migration and retain an advisory lock.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	migrations, err := fs.Sub(files, "migrations")
	if err != nil {
		return err
	}
	sqlDB := stdlib.OpenDB(*pool.Config().ConnConfig)
	defer sqlDB.Close()
	return migratelock.Up(ctx, sqlDB, migrations, 0x6c696e6f)
}
