// SPDX-License-Identifier: FSL-1.1-ALv2

package lease

import (
	"context"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"log/slog"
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
