// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
)

type claimReleaseAdapter struct {
	Adapter
	release func(context.Context) error
}

func (a claimReleaseAdapter) ReleaseClaim(ctx context.Context, _ *Request) error {
	return a.release(ctx)
}

func TestPostCommitClaimReleaseTimesOut(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const kind = sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		var err error
		var noDeadline bool
		e := &Engine{
			svc: &api.Service{Logger: slog.New(slog.DiscardHandler)},
			adapters: map[sandrunv1.WorkloadKind]Adapter{kind: claimReleaseAdapter{release: func(ctx context.Context) error {
				// Return before the channel receive when the context can never
				// end: a detached context has a nil Done channel, and blocking
				// on it would deadlock the synctest bubble instead of failing.
				if _, ok := ctx.Deadline(); !ok {
					noDeadline = true
					return nil
				}
				<-ctx.Done()
				err = ctx.Err()
				return err
			}}},
		}
		// The literal budget is the documented production contract; do not
		// derive it from claimReleaseTimeout, or a changed constant would pass.
		const wantTimeout = 65 * time.Second
		start := time.Now()
		e.releaseClaim(context.WithoutCancel(ctx), &Request{Kind: kind})
		if noDeadline {
			t.Fatal("claim release context has no deadline")
		}
		if elapsed := time.Since(start); elapsed != wantTimeout || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("release returned %v after %v, want deadline exceeded after %v", err, elapsed, wantTimeout)
		}
	})
}
