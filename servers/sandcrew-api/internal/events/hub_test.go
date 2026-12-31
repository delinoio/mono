// SPDX-License-Identifier: FSL-1.1-ALv2

package events_test

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/events"
)

type logRecordHandler struct {
	records chan slog.Record
}

func (h *logRecordHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *logRecordHandler) Handle(_ context.Context, r slog.Record) error {
	h.records <- r.Clone()
	return nil
}
func (h *logRecordHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *logRecordHandler) WithGroup(string) slog.Handler      { return h }

func waitForLog(t *testing.T, records <-chan slog.Record, message string) slog.Record {
	t.Helper()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for {
		select {
		case r := <-records:
			if r.Message == message {
				return r
			}
		case <-timer.C:
			t.Fatalf("no %q log record", message)
		}
	}
}

func logAttrs(r slog.Record) map[string]any {
	attrs := map[string]any{}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	return attrs
}

func TestListenerConnectFailureLogsCause(t *testing.T) {
	t.Parallel()
	config, err := pgxpool.ParseConfig("postgres://test@127.0.0.1:1/test?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	logs := &logRecordHandler{records: make(chan slog.Record, 8)}
	hub := events.NewHub(&db.DB{Pool: pool}, slog.New(logs))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); hub.Run(ctx) }()
	failure := logAttrs(waitForLog(t, logs.records, "event_listener_lost"))
	cancel()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("listener did not stop after cancellation")
	}
	if fmt.Sprint(failure["stage"]) != "CONNECT" || failure["error_type"] == nil {
		t.Fatalf("listener failure cause was not logged: %#v", failure)
	}
}

// A stream can pass Ready just before a loss and subscribe just after the loss
// signal. The signal of the next LISTEN must reach it.
func TestSubscriptionAfterTheLossSignal(t *testing.T) {
	t.Parallel()
	d, gate := dbtest.GateListen(t, dbtest.New(t), events.Channel)
	logs := &logRecordHandler{records: make(chan slog.Record, 32)}
	hub := events.NewHub(d, slog.New(logs))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); hub.Run(ctx) }()
	t.Cleanup(func() { gate.Release(); cancel(); <-done })
	ready := func() {
		t.Helper()
		wait, stop := context.WithTimeout(t.Context(), 15*time.Second)
		defer stop()
		if err := hub.Ready(wait); err != nil {
			t.Fatal(err)
		}
	}
	subscribe := func() *events.Subscription {
		s := hub.Subscribe(func(events.Change) bool { return true })
		t.Cleanup(s.Close)
		return s
	}
	signalled := func(what string, s *events.Subscription) (map[string]events.Change, bool) {
		t.Helper()
		select {
		case <-s.C():
			return s.Take()
		case <-time.After(15 * time.Second):
			t.Fatal("no signal: " + what)
			return nil, false
		}
	}

	ready()
	before := subscribe()
	gate.Hold()
	if _, err := d.Pool.Exec(t.Context(), "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname=current_database() AND query LIKE 'LISTEN%'"); err != nil {
		t.Fatal(err)
	}
	if _, lost := signalled("loss", before); !lost {
		t.Fatal("the loss was not reported")
	}
	failure := logAttrs(waitForLog(t, logs.records, "event_listener_lost"))
	if fmt.Sprint(failure["stage"]) != "WAIT" || failure["error_type"] != "*pgconn.PgError" || failure["sqlstate"] != "57P01" {
		t.Fatalf("unexpected listener failure attributes: %#v", failure)
	}
	late := subscribe()
	select {
	case <-gate.Held():
	case <-time.After(15 * time.Second):
		t.Fatal("no new LISTEN")
	}
	if _, lost := late.Take(); lost {
		t.Fatal("a signal before the listener is back")
	}
	gate.Release()
	for _, s := range []*events.Subscription{before, late} {
		if _, lost := signalled("listening", s); !lost {
			t.Fatal("the gap was not reported")
		}
	}
	// A subscription that is made while the hub listens gets changes only.
	ready()
	fresh := subscribe()
	err := d.InTx(t.Context(), func(tx pgx.Tx) error {
		return events.Send(t.Context(), tx, events.Change{SessionID: "s", Sequence: 1})
	})
	if err != nil {
		t.Fatal(err)
	}
	if changes, lost := signalled("change", fresh); lost || changes["s"].Sequence != 1 {
		t.Fatal(changes, lost)
	}
	const invalidPayload = "invalid-payload-with-sensitive-content"
	if _, err := d.Pool.Exec(t.Context(), "SELECT pg_notify($1,$2)", events.Channel, "{\"payload\":\""+invalidPayload); err != nil {
		t.Fatal(err)
	}
	invalid := logAttrs(waitForLog(t, logs.records, "event_listener_payload_invalid"))
	if invalid["payload_bytes"] != int64(len("{\"payload\":\""+invalidPayload)) {
		t.Fatalf("unexpected invalid payload attributes: %#v", invalid)
	}
	if _, ok := invalid["payload"]; ok {
		t.Fatalf("invalid payload content was logged: %#v", invalid)
	}
	if strings.Contains(fmt.Sprint(invalid), invalidPayload) {
		t.Fatalf("invalid payload content was logged: %#v", invalid)
	}
	if err := d.InTx(t.Context(), func(tx pgx.Tx) error {
		return events.Send(t.Context(), tx, events.Change{SessionID: "after-invalid", Sequence: 2})
	}); err != nil {
		t.Fatal(err)
	}
	if changes, lost := signalled("change after invalid payload", fresh); lost || changes["after-invalid"].Sequence != 2 {
		t.Fatalf("invalid payload stopped notification delivery: changes=%v lost=%v", changes, lost)
	}
}

func TestListenerShutdownDoesNotLogFailure(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	logs := &logRecordHandler{records: make(chan slog.Record, 8)}
	hub := events.NewHub(d, slog.New(logs))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); hub.Run(ctx) }()
	wait, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	if err := hub.Ready(wait); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("listener did not stop after cancellation")
	}
	for {
		select {
		case r := <-logs.records:
			if r.Message == "event_listener_lost" {
				t.Fatalf("normal shutdown logged a listener failure: %#v", logAttrs(r))
			}
		default:
			return
		}
	}
}
