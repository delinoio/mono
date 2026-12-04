// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/jobs"
)

// claimHeldState is agent.ClaimHeld. The agent package imports work, so a work
// test cannot import it; register.go also uses the literal.
const claimHeldState = 1

// retentionCase is one row of the ended work retention matrix.
type retentionCase struct {
	name string
	// age is how long before the run time the row ended.
	age time.Duration
	// heldClaim makes a request keep a held vendor claim; pendingCleanup sets
	// sandbox_cleanup on a runner.
	heldClaim, pendingCleanup bool
	kept                      bool
}

// retentionRunTimes are a spring-forward and a fall-back instant of the
// America/Denver calendar. A cutoff of 30 calendar days in that zone is 719
// and 721 elapsed hours before them.
var retentionRunTimes = []struct {
	name string
	now  time.Time
}{
	{"spring forward", time.Date(2026, 3, 10, 16, 0, 0, 0, time.UTC)},
	{"fall back", time.Date(2026, 11, 3, 16, 0, 0, 0, time.UTC)},
}

func openRetentionDB(t *testing.T, zone string) *db.DB {
	t.Helper()
	url := dbtest.NewURL(t)
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	ctx := context.Background()
	d, err := db.Open(ctx, url+sep+"timezone="+zone)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(d.Close)
	var got string
	if err := d.Pool.QueryRow(ctx, "SHOW TIME ZONE").Scan(&got); err != nil || got != zone {
		t.Fatalf("session time zone = %q, %v, want %q", got, err, zone)
	}
	return d
}

// TestEndedRequestRetentionUsesElapsedHoursInSessionTimeZone checks that the
// ended request job deletes by a cutoff of 720 elapsed hours in UTC and
// America/Denver sessions, keeps a request at the cutoff, and keeps a request
// whose vendor claim is held.
func TestEndedRequestRetentionUsesElapsedHoursInSessionTimeZone(t *testing.T) {
	t.Parallel()
	const cutoffAge = 720 * time.Hour
	cases := []retentionCase{
		{name: "before", age: cutoffAge + time.Second},
		{name: "one hour before", age: cutoffAge + time.Hour},
		{name: "at the cutoff", age: cutoffAge, kept: true},
		{name: "after", age: cutoffAge - time.Second, kept: true},
		{name: "one hour after", age: cutoffAge - time.Hour, kept: true},
		{name: "old with a held claim", age: cutoffAge + 24*time.Hour, heldClaim: true, kept: true},
	}
	for _, zone := range []string{"UTC", "America/Denver"} {
		for _, rt := range retentionRunTimes {
			t.Run(zone+" "+rt.name, func(t *testing.T) {
				t.Parallel()
				d := openRetentionDB(t, zone)
				ctx := context.Background()
				orgID, _ := uuidv7.NewString()
				integrationID, _ := uuidv7.NewString()
				if _, err := d.Pool.Exec(ctx, `INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'retention', $2)`, orgID, rt.now); err != nil {
					t.Fatal(err)
				}
				if _, err := d.Pool.Exec(ctx, `INSERT INTO agent_integrations (agent_integration_id, organization_id, vendor, name, create_time, update_time)
					VALUES ($1, $2, 1, 'retention', $3, $3)`, integrationID, orgID, rt.now); err != nil {
					t.Fatal(err)
				}
				ids := make([]string, len(cases))
				for i, c := range cases {
					ids[i], _ = uuidv7.NewString()
					if _, err := d.Pool.Exec(ctx, `INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key,
							state, priority, queue_time, queue_deadline, end_time, create_time, update_time)
						VALUES ($1, $2, gen_random_uuid(), 3, 1, $3, 3, 2, $4, $4, $5, $4, $4)`,
						ids[i], orgID, c.name, rt.now.Add(-cutoffAge-48*time.Hour), rt.now.Add(-c.age)); err != nil {
						t.Fatal(err)
					}
					if c.heldClaim {
						if _, err := d.Pool.Exec(ctx, `INSERT INTO agent_claims (request_id, organization_id, agent_integration_id, vendor,
								vendor_request_id, worker_id, state, create_time, update_time)
							VALUES ($1, $2, $3, 1, $4, 'worker', $5, $6, $6)`, ids[i], orgID, integrationID, c.name, claimHeldState, rt.now); err != nil {
							t.Fatal(err)
						}
					}
				}
				// An open request has no end time and is never eligible.
				if _, err := d.Pool.Exec(ctx, `INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key,
						state, priority, queue_time, queue_deadline, create_time, update_time)
					VALUES (gen_random_uuid(), $1, gen_random_uuid(), 3, 1, 'open', 3, 2, $2, $2, $2, $2)`, orgID, rt.now.Add(-cutoffAge-48*time.Hour)); err != nil {
					t.Fatal(err)
				}
				wantDeleted := int64(0)
				for _, c := range cases {
					if !c.kept {
						wantDeleted++
					}
				}
				n, err := jobs.SQLJob(d, "ended_requests", endedRequestsRetentionSQL).Run(ctx, rt.now)
				if err != nil || n != wantDeleted {
					t.Fatalf("deleted %d, %v, want %d", n, err, wantDeleted)
				}
				for i, c := range cases {
					var present bool
					if err := d.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM requests WHERE request_id = $1)", ids[i]).Scan(&present); err != nil {
						t.Fatal(err)
					}
					if present != c.kept {
						t.Errorf("%s: present = %v, want %v", c.name, present, c.kept)
					}
				}
				var open bool
				if err := d.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM requests WHERE source_key = 'open')").Scan(&open); err != nil || !open {
					t.Errorf("open request present = %v, %v, want true", open, err)
				}
			})
		}
	}
}

// TestEndedRunnerRetentionUsesElapsedHoursInSessionTimeZone is the runner
// counterpart: a cutoff of 720 elapsed hours in every session time zone, and a
// runner whose sandbox cleanup is pending stays.
func TestEndedRunnerRetentionUsesElapsedHoursInSessionTimeZone(t *testing.T) {
	t.Parallel()
	const cutoffAge = 720 * time.Hour
	cases := []retentionCase{
		{name: "before", age: cutoffAge + time.Second},
		{name: "one hour before", age: cutoffAge + time.Hour},
		{name: "at the cutoff", age: cutoffAge, kept: true},
		{name: "after", age: cutoffAge - time.Second, kept: true},
		{name: "one hour after", age: cutoffAge - time.Hour, kept: true},
		{name: "old with pending cleanup", age: cutoffAge + 24*time.Hour, pendingCleanup: true, kept: true},
	}
	for _, zone := range []string{"UTC", "America/Denver"} {
		for _, rt := range retentionRunTimes {
			t.Run(zone+" "+rt.name, func(t *testing.T) {
				t.Parallel()
				d := openRetentionDB(t, zone)
				ctx := context.Background()
				orgID, _ := uuidv7.NewString()
				if _, err := d.Pool.Exec(ctx, `INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'retention', $2)`, orgID, rt.now); err != nil {
					t.Fatal(err)
				}
				ids := make([]string, len(cases))
				for i, c := range cases {
					ids[i], _ = uuidv7.NewString()
					if _, err := d.Pool.Exec(ctx, `INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
							idempotency_key, create_request, sandbox_cleanup, create_time, end_time, update_time)
						VALUES ($1, $2, gen_random_uuid(), 3, 1, 8, gen_random_uuid(), ''::bytea, $3, $4, $5, $4)`,
						ids[i], orgID, c.pendingCleanup, rt.now.Add(-cutoffAge-48*time.Hour), rt.now.Add(-c.age)); err != nil {
						t.Fatal(err)
					}
				}
				// An open runner has no end time and is never eligible.
				openID, _ := uuidv7.NewString()
				if _, err := d.Pool.Exec(ctx, `INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
						idempotency_key, create_request, create_time, update_time)
					VALUES ($1, $2, gen_random_uuid(), 3, 1, 5, gen_random_uuid(), ''::bytea, $3, $3)`, openID, orgID, rt.now.Add(-cutoffAge-48*time.Hour)); err != nil {
					t.Fatal(err)
				}
				wantDeleted := int64(0)
				for _, c := range cases {
					if !c.kept {
						wantDeleted++
					}
				}
				n, err := jobs.SQLJob(d, "ended_runners", endedRunnersRetentionSQL).Run(ctx, rt.now)
				if err != nil || n != wantDeleted {
					t.Fatalf("deleted %d, %v, want %d", n, err, wantDeleted)
				}
				for i, c := range cases {
					var present bool
					if err := d.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM runners WHERE runner_id = $1)", ids[i]).Scan(&present); err != nil {
						t.Fatal(err)
					}
					if present != c.kept {
						t.Errorf("%s: present = %v, want %v", c.name, present, c.kept)
					}
				}
				var open bool
				if err := d.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM runners WHERE runner_id = $1)", openID).Scan(&open); err != nil || !open {
					t.Errorf("open runner present = %v, %v, want true", open, err)
				}
			})
		}
	}
}
