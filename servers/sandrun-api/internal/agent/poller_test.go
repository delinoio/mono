// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

// lockedBuffer is a log sink that the poller goroutines and the test read
// and write.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestRunPollerFirstRound runs the agent_claims component against a closed
// pool, so that every round that starts logs a failed pending claim load. The
// poll interval is one hour and the test never advances past it: only the
// immediate first round can produce the log line. It needs no database.
func TestRunPollerFirstRound(t *testing.T) {
	// Not parallel: newClosedPool calls t.Setenv.
	for _, tc := range []struct {
		name       string
		disable    bool
		wantRounds bool
	}{
		{name: "default options poll before the first tick", wantRounds: true},
		{name: "disabled claim polling runs no round", disable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := &lockedBuffer{}
			svc := &api.Service{DB: &db.DB{Pool: newClosedPool(t)}}
			synctest.Test(t, func(t *testing.T) {
				h := &Hub{
					svc:    svc,
					log:    slog.New(slog.NewTextHandler(logs, nil)),
					timing: Timing{SyncInterval: time.Hour, PollInterval: time.Hour, BackoffMin: time.Second, BackoffMax: time.Minute, DisableClaimPolling: tc.disable},
				}
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan error, 1)
				go func() { done <- h.runPoller(ctx) }()
				synctest.Wait()
				if got := strings.Contains(logs.String(), "agent_pending_claims_load_failed"); got != tc.wantRounds {
					t.Fatalf("first round ran = %v, want %v; logs: %s", got, tc.wantRounds, logs.String())
				}
				cancel()
				if err := <-done; err != context.Canceled {
					t.Fatalf("runPoller = %v, want %v", err, context.Canceled)
				}
			})
		})
	}
}
