// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/integration"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// startingCheckVendor records the integrations whose STARTING claims the Hub
// checks. It confirms no start.
type startingCheckVendor struct {
	unimplementedVendor
	checked []string
}

func (v *startingCheckVendor) CheckStarted(_ context.Context, in integration.Integration, _ []*Claim, _ func(string)) error {
	v.checked = append(v.checked, in.ID)
	return nil
}

// cancelOnQuery cancels a context when a statement that contains match starts,
// so that the statement fails because its context ended.
type cancelOnQuery struct {
	match  string
	cancel context.CancelFunc
}

func (c cancelOnQuery) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, c.match) {
		c.cancel()
	}
	return ctx
}

func (cancelOnQuery) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func startingCheckHub(d *db.DB, v Vendor, logs *lockedBuffer) *Hub {
	return &Hub{
		svc:          &api.Service{DB: d},
		engine:       &work.Engine{},
		integrations: &integration.Store{},
		log:          slog.New(slog.NewJSONHandler(logs, nil)),
		vendors:      map[sandrunv1.AgentVendor]Vendor{fixtureVendor: v},
	}
}

// startingCheckEvents decodes the JSON log records that logs holds.
func startingCheckEvents(t *testing.T, logs *lockedBuffer) []map[string]any {
	t.Helper()
	var events []map[string]any
	for line := range strings.Lines(logs.String()) {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode log record %q: %v", line, err)
		}
		events = append(events, event)
	}
	return events
}

// seedStartingClaim stores an organization, an integration and a held claim of
// a STARTING request whose runner waits for work.
func seedStartingClaim(t *testing.T, d *db.DB) (orgID, integrationID string) {
	t.Helper()
	orgID, integrationID = api.NewID(), api.NewID()
	requestID, runnerID, profileID := api.NewID(), api.NewID(), api.NewID()
	insertOrganization(t, d, orgID, nil)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO agent_integrations (agent_integration_id, organization_id, vendor, name, create_time, update_time)
		VALUES ($1, $2, $3, 'integration', now(), now())`, integrationID, orgID, int16(fixtureVendor))
	exec(`INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key,
		state, priority, queue_time, queue_deadline, runner_id, create_time, update_time)
		VALUES ($1, $2, $3, $4, $5, $1::uuid::text, $6, $7, now(), now() + interval '1 hour', $8, now(), now())`,
		requestID, orgID, profileID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION), int16(work.SourceCursor),
		int16(sandrunv1.RequestState_REQUEST_STATE_STARTING), int16(sandrunv1.Priority_PRIORITY_NORMAL), runnerID)
	exec(`INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
		request_id, idempotency_key, create_request, create_time, update_time)
		VALUES ($1, $2, $3, $4, $5, $6, $7, gen_random_uuid(), ''::bytea, now(), now())`,
		runnerID, orgID, profileID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION), int16(linux),
		int16(sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK), requestID)
	exec(`INSERT INTO agent_claims (request_id, organization_id, agent_integration_id, vendor,
		vendor_request_id, worker_id, state, create_time, update_time)
		VALUES ($1, $2, $3, $4, $1::uuid::text, 'worker', $5, now(), now())`,
		requestID, orgID, integrationID, int16(fixtureVendor), int16(ClaimHeld))
	return orgID, integrationID
}

// A failed claim lookup is logged while the context is live. A closed pool
// makes the lookup fail, so the test needs no database; see newClosedPool.
func TestCheckStartingLogsFailedClaimLookup(t *testing.T) {
	// Not parallel: newClosedPool calls t.Setenv.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want int
	}{
		{name: "live context", ctx: t.Context(), want: 1},
		{name: "canceled context", ctx: canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := &lockedBuffer{}
			startingCheckHub(&db.DB{Pool: newClosedPool(t)}, &startingCheckVendor{}, logs).checkStarting(tc.ctx)
			events := startingCheckEvents(t, logs)
			if len(events) != tc.want {
				t.Fatalf("log records = %v, want %d", events, tc.want)
			}
			for _, event := range events {
				if event["level"] != "WARN" || event["msg"] != "agent_starting_claims_poll_failed" || event["error"] == "" {
					t.Fatalf("log record = %v", event)
				}
			}
		})
	}
}

// A failed integration read is logged with its IDs, and the round still checks
// the other integrations. An infinite create_time cannot be read into a Go
// time, so only the read of that integration fails.
func TestCheckStartingLogsFailedIntegrationRead(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	brokenOrg, brokenID := seedStartingClaim(t, database)
	_, healthyID := seedStartingClaim(t, database)
	if _, err := database.Pool.Exec(t.Context(), "UPDATE agent_integrations SET create_time = 'infinity' WHERE agent_integration_id = $1", brokenID); err != nil {
		t.Fatal(err)
	}
	logs, v := &lockedBuffer{}, &startingCheckVendor{}
	startingCheckHub(database, v, logs).checkStarting(t.Context())
	if len(v.checked) != 1 || v.checked[0] != healthyID {
		t.Fatalf("checked integrations = %v, want %v", v.checked, healthyID)
	}
	events := startingCheckEvents(t, logs)
	if len(events) != 1 {
		t.Fatalf("log records = %v, want 1", events)
	}
	if e := events[0]; e["level"] != "WARN" || e["msg"] != "agent_starting_integration_load_failed" ||
		e["organization_id"] != brokenOrg || e["agent_integration_id"] != brokenID || e["error"] == nil {
		t.Fatalf("log record = %v", e)
	}
}

// An integration read that fails because the context ended is not logged.
func TestCheckStartingCanceledIntegrationReadLogsNothing(t *testing.T) {
	t.Parallel()
	url := dbtest.NewURL(t)
	seed, err := dbtest.OpenWithin(t.Context(), url, dbtest.OpenTimeout)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(seed.Close)
	seedStartingClaim(t, seed)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Tracer = cancelOnQuery{match: "FROM agent_integrations WHERE", cancel: cancel}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	logs, v := &lockedBuffer{}, &startingCheckVendor{}
	startingCheckHub(&db.DB{Pool: pool}, v, logs).checkStarting(ctx)
	if ctx.Err() == nil {
		t.Fatal("the integration read did not run")
	}
	if len(v.checked) != 0 {
		t.Fatalf("checked integrations = %v, want none", v.checked)
	}
	if got := logs.String(); got != "" {
		t.Fatalf("log records = %s, want none", got)
	}
}
