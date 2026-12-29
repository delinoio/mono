// SPDX-License-Identifier: FSL-1.1-ALv2

package migrationconn

import (
	"maps"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestUTCUsesOnlyUTCTimeZone(t *testing.T) {
	// Skip service lookup so the parsed startup parameters come only from the URL.
	t.Setenv("PGSERVICE", "")

	config, err := pgx.ParseConfig("postgres://localhost/service?timezone=America/Los_Angeles&TimeZone=Pacific/Kiritimati&TIMEZONE=Asia/Seoul&application_name=service")
	if err != nil {
		t.Fatal(err)
	}
	originalParams := maps.Clone(config.RuntimeParams)
	migration := UTC(config)

	for key, value := range migration.RuntimeParams {
		if strings.EqualFold(key, "timezone") && key != "timezone" {
			t.Errorf("migration startup parameters retain %s=%q", key, value)
		}
	}
	if got := migration.RuntimeParams["timezone"]; got != "UTC" {
		t.Errorf("migration startup timezone = %q, want UTC", got)
	}
	if got := migration.RuntimeParams["application_name"]; got != "service" {
		t.Errorf("migration startup application_name = %q, want service", got)
	}
	if !maps.Equal(config.RuntimeParams, originalParams) {
		t.Fatal("migration configuration changed the source startup parameters")
	}
}
