// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// fakeConnect is a pending native connect that completes only when it is
// aborted or finished by the test.
type fakeConnect struct {
	complete  chan error
	aborts    atomic.Int32
	completed atomic.Bool
}

func newFakeConnect() *fakeConnect { return &fakeConnect{complete: make(chan error, 1)} }

// abort models CancelIoEx: the pending operation completes with an error.
func (f *fakeConnect) abort() {
	f.aborts.Add(1)
	select {
	case f.complete <- errors.New("operation aborted"):
	default:
	}
}

func (f *fakeConnect) wait() error {
	err := <-f.complete
	f.completed.Store(true)
	return err
}

func TestAwaitPendingConnect(t *testing.T) {
	t.Parallel()
	errNative := errors.New("native connect failed")
	for _, tc := range []struct {
		name string
		// setup returns the context passed to awaitPendingConnect and the
		// function that ends it.
		setup func() (context.Context, func())
		// finish completes the pending connect from the test side. When it is
		// nil, the test ends the context instead.
		finish      func(f *fakeConnect)
		wantErr     func(error) bool
		wantAborted bool
	}{
		{
			name: "caller cancellation aborts a pending connect",
			setup: func() (context.Context, func()) {
				ctx, cancel := context.WithCancel(t.Context())
				return ctx, cancel
			},
			wantErr:     func(err error) bool { return err != nil && !errors.Is(err, errNative) },
			wantAborted: true,
		},
		{
			name: "deadline aborts a pending connect",
			setup: func() (context.Context, func()) {
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
				return ctx, func() { <-ctx.Done(); cancel() }
			},
			wantErr:     func(err error) bool { return err != nil },
			wantAborted: true,
		},
		{
			name: "a connect that completes first needs no abort",
			setup: func() (context.Context, func()) {
				ctx, cancel := context.WithCancel(t.Context())
				return ctx, cancel
			},
			finish:  func(f *fakeConnect) { f.complete <- nil },
			wantErr: func(err error) bool { return err == nil },
		},
		{
			name: "a native failure is returned",
			setup: func() (context.Context, func()) {
				ctx, cancel := context.WithCancel(t.Context())
				return ctx, cancel
			},
			finish:  func(f *fakeConnect) { f.complete <- errNative },
			wantErr: func(err error) bool { return errors.Is(err, errNative) },
		},
		{
			name: "a context that ended before the call aborts at once",
			setup: func() (context.Context, func()) {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				return ctx, cancel
			},
			wantErr:     func(err error) bool { return err != nil },
			wantAborted: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeConnect()
			ctx, end := tc.setup()
			defer end()
			result := make(chan error, 1)
			go func() { result <- awaitPendingConnect(ctx, f.abort, f.wait) }()
			if tc.finish != nil {
				tc.finish(f)
			} else {
				end()
			}
			select {
			case err := <-result:
				if !tc.wantErr(err) {
					t.Fatalf("awaitPendingConnect = %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("awaitPendingConnect did not return after the context ended")
			}
			if !f.completed.Load() {
				t.Fatal("awaitPendingConnect returned before the native operation completed")
			}
			if got := f.aborts.Load() > 0; got != tc.wantAborted {
				t.Fatalf("aborted = %v, want %v", got, tc.wantAborted)
			}
		})
	}
}

func TestAwaitPendingConnectReportsRacedSuccess(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	// The connect completes successfully, but the context ended first: the
	// caller must close the connected socket and see the cancellation.
	err := awaitPendingConnect(ctx, func() {}, func() error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("awaitPendingConnect = %v, want context.Canceled", err)
	}
}
