// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
)

type streamCheckDirectory struct {
	Directory
	check func(context.Context, string) error
}

func (d streamCheckDirectory) CheckService(ctx context.Context, org, _ string) error {
	return d.check(ctx, org)
}

func TestDirectoryStreamCheckPass(t *testing.T) {
	t.Parallel()
	const checkLimit = 16
	for _, tc := range []struct {
		name        string
		principals  int
		delay       time.Duration
		stalled     int
		denied      bool
		lateSuccess bool
		cancelAfter time.Duration
		wantElapsed time.Duration
		wantChecks  int
	}{
		{name: "400 healthy principals", principals: 400, delay: 50 * time.Millisecond, wantChecks: 400},
		{name: "150 healthy principals", principals: 150, delay: 100 * time.Millisecond, wantChecks: 150},
		{name: "one stalled principal", principals: 51, delay: 100 * time.Millisecond, stalled: 1, wantElapsed: 10 * time.Second, wantChecks: 51},
		{name: "all principals stalled", principals: 50, stalled: 50, wantElapsed: 10 * time.Second, wantChecks: checkLimit},
		{name: "late success", principals: 1, stalled: 1, lateSuccess: true, wantElapsed: 10 * time.Second, wantChecks: 1},
		{name: "one denied principal", principals: 2, denied: true, wantChecks: 2},
		{name: "parent canceled", principals: 50, stalled: 50, cancelAfter: time.Second, wantElapsed: time.Second, wantChecks: checkLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := revocationTestPlane(time.Now)
				p.S.DB = &db.DB{}
				p.S.SandRunClientID = "run"
				orgs := make(map[string]int, tc.principals)
				for i := range tc.principals {
					org := newID()
					orgs[org] = i
					principal := auth.Principal{Kind: pb.PrincipalKind_PRINCIPAL_KIND_API_KEY, ID: org, OrganizationID: org, ManagedClient: "run"}
					g, _, err := p.Grants.Reserve(grants.Request{AuthorizationID: org, OrgID: org, DeviceID: org, Principal: principal}, func() string { return org })
					if err != nil {
						t.Fatal(err)
					}
					if _, ok := p.Grants.Ack(g.ID, pb.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED, ""); !ok {
						t.Fatalf("install grant %s", g.ID)
					}
				}
				var mu sync.Mutex
				var checks, running, peak int
				p.S.Directory = streamCheckDirectory{check: func(ctx context.Context, org string) error {
					mu.Lock()
					checks++
					running++
					peak = max(peak, running)
					mu.Unlock()
					defer func() {
						mu.Lock()
						running--
						mu.Unlock()
					}()
					i := orgs[org]
					if i < tc.stalled {
						<-ctx.Done()
						if tc.lateSuccess {
							return nil
						}
						return ctx.Err()
					}
					if tc.denied && i == 0 {
						return productaccess.ErrDenied
					}
					delay := time.NewTimer(tc.delay)
					defer delay.Stop()
					select {
					case <-delay.C:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}}

				ctx := t.Context()
				if tc.cancelAfter > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithCancel(ctx)
					timer := time.AfterFunc(tc.cancelAfter, cancel)
					defer timer.Stop()
					defer cancel()
				}
				started := time.Now()
				p.checkStreams(ctx)
				if elapsed := time.Since(started); tc.wantElapsed > 0 && elapsed != tc.wantElapsed {
					t.Errorf("pass took %v, want %v", elapsed, tc.wantElapsed)
				}
				for org, i := range orgs {
					want := tc.cancelAfter > 0 || (i >= tc.stalled && !(tc.denied && i == 0))
					if kept := p.Grants.Get(org) != nil; kept != want {
						t.Fatalf("kept grant for principal %d = %t, want %t", i, kept, want)
					}
				}
				mu.Lock()
				defer mu.Unlock()
				if checks != tc.wantChecks || peak > checkLimit || running != 0 {
					t.Errorf("directory checks = %d, peak = %d, still running = %d; want %d checks, at most %d concurrent, and none running", checks, peak, running, tc.wantChecks, checkLimit)
				}
			})
		})
	}
}
