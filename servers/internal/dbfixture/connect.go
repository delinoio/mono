// SPDX-License-Identifier: FSL-1.1-ALv2

package dbfixture

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Connect opens a standalone session, outside any pool, to a fixture database
// URL. Fixture URLs may carry pool_* options, which only the pool parser
// removes: pgx.Connect would send them to PostgreSQL as startup parameters,
// and the server rejects unknown parameters. The caller closes the session.
func Connect(ctx context.Context, url string) (*pgx.Conn, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// The parse error can quote parts of the URL.
		return nil, errors.New("parse fixture database URL: invalid database configuration")
	}
	return pgx.ConnectConfig(ctx, cfg.ConnConfig)
}
