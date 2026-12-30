// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/secrets"
)

const testComponent = "test_component"

// componentStartHandler runs onStart inside the lease_component_started record
// of the test component. The record is after the check of OnAcquire and before
// Run, so onStart acts between the two.
type componentStartHandler struct {
	slog.Handler
	onStart func()
}

func (h componentStartHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "lease_component_started" {
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "component" && a.Value.String() == testComponent {
				h.onStart()
			}
			return true
		})
	}
	return h.Handler.Handle(ctx, r)
}

// newLeaseTestApp wires an app with one lease component on database. It
// returns the number of Run calls and a channel that receives the context of
// each Run.
func newLeaseTestApp(t *testing.T, database *db.DB, onStart func()) (*App, *atomic.Int32, <-chan context.Context) {
	t.Helper()
	key, err := secrets.GenerateKey("k1")
	if err != nil {
		t.Fatal(err)
	}
	ring, err := secrets.NewKeyring(key)
	if err != nil {
		t.Fatal(err)
	}
	runs := new(atomic.Int32)
	started := make(chan context.Context, 1)
	a, err := newDirectoryApp(Options{
		DB:      database,
		Secrets: ring,
		Logger:  slog.New(componentStartHandler{Handler: slog.NewTextHandler(io.Discard, nil), onStart: onStart}),
		Extensions: []Extension{func(r *Registry) error {
			r.AddLeaseComponent(lease.ComponentFunc{ComponentName: testComponent, RunFunc: func(ctx context.Context) error {
				runs.Add(1)
				started <- ctx
				<-ctx.Done()
				return nil
			}})
			return nil
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return a, runs, started
}

func leaseRows(t *testing.T, database *db.DB) (rows int) {
	t.Helper()
	if err := database.Pool.QueryRow(context.Background(), "SELECT count(*) FROM instance_leases").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestRunStartsNoComponentAfterWorkerCancellation(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, runs, _ := newLeaseTestApp(t, database, cancel)
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the lease worker did not shut down")
	}
	if got := runs.Load(); got != 0 {
		t.Fatalf("component ran %d times after the worker was canceled, want 0", got)
	}
	if rows := leaseRows(t, database); rows != 0 {
		t.Fatalf("lease rows after the release = %d, want 0", rows)
	}
}

func TestRunStartsComponentOnceAndJoinsIt(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, runs, started := newLeaseTestApp(t, database, func() {})
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	var component context.Context
	select {
	case component = <-started:
	case <-time.After(30 * time.Second):
		t.Fatal("the component did not start")
	}
	if component.Err() != nil {
		t.Fatalf("the component context ended during a live worker: %v", component.Err())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the lease worker did not shut down")
	}
	if component.Err() == nil {
		t.Fatal("the component context is live after the shutdown")
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("component ran %d times, want 1", got)
	}
	if rows := leaseRows(t, database); rows != 0 {
		t.Fatalf("lease rows after the release = %d, want 0", rows)
	}
}
