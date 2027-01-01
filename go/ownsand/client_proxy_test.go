// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func setTestProxy(t *testing.T, selector func(*http.Request) (*url.URL, error)) {
	t.Helper()
	previous := proxyFromEnvironment
	proxyFromEnvironment = selector
	t.Cleanup(func() { proxyFromEnvironment = previous })
}

func newProxyTestClient(t *testing.T, opts Options) *Client {
	t.Helper()
	opts.LookupEnv = envOf(nil)
	if opts.APIKey == "" {
		opts.APIKey = testAPIKey
	}
	c, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.httpClient.CloseIdleConnections)
	return c
}

func TestDefaultClientRejectsCleartextProxy(t *testing.T) { //nolint:paralleltest // Replaces proxyFromEnvironment.
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			var connections atomic.Int64
			proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadGateway)
			}))
			proxy.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				if state == http.StateNew {
					connections.Add(1)
				}
			}
			if scheme == "http" {
				proxy.Start()
			} else {
				proxy.StartTLS()
			}
			t.Cleanup(proxy.Close)
			proxyURL := &url.URL{Scheme: scheme, Host: proxy.Listener.Addr().String(), User: url.UserPassword("proxy-user", "proxy-password")}
			setTestProxy(t, func(*http.Request) (*url.URL, error) { return proxyURL, nil })
			const origin = "http://ownsand.invalid:18300"
			c := newProxyTestClient(t, Options{BaseURL: origin})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			_, err := c.Organizations().List(ctx, nil)
			if connect.CodeOf(err) != connect.CodeFailedPrecondition {
				t.Errorf("List error = %v, want failed_precondition", err)
			}
			if err != nil {
				for _, want := range []string{"h2c", "https://", "NO_PROXY", "Options.HTTPClient"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("proxy error lacks %q", want)
					}
				}
				for _, secret := range []string{"ownsand.invalid", proxyURL.Host, "proxy-user", "proxy-password", testAPIKey} {
					if strings.Contains(err.Error(), secret) {
						t.Error("proxy error includes connection or credential information")
					}
				}
			}
			if got := connections.Load(); got != 0 {
				t.Errorf("connections to proxy = %d, want 0", got)
			}
		})
	}
}

func TestDataPathStopsOnCleartextProxy(t *testing.T) { //nolint:paralleltest // Replaces proxyFromEnvironment.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the data path reached the proxy")
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(proxy.Close)
	proxyURL := &url.URL{Scheme: "http", Host: proxy.Listener.Addr().String()}
	for _, operation := range []struct {
		name string
		run  func(context.Context, *Sandbox) error
	}{
		{"exec", func(ctx context.Context, s *Sandbox) error {
			_, err := s.Exec(ctx, ExecParams{Command: []string{"true"}})
			return err
		}},
		{"read", func(ctx context.Context, s *Sandbox) error {
			_, err := s.ReadFile(ctx, "/file", io.Discard)
			return err
		}},
		{"write", func(ctx context.Context, s *Sandbox) error {
			return s.WriteFileBytes(ctx, "/file", []byte("file contents"), WriteOptions{})
		}},
	} {
		t.Run(operation.name, func(t *testing.T) {
			for _, target := range []string{"api-auto", "api-relay", "separate-relay"} {
				t.Run(target, func(t *testing.T) {
					cp := newFakeCP(t)
					const blockedHost = "blocked.ownsand.invalid:18300"
					const blockedOrigin = "http://" + blockedHost
					opts := Options{BaseURL: blockedOrigin, Transport: TransportRelay, OrganizationID: cp.orgID}
					wantCalls := int64(1)
					switch target {
					case "api-auto":
						opts.Transport = TransportAuto
						// Redacting a token that matches part of the message must
						// preserve the terminal error for automatic routing.
						opts.APIKey = "NO_PROXY"
					case "separate-relay":
						opts.BaseURL, wantCalls = cp.srv.URL, 2
						cp.authScript = func(int, *ownsandv1.AuthorizeRelayRequest) authAction {
							return authAction{relayOrigin: blockedOrigin}
						}
					}
					var calls atomic.Int64
					setTestProxy(t, func(req *http.Request) (*url.URL, error) {
						calls.Add(1)
						if req.URL.Host == blockedHost {
							return proxyURL, nil
						}
						return nil, nil
					})
					c := newProxyTestClient(t, opts)
					s := cp.handle(t, c)
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					defer cancel()

					err := operation.run(ctx, s)
					if connect.CodeOf(err) != connect.CodeFailedPrecondition || ctx.Err() != nil {
						t.Errorf("operation error = %v (context %v), want a prompt failed_precondition", err, ctx.Err())
					}
					if opts.APIKey != "" && err != nil && strings.Contains(err.Error(), opts.APIKey) {
						t.Error("operation error includes the credential")
					}
					if got := calls.Load(); got != wantCalls {
						t.Errorf("proxy selections = %d, want %d", got, wantCalls)
					}
				})
			}
		})
	}
}

func TestDefaultClientUsesH2CWithoutProxy(t *testing.T) { //nolint:paralleltest // Replaces proxyFromEnvironment.
	setTestProxy(t, func(*http.Request) (*url.URL, error) { return nil, nil })
	srv := newFakeServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Errorf("protocol = %s, want HTTP/2", r.Proto)
		}
		w.Header().Set("Content-Type", "application/proto")
	}))
	t.Cleanup(srv.Close)
	c := newProxyTestClient(t, Options{BaseURL: srv.URL})
	if _, err := c.Organizations().List(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultClientUsesProxyForHTTPS(t *testing.T) { //nolint:paralleltest // Replaces proxyFromEnvironment.
	const host = "ownsand.invalid:443"
	var tunnels atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != host {
			t.Errorf("proxy received %s %s, want CONNECT %s", r.Method, r.Host, host)
		}
		tunnels.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(srv.Close)
	proxy := &url.URL{Scheme: "http", Host: srv.Listener.Addr().String()}
	setTestProxy(t, func(*http.Request) (*url.URL, error) { return proxy, nil })
	c := newProxyTestClient(t, Options{BaseURL: "https://" + host})
	_, err := c.Organizations().List(t.Context(), nil)
	if err == nil || tunnels.Load() != 1 {
		t.Fatalf("List error = %v, proxy requests = %d, want one rejected CONNECT", err, tunnels.Load())
	}
}

func TestExplicitHTTPClientKeepsItsTransport(t *testing.T) { //nolint:paralleltest // Replaces proxyFromEnvironment.
	proxy := &url.URL{Scheme: "http", Host: "proxy.invalid:3128"}
	setTestProxy(t, func(*http.Request) (*url.URL, error) {
		t.Error("the SDK selected a proxy for a custom transport")
		return proxy, nil
	})
	var calls atomic.Int64
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/proto"}},
			Body:       http.NoBody,
		}, nil
	})
	c := newProxyTestClient(t, Options{BaseURL: "http://ownsand.invalid:18300", HTTPClient: &http.Client{Transport: transport}})
	if _, err := c.Organizations().List(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("custom transport calls = %d, want 1", got)
	}
}
