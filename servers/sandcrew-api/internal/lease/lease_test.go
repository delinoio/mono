// SPDX-License-Identifier: FSL-1.1-ALv2

package lease

import (
	"bytes"
	"context"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"log/slog"
	"net"
	"testing"
	"time"
)

func TestElection(t *testing.T) {
	d := dbtest.New(t)
	ctx := t.Context()
	a, b := Lease{DB: d, InstanceID: "a"}, Lease{DB: d, InstanceID: "b"}
	check := func(want bool, fn func(context.Context) (bool, error)) {
		t.Helper()
		if got, err := fn(ctx); got != want || err != nil {
			t.Fatalf("want %v got %v %v", want, got, err)
		}
	}
	check(true, a.TryAcquire)
	check(false, b.TryAcquire)
	check(true, a.Renew)
	check(false, b.Renew)
	if _, err := d.Pool.Exec(ctx, "update lease set expire_time=now()"); err != nil {
		t.Fatal(err)
	}
	check(false, a.Renew)
	check(true, b.TryAcquire)
	if err := a.Release(ctx); err != nil {
		t.Fatal(err)
	}
	check(true, b.Renew)
	check(false, a.TryAcquire)
}
func TestRunReleasesAfterWorkerStops(t *testing.T) {
	d := dbtest.New(t)
	a := Lease{DB: d, InstanceID: "a", Logger: slog.Default()}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ran := false
	a.Run(ctx, func(period context.Context) { ran = true; cancel(); <-period.Done() })
	if !ran {
		t.Fatal("no work")
	}
	b := Lease{DB: d, InstanceID: "b"}
	if ok, err := b.TryAcquire(t.Context()); !ok || err != nil {
		t.Fatal(ok, err)
	}
}

// cancelAtAcquire cancels the caller after the server received the acquisition
// statement, and before the client reads the reply.
type cancelAtAcquire struct {
	net.Conn
	cancel context.CancelFunc
}

func (c cancelAtAcquire) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if bytes.Contains(p, []byte("INSERT INTO lease")) {
		// The server applies the statement in this time.
		time.Sleep(200 * time.Millisecond)
		c.cancel()
	}
	return n, err
}

func TestRunReleasesACanceledAcquisition(t *testing.T) {
	d := dbtest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	config := d.Pool.Config()
	// One message then carries the statement and runs it.
	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	dial := config.ConnConfig.DialFunc
	config.ConnConfig.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return cancelAtAcquire{conn, cancel}, nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	a := Lease{DB: &db.DB{Pool: pool}, InstanceID: "a", Logger: slog.Default()}
	a.Run(ctx, func(context.Context) { t.Error("work started") })
	b := Lease{DB: d, InstanceID: "b"}
	if ok, err := b.TryAcquire(t.Context()); !ok || err != nil {
		t.Fatal("the lease stayed held", ok, err)
	}
}
