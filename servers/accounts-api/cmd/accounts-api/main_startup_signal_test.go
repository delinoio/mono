// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A signal that arrives after the last startup check of run, while runServers
// dispatches the background tasks, still skips startup. The dispatcher seam is
// the only deterministic place to deliver it.
func TestRunServersSkipsStartupCanceledDuringDispatch(t *testing.T) {
	t.Parallel()

	for _, metricsEnabled := range []bool{true, false} {
		name := "without metrics"
		if metricsEnabled {
			name = "with metrics"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var logs strings.Builder
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			var workerStarted, metricsStarted atomic.Bool
			var stops int
			// runServers joins the dispatched task, so the flags are final when
			// it returns.
			dispatchWorker := func(fn func() error) <-chan error {
				cancel()
				return runAsync(fn)
			}
			worker := func(context.Context) { workerStarted.Store(true) }
			var serveMetrics func(context.Context) error
			if metricsEnabled {
				serveMetrics = func(context.Context) error {
					metricsStarted.Store(true)
					return nil
				}
			}
			srv := newServer(http.NotFoundHandler(), slog.New(slog.NewTextHandler(io.Discard, nil)))

			result := runAsync(func() error {
				return runServers(ctx, func() { stops++ }, srv, listener, logger, time.Second, nil, worker, dispatchWorker, serveMetrics)
			})
			select {
			case err = <-result:
			case <-time.After(10 * time.Second):
				t.Fatal("runServers did not return after a canceled startup")
			}
			if err != nil {
				t.Fatalf("runServers = %v, want nil", err)
			}
			if workerStarted.Load() {
				t.Error("billing worker started after the signal")
			}
			if metricsStarted.Load() {
				t.Error("metrics server started after the signal")
			}
			if stops != 1 {
				t.Errorf("stop calls = %d, want 1", stops)
			}
			if got := logs.String(); got != "" {
				t.Errorf("logs = %q, want none (no drain)", got)
			}
			// The deadline keeps a listener that is still open from blocking.
			_ = listener.(*net.TCPListener).SetDeadline(time.Now())
			if _, err := listener.Accept(); !errors.Is(err, net.ErrClosed) {
				t.Errorf("Accept on the public listener = %v, want net.ErrClosed", err)
			}
		})
	}
}
