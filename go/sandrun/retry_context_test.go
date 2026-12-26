// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// endingContext places the end of a caller context inside retry
// classification: after end, the next Err call still returns nil, so the check
// that follows an RPC passes, and each later call returns context.Canceled. Its
// parent is context.Background, so no other goroutine reads Err.
type endingContext struct {
	context.Context
	ending bool
	reads  int
}

func newEndingContext() *endingContext { return &endingContext{Context: context.Background()} }

func (c *endingContext) end() { c.ending = true }

func (c *endingContext) Err() error {
	if !c.ending {
		return nil
	}
	c.reads++
	if c.reads == 1 {
		return nil
	}
	return context.Canceled
}

func TestWaitDevSessionRetryClassification(t *testing.T) {
	t.Parallel()
	queued := &sandrunv1.DevSession{DevSessionId: "session", State: sandrunv1.RequestState_REQUEST_STATE_QUEUED}
	running := &sandrunv1.DevSession{DevSessionId: "session", State: sandrunv1.RequestState_REQUEST_STATE_RUNNING}
	unavailable := connect.NewError(connect.CodeUnavailable, errors.New("unavailable"))
	denied := connect.NewError(connect.CodePermissionDenied, errors.New("denied"))
	type poll struct {
		session *sandrunv1.DevSession
		err     error
		end     bool // end the context inside the classification of this result
	}

	for _, tc := range []struct {
		name        string
		polls       []poll
		wantSession *sandrunv1.DevSession
		wantErr     error
	}{
		{
			name:  "context ends after an accepted session",
			polls: []poll{{session: queued}, {err: unavailable, end: true}}, wantSession: queued, wantErr: context.Canceled,
		},
		{
			name:  "context ends with no accepted session",
			polls: []poll{{err: unavailable, end: true}}, wantErr: context.Canceled,
		},
		{
			name:  "active caller retries a transient error",
			polls: []poll{{session: queued}, {err: unavailable}, {session: running}}, wantSession: running,
		},
		{
			name:  "active caller gets a permanent error",
			polls: []poll{{session: queued}, {err: denied}}, wantSession: queued, wantErr: denied,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newEndingContext()
			polls := 0
			c := &Client{
				logger: slog.New(slog.DiscardHandler),
				devSessions: waitDevSessionClientStub{
					get: func(context.Context) (*connect.Response[sandrunv1.GetDevSessionResponse], error) {
						if polls >= len(tc.polls) {
							t.Fatalf("unexpected poll %d", polls+1)
						}
						reply := tc.polls[polls]
						polls++
						if reply.end {
							ctx.end()
						}
						if reply.err != nil {
							return nil, reply.err
						}
						return connect.NewResponse(&sandrunv1.GetDevSessionResponse{DevSession: reply.session}), nil
					},
				},
			}
			session, err := c.WaitDevSession(ctx, WaitDevSessionParams{
				OrganizationID: "org",
				DevSessionID:   "session",
				Interval:       time.Millisecond,
			})
			if !proto.Equal(session, tc.wantSession) || err != tc.wantErr || polls != len(tc.polls) {
				t.Errorf("wait = (%v, %v) after %d polls, want (%v, %v) after %d polls",
					session, err, polls, tc.wantSession, tc.wantErr, len(tc.polls))
			}
		})
	}
}

type watchQueueClientStub struct {
	sandrunv1connect.WorkServiceClient
	watch func() error
}

func (s watchQueueClientStub) WatchQueue(context.Context, *connect.Request[sandrunv1.WatchQueueRequest]) (*connect.ServerStreamForClient[sandrunv1.WatchQueueResponse], error) {
	return nil, s.watch()
}

func TestWatchQueueRetryClassification(t *testing.T) {
	t.Parallel()
	// A plain stream error is transient while the caller is active.
	transientErr := errors.New("stream broke")
	denied := connect.NewError(connect.CodePermissionDenied, errors.New("denied"))
	handlerErr := errors.New("handler stopped")

	for _, tc := range []struct {
		name string
		// streams are the errors of the successive streams.
		streams []error
		// endAtStream ends the context inside the classification of the
		// error of the first stream.
		endAtStream bool
		// gapErr is the result of the gap callback of stream len(streams).
		gapErr   error
		wantErr  error
		wantGaps int
	}{
		{name: "context ends", streams: []error{transientErr}, endAtStream: true, wantErr: context.Canceled},
		{name: "active caller reconnects", streams: []error{transientErr, denied}, wantErr: denied, wantGaps: 1},
		{name: "active caller gets a permanent error", streams: []error{denied}, wantErr: denied},
		{name: "started callback keeps its error", streams: []error{transientErr}, gapErr: handlerErr, wantErr: handlerErr, wantGaps: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newEndingContext()
			streams, gaps := 0, 0
			c := &Client{
				logger: slog.New(slog.DiscardHandler),
				work: watchQueueClientStub{watch: func() error {
					if streams >= len(tc.streams) {
						t.Fatalf("unexpected stream %d", streams+1)
					}
					err := tc.streams[streams]
					streams++
					if tc.endAtStream {
						ctx.end()
					}
					return err
				}},
			}
			err := c.WatchQueue(ctx, "org", func(event QueueEvent) error {
				if event.Kind != QueueEventGap {
					t.Errorf("event kind = %v, want a gap", event.Kind)
				}
				gaps++
				if tc.gapErr != nil {
					// The callback has started, so its error wins over the
					// end of the context.
					ctx.end()
				}
				return tc.gapErr
			})
			if err != tc.wantErr || streams != len(tc.streams) || gaps != tc.wantGaps {
				t.Errorf("WatchQueue = %v after %d streams and %d gaps, want %v after %d streams and %d gaps",
					err, streams, gaps, tc.wantErr, len(tc.streams), tc.wantGaps)
			}
		})
	}
}
