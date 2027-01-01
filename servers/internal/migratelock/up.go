// SPDX-License-Identifier: FSL-1.1-ALv2

package migratelock

import (
	"context"
	"database/sql"
	"io/fs"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// Up applies the pending Goose migrations of a server at startup, while it
// holds the session advisory lock lockID, which Wrap releases. migrations
// holds the SQL files at its root. The caller opens db for the migrations and
// closes it.
func Up(ctx context.Context, db *sql.DB, migrations fs.FS, lockID int64, goMigrations ...*goose.Migration) error {
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockID(lockID))
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations, goose.WithSessionLocker(Wrap(locker)), goose.WithDisableGlobalRegistry(true), goose.WithGoMigrations(goMigrations...))
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}
