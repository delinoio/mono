// SPDX-License-Identifier: FSL-1.1-ALv2

package dbfixture

import (
	"context"
	"errors"
	"log/slog"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// validLeaseName keeps a leased name safe in the creator lock statement and
// whole as a Postgres identifier.
var validLeaseName = regexp.MustCompile(`^[A-Za-z0-9_]{1,63}$`)

var errLeaseConnect = errors.New("cannot connect to the Postgres admin database")

// Lease creates the database name on the server of the admin URL for a program
// outside Go tests, such as the e2e-db command, and returns the function that
// drops it. The statements quote the name, so it keeps its upper case. Lease
// follows the create and cleanup rules of Fixture: after an ambiguous create
// result it waits for the creator session and drops the database before it
// returns the error, and a definite create error or a name that already exists
// drops nothing. The errors name the failed operation and the database but
// never the connection error.
func Lease(admin, name string) (release func() error, err error) {
	cfg, err := pgxpool.ParseConfig(admin)
	if err != nil {
		// The parse error can quote parts of the URL.
		return nil, errLeaseConnect
	}
	return lease(cfg.ConnConfig, name)
}

// lease is Lease with a parsed connection configuration.
func lease(cfg *pgx.ConnConfig, name string) (func() error, error) {
	if !validLeaseName.MatchString(name) {
		return nil, errors.New("invalid database name")
	}
	identifier := pgx.Identifier{name}.Sanitize()
	drop := func(waitForCreator bool) error {
		return dropByIdentifier(name, identifier, waitForCreator, cleanupTimeout, func(ctx context.Context) (adminConn, error) {
			return pgx.ConnectConfig(ctx, cfg)
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	var pending bool
	connectErr, createErr := onCreatorSession(ctx, cfg, func(exec func(string) error, exists func(string) (bool, error)) error {
		return createDatabaseByStatement(name, "CREATE DATABASE "+identifier, exec, func() (bool, error) {
			return exists(name)
		}, func(bool) {
			// A successful or an ambiguous create leaves a database to drop.
			pending = true
		})
	})
	if connectErr != nil {
		return nil, errLeaseConnect
	}
	if createErr != nil {
		err := errors.New("Postgres failed to execute CREATE DATABASE " + identifier)
		if !pending {
			return nil, err
		}
		slog.Warn("database create result is unknown; dropping the database", "database", name)
		if dropErr := drop(true); dropErr != nil {
			return nil, errors.Join(err, dropErr)
		}
		slog.Info("dropped the database after the unknown create result", "database", name)
		return nil, err
	}
	return func() error { return drop(false) }, nil
}
