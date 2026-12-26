// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// TestWatchQueueChecksDeadlineBeforeOpen checks that WatchQueue neither calls
// the token source nor sends a request for a stream that would open at or after
// the caller's absolute deadline, even when the context has not reported the
// expiry yet. It covers the first stream and a reconnect whose backoff crosses
// the deadline.
func TestWatchQueueChecksDeadlineBeforeOpen(t *testing.T) {
	t.Parallel()
	handlerErr := errors.New("handler stopped")
	snapshot := &sandrunv1.WatchQueueResponse{
		Event: &sandrunv1.WatchQueueResponse_SnapshotComplete{SnapshotComplete: &sandrunv1.WatchQueueSnapshotComplete{}},
	}
	// The first reconnect waits between 800 ms and the 1 s minimum backoff.
	gapped := []QueueEventKind{QueueEventSnapshotComplete, QueueEventGap}
	for _, tc := range []struct {
		name        string
		deadline    time.Duration // relative to the start of the watch
		canceled    bool
		wantErr     error
		wantStreams int // token lookups and requests
		wantKinds   []QueueEventKind
	}{
		{name: "open at deadline", wantErr: context.DeadlineExceeded},
		{name: "open after deadline", deadline: -time.Millisecond, wantErr: context.DeadlineExceeded},
		{name: "canceled after deadline", deadline: -time.Millisecond, canceled: true, wantErr: context.Canceled},
		{name: "reconnect after deadline", deadline: 500 * time.Millisecond, wantErr: context.DeadlineExceeded, wantStreams: 1, wantKinds: gapped},
		{name: "reconnect before deadline", deadline: time.Minute, wantErr: handlerErr, wantStreams: 2, wantKinds: append(slices.Clone(gapped), QueueEventSnapshotComplete)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				parent, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.canceled {
					cancel()
				}
				ctx := absoluteDeadlineContext{Context: parent, deadline: time.Now().Add(tc.deadline)}

				tokens, requests := 0, 0
				client, err := New(Options{
					BaseURL: "http://127.0.0.1:18400",
					TokenSource: func(context.Context) (string, error) {
						tokens++
						return "test-token", nil
					},
					HTTPClient: &http.Client{Transport: connectTestTransport(func(req *http.Request) (*http.Response, error) {
						requests++
						_ = req.Body.Close()
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": {"application/connect+proto"}},
							Body:       newConnectTestBody(t, nil, snapshot),
						}, nil
					})},
				})
				if err != nil {
					t.Fatal(err)
				}

				var kinds []QueueEventKind
				snapshots := 0
				err = client.WatchQueue(ctx, "test-org", func(event QueueEvent) error {
					kinds = append(kinds, event.Kind)
					if event.Kind == QueueEventSnapshotComplete {
						if snapshots++; snapshots == 2 {
							return handlerErr
						}
					}
					return nil
				})
				if err != tc.wantErr || !slices.Equal(kinds, tc.wantKinds) {
					t.Errorf("WatchQueue = %v with events %v, want %v with events %v", err, kinds, tc.wantErr, tc.wantKinds)
				}
				if tokens != tc.wantStreams || requests != tc.wantStreams {
					t.Errorf("token lookups = %d and requests = %d, want %d each", tokens, requests, tc.wantStreams)
				}
			})
		})
	}
}
