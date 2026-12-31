// SPDX-License-Identifier: Apache-2.0

package logto

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestPollTokenStates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		responses []string
		want      error
	}{
		{[]string{"slow_down", "authorization_pending"}, nil},
		{[]string{"access_denied"}, ErrAccessDenied},
		{[]string{"expired_token"}, ErrExpired},
	} {
		n := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if n < len(tc.responses) {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprintf(w, `{"error":%q,"error_description":"synthetic-description-marker"}`, tc.responses[n])
				n++
				return
			}
			fmt.Fprint(w, `{"access_token":"a","refresh_token":"r","expires_in":60}`)
		}))
		cfg := Config{Endpoint: srv.URL, AppID: "app"}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		tok, err := cfg.PollToken(ctx, &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 60}, time.Millisecond)
		cancel()
		srv.Close()
		if tc.want != nil {
			if !errors.Is(err, tc.want) {
				t.Errorf("%v: got %v", tc.responses, err)
			}
			continue
		}
		if err != nil || tok.RefreshToken != "r" {
			t.Errorf("%v: %v %v", tc.responses, tok, err)
		}
	}
}

// The expiry tests use short device code lifetimes and wide margins, so that
// they stay stable on slow runners with coarse timers. A bug shows up as a
// wait of 5 seconds or more (the interval) or a request that outlives the code.
const expiryUpperBound = 4 * time.Second

func TestPollTokenExpiresDuringIntervalWait(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"authorization_pending"}`)
	}))
	defer srv.Close()
	cfg := Config{Endpoint: srv.URL, AppID: "app"}
	start := time.Now()
	// The code lives 1 second, the interval is 5 seconds.
	_, err := cfg.PollToken(context.Background(), &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 1, Interval: 5}, 0)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrExpired) {
		t.Fatalf("got %v", err)
	}
	if elapsed < 900*time.Millisecond || elapsed > expiryUpperBound {
		t.Fatalf("expired after %v, want about 1s", elapsed)
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("%d token requests after the code expired", n)
	}
}

func TestPollTokenCancelsPendingRequestAtDeadline(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The server notices a closed connection only after the handler
		// has read the request body.
		_ = r.ParseForm()
		started <- struct{}{}
		select {
		case <-r.Context().Done():
			cancelled <- struct{}{}
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	cfg := Config{Endpoint: srv.URL, AppID: "app"}
	start := time.Now()
	_, err := cfg.PollToken(context.Background(), &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 1}, 10*time.Millisecond)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrExpired) {
		t.Fatalf("got %v", err)
	}
	if elapsed < 900*time.Millisecond || elapsed > expiryUpperBound {
		t.Fatalf("expired after %v, want about 1s", elapsed)
	}
	select {
	case <-started:
	default:
		t.Fatal("the token request never started")
	}
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the pending token request was not cancelled")
	}
}

func TestPollTokenSlowDownPastDeadlineSendsNoRequest(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"slow_down"}`)
	}))
	defer srv.Close()
	cfg := Config{Endpoint: srv.URL, AppID: "app"}
	start := time.Now()
	// slow_down moves the next request about 5 seconds out, past the code
	// lifetime of 2 seconds.
	_, err := cfg.PollToken(context.Background(), &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 2}, 10*time.Millisecond)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrExpired) {
		t.Fatalf("got %v", err)
	}
	if elapsed < 1900*time.Millisecond || elapsed > 2*time.Second+expiryUpperBound {
		t.Fatalf("expired after %v, want about 2s", elapsed)
	}
	if n := requests.Load(); n != 1 {
		t.Fatalf("%d token requests, want exactly the one before slow_down", n)
	}
}

func TestPollTokenCallerEndsStayDistinctFromExpiry(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"authorization_pending"}`)
	}))
	defer srv.Close()
	cfg := Config{Endpoint: srv.URL, AppID: "app"}
	da := &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 60, Interval: 5}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := cfg.PollToken(ctx, da, 0); !errors.Is(err, context.Canceled) || errors.Is(err, ErrExpired) {
		t.Fatalf("caller cancellation: got %v", err)
	}
	// A caller deadline shorter than the code lifetime is not an expiry.
	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := cfg.PollToken(ctx, da, 0); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrExpired) {
		t.Fatalf("caller deadline: got %v", err)
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("%d token requests while the caller had cancelled", n)
	}
}

// The expiry deadline bounds only the device grant: the caller context stays
// usable for the refresh grant after the code lifetime has passed.
func TestPollTokenDeadlineDoesNotBoundTheCallerContext(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"access_token":"a","refresh_token":"r","expires_in":60}`)
	}))
	defer srv.Close()
	cfg := Config{Endpoint: srv.URL, AppID: "app"}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tok, err := cfg.PollToken(ctx, &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 1}, time.Millisecond)
	if err != nil || tok.RefreshToken != "r" {
		t.Fatalf("%v %v", tok, err)
	}
	time.Sleep(1200 * time.Millisecond)
	if ctx.Err() != nil {
		t.Fatalf("the caller context ended: %v", ctx.Err())
	}
	if _, err := cfg.Refresh(ctx, tok.RefreshToken); err != nil {
		t.Fatalf("refresh after the code lifetime: %v", err)
	}
}

// A device authorization without a positive expires_in falls back to a
// 10-minute lifetime; it must not expire at once.
func TestPollTokenWithoutExpiresInKeepsPolling(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) < 2 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"authorization_pending"}`)
			return
		}
		fmt.Fprint(w, `{"access_token":"a","refresh_token":"r","expires_in":60}`)
	}))
	defer srv.Close()
	cfg := Config{Endpoint: srv.URL, AppID: "app"}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tok, err := cfg.PollToken(ctx, &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 0}, time.Millisecond)
	if err != nil || tok.RefreshToken != "r" || requests.Load() != 2 {
		t.Fatalf("%v %v after %d requests", tok, err, requests.Load())
	}
}

// StartDeviceAuthorization records the local expiry deadline relative to the
// time of the response: expires_in seconds later, or 10 minutes later when
// expires_in is not positive.
func TestStartDeviceAuthorizationRecordsResponseRelativeDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		expiresIn int
		lifetime  time.Duration
	}{
		{"positive", 90, 90 * time.Second},
		{"missing", 0, 10 * time.Minute},
		{"negative", -5, 10 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"device_code":"d","user_code":"u","verification_uri":"https://login.example","expires_in":%d}`, tc.expiresIn)
			}))
			defer srv.Close()
			before := time.Now()
			da, err := Config{Endpoint: srv.URL, AppID: "app"}.StartDeviceAuthorization(context.Background())
			after := time.Now()
			if err != nil {
				t.Fatal(err)
			}
			if da.ExpiresAt.Before(before.Add(tc.lifetime)) || da.ExpiresAt.After(after.Add(tc.lifetime)) {
				t.Fatalf("ExpiresAt %v, want between %v and %v", da.ExpiresAt, before.Add(tc.lifetime), after.Add(tc.lifetime))
			}
		})
	}
}

// A device authorization whose deadline passed before the polling started
// returns ErrExpired at once and sends no token request.
func TestPollTokenAlreadyExpiredSendsNoRequest(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fmt.Fprint(w, `{"access_token":"a","refresh_token":"r","expires_in":60}`)
	}))
	defer srv.Close()
	cfg := Config{Endpoint: srv.URL, AppID: "app"}
	start := time.Now()
	da := &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 60, ExpiresAt: time.Now().Add(-time.Second)}
	_, err := cfg.PollToken(context.Background(), da, time.Millisecond)
	if !errors.Is(err, ErrExpired) {
		t.Fatalf("got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("returned after %v, want at once", elapsed)
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("%d token requests for an expired authorization", n)
	}
}

// Time that passes between the device authorization response and the start of
// the polling (the caller blocks while it writes the sign-in prompt) counts
// against the code lifetime.
func TestPollTokenCountsTimeSinceAuthorizationResponse(t *testing.T) {
	t.Parallel()
	var tokenRequests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oidc/device/auth" {
			fmt.Fprint(w, `{"device_code":"d","user_code":"u","verification_uri":"https://login.example","expires_in":1,"interval":0}`)
			return
		}
		tokenRequests.Add(1)
		fmt.Fprint(w, `{"access_token":"a","refresh_token":"r","expires_in":60}`)
	}))
	defer srv.Close()
	cfg := Config{Endpoint: srv.URL, AppID: "app"}
	da, err := cfg.StartDeviceAuthorization(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The code lives 1 second; the caller is blocked for longer.
	time.Sleep(1200 * time.Millisecond)
	start := time.Now()
	_, err = cfg.PollToken(context.Background(), da, time.Millisecond)
	if !errors.Is(err, ErrExpired) {
		t.Fatalf("got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("returned after %v, want at once", elapsed)
	}
	if n := tokenRequests.Load(); n != 0 {
		t.Fatalf("%d token requests after the code expired", n)
	}
}

// The response-relative deadline cancels a token request that is still in
// flight, even though the polling started well before it. The test runs in
// virtual time, so the timing assertions are exact and cannot flake on a slow
// runner.
func TestPollTokenCancelsPendingRequestAtResponseRelativeDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var requests atomic.Int32
		var requestCtx atomic.Value
		cfg := Config{Endpoint: "https://issuer.example", AppID: "app", HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests.Add(1)
				requestCtx.Store(req.Context())
				if err := req.Context().Err(); err != nil {
					t.Errorf("the token request started with an ended context: %v", err)
				}
				// Hold the request until the poll deadline ends its context.
				<-req.Context().Done()
				return nil, req.Context().Err()
			}),
		}}
		start := time.Now()
		// The authorization response arrived 2 seconds ago; the code lives 3.
		da := &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 3, ExpiresAt: start.Add(time.Second)}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		tok, err := cfg.PollToken(ctx, da, 10*time.Millisecond)
		if tok != nil || !errors.Is(err, ErrExpired) {
			t.Fatalf("got (%v, %v), want nil token and ErrExpired", tok, err)
		}
		if elapsed := time.Since(start); elapsed != time.Second {
			t.Fatalf("expired after %v, want exactly the response-relative 1s", elapsed)
		}
		if n := requests.Load(); n != 1 {
			t.Fatalf("%d token requests, want exactly 1", n)
		}
		reqCtx, _ := requestCtx.Load().(context.Context)
		if reqCtx == nil {
			t.Fatal("the token request never started")
		}
		if err := reqCtx.Err(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("the pending token request context ended with %v, want %v", err, context.DeadlineExceeded)
		}
		if err := ctx.Err(); err != nil {
			t.Fatalf("the caller context ended with %v, want it to stay active", err)
		}
	})
}

// An earlier cancellation or deadline of the caller still returns the caller
// error, also when the authorization is already expired or a deadline is set.
func TestPollTokenCallerEndsWinOverResponseRelativeDeadline(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"authorization_pending"}`)
	}))
	defer srv.Close()
	cfg := Config{Endpoint: srv.URL, AppID: "app"}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		at   time.Time
		want error
	}{
		{"cancelled before an expired deadline", cancelled, time.Now().Add(-time.Second), context.Canceled},
		{"cancelled before a future deadline", cancelled, time.Now().Add(time.Minute), context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cfg.PollToken(tc.ctx, &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 60, ExpiresAt: tc.at}, time.Millisecond)
			if !errors.Is(err, tc.want) || errors.Is(err, ErrExpired) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
	t.Run("caller deadline before the code deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		_, err := cfg.PollToken(ctx, &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 60, ExpiresAt: time.Now().Add(time.Minute)}, 10*time.Millisecond)
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrExpired) {
			t.Fatalf("got %v, want the caller deadline", err)
		}
	})
}

func TestRefreshTokenLifetime(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, lifetime string
		want           int64
		invalid        bool
	}{
		{name: "omitted"},
		{name: "zero", lifetime: "0"},
		{name: "normal", lifetime: "3600", want: 3600},
		{name: "negative", lifetime: "-1", want: -1},
		{name: "minimum", lifetime: "-9223372036", want: -9223372036},
		{name: "maximum", lifetime: "9223372036", want: 9223372036},
		{name: "below the duration range", lifetime: "-9223372037", invalid: true},
		{name: "above the duration range", lifetime: "9223372037", invalid: true},
		{name: "below the int64 range", lifetime: "-9223372036854775809", invalid: true},
		{name: "above the int64 range", lifetime: "9223372036854775808", invalid: true},
		{name: "wrong field type", lifetime: `"synthetic-lifetime-marker"`, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if strconv.IntSize == 32 && (tc.name == "minimum" || tc.name == "maximum") {
				t.Skip("duration boundaries do not fit in a 32-bit int")
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"access_token":"synthetic-access-marker","refresh_token":"synthetic-refresh-marker"`)
				if tc.lifetime != "" {
					fmt.Fprint(w, `,"expires_in":`, tc.lifetime)
				}
				fmt.Fprint(w, "}")
			}))
			defer srv.Close()

			tok, err := (Config{Endpoint: srv.URL, AppID: "app", Resource: "resource"}).Refresh(t.Context(), "refresh")
			if tc.invalid {
				const want = "logto: invalid token response: expires_in must be an integer in the supported duration range"
				var oauth *Error
				if tok != nil || err == nil || err.Error() != want || errors.As(err, &oauth) {
					t.Fatalf("Refresh() = %v, %v, want nil and %q", tok, err, want)
				}
				return
			}
			if err != nil || tok == nil || int64(tok.ExpiresIn) != tc.want ||
				tok.AccessToken != "synthetic-access-marker" || tok.RefreshToken != "synthetic-refresh-marker" {
				t.Fatalf("Refresh() = %v, %v, want both tokens and expires_in %d", tok, err, tc.want)
			}
		})
	}
}

func TestOAuthResponseBodyLimit(t *testing.T) {
	t.Parallel()
	const (
		limit        = 1 << 20
		successBody  = `{"access_token":"test-access","expires_in":60}`
		oauthErrBody = `{"error":"invalid_grant","error_description":"synthetic-description-marker"}`
	)
	for _, tc := range []struct {
		name   string
		status int
		body   string
		size   int
		code   ErrorCode
		want   string
	}{
		{"success at limit", http.StatusOK, successBody, limit, "", ""},
		{"success over limit", http.StatusOK, successBody, limit + 1, "", "logto: /oidc/token: invalid response"},
		{"OAuth error at limit", http.StatusBadRequest, oauthErrBody, limit, InvalidGrant, "logto: invalid_grant"},
		{"OAuth error over limit", http.StatusBadRequest, oauthErrBody, limit + 1, "", "logto: http_400"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The first 1 MiB is valid JSON even when the full body is larger.
			body := tc.body + strings.Repeat(" ", tc.size-len(tc.body))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, body)
			}))
			defer srv.Close()

			token, err := Config{Endpoint: srv.URL, AppID: "app"}.Refresh(t.Context(), "synthetic-refresh-marker")
			if tc.want == "" {
				if err != nil || token == nil || token.AccessToken != "test-access" {
					t.Fatalf("got token %v and error %v, want a valid token", token, err)
				}
				return
			}
			if token != nil || err == nil || err.Error() != tc.want {
				t.Fatalf("got token %v and error %v, want no token and %q", token, err, tc.want)
			}
			if tc.status != http.StatusOK {
				var oe *Error
				if !errors.As(err, &oe) || oe.Status != tc.status || oe.Code() != tc.code {
					t.Fatalf("got %v, want OAuth status %d and code %q", err, tc.status, tc.code)
				}
			}
		})
	}
}

func TestOAuthErrorDiagnostics(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		body   string
		code   ErrorCode
		want   string
	}{
		{"recognized", 400, `{"error":"invalid_grant","error_description":"synthetic-description-marker"}`, InvalidGrant, "logto: invalid_grant"},
		{"unknown", 400, `{"error":"synthetic-code-marker","error_description":"synthetic-description-marker"}`, "", "logto: http_400"},
		{"missing code", 401, `{"error_description":"synthetic-description-marker"}`, "", "logto: http_401"},
		{"empty code", 401, `{"error":"","error_description":"synthetic-description-marker"}`, "", "logto: http_401"},
		{"wrong code type", 400, `{"error":["synthetic-code-marker"],"error_description":"synthetic-description-marker"}`, "", "logto: http_400"},
		{"malformed", 503, `{"error":"invalid_grant","error_description":"synthetic-description-marker"`, "", "logto: http_503"},
		{"empty body", 503, "", "", "logto: http_503"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			_, err := Config{Endpoint: srv.URL, AppID: "app"}.Refresh(t.Context(), "synthetic-refresh-marker")
			var oe *Error
			if !errors.As(err, &oe) {
				t.Fatalf("got %v, want an OAuth error", err)
			}
			if oe.Status != tc.status || oe.Code() != tc.code || err.Error() != tc.want {
				t.Errorf("got status %d, code %q and message %q, want %d, %q and %q", oe.Status, oe.Code(), err, tc.status, tc.code, tc.want)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()
	for _, cfg := range []Config{
		{AppID: "a"},
		{Endpoint: "https://auth.example"},
	} {
		if err := cfg.Validate(); !errors.Is(err, ErrMissingConfig) {
			t.Errorf("Validate() = %v, want ErrMissingConfig", err)
		}
	}
	const invalidURL = "logto: the tenant endpoint must be an http or https URL"
	for _, endpoint := range []string{"ftp://x", "https://:443", "https://auth.example:not-a-port"} {
		err := (Config{Endpoint: endpoint, AppID: "a"}).Validate()
		if err == nil || err.Error() != invalidURL {
			t.Errorf("Validate(%q) = %v, want %q", endpoint, err, invalidURL)
		}
	}

	for _, endpoint := range []string{
		"https://auth.example",
		"https://auth.example/tenant/",
		"https://auth.example:/tenant/",
		"https://auth.example:0/tenant/",
		"http://[::1]:65535/tenant/",
		"http://auth.example:8080/tenant/",
		"https://auth.example/tenant%3F%23/",
	} {
		if err := (Config{Endpoint: endpoint, AppID: "a"}).Validate(); err != nil {
			t.Errorf("Validate(%q) = %v", endpoint, err)
		}
	}

	const invalidPort = "logto: the tenant endpoint port must be at most 65535"
	for _, endpoint := range []string{
		"https://auth.example:65536/tenant",
		"http://[::1]:65536",
		"https://auth.example:999999999999999999999999",
	} {
		err := (Config{Endpoint: endpoint, AppID: "app"}).Validate()
		if err == nil || err.Error() != invalidPort {
			t.Errorf("Validate(%q) = %v, want %q", endpoint, err, invalidPort)
		}
	}

	const wantError = "logto: the tenant endpoint must not contain a query or fragment"
	for _, suffix := range []string{"?mode=test", "#login", "?", "#"} {
		endpoint := "https://auth.example:65536/tenant" + suffix
		err := (Config{Endpoint: endpoint, AppID: "a"}).Validate()
		if err == nil || err.Error() != wantError {
			t.Errorf("Validate(%q) = %v, want %q", endpoint, err, wantError)
		}
	}
}

// A sign-in for several APIs names each resource in the device
// authorization, and each refresh names exactly one.
func TestDeviceAuthorizationNamesEveryResource(t *testing.T) {
	t.Parallel()
	var forms []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		forms = append(forms, r.Form)
		if r.URL.Path == "/oidc/device/auth" {
			fmt.Fprint(w, `{"device_code":"d","user_code":"u","verification_uri":"https://login.example","expires_in":60}`)
			return
		}
		fmt.Fprint(w, `{"access_token":"a","refresh_token":"r","expires_in":60}`)
	}))
	defer srv.Close()
	c := Config{Endpoint: srv.URL, AppID: "app", Resource: "https://b.example", Resources: []string{"https://a.example", "https://b.example"}}
	if _, err := c.StartDeviceAuthorization(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Refresh(t.Context(), "r"); err != nil {
		t.Fatal(err)
	}
	if got := forms[0]["resource"]; !slices.Equal(got, c.Resources) {
		t.Fatalf("device authorization resources %v, want %v", got, c.Resources)
	}
	if got := forms[1]["resource"]; !slices.Equal(got, []string{c.Resource}) {
		t.Fatalf("refresh resources %v, want %v", got, c.Resource)
	}
}
