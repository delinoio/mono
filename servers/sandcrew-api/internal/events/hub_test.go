// SPDX-License-Identifier: FSL-1.1-ALv2

package events_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/events"
)

// A stream can pass Ready just before a loss and subscribe just after the loss
// signal. The signal of the next LISTEN must reach it.
func TestSubscriptionAfterTheLossSignal(t *testing.T) {
	d, gate := dbtest.GateListen(t, dbtest.New(t), events.Channel)
	hub := events.NewHub(d, slog.New(slog.DiscardHandler))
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
}
