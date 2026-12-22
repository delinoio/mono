// SPDX-License-Identifier: Apache-2.0

package sandrun_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

type waitTransport func(*http.Request) (*http.Response, error)

func (f waitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type waitBodyReader func([]byte) (int, error)

func (f waitBodyReader) Read(p []byte) (int, error) {
	return f(p)
}

func TestWaitDevSessionPollResult(t *testing.T) {
	const (
		empty    = sandrunv1.RequestState_REQUEST_STATE_UNSPECIFIED
		queued   = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		running  = sandrunv1.RequestState_REQUEST_STATE_RUNNING
		expired  = sandrunv1.RequestState_REQUEST_STATE_EXPIRED
		interval = time.Millisecond
	)

	for _, tt := range []struct {
		name          string
		states        []sandrunv1.RequestState
		deadline      time.Duration
		endDuringRead bool
		wantState     sandrunv1.RequestState
		wantErr       error
	}{
		{
			name: "deadline before running", states: []sandrunv1.RequestState{queued, running},
			deadline: time.Second, endDuringRead: true, wantState: queued, wantErr: context.DeadlineExceeded,
		},
		{
			name: "cancel before terminal", states: []sandrunv1.RequestState{queued, expired},
			endDuringRead: true, wantState: queued, wantErr: context.Canceled,
		},
		{
			name: "cancel during first poll", states: []sandrunv1.RequestState{running},
			endDuringRead: true, wantState: empty, wantErr: context.Canceled,
		},
		{
			name: "deadline after empty poll", states: []sandrunv1.RequestState{queued, empty},
			deadline: 1500 * time.Microsecond, wantState: queued, wantErr: context.DeadlineExceeded,
		},
		{
			name: "deadline with no accepted session", states: []sandrunv1.RequestState{empty},
			deadline: 500 * time.Microsecond, wantState: empty, wantErr: context.DeadlineExceeded,
		},
		{
			name: "running after empty poll", states: []sandrunv1.RequestState{queued, empty, running}, wantState: running,
		},
		{
			name: "terminal after empty poll", states: []sandrunv1.RequestState{queued, empty, expired}, wantState: expired,
		},
		{
			name: "running", states: []sandrunv1.RequestState{queued, running}, wantState: running,
		},
		{
			name: "terminal", states: []sandrunv1.RequestState{expired}, wantState: expired,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				cancel := func() {}
				switch tt.wantErr {
				case context.Canceled:
					ctx, cancel = context.WithCancel(ctx)
				case context.DeadlineExceeded:
					ctx, cancel = context.WithTimeout(ctx, tt.deadline)
				}
				defer cancel()

				polls := 0
				start := time.Now()
				transport := waitTransport(func(req *http.Request) (*http.Response, error) {
					defer req.Body.Close()
					if req.URL.Path != sandrunv1connect.DevSessionServiceGetDevSessionProcedure {
						t.Fatalf("unexpected request path %q", req.URL.Path)
					}
					polls++
					if polls > len(tt.states) {
						t.Fatalf("unexpected poll %d", polls)
					}
					if elapsed, want := time.Since(start), time.Duration(polls-1)*interval; elapsed != want {
						t.Errorf("poll %d started after %v, want %v", polls, elapsed, want)
					}
					reply := &sandrunv1.GetDevSessionResponse{}
					if state := tt.states[polls-1]; state != empty {
						reply.DevSession = &sandrunv1.DevSession{DevSessionId: "session", State: state}
					}
					payload, err := proto.Marshal(reply)
					if err != nil {
						t.Fatal(err)
					}
					var body io.Reader = bytes.NewReader(payload)
					if polls == len(tt.states) && tt.endDuringRead {
						body = waitBodyReader(func(p []byte) (int, error) {
							if err := req.Context().Err(); err != nil {
								t.Fatalf("context ended before body read: %v", err)
							}
							if tt.wantErr == context.Canceled {
								cancel()
							}
							<-req.Context().Done()
							// Return the full message with EOF so Connect can decode
							// it without another read of the canceled request.
							n := copy(p, payload)
							if n != len(payload) {
								t.Fatalf("read buffer has %d bytes, need %d", len(p), len(payload))
							}
							return n, io.EOF
						})
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/proto"}},
						Body:       io.NopCloser(body),
					}, nil
				})

				client, err := sandrun.New(sandrun.Options{
					BaseURL:    "https://example.test",
					APIKey:     "test-key",
					HTTPClient: &http.Client{Transport: transport},
				})
				if err != nil {
					t.Fatal(err)
				}
				session, err := client.WaitDevSession(ctx, sandrun.WaitDevSessionParams{
					OrganizationID: "org",
					DevSessionID:   "session",
					Interval:       interval,
				})
				// A deadline result must come from the ended caller context:
				// no early return and no extra wait after the deadline.
				if tt.wantErr == context.DeadlineExceeded {
					// The wait can return at the deadline before the context
					// timer publishes its error. Let that timer run first.
					synctest.Wait()
					if elapsed := time.Since(start); ctx.Err() == nil || elapsed != tt.deadline {
						t.Errorf("wait returned after %v with context error %v, want after %v with an ended context", elapsed, ctx.Err(), tt.deadline)
					}
				}
				var want *sandrunv1.DevSession
				if tt.wantState != empty {
					want = &sandrunv1.DevSession{DevSessionId: "session", State: tt.wantState}
				}
				if !proto.Equal(session, want) || err != tt.wantErr || polls != len(tt.states) {
					t.Errorf("wait = (%v, %v) after %d polls, want (%v, %v) after %d polls",
						session, err, polls, want, tt.wantErr, len(tt.states))
				}
			})
		})
	}
}

// lateDeadlineContext reports an absolute deadline but, like a context whose
// timer has not fired yet, keeps Err nil until its parent ends.
type lateDeadlineContext struct {
	context.Context
	deadline time.Time
}

func (c lateDeadlineContext) Deadline() (time.Time, bool) { return c.deadline, true }

// TestWaitDevSessionIgnoresReplyAtDeadline checks that a reply completing at
// the context's absolute deadline, before the context timer is observed, does
// not replace the last on-time state or end the wait with success.
func TestWaitDevSessionIgnoresReplyAtDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const (
			interval = time.Millisecond
			deadline = 1500 * time.Microsecond
		)
		polls := 0
		start := time.Now()
		ctx := lateDeadlineContext{Context: t.Context(), deadline: start.Add(deadline)}
		transport := waitTransport(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			polls++
			state := sandrunv1.RequestState_REQUEST_STATE_QUEUED
			if polls == 2 {
				// Answer at the deadline while ctx.Err() is still nil.
				time.Sleep(time.Until(start.Add(deadline)))
				state = sandrunv1.RequestState_REQUEST_STATE_RUNNING
			}
			payload, err := proto.Marshal(&sandrunv1.GetDevSessionResponse{
				DevSession: &sandrunv1.DevSession{DevSessionId: "session", State: state},
			})
			if err != nil {
				t.Fatal(err)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/proto"}},
				Body:       io.NopCloser(bytes.NewReader(payload)),
			}, nil
		})
		client, err := sandrun.New(sandrun.Options{
			BaseURL:    "https://example.test",
			APIKey:     "test-key",
			HTTPClient: &http.Client{Transport: transport},
		})
		if err != nil {
			t.Fatal(err)
		}
		session, err := client.WaitDevSession(ctx, sandrun.WaitDevSessionParams{
			OrganizationID: "org",
			DevSessionID:   "session",
			Interval:       interval,
		})
		want := &sandrunv1.DevSession{DevSessionId: "session", State: sandrunv1.RequestState_REQUEST_STATE_QUEUED}
		if !proto.Equal(session, want) || err != context.DeadlineExceeded || polls != 2 {
			t.Errorf("wait = (%v, %v) after %d polls, want (%v, %v) after 2 polls",
				session, err, polls, want, context.DeadlineExceeded)
		}
	})
}

// TestWaitDevSessionStopsAtUnpublishedDeadline checks that a deadline that
// passes between two polls, before ctx.Err() reports it, ends the pause on time
// and starts no new poll.
func TestWaitDevSessionStopsAtUnpublishedDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const (
			interval = time.Second
			deadline = 500 * time.Millisecond
		)
		polls := 0
		start := time.Now()
		ctx := lateDeadlineContext{Context: t.Context(), deadline: start.Add(deadline)}
		transport := waitTransport(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			polls++
			payload, err := proto.Marshal(&sandrunv1.GetDevSessionResponse{
				DevSession: &sandrunv1.DevSession{DevSessionId: "session", State: sandrunv1.RequestState_REQUEST_STATE_QUEUED},
			})
			if err != nil {
				t.Fatal(err)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/proto"}},
				Body:       io.NopCloser(bytes.NewReader(payload)),
			}, nil
		})
		client, err := sandrun.New(sandrun.Options{
			BaseURL:    "https://example.test",
			APIKey:     "test-key",
			HTTPClient: &http.Client{Transport: transport},
		})
		if err != nil {
			t.Fatal(err)
		}
		session, err := client.WaitDevSession(ctx, sandrun.WaitDevSessionParams{
			OrganizationID: "org",
			DevSessionID:   "session",
			Interval:       interval,
		})
		want := &sandrunv1.DevSession{DevSessionId: "session", State: sandrunv1.RequestState_REQUEST_STATE_QUEUED}
		if !proto.Equal(session, want) || err != context.DeadlineExceeded || polls != 1 {
			t.Errorf("wait = (%v, %v) after %d polls, want (%v, %v) after 1 poll",
				session, err, polls, want, context.DeadlineExceeded)
		}
		if elapsed := time.Since(start); elapsed != deadline {
			t.Errorf("wait returned after %v, want %v", elapsed, deadline)
		}
	})
}

// TestWaitDevSessionEndedContext checks that a context that ended before the
// call neither calls the token source nor sends a request.
func TestWaitDevSessionEndedContext(t *testing.T) {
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
			tokenCalls, requests := 0, 0
			client, err := sandrun.New(sandrun.Options{
				BaseURL: "https://example.test",
				TokenSource: func(context.Context) (string, error) {
					tokenCalls++
					return "test-token", nil
				},
				HTTPClient: &http.Client{Transport: waitTransport(func(req *http.Request) (*http.Response, error) {
					requests++
					_ = req.Body.Close()
					return nil, errors.New("unexpected request")
				})},
			})
			if err != nil {
				t.Fatal(err)
			}
			session, err := client.WaitDevSession(ctx, sandrun.WaitDevSessionParams{OrganizationID: "org", DevSessionID: "session"})
			if session != nil || err != tc.want || tokenCalls != 0 || requests != 0 {
				t.Errorf("wait = (%v, %v) with %d token calls and %d requests, want (nil, %v) with none", session, err, tokenCalls, requests, tc.want)
			}
		})
	}
}
