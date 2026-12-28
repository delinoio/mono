// SPDX-License-Identifier: FSL-1.1-ALv2

package ownsandclient_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/servers/sandrun-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

func gzipped(t *testing.T, s string) string {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// Only an HTTP answer with a Connect code proves that OwnSand rejected the
// key. The answers go over real HTTP through the SDK client of the factory,
// because the Connect client derives the wire flag from the response.
func TestSDKUnauthorizedAnswerNeedsConnectCode(t *testing.T) {
	t.Parallel()
	const (
		jsonType = "application/json"
		codeless = `{"message":"Unauthorized"}`
		rejected = `{"code":"unauthenticated","message":"invalid API key"}`
	)
	oversized := `{"code":"unauthenticated","message":"` + strings.Repeat("x", 64<<10) + `"}`
	for _, tc := range []struct {
		name        string
		status      int
		contentType string
		encoding    string
		body        string
		code        connect.Code
		wire        bool
	}{
		{name: "JSON without code", contentType: jsonType, body: codeless},
		{name: "JSON with charset without code", contentType: "application/json; charset=utf-8", body: codeless},
		{name: "compressed JSON without code", contentType: jsonType, encoding: "gzip", body: gzipped(t, codeless)},
		{name: "JSON with another code name", contentType: jsonType, body: `{"code":"invalid_token"}`},
		{name: "JSON with a zero code", contentType: jsonType, body: `{"code":"code_0"}`},
		{name: "JSON null", contentType: jsonType, body: `null`},
		{name: "oversized JSON", contentType: jsonType, body: oversized},
		{name: "oversized compressed JSON", contentType: jsonType, encoding: "gzip", body: gzipped(t, oversized)},
		{name: "broken compression", contentType: jsonType, encoding: "gzip", body: rejected},
		{name: "plain text", contentType: "text/plain", body: "proxy authentication required"},
		{name: "HTML", contentType: "text/html", body: "<html><body>401</body></html>"},
		{name: "problem JSON without code", contentType: "application/problem+json", body: codeless},
		{name: "OwnSand rejection", contentType: jsonType, body: rejected, wire: true},
		{name: "compressed OwnSand rejection", contentType: jsonType, encoding: "gzip", body: gzipped(t, rejected), wire: true},
		{name: "OwnSand unavailable", status: http.StatusServiceUnavailable, contentType: jsonType,
			body: `{"code":"unavailable","message":"device busy"}`, code: connect.CodeUnavailable, wire: true},
	} {
		if tc.status == 0 {
			tc.status = http.StatusUnauthorized
		}
		if tc.code == 0 {
			tc.code = connect.CodeUnauthenticated
		}
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				if tc.encoding != "" {
					w.Header().Set("Content-Encoding", tc.encoding)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			server.Config.Protocols = new(http.Protocols)
			server.Config.Protocols.SetUnencryptedHTTP2(true)
			server.Start()
			t.Cleanup(server.Close)

			m, err := metrics.New(sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewManualReader())))
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			key := "osk_" + strings.Repeat("a", 43)
			inner, err := (ownsandclient.SDKFactory{BaseURL: server.URL, Logger: logger}).New("ownsand-org", key)
			if err != nil {
				t.Fatal(err)
			}
			invalidations := 0
			c := &ownsandclient.Instrumented{
				Inner: inner, Metrics: m, Logger: slog.New(slog.DiscardHandler),
				OrganizationID: "sandrun-org", OnUnauthenticated: func() { invalidations++ },
			}
			wantInvalidations := 0
			if tc.wire && tc.code == connect.CodeUnauthenticated {
				wantInvalidations = 1
			}
			for _, call := range []struct {
				rpc string
				do  func() error
			}{
				{"ListDevices", func() error { _, err := c.ListDevices(t.Context()); return err }},
				{"ListTemplates", func() error { _, err := c.TemplateGuestOS(t.Context(), "template-1"); return err }},
			} {
				invalidations = 0
				err := call.do()
				if connect.CodeOf(err) != tc.code || connect.IsWireError(err) != tc.wire {
					t.Fatalf("%s error = %v (wire %t), want %v (wire %t)", call.rpc, err, connect.IsWireError(err), tc.code, tc.wire)
				}
				if invalidations != wantInvalidations {
					t.Fatalf("%s invalidations = %d, want %d", call.rpc, invalidations, wantInvalidations)
				}
			}
			// The transport logs the JSON answers that it does not accept.
			wantLog := !tc.wire && strings.HasPrefix(tc.contentType, jsonType)
			if got := strings.Contains(logs.String(), "ownsand_unauthorized_without_connect_code"); got != wantLog {
				t.Fatalf("logged the unaccepted answer = %t, want %t: %s", got, wantLog, logs.String())
			}
			if strings.Contains(logs.String(), key) {
				t.Fatalf("log contains the key: %s", logs.String())
			}
		})
	}
}

type rejectedExecClient struct {
	ownsandclient.Client
	err error
}

func (c rejectedExecClient) Exec(context.Context, string, ownsand.ExecParams) (*ownsand.ExecResult, error) {
	return nil, c.err
}

func (c rejectedExecClient) AttachExec(context.Context, string, string, ownsand.AttachParams) (*ownsand.ExecResult, error) {
	return nil, c.err
}

func TestInstrumentedExecStillInvalidatesRejectedKey(t *testing.T) {
	t.Parallel()
	m, err := metrics.New(sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewManualReader())))
	if err != nil {
		t.Fatal(err)
	}
	wireErr := connect.NewWireError(connect.CodeUnauthenticated, errors.New("invalid API key"))
	invalidations := 0
	c := &ownsandclient.Instrumented{
		Inner: rejectedExecClient{err: wireErr}, Metrics: m, Logger: slog.New(slog.DiscardHandler),
		OnUnauthenticated: func() { invalidations++ },
	}
	if _, err := c.Exec(t.Context(), "sandbox", ownsand.ExecParams{}); err != wireErr || invalidations != 1 {
		t.Fatalf("Exec returned %v with %d invalidations, want the wire error and one invalidation", err, invalidations)
	}
	invalidations = 0
	if _, err := c.AttachExec(t.Context(), "sandbox", "exec", ownsand.AttachParams{}); err != wireErr || invalidations != 1 {
		t.Fatalf("AttachExec returned %v with %d invalidations, want the wire error and one invalidation", err, invalidations)
	}
}
