// SPDX-License-Identifier: Apache-2.0

package logto

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const maxDeviceTimingSeconds int64 = 9_223_372_036

func TestStartDeviceAuthorizationTimingBounds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		expiresIn string
		interval  string
		wantField string
	}{
		{"largest whole-second durations", "9223372036", "9223372036", ""},
		{"lifetime exceeds duration", "9223372037", "5", "expires_in"},
		{"interval exceeds duration", "60", "9223372037", "interval"},
		{"lifetime exceeds JSON integer storage", "9223372036854775808", "5", "expires_in"},
		{"interval exceeds JSON integer storage", "60", "9223372036854775808", "interval"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.wantField == "" && strconv.IntSize < 64 {
				t.Skip("the maximum whole-second duration requires a 64-bit int")
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"device_code":"device-marker","user_code":"user-marker","verification_uri":"https://issuer.example/verify","expires_in":%s,"interval":%s}`, tc.expiresIn, tc.interval)
			}))
			defer srv.Close()
			cfg := Config{Endpoint: srv.URL, AppID: "app"}
			before := time.Now()
			da, err := cfg.StartDeviceAuthorization(context.Background())
			after := time.Now()
			if tc.wantField != "" {
				wantError := "logto: invalid device authorization response: " + tc.wantField + " must be an integer in the supported duration range"
				if da != nil || err == nil || err.Error() != wantError {
					t.Fatalf("got (%v, %v), want nil authorization and %q", da, err, wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			lifetime := time.Duration(maxDeviceTimingSeconds) * time.Second
			if da.ExpiresAt.Before(before.Add(lifetime)) || da.ExpiresAt.After(after.Add(lifetime)) {
				t.Fatalf("ExpiresAt %v, want between %v and %v", da.ExpiresAt, before.Add(lifetime), after.Add(lifetime))
			}
		})
	}
}

func TestPollTokenRejectsOverflowingTimingWithoutRequest(t *testing.T) {
	t.Parallel()
	if strconv.IntSize < 64 {
		t.Skip("an overflowing duration in whole seconds requires a 64-bit int")
	}
	overflowSeconds := maxDeviceTimingSeconds + 1
	cfg := Config{Endpoint: "https://issuer.example", AppID: "app", HTTPClient: &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			t.Error("sent a token request for invalid timing")
			return nil, fmt.Errorf("unexpected request to %s", req.URL.Path)
		}),
	}}
	for field, da := range map[string]DeviceAuthorization{
		"expires_in": {DeviceCode: "device-marker", ExpiresIn: int(overflowSeconds), Interval: 1},
		"interval":   {DeviceCode: "device-marker", ExpiresIn: 60, Interval: int(overflowSeconds)},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		token, err := cfg.PollToken(ctx, &da, time.Millisecond)
		cancel()
		wantError := "logto: invalid device authorization response: " + field + " must be an integer in the supported duration range"
		if token != nil || err == nil || err.Error() != wantError {
			t.Errorf("got (%v, %v), want nil token and %q", token, err, wantError)
		}
	}
}

func TestPollTokenPreservesIntervalAndExplicitDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		interval int
		wait     time.Duration
	}{
		{"zero interval", 0, 5 * time.Second},
		{"negative interval", -1, 5 * time.Second},
		{"positive interval", 6, 6 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				da := &DeviceAuthorization{
					DeviceCode: "device",
					ExpiresIn:  1,
					Interval:   tc.interval,
					ExpiresAt:  start.Add(10 * time.Second),
				}
				cfg := Config{Endpoint: "https://issuer.example", AppID: "app", HTTPClient: &http.Client{
					Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						if elapsed := time.Since(start); elapsed != tc.wait {
							t.Errorf("sent a token request after %v, want %v", elapsed, tc.wait)
						}
						return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"refresh_token":"refresh"}`))}, nil
					}),
				}}
				token, err := cfg.PollToken(context.Background(), da, 0)
				if err != nil || token == nil || token.RefreshToken != "refresh" {
					t.Fatalf("got (%v, %v), want the token before the explicit deadline", token, err)
				}
			})
		})
	}
}

// lateNotifyContext declares a deadline but never publishes it: Err stays nil
// (or err when set) and Done never closes, like a context whose deadline timer
// notification lags behind the clock.
type lateNotifyContext struct {
	context.Context
	deadline time.Time
	err      error
}

func (c lateNotifyContext) Deadline() (time.Time, bool) { return c.deadline, true }

func (c lateNotifyContext) Err() error { return c.err }

func TestPollTokenEnforcesDeclaredCallerDeadline(t *testing.T) {
	t.Parallel()
	tokenBody := `{"access_token":"access","refresh_token":"refresh"}`
	for _, tc := range []struct {
		name string
		// callerAfter and grantAfter are the deadlines relative to the start.
		callerAfter time.Duration
		grantAfter  time.Duration
		published   error
		// responseDelay is how long the token endpoint takes to answer.
		responseDelay time.Duration
		wantErr       error
		wantRequests  int
	}{
		{"backoff past the caller deadline sends no request", 3 * time.Second, time.Minute, nil, 0, context.DeadlineExceeded, 0},
		{"token that arrives after the caller deadline is rejected", 7 * time.Second, time.Minute, nil, 5 * time.Second, context.DeadlineExceeded, 1},
		{"equal deadlines return the caller deadline error", 7 * time.Second, 7 * time.Second, nil, 5 * time.Second, context.DeadlineExceeded, 1},
		{"equal deadlines during the backoff return the caller deadline error", 3 * time.Second, 3 * time.Second, nil, 0, context.DeadlineExceeded, 0},
		{"earlier grant expiry still returns the expiry", time.Minute, 3 * time.Second, nil, 0, ErrExpired, 0},
		{"earlier grant expiry rejects a late token", time.Minute, 7 * time.Second, nil, 5 * time.Second, ErrExpired, 1},
		{"published cancellation wins over the due deadline", 3 * time.Second, time.Minute, context.Canceled, 0, context.Canceled, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				requests := 0
				cfg := Config{Endpoint: "https://issuer.example", AppID: "app", HTTPClient: &http.Client{
					Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						requests++
						time.Sleep(tc.responseDelay)
						return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tokenBody))}, nil
					}),
				}}
				da := &DeviceAuthorization{DeviceCode: "device", ExpiresIn: 60, Interval: 5, ExpiresAt: start.Add(tc.grantAfter)}
				ctx := lateNotifyContext{Context: context.Background(), deadline: start.Add(tc.callerAfter), err: tc.published}
				token, err := cfg.PollToken(ctx, da, 0)
				if token != nil || err != tc.wantErr {
					t.Fatalf("got (%v, %v), want no token and %v", token, err, tc.wantErr)
				}
				if requests != tc.wantRequests {
					t.Fatalf("sent %d token requests, want %d", requests, tc.wantRequests)
				}
			})
		})
	}
}

// cancelAfterReadContext cancels itself right after the first Err call that
// follows arm, so the cancellation arrives between that read and the next one.
type cancelAfterReadContext struct {
	context.Context
	cancel context.CancelFunc
	armed  atomic.Bool
}

func (c *cancelAfterReadContext) Err() error {
	err := c.Context.Err()
	if c.armed.CompareAndSwap(true, false) {
		c.cancel()
	}
	return err
}

// A cancellation that arrives while PollToken checks for the end of the polling
// is the caller's cancellation, not the expiry of the device code.
func TestPollTokenReportsACancellationThatArrivesDuringItsExpiryCheck(t *testing.T) {
	t.Parallel()
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &cancelAfterReadContext{Context: parent, cancel: cancel}
	cfg := Config{Endpoint: "https://issuer.example", AppID: "app", HTTPClient: &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			// The next read of the caller context follows this response.
			ctx.armed.Store(true)
			return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(`{"error":"authorization_pending"}`))}, nil
		}),
	}}
	token, err := cfg.PollToken(ctx, &DeviceAuthorization{DeviceCode: "device", ExpiresIn: 60}, time.Millisecond)
	if token != nil || err != context.Canceled {
		t.Fatalf("got (%v, %v), want no token and %v", token, err, context.Canceled)
	}
}
