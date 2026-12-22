// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"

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
	d, err := openRetentionPool(t.Context(), url+sep+"timezone="+zone, dbtest.OpenTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	if err := checkRetentionTimeZone(t.Context(), d, zone, dbtest.OpenTimeout); err != nil {
		t.Fatal(err)
	}
	return d
}

// openRetentionPool opens the fixture pool. The connection and the readiness
// ping share the budget timeout.
func openRetentionPool(parent context.Context, url string, timeout time.Duration) (*db.DB, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	type result struct {
		d   *db.DB
		err error
	}
	done := make(chan result, 1)
	go func() {
		d, err := dbtest.OpenWithin(ctx, url, timeout)
		done <- result{d, err}
	}()
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		// db.Open closes the pool before it reports a failed ping, and pgx
		// waits up to 15 seconds for a silent server to close the connection.
		// Report at the deadline and close a late pool in the background.
		go func() {
			if late := <-done; late.d != nil {
				late.d.Close()
			}
		}()
		r.err = ctx.Err()
	}
	if r.err != nil {
		return nil, fmt.Errorf("open retention test database: %w", r.err)
	}
	return r.d, nil
}

// checkRetentionTimeZone checks within timeout that a session of d has the
// server time zone zone.
func checkRetentionTimeZone(parent context.Context, d *db.DB, zone string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	var got string
	if err := d.Pool.QueryRow(ctx, "SHOW TIME ZONE").Scan(&got); err != nil {
		return fmt.Errorf("query session time zone: %w", err)
	}
	if got != zone {
		return fmt.Errorf("session time zone = %q, want %q", got, zone)
	}
	return nil
}

const (
	// stalledBudget is the fixture budget against a stalled server.
	stalledBudget = time.Second
	// stalledWatchdog closes the stalled server, so a call that ignores its
	// budget fails the test instead of blocking until the package timeout.
	stalledWatchdog = 10 * time.Second
)

// stalledPostgres is a loopback server that completes the PostgreSQL startup
// and then stops answering, either at the readiness ping or, when answerPing is
// set, at the first statement after it. It returns the database URL and the SQL
// of each unanswered message. It never closes a stalled connection itself; the
// returned function closes the server.
func stalledPostgres(t *testing.T, answerPing bool) (string, <-chan string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu     sync.Mutex
		conns  []net.Conn
		closed bool
	)
	closeAll := func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		closed = true
		for _, c := range conns {
			_ = c.Close()
		}
	}
	watchdog := time.AfterFunc(stalledWatchdog, closeAll)
	t.Cleanup(func() {
		watchdog.Stop()
		closeAll()
	})
	stalled := make(chan string, 1)
	serve := func(c net.Conn) {
		defer func() { _ = c.Close() }()
		backend := pgproto3.NewBackend(c, c)
		startup, err := backend.ReceiveStartupMessage()
		if err != nil {
			return
		}
		// A cancel request only needs the server to close its connection.
		if _, ok := startup.(*pgproto3.StartupMessage); !ok {
			return
		}
		backend.Send(&pgproto3.AuthenticationOk{})
		backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		if backend.Flush() != nil {
			return
		}
		ping := answerPing
		for {
			msg, err := backend.Receive()
			if err != nil {
				return
			}
			var sql string
			switch m := msg.(type) {
			case *pgproto3.Query:
				sql = m.String
			case *pgproto3.Parse:
				sql = m.Query
			default:
				return
			}
			if !ping {
				select {
				case stalled <- sql:
				default:
				}
				_, _ = io.Copy(io.Discard, c)
				return
			}
			ping = false
			backend.Send(&pgproto3.EmptyQueryResponse{})
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			if backend.Flush() != nil {
				return
			}
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			if closed {
				mu.Unlock()
				_ = c.Close()
				return
			}
			conns = append(conns, c)
			mu.Unlock()
			go serve(c)
		}
	}()
	return "postgres://u:p@" + ln.Addr().String() + "/db?sslmode=disable", stalled, closeAll
}

// checkStalledFailure checks that err reports the deadline of the setup phase,
// that it arrived before the watchdog, and that the server stalled on wantSQL.
func checkStalledFailure(t *testing.T, err error, elapsed time.Duration, phase string, stalled <-chan string, wantSQL string) {
	t.Helper()
	if !errors.Is(err, context.DeadlineExceeded) || !strings.HasPrefix(err.Error(), phase+": ") {
		t.Errorf("error = %v, want a deadline error of phase %q", err, phase)
	}
	if elapsed >= stalledWatchdog {
		t.Errorf("failed after %v, want near %v", elapsed, stalledBudget)
	}
	select {
	case sql := <-stalled:
		if !strings.Contains(sql, wantSQL) {
			t.Errorf("server stalled on %q, want %q", sql, wantSQL)
		}
	case <-time.After(stalledWatchdog):
		t.Errorf("server never received %q", wantSQL)
	}
}

// TestOpenRetentionPoolBoundsStalledPing needs no database.
func TestOpenRetentionPoolBoundsStalledPing(t *testing.T) {
	t.Parallel()
	url, stalled, _ := stalledPostgres(t, false)
	start := time.Now()
	d, err := openRetentionPool(t.Context(), url, stalledBudget)
	elapsed := time.Since(start)
	if err == nil {
		d.Close()
		t.Fatal("open succeeded against a server that never answers the ping")
	}
	checkStalledFailure(t, err, elapsed, "open retention test database", stalled, "-- ping")
}

// TestCheckRetentionTimeZoneBoundsStalledQuery needs no database.
func TestCheckRetentionTimeZoneBoundsStalledQuery(t *testing.T) {
	t.Parallel()
	url, stalled, closeServer := stalledPostgres(t, true)
	d, err := openRetentionPool(t.Context(), url, dbtest.OpenTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	// Runs before d.Close, which would otherwise wait for the silent server.
	t.Cleanup(closeServer)
	start := time.Now()
	err = checkRetentionTimeZone(t.Context(), d, "UTC", stalledBudget)
	checkStalledFailure(t, err, time.Since(start), "query session time zone", stalled, "SHOW TIME ZONE")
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
						VALUES ($1, $2, gen_random_uuid(), 3, 1, $3, $6, 2, $4, $4, $5, $4, $4)`,
						ids[i], orgID, c.name, rt.now.Add(-cutoffAge-48*time.Hour), rt.now.Add(-c.age), reqEnded); err != nil {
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
					VALUES (gen_random_uuid(), $1, gen_random_uuid(), 3, 1, 'open', $3, 2, $2, $2, $2, $2)`, orgID, rt.now.Add(-cutoffAge-48*time.Hour), reqRunning); err != nil {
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
