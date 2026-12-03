// SPDX-License-Identifier: FSL-1.1-ALv2

package devin

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/vendorhttp"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

func TestWatchQueueRotationDeadline(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		override time.Duration
		want     time.Duration
	}{
		{name: "configured", override: 1500 * time.Millisecond, want: 1500 * time.Millisecond},
		{name: "default", want: 4*time.Minute + 30*time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const headerDelay = 250 * time.Millisecond
				parent, cancel := context.WithCancel(t.Context())
				defer cancel()

				opened := make(chan context.Context, 1)
				reading := make(chan struct{})
				result := make(chan error, 1)
				client := &vendorhttp.Client{
					Vendor:  "DEVIN",
					BaseURL: "https://devin.example",
					HTTP: &http.Client{Transport: watchTransport(func(r *http.Request) (*http.Response, error) {
						opened <- r.Context()
						time.Sleep(headerDelay)
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": {"text/event-stream"}},
							Body:       &watchBody{ctx: r.Context(), reading: reading},
						}, nil
					})},
				}
				v := &Vendor{opts: Options{WatchRefreshInterval: tc.override}}
				go func() {
					result <- v.watchQueue(parent, &agent.Watch{}, client, "outpost", "cursor")
				}()
				request := <-opened
				wantDeadline := time.Now().Add(tc.want)
				if deadline, ok := request.Deadline(); !ok || !deadline.Equal(wantDeadline) {
					t.Errorf("watch request deadline = %v (set: %t), want %v", deadline, ok, wantDeadline)
				}

				time.Sleep(headerDelay)
				synctest.Wait()
				select {
				case <-reading:
				default:
					t.Fatal("watch did not start reading after headers arrived")
				}
				time.Sleep(time.Until(wantDeadline) - time.Nanosecond)
				synctest.Wait()
				if err := request.Err(); err != nil {
					t.Fatalf("watch request ended before the deadline: %v", err)
				}
				select {
				case err := <-result:
					t.Fatalf("watch returned before the deadline: %v", err)
				default:
				}

				time.Sleep(time.Nanosecond)
				synctest.Wait()
				if err := request.Err(); err != context.DeadlineExceeded {
					t.Errorf("watch request error at the deadline = %v, want deadline exceeded", err)
				}
				if err := parent.Err(); err != nil {
					t.Errorf("parent context ended at the watch deadline: %v", err)
				}
				select {
				case err := <-result:
					if err != nil {
						t.Fatalf("watch returned %v at the deadline, want nil for scheduled rotation", err)
					}
				default:
					t.Fatal("watch did not return at the deadline")
				}
			})
		})
	}
}

type watchTransport func(*http.Request) (*http.Response, error)

func (f watchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type watchBody struct {
	ctx     context.Context
	reading chan struct{}
}

func (b *watchBody) Read([]byte) (int, error) {
	close(b.reading)
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (*watchBody) Close() error { return nil }

func TestWatchHTTPResponseHeaderTimeout(t *testing.T) {
	if got := defaultWatchHTTP.Transport.(*http.Transport).ResponseHeaderTimeout; got != 30*time.Second || defaultWatchHTTP.Timeout != 0 {
		t.Fatalf("default watch timeouts: headers %s, overall %s", got, defaultWatchHTTP.Timeout)
	}
	for _, protoMajor := range []int{1, 2} {
		t.Run(fmt.Sprintf("HTTP%d", protoMajor), func(t *testing.T) {
			const headerTimeout = 150 * time.Millisecond
			canceled := make(chan struct{})
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.ProtoMajor != protoMajor {
					t.Errorf("watch used %s, want HTTP/%d", r.Proto, protoMajor)
				}
				if r.URL.Path == "/withhold" {
					<-r.Context().Done()
					close(canceled)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				w.(http.Flusher).Flush()
				time.Sleep(2 * headerTimeout)
				fmt.Fprint(w, "data: after the header budget\n\n")
			}))
			if protoMajor == 2 {
				srv.EnableHTTP2 = true
				srv.StartTLS()
			} else {
				srv.Start()
			}
			t.Cleanup(srv.Close)
			client := newWatchHTTPClient(srv.Client().Transport.(*http.Transport), headerTimeout)
			t.Cleanup(client.CloseIdleConnections)
			c := vendorhttp.Client{Vendor: "DEVIN", BaseURL: srv.URL, HTTP: client}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			received := ""
			read := func(event vendorhttp.Event) error {
				received = string(event.Data)
				return nil
			}
			err := c.Stream(ctx, "watch_queue", "/withhold", nil, nil, read)
			var netErr net.Error
			if !errors.As(err, &netErr) || !netErr.Timeout() || ctx.Err() != nil {
				t.Fatalf("withheld headers: got %v, want a transport timeout while the parent remains active", err)
			}
			select {
			case <-canceled:
			case <-ctx.Done():
				t.Fatal("header timeout did not cancel the HTTP request")
			}
			if err := c.Stream(ctx, "watch_queue", "/stream", nil, nil, read); err != nil || received != "after the header budget" {
				t.Fatalf("stream after the header budget: event %q, error %v", received, err)
			}
		})
	}
}

func TestOperatorMessageNamesReleaseReasons(t *testing.T) {
	t.Parallel()
	reasons := []sandrunv1.RequestEndReason{
		sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT,
		sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE,
		sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED,
		sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER,
		sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED,
		sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED,
	}
	fallback := operatorMessage(&work.Request{EndReason: sandrunv1.RequestEndReason_REQUEST_END_REASON_UNSPECIFIED})
	seen := map[string]sandrunv1.RequestEndReason{fallback: sandrunv1.RequestEndReason_REQUEST_END_REASON_UNSPECIFIED}
	for _, r := range reasons {
		msg := operatorMessage(&work.Request{EndReason: r})
		if n := utf8.RuneCountInString(msg); n < 1 || n > 500 {
			t.Errorf("%v: message length %d outside 1..500", r, n)
		}
		if prev, dup := seen[msg]; dup {
			t.Errorf("%v: message %q duplicates the message of %v", r, msg, prev)
		}
		seen[msg] = r
	}
}
