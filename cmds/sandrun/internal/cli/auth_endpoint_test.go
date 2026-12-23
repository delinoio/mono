// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type loginEndpointTransport struct {
	requests []string
	port     string
}

func (tr *loginEndpointTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Record the request shape first so a mismatch is reported by the test
	// assertions, and close the body only when the request has one.
	tr.port = req.URL.Port()
	tr.requests = append(tr.requests, req.Method+" "+req.URL.EscapedPath())
	if req.Body != nil {
		req.Body.Close()
	}
	return &http.Response{
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(strings.NewReader(`{"error":"stop_after_device_request","error_description":"synthetic-description-marker"}`)),
	}, nil
}

func TestLoginEndpointTransportHandlesBodylessRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		body   io.Reader
		want   string
	}{
		{name: "bodyless GET", method: http.MethodGet, want: "GET /oidc/device/auth"},
		{name: "form POST", method: http.MethodPost, body: strings.NewReader("client_id=app"), want: "POST /oidc/device/auth"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, "https://auth.example:8443/oidc/device/auth", tc.body)
			if err != nil {
				t.Fatal(err)
			}
			tr := &loginEndpointTransport{}
			resp, err := tr.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if !slices.Equal(tr.requests, []string{tc.want}) || tr.port != "8443" {
				t.Errorf("requests = %v, port = %q, want [%s] and 8443", tr.requests, tr.port, tc.want)
			}
		})
	}
}

func TestLoginValidatesLogtoEndpoint(t *testing.T) {
	const tenantEndpoint = "http://auth.example:8080/tenant"
	const queryOrFragmentError = "logto: the tenant endpoint must not contain a query or fragment"
	for _, tc := range []struct {
		name         string
		endpoint     string
		wantRequests []string
		wantPort     string
		wantError    string
	}{
		{name: "query", endpoint: tenantEndpoint + "?mode=test", wantError: queryOrFragmentError},
		{name: "fragment", endpoint: tenantEndpoint + "#login", wantError: queryOrFragmentError},
		{name: "empty query", endpoint: tenantEndpoint + "?", wantError: queryOrFragmentError},
		{name: "empty fragment", endpoint: tenantEndpoint + "#", wantError: queryOrFragmentError},
		{
			name:      "port without hostname",
			endpoint:  "https://:443",
			wantError: "logto: the tenant endpoint must be an http or https URL",
		},
		{
			name:      "port out of range",
			endpoint:  "https://auth.example:65536/tenant",
			wantError: "logto: the tenant endpoint port must be at most 65535",
		},
		{
			name:         "maximum port with path prefix and trailing slash",
			endpoint:     "https://auth.example:65535/tenant/",
			wantRequests: []string{"POST /tenant/oidc/device/auth"},
			wantPort:     "65535",
			wantError:    "logto: http_400",
		},
		{
			name:         "HTTPS without explicit port",
			endpoint:     "https://auth.example",
			wantRequests: []string{"POST /oidc/device/auth"},
			wantError:    "logto: http_400",
		},
		{
			name:         "HTTPS with explicit port",
			endpoint:     "https://auth.example:8443",
			wantPort:     "8443",
			wantRequests: []string{"POST /oidc/device/auth"},
			wantError:    "logto: http_400",
		},
		{
			name:         "path prefix with trailing slash",
			endpoint:     tenantEndpoint + "/",
			wantPort:     "8080",
			wantRequests: []string{"POST /tenant/oidc/device/auth"},
			wantError:    "logto: http_400",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]string{EnvLogtoEndpoint: tc.endpoint, EnvLogtoAppID: "app", EnvNoColor: "1"}
			tr := &loginEndpointTransport{}
			var stderr bytes.Buffer
			code := Run(context.Background(), Env{
				Args:       []string{"login"},
				Stdout:     io.Discard,
				Stderr:     &stderr,
				LookupEnv:  func(key string) (string, bool) { value, ok := values[key]; return value, ok },
				HTTPClient: &http.Client{Transport: tr},
			})
			if got := stderr.String(); code != ExitError || got != "error: "+tc.wantError+"\n" {
				t.Errorf("login exit = %d, stderr = %q, want exit %d with %q", code, got, ExitError, tc.wantError)
			}
			if !slices.Equal(tr.requests, tc.wantRequests) {
				t.Errorf("requests = %v, want %v", tr.requests, tc.wantRequests)
			}
			if tr.port != tc.wantPort {
				t.Errorf("request port = %q, want %q", tr.port, tc.wantPort)
			}
		})
	}
}
