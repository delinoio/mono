// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

func TestRetireAgentSessions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 34))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	exec := func(sql string) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO organizations (organization_id,name,create_time) VALUES (gen_random_uuid(),'upgrade',now())")
	const integration = `INSERT INTO agent_integrations (agent_integration_id, organization_id, vendor, name, create_time, update_time)
 SELECT gen_random_uuid(), organization_id, 1, 'old', now(), now() FROM organizations`
	exec(integration)
	exec(`INSERT INTO requests (request_id,organization_id,runner_profile_id,kind,source,source_key,state,priority,queue_time,queue_deadline,create_time,update_time)
 SELECT gen_random_uuid(),organization_id,gen_random_uuid(),kind,source,'upgrade',1,2,now(),now(),now(),now()
 FROM organizations CROSS JOIN (VALUES (1,2),(2,3),(3,1)) kinds(kind,source)`)
	if err := d.Migrate(ctx, logger); err == nil || !strings.Contains(err.Error(), "Drain agent sessions") {
		t.Fatalf("upgrade with active work: %v", err)
	}
	exec("UPDATE requests SET state = 4, end_time = now() WHERE kind = 2")
	if err := d.Migrate(ctx, logger); err == nil || !strings.Contains(err.Error(), "Delete agent profiles") {
		t.Fatalf("upgrade with configuration: %v", err)
	}
	exec("DELETE FROM agent_integrations")
	if err := d.Migrate(ctx, logger); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{integration, "UPDATE requests SET end_time = NULL WHERE kind = 2"} {
		if _, err := d.Pool.Exec(ctx, sql); err == nil {
			t.Errorf("old writer succeeded: %s", sql)
		}
	}
	var n int
	if err := d.Pool.QueryRow(ctx, "SELECT count(*) FROM requests WHERE (kind=2) = (end_time IS NOT NULL)").Scan(&n); err != nil || n != 3 {
		t.Fatalf("preserved work = %d, %v", n, err)
	}
}
