// SPDX-License-Identifier: FSL-1.1-ALv2

package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/lino-api/internal/assistant"
	"github.com/jackc/pgx/v5/pgconn"
)

type workerLogRecords chan []byte

func (r workerLogRecords) Write(p []byte) (int, error) {
	r <- slices.Clone(p)
	return len(p), nil
}

func TestWorkerFailureLogs(t *testing.T) {
	const owner = "synthetic-private-owner"
	const prompt = "synthetic-private-prompt"
	for _, test := range []struct {
		name, stage, message, level, class string
		reservation                        bool
		multipleTurns                      bool
	}{
		{name: "claim", stage: "claim", message: "lino_claim_failed", level: "ERROR", class: "database"},
		{name: "single reservation", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database", reservation: true},
		{name: "multiple reservations", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database", reservation: true, multipleTurns: true},
		{name: "turn transition", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database"},
		{name: "invalid turn ID", stage: "tick", message: "lino_tick_failed", level: "WARN", class: "database"},
		{name: "release", stage: "release", message: "lino_release_failed", level: "ERROR", class: "database"},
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
				if err := state.Configure(state.Settings, assistant.Execution{OrganizationID: id(t), RunnerProfileID: id(t), Vendor: "CODEX"}); err != nil {
					t.Fatal(err)
				}
				if _, err := state.SendMessage(id(t), prompt, nil); err != nil {
					t.Fatal(err)
				}
				if test.name == "invalid turn ID" {
					state.Turns[0].ID = prompt
				} else if test.multipleTurns {
					if _, err := state.SendMessage(id(t), prompt, nil); err != nil {
						t.Fatal(err)
					}
					// A recall can run alongside the first turn. Two plans cannot.
					state.Turns[1].Operation = "recall"
				} else {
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
			if test.class == "database" {
				if _, err := pool.Exec(ctx, `CREATE FUNCTION synthetic_worker_failure() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF (CASE TG_ARGV[0]
    WHEN 'claim' THEN OLD.lease_id IS NULL AND NEW.lease_id IS NOT NULL
    WHEN 'reserve' THEN NEW.state <> OLD.state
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
				fault := test.stage
				if test.reservation {
					fault = "reserve"
				}
				// The fault name comes from the fixture literals above.
				if _, err := pool.Exec(ctx, `CREATE TRIGGER synthetic_worker_failure BEFORE UPDATE ON assistants
FOR EACH ROW EXECUTE FUNCTION synthetic_worker_failure('`+fault+`')`); err != nil {
					t.Fatal(err)
				}
			}

			records := make(workerLogRecords, 16)
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(records, nil)))
			defer slog.SetDefault(previous)
			done := make(chan struct{})
			go func() {
				defer close(done)
				Run(ctx, pool, "", func(context.Context) (string, error) { return "synthetic-token", nil })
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

			var got map[string]string
			select {
			case record := <-records:
				if err := json.Unmarshal(record, &got); err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatalf("no worker failure record: %v", ctx.Err())
			}
			delete(got, "time")
			want := map[string]string{"msg": test.message, "level": test.level, "stage": test.stage, "error_class": test.class}
			if test.stage != "claim" {
				if !uuidv7.Valid(got["lease_id"]) {
					t.Errorf("invalid lease ID in %v", got)
				}
				delete(got, "lease_id")
			}
			if test.class == "database" {
				want["sqlstate"] = "P0001"
			}
			if turnID != "" {
				want["turn_id"] = turnID
			}
			if !maps.Equal(got, want) {
				t.Errorf("failure log = %v, want %v", got, want)
			}
			if test.reservation {
				cancel()
				<-done
				var rolledBack, released, delayed bool
				if err := pool.QueryRow(t.Context(), `SELECT state=$2, lease_id IS NULL AND lease_until IS NULL,
  next_wake >= $3::timestamptz + interval '5 seconds' FROM assistants WHERE owner_id=$1`, owner, payload, due).
					Scan(&rolledBack, &released, &delayed); err != nil {
					t.Fatal(err)
				}
				if !rolledBack || !released || !delayed {
					t.Errorf("reservation failure: rolled back=%t, lease released=%t, retry delayed=%t", rolledBack, released, delayed)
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
		{name: "invalid SQLSTATE", err: &pgconn.PgError{Code: private.Error()}, class: workerErrorDatabase},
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
