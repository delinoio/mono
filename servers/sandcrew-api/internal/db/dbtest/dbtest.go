// SPDX-License-Identifier: FSL-1.1-ALv2

// Package dbtest gives each integration test an isolated, migrated database.
package dbtest

import (
	"context"
	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"testing"
	"time"
)

var fixture = dbfixture.Fixture{
	EnvVar: "SANDCREW_TEST_DATABASE_URL", NamePrefix: "sandcrew_test_",
	Migrate: func(ctx context.Context, url string, _ int64) error {
		d, err := db.Open(ctx, url)
		if err != nil {
			return err
		}
		defer d.Close()
		return d.Migrate(ctx)
	},
}

func New(t testing.TB) *db.DB {
	t.Helper()
	u := fixture.NewURL(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	d, err := db.Open(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}
func ID(t testing.TB) string {
	t.Helper()
	s, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func Session(t testing.TB, d *db.DB) (org, id string) {
	t.Helper()
	org, id = ID(t), ID(t)
	_, err := d.Pool.Exec(t.Context(), `INSERT INTO sessions (session_id,organization_id,owner_user_id,vendor,runner_profile_id,guest_os,dev_session_id,state,vendor_credential_id,user_generation,client_request_id,request_fingerprint)
 VALUES ($1,$2,'owner',1,$3,1,$4,1,$5,1,$6,'fingerprint')`, id, org, ID(t), ID(t), ID(t), ID(t))
	if err != nil {
		t.Fatal(err)
	}
	return org, id
}
