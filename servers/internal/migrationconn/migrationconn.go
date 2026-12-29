// SPDX-License-Identifier: FSL-1.1-ALv2

// Package migrationconn prepares the connection settings of the dedicated
// connections that run Goose startup migrations.
//
// Goose stores the application time of a migration in a `timestamp` column
// without a time zone, from now() in the session time zone. UTC keeps those
// times comparable, whatever the database or the connection URL sets, so that
// a later migration can read them.
package migrationconn

import (
	"strings"

	"github.com/jackc/pgx/v5"
)

// UTC returns a copy of config whose startup parameters hold exactly one time
// zone entry, set to UTC. It does not change config.
func UTC(config *pgx.ConnConfig) *pgx.ConnConfig {
	config = config.Copy()
	// pgx preserves startup parameter names. PostgreSQL treats their case
	// variants as the same setting, so remove every variant before setting UTC.
	for name := range config.RuntimeParams {
		if strings.EqualFold(name, "timezone") {
			delete(config.RuntimeParams, name)
		}
	}
	config.RuntimeParams["timezone"] = "UTC"
	return config
}
