// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type countedGuestConn struct {
	net.Conn
	closes atomic.Int32
}

func (c *countedGuestConn) Close() error {
	c.closes.Add(1)
	return c.Conn.Close()
}

func guestTestConn(t *testing.T) *countedGuestConn {
	t.Helper()
	conn, peer := net.Pipe()
	t.Cleanup(func() {
		conn.Close()
		peer.Close()
	})
	return &countedGuestConn{Conn: conn}
}

func TestDialGuestSkipsLookupWithEndedContext(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	for _, ctx := range []context.Context{canceled, expired} {
		t.Run(ctx.Err().Error(), func(t *testing.T) {
			conn, err := dialGuest(ctx, func() guestConnector {
				t.Fatal("socket lookup started after the context ended")
				return nil
			}, nil)
			if conn != nil || err != ctx.Err() {
				t.Fatalf("dial = %v, %v, want nil, %v", conn, err, ctx.Err())
			}
		})
	}
}

func TestDialGuestSkipsConnectAfterCanceledLookup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		conn, err := dialGuest(ctx, func() guestConnector {
			cancel()
			return func() (net.Conn, error) {
				t.Error("connect started after the socket lookup canceled the context")
				return nil, nil
			}
		}, nil)
		synctest.Wait()
		if conn != nil || err != context.Canceled {
			t.Fatalf("dial = %v, %v, want nil, context.Canceled", conn, err)
		}
	})
}

// cancelAtDialResult keeps Done open until the caller checks Err after
// receiving the result. Only the result case can win the select.
type cancelAtDialResult struct {
	context.Context
	resultReady <-chan struct{}
	cancel      context.CancelFunc
}

func (c cancelAtDialResult) Err() error {
	select {
	case <-c.resultReady:
		c.cancel()
	default:
	}
	return c.Context.Err()
}

func TestDialGuestClosesResultAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	conn := guestTestConn(t)
	ready := make(chan struct{})
	got, err := dialGuest(cancelAtDialResult{ctx, ready, cancel}, func() guestConnector {
		return func() (net.Conn, error) {
			close(ready)
			return conn, nil
		}
	}, nil)
	if got != nil || err != context.Canceled || conn.closes.Load() != 1 {
		t.Fatalf("dial = %v, %v, close count = %d, want nil, context.Canceled, 1", got, err, conn.closes.Load())
	}
}

func TestDialGuestClosesLateResult(t *testing.T) {
	for _, stop := range []string{"cancellation", "timeout", "VM exit"} {
		t.Run(stop, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				exited := make(chan struct{})
				release := make(chan struct{})
				conn := guestTestConn(t)
				got, err := dialGuest(ctx, func() guestConnector {
					return func() (net.Conn, error) {
						switch stop {
						case "cancellation":
							cancel()
						case "VM exit":
							close(exited)
						}
						<-release
						return conn, nil
					}
				}, exited)
				close(release)
				synctest.Wait()

				wantErr := "vzrt: connect to the guest helper timed out"
				if stop == "cancellation" {
					wantErr = context.Canceled.Error()
				}
				if got != nil || err == nil || err.Error() != wantErr || conn.closes.Load() != 1 {
					t.Fatalf("dial = %v, %v, close count = %d, want nil, %q, 1", got, err, conn.closes.Load(), wantErr)
				}
			})
		})
	}
}

func TestDialGuestReturnsLiveResult(t *testing.T) {
	conn := guestTestConn(t)
	got, err := dialGuest(t.Context(), func() guestConnector {
		return func() (net.Conn, error) { return conn, nil }
	}, nil)
	if got != conn || err != nil || conn.closes.Load() != 0 {
		t.Fatalf("dial = %v, %v, close count = %d, want open connection", got, err, conn.closes.Load())
	}

	nativeErr := errors.New("connection refused")
	got, err = dialGuest(t.Context(), func() guestConnector {
		return func() (net.Conn, error) { return nil, nativeErr }
	}, nil)
	if got != nil || err != nativeErr {
		t.Fatalf("dial = %v, %v, want nil, %v", got, err, nativeErr)
	}
}
