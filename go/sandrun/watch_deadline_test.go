// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// TestWatchQueueDiscardsDispatchAtDeadline checks that WatchQueue starts no
// callback for a stream event or a gap that becomes dispatchable at or after
// the caller's absolute deadline, even when the context has not reported the
// expiry yet. A timely dispatch and a running handler keep their semantics.
func TestWatchQueueDiscardsDispatchAtDeadline(t *testing.T) {
	t.Parallel()
	handlerErr := errors.New("handler stopped")
	snapshot := &sandrunv1.WatchQueueResponse{
		Event: &sandrunv1.WatchQueueResponse_SnapshotComplete{SnapshotComplete: &sandrunv1.WatchQueueSnapshotComplete{}},
	}
	for _, tc := range []struct {
		name      string
		atTime    time.Duration // dispatch point relative to the deadline
		gap       bool          // dispatch the reconnect gap instead of a stream event
		wantErr   error
		wantKinds []QueueEventKind
	}{
		{name: "event at deadline", wantErr: context.DeadlineExceeded},
		{name: "event after deadline", atTime: time.Millisecond, wantErr: context.DeadlineExceeded},
		{name: "event before deadline", atTime: -time.Millisecond, wantErr: handlerErr, wantKinds: []QueueEventKind{QueueEventSnapshotComplete}},
		{name: "gap at deadline", gap: true, wantErr: context.DeadlineExceeded, wantKinds: []QueueEventKind{QueueEventSnapshotComplete}},
		{name: "gap after deadline", gap: true, atTime: time.Millisecond, wantErr: context.DeadlineExceeded, wantKinds: []QueueEventKind{QueueEventSnapshotComplete}},
		{name: "gap before deadline", gap: true, atTime: -time.Millisecond, wantErr: handlerErr, wantKinds: []QueueEventKind{QueueEventSnapshotComplete, QueueEventGap}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const deadline = time.Second
				start := time.Now()
				ctx := absoluteDeadlineContext{Context: t.Context(), deadline: start.Add(deadline)}
				waitUntil := func() { time.Sleep(time.Until(start.Add(deadline + tc.atTime))) }

				var beforePayload func()
				logger := slog.New(slog.DiscardHandler)
				if tc.gap {
					// The stream delivers its snapshot, then ends; the reconnect log entry
					// is the last point before the gap callback.
					logger = slog.New(reconnectHook{Handler: slog.DiscardHandler, hook: waitUntil})
				} else {
					beforePayload = waitUntil
				}
				body := newConnectTestBody(t, beforePayload, snapshot)
				client, err := New(Options{
					BaseURL: "http://127.0.0.1:18400",
					APIKey:  "test-token",
					Logger:  logger,
					HTTPClient: &http.Client{Transport: connectTestTransport(func(req *http.Request) (*http.Response, error) {
						_ = req.Body.Close()
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": {"application/connect+proto"}},
							Body:       body,
						}, nil
					})},
				})
				if err != nil {
					t.Fatal(err)
				}

				var kinds []QueueEventKind
				err = client.WatchQueue(ctx, "test-org", func(event QueueEvent) error {
					kinds = append(kinds, event.Kind)
					if tc.gap && event.Kind == QueueEventSnapshotComplete {
						return nil
					}
					return handlerErr
				})
				if err != tc.wantErr || !slices.Equal(kinds, tc.wantKinds) {
					t.Errorf("WatchQueue = %v with events %v, want %v with events %v", err, kinds, tc.wantErr, tc.wantKinds)
				}
				if !body.closed {
					t.Error("stream body is open, want it closed")
				}
			})
		})
	}
}

// reconnectHook runs hook when WatchQueue logs a reconnect.
type reconnectHook struct {
	slog.Handler
	hook func()
}

func (h reconnectHook) Enabled(context.Context, slog.Level) bool { return true }

func (h reconnectHook) Handle(_ context.Context, record slog.Record) error {
	if record.Message == "sandrun watch queue reconnects" {
		h.hook()
	}
	return nil
}
