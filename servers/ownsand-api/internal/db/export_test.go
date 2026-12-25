// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"
	"log/slog"

	"github.com/pressly/goose/v3/database"
)

// MigrateWithStore runs the migrations like MigrateUpTo with wrapStore
// wrapping the version store of the goose provider.
func (d *DB) MigrateWithStore(ctx context.Context, logger *slog.Logger, maxVersion int64, wrapStore func(database.Store) database.Store) error {
	return d.migrateUpTo(ctx, logger, maxVersion, wrapStore)
}
