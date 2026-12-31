// SPDX-License-Identifier: FSL-1.1-ALv2

package lease

import (
	"bytes"
	"context"
	"errors"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"log/slog"
	"net"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestElection(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

// wrapped returns the database of d through connections that wrap changes.
func wrapped(t *testing.T, d *db.DB, wrap func(net.Conn) net.Conn) *db.DB {
	t.Helper()
	config := d.Pool.Config()
	// One message then carries the statement and runs it.
	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	dial := config.ConnConfig.DialFunc
	config.ConnConfig.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return wrap(conn), nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return &db.DB{Pool: pool}
}

func TestRunReleasesACanceledAcquisition(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	faulty := wrapped(t, d, func(c net.Conn) net.Conn { return cancelAtAcquire{c, cancel} })
	a := Lease{DB: faulty, InstanceID: "a", Logger: slog.Default()}
	a.Run(ctx, func(context.Context) { t.Error("work started") })
	b := Lease{DB: d, InstanceID: "b"}
	if ok, err := b.TryAcquire(t.Context()); !ok || err != nil {
		t.Fatal("the lease stayed held", ok, err)
	}
}

type fault int

const (
	// loseReply lets the server apply the acquisition, and fails the client.
	loseReply fault = iota
	// loseStatement fails the client before the server gets the acquisition.
	loseStatement
)

// failAcquire fails the first acquisition of all connections that share armed
// and done.
type failAcquire struct {
	net.Conn
	fault       fault
	armed       atomic.Bool
	done        *atomic.Bool
	afterFailed func()
}

var errFault = errors.New("connection fault")

func (c *failAcquire) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("INSERT INTO lease")) && c.done.CompareAndSwap(false, true) {
		if c.fault == loseStatement {
			c.Conn.Close()
			c.afterFailed()
			return 0, errFault
		}
		c.armed.Store(true)
	}
	return c.Conn.Write(p)
}

func (c *failAcquire) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if c.armed.CompareAndSwap(true, false) {
		// The server replies only after it committed the statement.
		c.Conn.Close()
		c.afterFailed()
		return 0, errFault
	}
	return n, err
}

func failing(t *testing.T, d *db.DB, f fault, afterFailed func()) *db.DB {
	t.Helper()
	done := new(atomic.Bool)
	t.Cleanup(func() {
		if !done.Load() {
			t.Error("no acquisition failed")
		}
	})
	return wrapped(t, d, func(c net.Conn) net.Conn {
		return &failAcquire{Conn: c, fault: f, done: done, afterFailed: afterFailed}
	})
}

type row struct {
	holder string
	expiry time.Time
}

func leaseRows(t *testing.T, d *db.DB) []row {
	t.Helper()
	rows, err := d.Pool.Query(context.Background(), "SELECT holder,expire_time FROM lease WHERE lease_name=$1", Name)
	if err != nil {
		t.Fatal(err)
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var v row
		return v, r.Scan(&v.holder, &v.expiry)
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func TestRunReleasesAfterAFailedAcquisition(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		fault   fault
		applied int
	}{
		{"applied", loseReply, 1},
		{"not applied", loseStatement, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := dbtest.New(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			faulty := failing(t, d, test.fault, func() {
				if got := len(leaseRows(t, d)); got != test.applied {
					t.Errorf("want %d rows after the fault, got %d", test.applied, got)
				}
				cancel()
			})
			a := Lease{DB: faulty, InstanceID: "a", Logger: slog.Default()}
			a.Run(ctx, func(context.Context) { t.Error("work started") })
			if got := leaseRows(t, d); len(got) != 0 {
				t.Fatal("the lease stayed held", got)
			}
			b := Lease{DB: d, InstanceID: "b"}
			if ok, err := b.TryAcquire(t.Context()); !ok || err != nil {
				t.Fatal(ok, err)
			}
		})
	}
}

func TestRunKeepsAnotherLeaseAfterAFailedAcquisition(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	b := Lease{DB: d, InstanceID: "b"}
	if ok, err := b.TryAcquire(t.Context()); !ok || err != nil {
		t.Fatal(ok, err)
	}
	before := leaseRows(t, d)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a := Lease{DB: failing(t, d, loseReply, cancel), InstanceID: "a", Logger: slog.Default()}
	a.Run(ctx, func(context.Context) { t.Error("work started") })
	if after := leaseRows(t, d); !slices.Equal(before, after) {
		t.Fatal("the lease of another instance changed", before, after)
	}
}

// Without a shutdown the next attempt re-holds the row. It waits for one
// RenewInterval.
func TestRunHoldsTheLeaseAfterAFailedAcquisition(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*RenewInterval)
	defer cancel()
	a := Lease{DB: failing(t, d, loseReply, func() {}), InstanceID: "a", Logger: slog.Default()}
	ran := 0
	a.Run(ctx, func(period context.Context) {
		ran++
		if got := leaseRows(t, d); len(got) != 1 || got[0].holder != "a" {
			t.Error("work without the lease", got)
		}
		cancel()
		<-period.Done()
	})
	if ran != 1 {
		t.Fatal("work started", ran, "times")
	}
	if got := leaseRows(t, d); len(got) != 0 {
		t.Fatal("the lease stayed held", got)
	}
}
