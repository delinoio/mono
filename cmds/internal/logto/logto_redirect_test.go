// SPDX-License-Identifier: Apache-2.0

package logto

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLogtoRedirectsStayOnTenantOrigin(t *testing.T) {
	for _, client := range []struct {
		name string
		http *http.Client
	}{
		{"default", nil},
		{"injected", &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return nil }}},
	} {
		t.Run(client.name, func(t *testing.T) {
			t.Run("device flow", func(t *testing.T) {
				var requests atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					if !strings.HasPrefix(r.URL.Path, "/same") {
						http.Redirect(w, r, "/same"+r.URL.Path, http.StatusTemporaryRedirect)
						return
					}
					if r.Method != http.MethodPost || r.FormValue("client_id") != "test-app" {
						t.Error("redirect lost the POST method or client ID")
					}
					switch r.URL.Path {
					case "/same/oidc/device/auth":
						io.WriteString(w, `{"device_code":"device","user_code":"TEST","verification_uri":"https://example.invalid"}`)
					case "/same/oidc/token":
						switch r.FormValue("grant_type") {
						case "urn:ietf:params:oauth:grant-type:device_code":
							if r.FormValue("device_code") != "device" {
								t.Error("redirect lost the device code")
							}
						case "refresh_token":
							if r.FormValue("refresh_token") != "refresh" {
								t.Error("redirect lost the refresh token")
							}
						default:
							t.Error("redirect lost the grant type")
						}
						io.WriteString(w, `{"access_token":"access","refresh_token":"refresh"}`)
					default:
						t.Errorf("unexpected path %q", r.URL.Path)
						w.WriteHeader(http.StatusNotFound)
					}
				}))
				defer server.Close()
				cfg := Config{Endpoint: server.URL, AppID: "test-app", HTTPClient: client.http}
				ctx := context.Background()
				da, err := cfg.StartDeviceAuthorization(ctx)
				if err != nil {
					t.Fatal(err)
				}
				tok, err := cfg.PollToken(ctx, da, time.Millisecond)
				if err != nil {
					t.Fatal(err)
				}
				refreshed, err := cfg.Refresh(ctx, tok.RefreshToken)
				if err != nil || refreshed.AccessToken != "access" {
					t.Fatalf("refresh did not return the access token: %v", err)
				}
				if got := requests.Load(); got != 6 {
					t.Fatalf("made %d requests, want 6", got)
				}
			})

			t.Run("blocked hop", func(t *testing.T) {
				var targetRequests atomic.Int32
				target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					targetRequests.Add(1)
					w.WriteHeader(http.StatusNoContent)
				}))
				defer target.Close()
				issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					next := "/same"
					if r.URL.Path == next {
						next = target.URL + "/private?data=placeholder"
					}
					http.Redirect(w, r, next, http.StatusTemporaryRedirect)
				}))
				defer issuer.Close()
				cfg := Config{Endpoint: issuer.URL, AppID: "test-app", HTTPClient: client.http}
				tok, err := cfg.Refresh(context.Background(), "placeholder")
				if got := targetRequests.Load(); got != 0 {
					t.Fatalf("different origin received %d requests, want 0", got)
				}
				const diagnostic = "logto: redirect leaves the configured tenant origin"
				if tok != nil || err == nil || err.Error() != diagnostic {
					t.Fatalf("got token %t and error %v, want no token and %q", tok != nil, err, diagnostic)
				}
			})

			t.Run("limit", func(t *testing.T) {
				var requests atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					http.Redirect(w, r, r.URL.Path, http.StatusTemporaryRedirect)
				}))
				defer server.Close()
				cfg := Config{Endpoint: server.URL, AppID: "test-app", HTTPClient: client.http}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_, err := cfg.Refresh(ctx, "placeholder")
				if err == nil || !strings.Contains(err.Error(), "stopped after 10 redirects") {
					t.Fatalf("got %v, want the redirect limit error", err)
				}
				if got := requests.Load(); got != 10 {
					t.Fatalf("made %d requests, want 10", got)
				}
			})

			t.Run("cancellation", func(t *testing.T) {
				atDestination := make(chan struct{})
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/same" {
						http.Redirect(w, r, "/same", http.StatusTemporaryRedirect)
						return
					}
					io.Copy(io.Discard, r.Body)
					close(atDestination)
					<-r.Context().Done()
				}))
				defer server.Close()
				cfg := Config{Endpoint: server.URL, AppID: "test-app", HTTPClient: client.http}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				result := make(chan error, 1)
				go func() {
					_, err := cfg.Refresh(ctx, "placeholder")
					result <- err
				}()
				select {
				case <-atDestination:
					cancel()
				case err := <-result:
					t.Fatalf("request ended before the second hop: %v", err)
				}
				if err := <-result; !errors.Is(err, context.Canceled) {
					t.Fatalf("got %v, want context canceled", err)
				}
			})
		})
	}
}

func TestLogtoRedirectKeepsCallerPolicy(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Redirect(w, r, "/same", http.StatusTemporaryRedirect)
	}))
	defer server.Close()

	refused := errors.New("caller refused redirect")
	policyCalls := 0
	caller := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		policyCalls++
		return refused
	}}
	cfg := Config{Endpoint: server.URL, AppID: "test-app", HTTPClient: caller}
	_, err := cfg.Refresh(context.Background(), "placeholder")
	if !errors.Is(err, refused) || requests.Load() != 1 || policyCalls != 1 {
		t.Fatalf("got error %v, requests %d, policy calls %d, want caller refusal after one request",
			err, requests.Load(), policyCalls)
	}
	if err := caller.CheckRedirect(nil, nil); err != refused {
		t.Fatal("the caller's redirect policy changed")
	}
}

// TestLogtoRedirectUseLastResponse covers a caller policy that returns
// http.ErrUseLastResponse: the 3xx response is kept and reported as a
// *Error, not as a redirect policy failure.
func TestLogtoRedirectUseLastResponse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		body     string
		wantCode ErrorCode
	}{
		{name: "empty body"},
		{name: "oauth code body", body: `{"error":"invalid_grant"}`, wantCode: InvalidGrant},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.Header().Set("Location", "/same")
				w.WriteHeader(http.StatusTemporaryRedirect)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			policyCalls := 0
			caller := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
				policyCalls++
				return http.ErrUseLastResponse
			}}
			cfg := Config{Endpoint: server.URL, AppID: "test-app", HTTPClient: caller}
			_, err := cfg.Refresh(context.Background(), "placeholder")
			var apiErr *Error
			if !errors.As(err, &apiErr) {
				t.Fatalf("got %v, want a *Error for the kept response", err)
			}
			var policy *redirectPolicyError
			if errors.As(err, &policy) {
				t.Fatalf("got %v, want no redirect policy error", err)
			}
			if apiErr.Status != http.StatusTemporaryRedirect || apiErr.code != tt.wantCode {
				t.Fatalf("got status %d code %q, want status %d code %q",
					apiErr.Status, apiErr.code, http.StatusTemporaryRedirect, tt.wantCode)
			}
			if requests.Load() != 1 || policyCalls != 1 {
				t.Fatalf("got %d requests and %d policy calls, want one of each", requests.Load(), policyCalls)
			}
		})
	}
}

// TestLogtoRedirectUseLastResponseKeepsChecks verifies that the origin checks
// still run when the caller policy returns http.ErrUseLastResponse. The hop
// limit runs before the policy and has its own test.
func TestLogtoRedirectUseLastResponseKeepsChecks(t *testing.T) {
	t.Parallel()
	redirect := func(location string) http.RoundTripper {
		return roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusTemporaryRedirect,
				Header:     http.Header{"Location": {location}},
				Body:       http.NoBody,
			}, nil
		})
	}
	t.Run("cross-origin destination", func(t *testing.T) {
		t.Parallel()
		caller := &http.Client{
			Transport:     redirect("https://other.example/x"),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		cfg := Config{Endpoint: "https://issuer.example", AppID: "test-app", HTTPClient: caller}
		if _, err := cfg.Refresh(context.Background(), "placeholder"); err != errRedirectOrigin {
			t.Fatalf("got %v, want origin rejection", err)
		}
	})
	t.Run("policy rewrites the destination", func(t *testing.T) {
		t.Parallel()
		caller := &http.Client{
			Transport: redirect("/same"),
			CheckRedirect: func(next *http.Request, _ []*http.Request) error {
				next.URL.Host = "other.example"
				return http.ErrUseLastResponse
			},
		}
		cfg := Config{Endpoint: "https://issuer.example", AppID: "test-app", HTTPClient: caller}
		if _, err := cfg.Refresh(context.Background(), "placeholder"); err != errRedirectOrigin {
			t.Fatalf("got %v, want origin rejection", err)
		}
	})
}

func TestLogtoRequestOrigin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tenant string
		target string
		same   bool
	}{
		{"https default port and case", "https://ISSUER.example", "https://issuer.example:443/poll", true},
		{"http default port", "http://issuer.example", "http://issuer.example:80/poll", true},
		{"leading port zeros", "http://issuer.example:08080", "http://issuer.example:8080/poll", true},
		{"idna hostname", "https://bücher.example", "https://xn--bcher-kva.example/poll", true},
		{"equivalent IPv6", "http://[2001:DB8::1]", "http://[2001:db8:0:0::1]:80/poll", true},
		{"different IPv6 zone", "http://[fe80::1%25if1]", "http://[fe80::1%25IF1]/poll", false},
		{"different scheme", "https://issuer.example", "http://issuer.example:443/poll", false},
		{"different hostname", "https://issuer.example", "https://other.issuer.example/poll", false},
		{"different port", "https://issuer.example", "https://issuer.example:444/poll", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tenant, err := url.Parse(tc.tenant)
			if err != nil {
				t.Fatal(err)
			}
			target, err := url.Parse(tc.target)
			if err != nil {
				t.Fatal(err)
			}
			if same := requestOrigin(tenant) == requestOrigin(target); same != tc.same {
				t.Fatalf("same origin = %v, want %v", same, tc.same)
			}
		})
	}
}

func TestLogtoRedirectChecksCallerRewrite(t *testing.T) {
	requests := 0
	caller := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			requests++
			return &http.Response{
				StatusCode: http.StatusTemporaryRedirect,
				Header:     http.Header{"Location": {"/same"}},
				Body:       http.NoBody,
			}, nil
		}),
		CheckRedirect: func(next *http.Request, _ []*http.Request) error {
			next.URL.Host = "other.example"
			return nil
		},
	}
	cfg := Config{Endpoint: "https://issuer.example", AppID: "test-app", HTTPClient: caller}
	_, err := cfg.Refresh(context.Background(), "placeholder")
	if err != errRedirectOrigin || requests != 1 {
		t.Fatalf("got error %v after %d requests, want origin rejection after one request", err, requests)
	}
}

func TestLogtoRedirectFailuresOmitDestination(t *testing.T) {
	t.Parallel()
	const secret = "device_code=abc"
	const placeholder = "placeholder-refresh-token"
	assertRedacted := func(t *testing.T, err error) {
		t.Helper()
		for _, leaked := range []string{secret, "secret.invalid", "/token?", placeholder, "test-app"} {
			if strings.Contains(err.Error(), leaked) {
				t.Fatalf("error %q leaks %q", err, leaked)
			}
		}
	}

	t.Run("foreign origin", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://secret.invalid/token?"+secret, http.StatusTemporaryRedirect)
		}))
		defer server.Close()
		_, err := Config{Endpoint: server.URL, AppID: "test-app"}.Refresh(context.Background(), placeholder)
		if !errors.Is(err, errRedirectOrigin) {
			t.Fatalf("got %v, want the origin error", err)
		}
		assertRedacted(t, err)
	})

	t.Run("unparsable location", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "http://secret.invalid/%zz?"+secret)
			w.WriteHeader(http.StatusTemporaryRedirect)
		}))
		defer server.Close()
		_, err := Config{Endpoint: server.URL, AppID: "test-app"}.Refresh(context.Background(), placeholder)
		if !errors.Is(err, errRedirectParse) {
			t.Fatalf("got %v, want the parse error", err)
		}
		assertRedacted(t, err)
	})

	t.Run("hop limit", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/loop?"+secret, http.StatusTemporaryRedirect)
		}))
		defer server.Close()
		_, err := Config{Endpoint: server.URL, AppID: "test-app"}.Refresh(context.Background(), placeholder)
		if !errors.Is(err, errRedirectLimit) {
			t.Fatalf("got %v, want the limit error", err)
		}
		assertRedacted(t, err)
	})

	t.Run("caller policy", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/same?"+secret, http.StatusTemporaryRedirect)
		}))
		defer server.Close()
		refused := errors.New("refused " + secret)
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return refused }}
		_, err := Config{Endpoint: server.URL, AppID: "test-app", HTTPClient: client}.Refresh(context.Background(), placeholder)
		if !errors.Is(err, refused) {
			t.Fatalf("got %v, want an error that wraps the caller refusal", err)
		}
		assertRedacted(t, err)
	})

	t.Run("cancellation after redirect", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/oidc/token" {
				http.Redirect(w, r, "/same?"+secret, http.StatusTemporaryRedirect)
				return
			}
			cancel()
			// Read the body so the server notices the client closing the connection.
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		}))
		defer server.Close()
		_, err := Config{Endpoint: server.URL, AppID: "test-app"}.Refresh(ctx, placeholder)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
		assertRedacted(t, err)
	})

	t.Run("timeout after redirect", func(t *testing.T) {
		t.Parallel()
		// reached records the destination request so the subtest can prove that the
		// timeout happened after the redirect and not on the initial request.
		reached := make(chan string, 1)
		// release unblocks the handlers at cleanup so that server.Close stays bounded
		// even when the client never closes its connection.
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/oidc/token" {
				http.Redirect(w, r, "/same?"+secret, http.StatusTemporaryRedirect)
				return
			}
			select {
			case reached <- r.URL.Path + "?" + r.URL.RawQuery:
			default:
			}
			// Read the body so the server notices the client closing the connection.
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer server.Close()
		defer close(release)
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_, err := Config{Endpoint: server.URL, AppID: "test-app"}.Refresh(ctx, placeholder)
		select {
		case got := <-reached:
			if want := "/same?" + secret; got != want {
				t.Fatalf("destination handler received %q, want %q (error: %v)", got, want, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("destination handler never received the redirected request; the timeout did not follow the redirect (error: %v)", err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v, want context.DeadlineExceeded", err)
		}
		var timeout interface{ Timeout() bool }
		if !errors.As(err, &timeout) || !timeout.Timeout() {
			t.Fatalf("got %v, want a timeout error", err)
		}
		assertRedacted(t, err)
	})
}
