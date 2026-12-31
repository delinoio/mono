// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

func TestSaveStartResultCancelsRetry(t *testing.T) { //nolint:paralleltest // Not parallel: newClosedPool changes the process environment.
	// A closed pool fails the write without connecting to PostgreSQL.
	pool := newClosedPool(t)

	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		e := New(&api.Service{DB: &db.DB{Pool: pool}, Logger: slog.New(slog.NewTextHandler(&logs, nil))},
			nil, nil, nil, Timing{SandboxPoll: time.Hour})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			e.saveStartResult(ctx, &Runner{ID: "runner"}, StartResult{ProgramExecID: "exec"})
		}()

		synctest.Wait()
		if !strings.Contains(logs.String(), "runner_update_failed") {
			t.Fatal("the start outcome transaction did not fail")
		}
		select {
		case <-done:
			t.Fatal("the driver exited before retrying")
		default:
		}
		start := time.Now()
		cancel()
		<-done
		if spent := time.Since(start); spent != 0 || strings.Count(logs.String(), "runner_update_failed") != 1 {
			t.Fatalf("cancellation took %v and logged %d failures, want immediate exit after one write attempt",
				spent, strings.Count(logs.String(), "runner_update_failed"))
		}
	})
}
