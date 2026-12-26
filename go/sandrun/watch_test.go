// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestWatchQueueContextAtDispatch(t *testing.T) {
	t.Parallel()
	const requestID = "request-1"
	message := &sandrunv1.WatchQueueResponse{
		Event: &sandrunv1.WatchQueueResponse_Request{Request: &sandrunv1.Request{RequestId: requestID}},
	}

	for _, tc := range []struct {
		name           string
		wantContextErr error
	}{
		{name: "canceled", wantContextErr: context.Canceled},
		{name: "deadline", wantContextErr: context.DeadlineExceeded},
		{name: "active"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.wantContextErr == context.DeadlineExceeded {
					deadlineCtx, cancelDeadline := context.WithTimeout(ctx, time.Second)
					defer cancelDeadline()
					ctx = deadlineCtx
				}

				body := newConnectTestBody(t, func() {
					switch tc.wantContextErr {
					case context.Canceled:
						cancel()
					case context.DeadlineExceeded:
						<-ctx.Done()
					}
				}, message)
				requests := 0
				client, err := New(Options{
					BaseURL: "http://127.0.0.1:18400",
					APIKey:  "test-token",
					HTTPClient: &http.Client{Transport: connectTestTransport(func(req *http.Request) (*http.Response, error) {
						requests++
						_ = req.Body.Close()
						if req.URL.Path != sandrunv1connect.WorkServiceWatchQueueProcedure {
							t.Errorf("RPC path = %q, want WatchQueue", req.URL.Path)
						}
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

				handlerErr := errors.New("stop after request")
				var events []QueueEvent
				err = client.WatchQueue(ctx, "test-org", func(event QueueEvent) error {
					events = append(events, event)
					if ctx.Err() == nil {
						// An admitted callback keeps its error even if it cancels the watch.
						cancel()
					}
					return handlerErr
				})
				if tc.wantContextErr != nil {
					if err != tc.wantContextErr || len(events) != 0 {
						t.Errorf("WatchQueue returned %v with %d events, want %v and no events", err, len(events), tc.wantContextErr)
					}
				} else if err != handlerErr || len(events) != 1 || events[0].Kind != QueueEventRequest || events[0].Request.GetRequestId() != requestID {
					t.Errorf("WatchQueue returned %v with events %v, want the original handler error and the request event", err, events)
				}
				if requests != 1 || !body.closed || body.payload.Len() != 0 {
					t.Errorf("RPCs = %d, body closed = %t, unread payload = %d, want 1, true, 0", requests, body.closed, body.payload.Len())
				}
			})
		})
	}
}

// TestWatchQueueHandlerErrorCancelsStream checks that a handler error ends the
// stream context by itself. The parent context stays active, so only the
// cancellation of the child context of the stream can end the request context.
func TestWatchQueueHandlerErrorCancelsStream(t *testing.T) {
	t.Parallel()
	message := &sandrunv1.WatchQueueResponse{
		Event: &sandrunv1.WatchQueueResponse_Request{Request: &sandrunv1.Request{RequestId: "request-1"}},
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	body := newConnectTestBody(t, nil, message)
	var streamCtx context.Context
	client, err := New(Options{
		BaseURL: "http://127.0.0.1:18400",
		APIKey:  "test-token",
		HTTPClient: &http.Client{Transport: connectTestTransport(func(req *http.Request) (*http.Response, error) {
			_ = req.Body.Close()
			streamCtx = req.Context()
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

	handlerErr := errors.New("stop after request")
	events := 0
	err = client.WatchQueue(ctx, "test-org", func(QueueEvent) error {
		events++
		return handlerErr
	})
	if err != handlerErr || events != 1 {
		t.Errorf("WatchQueue returned %v with %d events, want the original handler error and one event", err, events)
	}
	if !body.closed {
		t.Error("response body was not closed")
	}
	if streamCtx == nil {
		t.Fatal("transport did not receive a request")
	}
	if got := streamCtx.Err(); got != context.Canceled {
		t.Errorf("stream context error = %v, want %v", got, context.Canceled)
	}
	if got := ctx.Err(); got != nil {
		t.Errorf("parent context error = %v, want nil", got)
	}
}

// TestWatchQueueEndedContext checks that a context that ended before the call
// neither calls the token source, sends a request nor dispatches an event.
func TestWatchQueueEndedContext(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		end  func(t *testing.T) (context.Context, context.CancelFunc)
		want error
	}{
		{name: "canceled", want: context.Canceled, end: func(t *testing.T) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			return ctx, cancel
		}},
		{name: "deadline", want: context.DeadlineExceeded, end: func(t *testing.T) (context.Context, context.CancelFunc) {
			return context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := tc.end(t)
			defer cancel()
			tokenCalls, requests, events := 0, 0, 0
			client, err := New(Options{
				BaseURL: "http://127.0.0.1:18400",
				TokenSource: func(context.Context) (string, error) {
					tokenCalls++
					return "test-token", nil
				},
				HTTPClient: &http.Client{Transport: connectTestTransport(func(req *http.Request) (*http.Response, error) {
					requests++
					_ = req.Body.Close()
					return nil, errors.New("unexpected request")
				})},
			})
			if err != nil {
				t.Fatal(err)
			}
			err = client.WatchQueue(ctx, "test-org", func(QueueEvent) error {
				events++
				return nil
			})
			if err != tc.want || tokenCalls != 0 || requests != 0 || events != 0 {
				t.Errorf("WatchQueue = %v with %d token calls, %d requests and %d events, want %v with none", err, tokenCalls, requests, events, tc.want)
			}
		})
	}
}

type connectTestTransport func(*http.Request) (*http.Response, error)

func (transport connectTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

type connectTestBody struct {
	prefix        *bytes.Reader
	payload       *bytes.Reader
	beforePayload func()
	closed        bool
}

// newConnectTestBody runs beforePayload when Connect starts reading the last payload.
func newConnectTestBody(t *testing.T, beforePayload func(), messages ...proto.Message) *connectTestBody {
	t.Helper()
	var prefix, payload []byte
	for i, message := range messages {
		var err error
		payload, err = proto.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		prefix = binary.BigEndian.AppendUint32(append(prefix, 0), uint32(len(payload)))
		if i < len(messages)-1 {
			prefix = append(prefix, payload...)
		}
	}
	return &connectTestBody{
		prefix: bytes.NewReader(prefix), payload: bytes.NewReader(payload), beforePayload: beforePayload,
	}
}

func (body *connectTestBody) Read(p []byte) (int, error) {
	if body.prefix.Len() > 0 {
		return body.prefix.Read(p)
	}
	if body.beforePayload != nil {
		// Connect has checked the context and is about to receive the complete payload.
		body.beforePayload()
		body.beforePayload = nil
	}
	return body.payload.Read(p)
}

func (body *connectTestBody) Close() error {
	body.closed = true
	return nil
}
