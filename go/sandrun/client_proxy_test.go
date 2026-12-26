// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

const (
	listOrganizationsPath = "/delino.sandrun.v1.OrganizationService/ListOrganizations"
	// proxyPlaceholderSecret is a synthetic proxy password. No test sends it
	// to a real proxy.
	proxyPlaceholderSecret = "placeholder-proxy-secret"
)

// setProxyFromEnvironment replaces the proxy selection of the default client
// for one test.
func setProxyFromEnvironment(t *testing.T, fn func(*http.Request) (*url.URL, error)) {
	t.Helper()
	previous := proxyFromEnvironment
	proxyFromEnvironment = fn
	t.Cleanup(func() { proxyFromEnvironment = previous })
}

// countingListener returns the address of a loopback listener that counts
// accepted connections and closes them at once. A count above zero means the
// client dialed the proxy.
func countingListener(t *testing.T) (addr string, accepted *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	accepted = new(atomic.Int64)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			_ = conn.Close()
		}
	}()
	return ln.Addr().String(), accepted
}

func newProxyTestClient(t *testing.T, opts Options) (*Client, *sandruntest.Server) {
	t.Helper()
	srv := sandruntest.New()
	t.Cleanup(srv.Close)
	opts.BaseURL = srv.URL
	opts.APIKey = srv.AccessToken
	c, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return c, srv
}

func TestDefaultClientRejectsProxyForCleartextOrigin(t *testing.T) { //nolint:paralleltest // Not parallel: replaces proxyFromEnvironment.
	for _, scheme := range []string{"https", "http"} {
		t.Run(scheme+" proxy", func(t *testing.T) {
			addr, accepted := countingListener(t)
			proxy := &url.URL{Scheme: scheme, User: url.UserPassword("proxy-user", proxyPlaceholderSecret), Host: addr}
			setProxyFromEnvironment(t, func(*http.Request) (*url.URL, error) { return proxy, nil })
			c, srv := newProxyTestClient(t, Options{})

			_, err := c.Organizations().ListOrganizations(context.Background(), connect.NewRequest(&sandrunv1.ListOrganizationsRequest{}))
			if err == nil {
				t.Fatal("the default client sent a cleartext request through a proxy")
			}
			if code := connect.CodeOf(err); code != connect.CodeFailedPrecondition {
				t.Errorf("code = %v, want %v", code, connect.CodeFailedPrecondition)
			}
			if !strings.Contains(err.Error(), errCleartextProxy.Message()) {
				t.Errorf("error = %v, want it to name the proxy incompatibility", err)
			}
			for _, secret := range []string{proxyPlaceholderSecret, "proxy-user", addr, srv.AccessToken} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error discloses %q: %v", secret, err)
				}
			}
			if n := accepted.Load(); n != 0 {
				t.Errorf("the client dialed the proxy %d times, want 0", n)
			}
			if n := srv.Calls(listOrganizationsPath); n != 0 {
				t.Errorf("the origin received %d requests, want 0", n)
			}
		})
	}
}

// A selected proxy is a permanent setting, so Exec must stop at once and not
// retry for its recovery window.
func TestExecStopsAtOnceOnCleartextProxy(t *testing.T) { //nolint:paralleltest // Not parallel: replaces proxyFromEnvironment.
	setProxyFromEnvironment(t, func(*http.Request) (*url.URL, error) {
		return &url.URL{Scheme: "http", Host: "proxy.invalid:3128"}, nil
	})
	c, _ := newProxyTestClient(t, Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := c.Exec(ctx, ExecParams{OrganizationID: "org", DevSessionID: "session", Command: []string{"true"}})
	if err == nil || ctx.Err() != nil {
		t.Fatalf("Exec = %v (context error %v), want a prompt proxy error", err, ctx.Err())
	}
	if !strings.Contains(err.Error(), errCleartextProxy.Message()) {
		t.Errorf("error = %v, want it to name the proxy incompatibility", err)
	}
}

func TestDefaultClientKeepsProxySelectionError(t *testing.T) { //nolint:paralleltest // Not parallel: replaces proxyFromEnvironment.
	want := errors.New("synthetic proxy selection failure")
	setProxyFromEnvironment(t, func(*http.Request) (*url.URL, error) { return nil, want })
	c, _ := newProxyTestClient(t, Options{})

	_, err := c.Organizations().ListOrganizations(context.Background(), connect.NewRequest(&sandrunv1.ListOrganizationsRequest{}))
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want it to wrap the proxy selection failure", err)
	}
}

func TestDefaultClientUsesH2CWhenNoProxyApplies(t *testing.T) { //nolint:paralleltest // Not parallel: replaces proxyFromEnvironment.
	var selected atomic.Int64
	setProxyFromEnvironment(t, func(*http.Request) (*url.URL, error) {
		selected.Add(1)
		return nil, nil
	})
	c, srv := newProxyTestClient(t, Options{})
	srv.AddOrganization("proxy-test")

	resp, err := c.Organizations().ListOrganizations(context.Background(), connect.NewRequest(&sandrunv1.ListOrganizationsRequest{}))
	if err != nil {
		t.Fatalf("ListOrganizations: %v", err)
	}
	if len(resp.Msg.GetOrganizations()) != 1 {
		t.Errorf("got %d organizations, want 1", len(resp.Msg.GetOrganizations()))
	}
	if selected.Load() == 0 {
		t.Error("the default client skipped proxy selection")
	}
	if n := srv.Calls(listOrganizationsPath); n != 1 {
		t.Errorf("the origin received %d requests, want 1", n)
	}
}

func TestExplicitHTTPClientKeepsItsOwnProxy(t *testing.T) { //nolint:paralleltest // Not parallel: replaces proxyFromEnvironment.
	setProxyFromEnvironment(t, func(*http.Request) (*url.URL, error) {
		t.Error("the SDK selected a proxy for a custom transport")
		return nil, nil
	})
	var proxied atomic.Int64
	custom := &http.Transport{
		Proxy: func(*http.Request) (*url.URL, error) {
			proxied.Add(1)
			return nil, nil
		},
	}
	t.Cleanup(custom.CloseIdleConnections)
	c, srv := newProxyTestClient(t, Options{HTTPClient: &http.Client{Transport: custom}})
	srv.AddOrganization("proxy-test")

	// The custom transport speaks HTTP/1.1 and keeps its own proxy policy.
	if _, err := c.Organizations().ListOrganizations(context.Background(), connect.NewRequest(&sandrunv1.ListOrganizationsRequest{})); err != nil {
		t.Fatalf("ListOrganizations: %v", err)
	}
	if proxied.Load() == 0 {
		t.Error("the custom transport did not select its own proxy")
	}
}

func TestDefaultClientKeepsProxyForHTTPSOrigin(t *testing.T) { //nolint:paralleltest // Not parallel: replaces proxyFromEnvironment.
	proxy := &url.URL{Scheme: "http", Host: "proxy.invalid:3128"}
	setProxyFromEnvironment(t, func(*http.Request) (*url.URL, error) { return proxy, nil })
	origin, err := url.Parse("https://api.example.test")
	if err != nil {
		t.Fatal(err)
	}
	hc := newHTTPClient(nil, origin)
	rt, ok := hc.Transport.(roundUpTimeoutTransport)
	if !ok {
		t.Fatalf("transport = %T, want roundUpTimeoutTransport", hc.Transport)
	}
	tr, ok := rt.next.(*http.Transport)
	if !ok {
		t.Fatalf("inner transport = %T, want *http.Transport", rt.next)
	}
	req, err := http.NewRequest(http.MethodPost, origin.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := tr.Proxy(req)
	if err != nil || got != proxy {
		t.Fatalf("proxy for an https origin = %v, %v; want the selected proxy", got, err)
	}
}
