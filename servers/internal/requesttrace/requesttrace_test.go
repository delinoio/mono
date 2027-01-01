// SPDX-License-Identifier: FSL-1.1-ALv2

package requesttrace

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
)

const (
	testTraceID  = "4bf92f3577b34da6a3ce929d0e0e4736"
	testParentID = "00f067aa0ba902b7"
	// secret stands for a credential or an identifier that a request carries.
	secret = "synthetic-sensitive-value"
)

func newRecorder(t *testing.T) (*sdktrace.TracerProvider, *tracetest.SpanRecorder) {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	return provider, spans
}

func onlySpan(t *testing.T, spans *tracetest.SpanRecorder) sdktrace.ReadOnlySpan {
	t.Helper()
	ended := spans.Ended()
	if len(ended) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(ended))
	}
	span := ended[0]
	for _, kv := range span.Attributes() {
		if strings.Contains(kv.Value.Emit(), secret) {
			t.Errorf("attribute %s holds a sensitive value", kv.Key)
		}
	}
	if strings.Contains(span.Name(), secret) || strings.Contains(span.Status().Description, secret) ||
		len(span.Events()) != 0 || strings.Contains(span.SpanContext().TraceState().String(), secret) {
		t.Errorf("span holds a sensitive value: name %q, status %q, events %v", span.Name(), span.Status().Description, span.Events())
	}
	return span
}

func attributes(span sdktrace.ReadOnlySpan) map[attribute.Key]string {
	values := map[attribute.Key]string{}
	for _, kv := range span.Attributes() {
		values[kv.Key] = kv.Value.Emit()
	}
	return values
}

type failingAccounts struct {
	accountsv1connect.UnimplementedAccountServiceHandler
	err error
}

func (f failingAccounts) GetProfile(context.Context, *connect.Request[accountsv1.GetProfileRequest]) (*connect.Response[accountsv1.GetProfileResponse], error) {
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&accountsv1.GetProfileResponse{}), nil
}

func newMux(handler failingAccounts) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("POST /items/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	mux.Handle(accountsv1connect.NewAccountServiceHandler(handler, connect.WithInterceptors(Interceptor())))
	return mux
}

func TestHandlerWithoutProviderIsNext(t *testing.T) {
	t.Parallel()
	next := http.NewServeMux()
	if got := Handler(nil, next); got != http.Handler(next) {
		t.Errorf("Handler(nil) = %T, want next", got)
	}
}

func TestServerSpan(t *testing.T) {
	t.Parallel()
	const procedure = accountsv1connect.AccountServiceGetProfileProcedure
	prefix := "/" + accountsv1connect.AccountServiceName + "/"
	for _, tc := range []struct {
		name, method, target string
		body                 string
		wantName, wantRoute  string
		wantStatus           string
		wantCode             codes.Code
	}{
		{name: "healthz", method: http.MethodGet, target: "/healthz?token=" + secret, wantName: "GET /healthz", wantRoute: "/healthz", wantStatus: "200"},
		{name: "wildcard", method: http.MethodPost, target: "/items/" + secret, wantName: "POST /items/{id}", wantRoute: "/items/{id}", wantStatus: "502", wantCode: codes.Error},
		{name: "procedure", method: http.MethodPost, target: procedure + "?token=" + secret, body: "{}", wantName: "POST " + procedure, wantRoute: procedure, wantStatus: "200"},
		{name: "unknown method of a service", method: http.MethodPost, target: prefix + secret, body: "{}", wantName: "POST " + prefix, wantRoute: prefix, wantStatus: "404"},
		{name: "below a method", method: http.MethodPost, target: procedure + "/" + secret, body: "{}", wantName: "POST " + prefix, wantRoute: prefix, wantStatus: "404"},
		{name: "no route", method: http.MethodGet, target: "/" + secret, wantName: "GET", wantStatus: "404"},
		{name: "unknown request method", method: secret, target: "/healthz", wantName: "HTTP", wantStatus: "405"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider, spans := newRecorder(t)
			srv := httptest.NewServer(Handler(provider, newMux(failingAccounts{})))
			defer srv.Close()
			req, err := http.NewRequest(tc.method, srv.URL+tc.target, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+secret)
			req.Header.Set("Traceparent", "00-"+testTraceID+"-"+testParentID+"-01")
			req.Header.Set("Tracestate", "vendor="+secret)
			// Each test server owns its transport. Closing another httptest
			// server closes idle connections on the default transport while a
			// request can be in progress.
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			srv.Close()

			span := onlySpan(t, spans)
			if span.SpanKind() != trace.SpanKindServer {
				t.Errorf("kind = %v", span.SpanKind())
			}
			if got := span.SpanContext().TraceID().String(); got != testTraceID {
				t.Errorf("trace ID = %s", got)
			}
			if got := span.Parent().SpanID().String(); got != testParentID {
				t.Errorf("parent span ID = %s", got)
			}
			if span.Name() != tc.wantName {
				t.Errorf("name = %q, want %q", span.Name(), tc.wantName)
			}
			values := attributes(span)
			if values["http.route"] != tc.wantRoute {
				t.Errorf("http.route = %q, want %q", values["http.route"], tc.wantRoute)
			}
			if values["http.response.status_code"] != tc.wantStatus {
				t.Errorf("status = %q, want %q", values["http.response.status_code"], tc.wantStatus)
			}
			if span.Status().Code != tc.wantCode {
				t.Errorf("span status = %v, want %v", span.Status().Code, tc.wantCode)
			}
		})
	}
}

func TestInvalidTraceparentStartsARootSpan(t *testing.T) {
	t.Parallel()
	provider, spans := newRecorder(t)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("Traceparent", "00-"+secret)
	Handler(provider, newMux(failingAccounts{})).ServeHTTP(httptest.NewRecorder(), req)
	if span := onlySpan(t, spans); span.Parent().IsValid() {
		t.Errorf("parent = %v, want none", span.Parent())
	}
}

// TestConnectCode checks the outcome of a failed call over gRPC-Web, whose
// HTTP status stays 200.
func TestConnectCode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		err      error
		wantCode string
		want     codes.Code
	}{
		{name: "ok"},
		{name: "request result", err: connect.NewError(connect.CodeNotFound, errors.New(secret)), wantCode: "not_found"},
		{name: "server failure", err: connect.NewError(connect.CodeInternal, errors.New(secret)), wantCode: "internal", want: codes.Error},
		{name: "bare cancellation", err: context.Canceled, wantCode: "canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider, spans := newRecorder(t)
			srv := httptest.NewServer(Handler(provider, newMux(failingAccounts{err: tc.err})))
			defer srv.Close()
			client := accountsv1connect.NewAccountServiceClient(srv.Client(), srv.URL, connect.WithGRPCWeb())
			_, err := client.GetProfile(t.Context(), connect.NewRequest(&accountsv1.GetProfileRequest{}))
			if (err != nil) != (tc.err != nil) {
				t.Fatalf("GetProfile error = %v", err)
			}
			srv.Close()

			span := onlySpan(t, spans)
			values := attributes(span)
			if values["http.response.status_code"] != "200" {
				t.Errorf("status = %q, want 200", values["http.response.status_code"])
			}
			if values["rpc.response.status_code"] != tc.wantCode {
				t.Errorf("rpc code = %q, want %q", values["rpc.response.status_code"], tc.wantCode)
			}
			if span.Status().Code != tc.want {
				t.Errorf("span status = %v, want %v", span.Status().Code, tc.want)
			}
		})
	}
}

func TestPanicEndsTheSpan(t *testing.T) {
	t.Parallel()
	provider, spans := newRecorder(t)
	handler := Handler(provider, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(secret) }))
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic did not reach the caller")
			}
		}()
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}()
	span := onlySpan(t, spans)
	values := attributes(span)
	if values["http.response.status_code"] != "500" || values["error.type"] != "panic" || span.Status().Code != codes.Error {
		t.Errorf("attributes = %v, status = %v", values, span.Status())
	}
}

// TestResponseWriterCapabilities checks that the handlers keep flushing, the
// ResponseController operations and hijacking on the wrapped writer.
func TestResponseWriterCapabilities(t *testing.T) {
	t.Parallel()
	provider, spans := newRecorder(t)
	traced := Handler(provider, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		controller := http.NewResponseController(w)
		if err := controller.EnableFullDuplex(); err != nil {
			t.Errorf("EnableFullDuplex: %v", err)
		}
		if _, ok := w.(http.Flusher); !ok {
			t.Error("the writer is not a Flusher")
		}
		conn, rw, err := controller.Hijack()
		if err != nil {
			t.Errorf("Hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: test\r\n\r\n")
		_ = rw.Flush()
	}))
	// Server.Close does not wait for a hijacked connection, so wait for the
	// end of the handler before the span is read.
	served := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(served)
		traced.ServeHTTP(w, r)
	}))
	defer srv.Close()
	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Errorf("status = %d, want 101", resp.StatusCode)
	}
	<-served
	// The status of a hijacked connection is unknown.
	if values := attributes(onlySpan(t, spans)); values["http.response.status_code"] != "" {
		t.Errorf("status = %q, want none", values["http.response.status_code"])
	}
}

func TestFlushCommitsTheStatus(t *testing.T) {
	t.Parallel()
	provider, spans := newRecorder(t)
	recorder := httptest.NewRecorder()
	Handler(provider, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush()
		w.WriteHeader(http.StatusInternalServerError)
	})).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if !recorder.Flushed {
		t.Error("the response was not flushed")
	}
	if values := attributes(onlySpan(t, spans)); values["http.response.status_code"] != "200" {
		t.Errorf("status = %q, want 200", values["http.response.status_code"])
	}
}
