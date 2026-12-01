// SPDX-License-Identifier: FSL-1.1-ALv2

package ops

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

type execAttemptStream struct {
	sendErr       error
	receive       func() error
	closeResponse func()
	requestClosed chan struct{}
}

func (s *execAttemptStream) Send(*ownsandv1.ServeRequest) error {
	return s.sendErr
}

func (s *execAttemptStream) Receive() (*ownsandv1.ServeResponse, error) {
	return nil, s.receive()
}

func (s *execAttemptStream) CloseRequest() error {
	close(s.requestClosed)
	return nil
}

func (s *execAttemptStream) CloseResponse() error {
	s.closeResponse()
	return nil
}

func TestGuestExecAttemptReleasesStream(t *testing.T) {
	d := &Dispatcher{}
	injected := errors.New("guest stream lost")
	var previous context.Context
	for _, sendErr := range []error{injected, nil} {
		var attempt context.Context
		responseClosed := false
		stream := &execAttemptStream{
			sendErr: sendErr,
			receive: func() error { return injected },
			closeResponse: func() {
				responseClosed = true
				if err := attempt.Err(); err != nil {
					t.Errorf("attempt context ended before response close: %v", err)
				}
			},
			requestClosed: make(chan struct{}),
		}
		done, err := d.runGuestExec(t.Context(), func(ctx context.Context) guestStream {
			if previous != nil && previous.Err() != context.Canceled {
				t.Error("previous attempt still active when the next stream opens")
			}
			attempt = ctx
			guestclient.CloseOnDone(ctx, stream)
			return stream
		}, nil, nil)
		if done || err != injected || !responseClosed {
			t.Fatalf("attempt result: done %t, err %v, response closed %t", done, err, responseClosed)
		}
		if attempt.Err() != context.Canceled || t.Context().Err() != nil {
			t.Fatalf("context errors: attempt %v, exec %v", attempt.Err(), t.Context().Err())
		}
		previous = attempt
		select {
		case <-stream.requestClosed:
		case <-time.After(5 * time.Second):
			t.Fatal("completed attempt did not close the request side")
		}
	}
}

func TestGuestExecAttemptCancellationUnblocksReceive(t *testing.T) {
	d := &Dispatcher{}
	ctx, cancel := context.WithCancel(t.Context())
	receiving := make(chan struct{})
	requestClosed := make(chan struct{})
	stream := &execAttemptStream{
		receive: func() error {
			close(receiving)
			select {
			case <-requestClosed:
				return ctx.Err()
			case <-time.After(guestExecFixtureTimeout):
				return errors.New("request side stayed open")
			}
		},
		closeResponse: func() {},
		requestClosed: requestClosed,
	}
	result := make(chan error, 1)
	go func() {
		_, err := d.runGuestExec(ctx, func(ctx context.Context) guestStream {
			guestclient.CloseOnDone(ctx, stream)
			return stream
		}, nil, nil)
		result <- err
	}()
	if err := cancelGuestExecAfterReceive(cancel, receiving, result); err != nil {
		t.Fatal(err)
	}
}

const guestExecFixtureTimeout = 5 * time.Second

func cancelGuestExecAfterReceive(cancel context.CancelFunc, receiving <-chan struct{}, result <-chan error) error {
	defer cancel()
	select {
	case <-receiving:
	case err := <-result:
		if err == nil {
			return errors.New("guest exec ended before receive")
		}
		return fmt.Errorf("guest exec ended before receive: %w", err)
	case <-time.After(guestExecFixtureTimeout):
		return errors.New("guest exec did not enter receive before the timeout")
	}

	cancel()
	select {
	case err := <-result:
		if err != context.Canceled {
			return fmt.Errorf("receive after cancel: got %v, want %v", err, context.Canceled)
		}
		return nil
	case <-time.After(guestExecFixtureTimeout):
		return errors.New("guest exec did not return after cancellation")
	}
}

func TestCancelGuestExecAfterReceiveFailure(t *testing.T) {
	earlyErr := errors.New("guest stream lost")
	for _, test := range []struct {
		name    string
		worker  func(context.Context, chan struct{}, chan error)
		want    string
		elapsed time.Duration
	}{
		{
			name: "early worker error",
			worker: func(_ context.Context, _ chan struct{}, result chan error) {
				result <- earlyErr
			},
			want: "guest exec ended before receive: guest stream lost",
		},
		{
			name: "missing receive phase",
			worker: func(ctx context.Context, _ chan struct{}, result chan error) {
				<-ctx.Done()
				result <- ctx.Err()
			},
			want:    "guest exec did not enter receive before the timeout",
			elapsed: guestExecFixtureTimeout,
		},
		{
			name: "missing result after cancellation",
			worker: func(ctx context.Context, receiving chan struct{}, _ chan error) {
				close(receiving)
				<-ctx.Done()
			},
			want:    "guest exec did not return after cancellation",
			elapsed: guestExecFixtureTimeout,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				receiving := make(chan struct{})
				result := make(chan error, 1)
				start := time.Now()
				go test.worker(ctx, receiving, result)

				if err := cancelGuestExecAfterReceive(cancel, receiving, result); err == nil || err.Error() != test.want {
					t.Errorf("fixture error = %v, want %q", err, test.want)
				}
				if elapsed := time.Since(start); elapsed != test.elapsed {
					t.Errorf("fixture returned after %v, want %v", elapsed, test.elapsed)
				}
				if ctx.Err() != context.Canceled {
					t.Errorf("worker context after fixture failure = %v, want %v", ctx.Err(), context.Canceled)
				}
			})
		})
	}
}
