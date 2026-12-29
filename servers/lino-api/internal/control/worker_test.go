// SPDX-License-Identifier: FSL-1.1-ALv2

package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/lino-api/internal/assistant"
	"github.com/delinoio/mono/servers/lino-api/internal/db"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type workerLogRecords chan []byte

func (r workerLogRecords) Write(p []byte) (int, error) {
	r <- slices.Clone(p)
	return len(p), nil
}

type workerQueryInterruption struct {
	prefix           string
	fired, interrupt atomic.Bool
}

func (f *workerQueryInterruption) TraceQueryStart(ctx context.Context, _ *pgx.Conn, query pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(query.SQL, f.prefix) && f.fired.CompareAndSwap(false, true) {
		f.interrupt.Store(true)
	}
	return ctx
}

func (*workerQueryInterruption) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestWorkerFailureLogs(t *testing.T) {
	const owner = "synthetic-private-owner"
	const prompt = "synthetic-private-prompt"
	for _, test := range []struct {
		name, stage, message, level, class, fault string
		multipleTurns, withCleanup, cancelSecond  bool
		interruptedQuery                          string
	}{
		{name: "claim", stage: "claim", message: "lino_claim_failed", level: "ERROR", class: "database"},
		{name: "claim transport", stage: "claim", message: "lino_claim_failed", level: "ERROR", class: "database", interruptedQuery: "UPDATE assistants SET lease_id=$1"},
		{name: "single reservation", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database", fault: "reserve"},
		{name: "reservation transport", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database", fault: "reserve", interruptedQuery: "UPDATE assistants SET state=$2"},
		{name: "reservation without runtime", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database", fault: "reserve"},
		{name: "reservation without budget", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database", fault: "reserve"},
		{name: "multiple reservations", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database", fault: "reserve", multipleTurns: true},
		{name: "ready and budget blocked", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database", fault: "reserve", multipleTurns: true},
		{name: "single blocked turn", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database", fault: "block"},
		{name: "multiple blocked turns", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database", fault: "block", multipleTurns: true},
		{name: "blocked turn after cancellation", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database", fault: "block", cancelSecond: true},
		{name: "blocked turn and cleanup", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database", fault: "block", withCleanup: true},
		{name: "turn transition", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database"},
		{name: "invalid turn ID", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database"},
		{name: "release", stage: "release", message: "lino_release_failed", level: "ERROR", class: "database"},
		{name: "release transport", stage: "release", message: "lino_release_failed", level: "ERROR", class: "database", interruptedQuery: "UPDATE assistants SET lease_id=NULL"},
		{name: "state decode", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "state_decode"},
		{name: "success"},
	} {
		t.Run(test.name, func(t *testing.T) {
			pool := database(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			state := assistant.NewState()
			var turnID string
			if test.stage == "tick" && test.class == "database" {
				settings := state.Settings
				execution := assistant.Execution{OrganizationID: id(t), RunnerProfileID: id(t), Vendor: "CODEX"}
				switch test.name {
				case "reservation without runtime":
					execution = assistant.Execution{}
				case "reservation without budget":
					settings.DailyModelTurns = 0
				case "ready and budget blocked":
					settings.DailyModelTurns = 1
				}
				if err := state.Configure(settings, execution); err != nil {
					t.Fatal(err)
				}
				if _, err := state.SendMessage(id(t), prompt, nil); err != nil {
					t.Fatal(err)
				}
				if test.multipleTurns || test.cancelSecond {
					if _, err := state.SendMessage(id(t), prompt, nil); err != nil {
						t.Fatal(err)
					}
					// A recall can run alongside the first turn. Two plans cannot.
					state.Turns[1].Operation = "recall"
				}
				if test.withCleanup {
					queued := fmt.Sprintf(`{"Cleanup":[{"OrganizationID":%q,"RequestID":%q,"Next":"2000-01-01T00:00:00Z"}]}`, state.Execution.OrganizationID, id(t))
					if err := json.Unmarshal([]byte(queued), &state); err != nil {
						t.Fatal(err)
					}
				}
				if test.name == "invalid turn ID" {
					state.Turns[0].ID = prompt
				} else if !test.multipleTurns && !test.withCleanup {
					turnID = state.Turns[0].ID
				}
			}
			payload, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			if test.name == "state decode" {
				payload = []byte(`{"Turns":"synthetic-private-state"}`)
			}
			var due time.Time
			if err := pool.QueryRow(ctx, `INSERT INTO assistants(owner_id,state,next_wake) VALUES ($1,$2,statement_timestamp())
RETURNING next_wake`, owner, payload).Scan(&due); err != nil {
				t.Fatal(err)
			}
			if test.class == "database" && test.interruptedQuery == "" {
				if _, err := pool.Exec(ctx, `CREATE FUNCTION synthetic_worker_failure() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF (CASE TG_ARGV[0]
    WHEN 'claim' THEN OLD.lease_id IS NULL AND NEW.lease_id IS NOT NULL
    WHEN 'reserve' THEN NEW.state <> OLD.state
    WHEN 'block' THEN convert_from(NEW.state,'UTF8')::jsonb #>> '{Turns,0,LastProblem}' <> ''
    WHEN 'tick' THEN NEW.state <> OLD.state AND convert_from(NEW.state,'UTF8')::jsonb #>> '{Turns,0,Prompt}' <> ''
    WHEN 'release' THEN OLD.lease_id IS NOT NULL AND NEW.lease_id IS NULL
  END) THEN
    RAISE EXCEPTION USING ERRCODE='P0001', MESSAGE='synthetic-private-db-error',
      DETAIL=OLD.owner_id || ' ' || convert_from(NEW.state,'UTF8');
  END IF;
  RETURN NEW;
END;
$$`); err != nil {
					t.Fatal(err)
				}
				fault := test.fault
				if fault == "" {
					fault = test.stage
				}
				// The fault name comes from the fixture literals above.
				if _, err := pool.Exec(ctx, `CREATE TRIGGER synthetic_worker_failure BEFORE UPDATE ON assistants
FOR EACH ROW EXECUTE FUNCTION synthetic_worker_failure('`+fault+`')`); err != nil {
					t.Fatal(err)
				}
			}

			workerPool := pool
			transport := workerQueryInterruption{prefix: test.interruptedQuery}
			if test.interruptedQuery != "" {
				cfg := pool.Config()
				cfg.MaxConns = 1
				cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
				cfg.ConnConfig.Tracer = &transport
				cfg.ConnConfig.AfterNetConnect = func(_ context.Context, _ *pgconn.Config, conn net.Conn) (net.Conn, error) {
					return interruptedDatabaseConn{Conn: conn, interrupt: &transport.interrupt}, nil
				}
				workerPool, err = pgxpool.NewWithConfig(ctx, cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(workerPool.Close)
				if err := workerPool.Ping(ctx); err != nil {
					t.Fatal(err)
				}
			}

			records := make(workerLogRecords, 16)
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(records, nil)))
			defer slog.SetDefault(previous)
			done := make(chan struct{})
			rollbackState, savedWake := payload, due
			go func() {
				defer close(done)
				Run(ctx, workerPool, "", func(work context.Context) (string, error) {
					if test.cancelSecond {
						// Apply a concurrent cancellation after the reservation committed.
						if err := (store{pool: pool}).update(ctx, owner, func(s *assistant.State) error {
							if len(s.Turns) != 2 || s.ModelTurns != 2 {
								return errors.New("expected two committed reservations")
							}
							s.Turns = s.Turns[:1]
							return nil
						}); err != nil {
							t.Error(err)
							return "", err
						}
					}
					if test.fault == "block" {
						err := pool.QueryRow(work, `SELECT state,next_wake FROM assistants WHERE owner_id=$1`, owner).
							Scan(&rollbackState, &savedWake)
						if err != nil {
							t.Error(err)
							return "", err
						}
						return "", errors.New("synthetic-private-credential-error")
					}
					return "synthetic-token", nil
				})
			}()
			defer func() {
				cancel()
				<-done
			}()

			if test.message == "" {
				poll := time.NewTicker(20 * time.Millisecond)
				defer poll.Stop()
				for range poll.C {
					var finished bool
					err := pool.QueryRow(ctx, `SELECT next_wake IS NULL AND lease_id IS NULL FROM assistants WHERE owner_id=$1`, owner).Scan(&finished)
					if err != nil {
						t.Fatal(err)
					}
					if finished {
						break
					}
				}
				cancel()
				<-done
				select {
				case record := <-records:
					t.Fatalf("successful tick logged a failure: %s", record)
				default:
				}
				return
			}

			readLog := func() map[string]string {
				t.Helper()
				var fields map[string]string
				select {
				case record := <-records:
					if err := json.Unmarshal(record, &fields); err != nil {
						t.Fatal(err)
					}
				case <-ctx.Done():
					t.Fatalf("no worker failure record: %v", ctx.Err())
				}
				delete(fields, "time")
				return fields
			}
			if test.fault == "block" {
				if got := readLog(); !maps.Equal(got, map[string]string{"msg": "lino_credential_unavailable", "level": "WARN"}) {
					t.Errorf("unexpected credential failure log = %v", got)
				}
			}
			got := readLog()
			if test.interruptedQuery != "" && (!transport.fired.Load() || transport.interrupt.Load()) {
				t.Error("the worker did not read the interrupted PostgreSQL response")
			}
			want := map[string]string{"msg": test.message, "level": test.level, "stage": test.stage, "error_class": test.class}
			if test.stage != "claim" {
				if !uuidv7.Valid(got["lease_id"]) {
					t.Errorf("invalid lease ID in %v", got)
				}
				delete(got, "lease_id")
			}
			if test.class == "database" && test.interruptedQuery == "" {
				want["sqlstate"] = "P0001"
			}
			if turnID != "" {
				want["turn_id"] = turnID
			}
			if !maps.Equal(got, want) {
				t.Errorf("failure log = %v, want %v", got, want)
			}
			if test.fault == "reserve" || test.fault == "block" {
				cancel()
				<-done
				var rolledBack, released bool
				var nextWake time.Time
				if err := pool.QueryRow(t.Context(), `SELECT state=$2, lease_id IS NULL AND lease_until IS NULL,
					next_wake FROM assistants WHERE owner_id=$1`, owner, rollbackState).
					Scan(&rolledBack, &released, &nextWake); err != nil {
					t.Fatal(err)
				}
				if !rolledBack || !released {
					t.Errorf("state rolled back=%t, lease released=%t", rolledBack, released)
				}
				if test.fault == "reserve" || test.withCleanup {
					if nextWake.Before(savedWake.Add(5 * time.Second)) {
						t.Error("overdue retry was not delayed")
					}
				} else if !nextWake.Equal(savedWake) {
					t.Error("release changed the wake time of the reserved turns")
				}
			}
		})
	}
}

func TestClassifyWorkerError(t *testing.T) {
	private := errors.New("synthetic-private-error")
	for _, test := range []struct {
		name  string
		err   error
		class workerErrorClass
		code  slog.Attr
	}{
		{name: "connect", err: connect.NewError(connect.CodeUnavailable, private), class: workerErrorConnect, code: slog.String("connect_code", "unavailable")},
		{name: "deadline", err: context.DeadlineExceeded, class: workerErrorDeadline},
		{name: "canceled", err: context.Canceled, class: workerErrorCanceled},
		{name: "database deadline", err: db.WrapError(context.DeadlineExceeded), class: workerErrorDeadline},
		{name: "database cancellation", err: db.WrapError(context.Canceled), class: workerErrorCanceled},
		{name: "invalid SQLSTATE", err: &pgconn.PgError{Code: private.Error()}, class: workerErrorDatabase},
		{name: "database read", err: db.WrapError(io.EOF), class: workerErrorDatabase},
		{name: "non-database read", err: io.EOF, class: workerErrorOther},
		{name: "other", err: private, class: workerErrorOther},
	} {
		t.Run(test.name, func(t *testing.T) {
			class, code := classifyWorkerError(fmt.Errorf("transition: %w", test.err))
			if class != test.class || !code.Equal(test.code) {
				t.Errorf("got class %q and code %v, want %q and %v", class, code, test.class, test.code)
			}
		})
	}
}
