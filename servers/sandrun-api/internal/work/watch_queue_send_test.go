// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func watchQueueSnapshotComplete() *sandrunv1.WatchQueueResponse {
	return &sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_SnapshotComplete{SnapshotComplete: &sandrunv1.WatchQueueSnapshotComplete{}}}
}

// TestSendWatchQueueEventStopsAfterCancellation covers the completed initial
// read whose result is picked while the stream context is already done: the
// completion marker must not be submitted.
func TestSendWatchQueueEventStopsAfterCancellation(t *testing.T) {
	t.Parallel()
	writeErr := errors.New("write failed")
	tests := []struct {
		name       string
		ctx        func(t *testing.T) context.Context
		write      error
		wantErr    error
		wantWrites int
	}{
		{
			name:       "live context writes the marker",
			ctx:        func(t *testing.T) context.Context { return context.Background() },
			wantWrites: 1,
		},
		{
			name:       "live context keeps the write error",
			ctx:        func(t *testing.T) context.Context { return context.Background() },
			write:      writeErr,
			wantErr:    writeErr,
			wantWrites: 1,
		},
		{
			name: "canceled context propagates cancellation",
			ctx: func(t *testing.T) context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx
			},
			wantErr: context.Canceled,
		},
		{
			name: "caller deadline propagates deadline exceeded",
			ctx: func(t *testing.T) context.Context {
				ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
				t.Cleanup(cancel)
				return ctx
			},
			wantErr: context.DeadlineExceeded,
		},
		{
			name: "rotation keeps its sentinel",
			ctx: func(t *testing.T) context.Context {
				ctx, cancel := context.WithDeadlineCause(context.Background(), time.Now().Add(-time.Second), errWatchQueueRotation)
				t.Cleanup(cancel)
				return ctx
			},
			wantErr: errWatchQueueRotation,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writes := 0
			err := sendWatchQueueEvent(tt.ctx(t), func(*sandrunv1.WatchQueueResponse) error {
				writes++
				return tt.write
			}, watchQueueSnapshotComplete())
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("error = %v, want %v", err, tt.wantErr)
			}
			if writes != tt.wantWrites {
				t.Errorf("writes = %d, want %d", writes, tt.wantWrites)
			}
		})
	}
}

// rotationAfterFirstErrContext reports a live context on its first Err call
// and the expired rotation deadline on every later call. It models the
// rotation timer that fires after a caller made its first read of the
// context and before its second read.
type rotationAfterFirstErrContext struct {
	context.Context
	errCalls atomic.Int32
}

func (c *rotationAfterFirstErrContext) Err() error {
	if c.errCalls.Add(1) == 1 {
		return nil
	}
	return c.Context.Err()
}

// TestSendWatchQueueEventClassifiesRotationFiringBetweenReads covers the
// rotation deadline that fires while sendWatchQueueEvent inspects the context.
// Either the helper observes the live context and starts the write, or it
// observes the rotation and returns the sentinel. It must never return the raw
// deadline error, because finish keeps that as a failure instead of the OK
// rotation stop.
func TestSendWatchQueueEventClassifiesRotationFiringBetweenReads(t *testing.T) {
	t.Parallel()
	expired, cancel := context.WithDeadlineCause(context.Background(), time.Now().Add(-time.Second), errWatchQueueRotation)
	t.Cleanup(cancel)
	ctx := &rotationAfterFirstErrContext{Context: expired}
	err := sendWatchQueueEvent(ctx, func(*sandrunv1.WatchQueueResponse) error { return nil }, watchQueueSnapshotComplete())
	if err != nil && !errors.Is(err, errWatchQueueRotation) {
		t.Errorf("error = %v, want nil or %v", err, errWatchQueueRotation)
	}
}
