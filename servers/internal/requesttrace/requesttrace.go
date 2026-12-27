// SPDX-License-Identifier: FSL-1.1-ALv2

// Package requesttrace creates one OpenTelemetry server span for each inbound
// HTTP request of a server. Handler wraps the public handler, and Interceptor
// adds the result of a Connect call to the span.
//
// A span carries only values from fixed sets: the request method, the route or
// Connect procedure that the server registered, the response status and the
// Connect code. It never carries a URL path or query, a header, an address, an
// identifier, a payload or an error message.
package requesttrace

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/delinoio/mono/servers/internal/connectcode"
)

const tracerName = "github.com/delinoio/mono/servers/internal/requesttrace"

// traceparentHeader is the only W3C Trace Context header that sets the parent.
// tracestate is free text of the caller, so it is not copied into the span.
const traceparentHeader = "traceparent"

const errorTypePanic = "panic"

// Handler returns next with one server span for each request. The parent of
// the span is the context of a valid traceparent header. A nil provider, which
// means that trace export is off, returns next unchanged.
//
// The span name is the method and the route: the pattern that the
// http.ServeMux inside next matched, or the Connect procedure when the request
// names a method of a registered service. A request that matches no route has
// only the method as its name.
func Handler(provider trace.TracerProvider, next http.Handler) http.Handler {
	if provider == nil {
		return next
	}
	tracer := provider.Tracer(tracerName)
	propagator := propagation.TraceContext{}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, name := methodName(r.Method)
		ctx := propagator.Extract(r.Context(), propagation.MapCarrier{traceparentHeader: r.Header.Get(traceparentHeader)})
		ctx, span := tracer.Start(ctx, name,
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(semconv.HTTPRequestMethodKey.String(method)))
		// http.ServeMux writes the matched pattern to the request that it
		// receives, so keep the pointer that next gets.
		r = r.WithContext(ctx)
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		returned := false
		// The span ends in a defer so that a panicking handler has one too.
		// The panic is not recovered: net/http keeps its own recovery.
		defer func() {
			if route := routeOf(r); route != "" {
				span.SetName(name + " " + route)
				span.SetAttributes(semconv.HTTPRoute(route))
			}
			finish(span, recorder, returned)
			span.End()
		}()
		next.ServeHTTP(recorder, r)
		returned = true
	})
}

// finish records the outcome of the request on span.
func finish(span trace.Span, recorder *statusRecorder, returned bool) {
	status := recorder.status
	if !returned && !recorder.wroteHeader {
		status = http.StatusInternalServerError
	}
	// The status of a hijacked connection is not observable.
	if !recorder.hijacked {
		span.SetAttributes(semconv.HTTPResponseStatusCode(status))
	}
	switch {
	case !returned:
		span.SetAttributes(semconv.ErrorTypeKey.String(errorTypePanic))
	case !recorder.hijacked && status >= http.StatusInternalServerError:
		span.SetAttributes(semconv.ErrorTypeKey.String(strconv.Itoa(status)))
	default:
		return
	}
	span.SetStatus(codes.Error, "")
}

// methodName returns the http.request.method value and the method part of the
// span name. A client chooses the method freely, so only known ones are kept.
func methodName(method string) (string, string) {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace:
		return method, method
	}
	return "_OTHER", "HTTP"
}

// routeOf returns the stable route of a served request: the path of the
// matched ServeMux pattern, or the path of a registered Connect procedure. It
// returns "" when the request matched no pattern.
func routeOf(r *http.Request) string {
	// A pattern is "[METHOD ][HOST]/[PATH]".
	start := strings.IndexByte(r.Pattern, '/')
	if start < 0 {
		return ""
	}
	route := r.Pattern[start:]
	// The pattern of a Connect service ends with "/" and matches any path
	// below it, so only a method that the service declares names the call.
	if strings.HasSuffix(route, "/") && strings.HasPrefix(r.URL.Path, route) && isProcedure(r.URL.Path) {
		return r.URL.Path
	}
	return route
}

// isProcedure reports whether path is "/package.Service/Method" of a method
// that a generated package registered.
func isProcedure(path string) bool {
	service, method, ok := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if !ok || !protoreflect.FullName(service).IsValid() || !protoreflect.Name(method).IsValid() {
		return false
	}
	descriptor, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service))
	if err != nil {
		return false
	}
	declared, ok := descriptor.(protoreflect.ServiceDescriptor)
	return ok && declared.Methods().ByName(protoreflect.Name(method)) != nil
}

// Interceptor returns the server interceptor that records the Connect code of
// a failed call on the span of the request. The HTTP status does not show the
// result of a streaming, gRPC or gRPC-Web call, which is 200 when the call
// fails. Add it first, so that it sees the result of the other interceptors.
// It does nothing without a span.
func Interceptor() connect.Interceptor { return outcomeInterceptor{} }

type outcomeInterceptor struct{}

func (outcomeInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		resp, err := next(ctx, req)
		if !req.Spec().IsClient {
			recordCode(ctx, err)
		}
		return resp, err
	}
}

func (outcomeInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (outcomeInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		err := next(ctx, conn)
		recordCode(ctx, err)
		return err
	}
}

func recordCode(ctx context.Context, err error) {
	if err == nil {
		return
	}
	span := trace.SpanFromContext(ctx)
	if !span.IsRecording() {
		return
	}
	code := connectcode.Of(err)
	span.SetAttributes(semconv.RPCResponseStatusCode(code.String()))
	// The codes that report a failure of the server, as in the OpenTelemetry
	// rules for server spans. The others are results of the request.
	switch code {
	case connect.CodeUnknown, connect.CodeDeadlineExceeded, connect.CodeUnimplemented,
		connect.CodeInternal, connect.CodeUnavailable, connect.CodeDataLoss:
		span.SetAttributes(semconv.ErrorTypeKey.String(code.String()))
		span.SetStatus(codes.Error, "")
	}
}

// statusRecorder records the response status. It keeps the flush and hijack
// methods of the writer, and Unwrap gives http.ResponseController the rest.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	hijacked    bool
}

// maxCommitStatus is the highest status code that net/http accepts.
const maxCommitStatus = 999

func (r *statusRecorder) WriteHeader(status int) {
	// net/http sends informational headers, except 101, without committing the
	// final status, and it panics on a code outside 100 to 999.
	if status >= http.StatusContinue && status <= maxCommitStatus &&
		(status >= http.StatusOK || status == http.StatusSwitchingProtocols) {
		r.commitStatus(status)
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(body []byte) (int, error) {
	r.commitStatus(http.StatusOK)
	return r.ResponseWriter.Write(body)
}

func (r *statusRecorder) commitStatus(status int) {
	if !r.hijacked && !r.wroteHeader {
		r.status = status
		r.wroteHeader = true
	}
}

func (r *statusRecorder) FlushError() error {
	err := http.NewResponseController(r.ResponseWriter).Flush()
	if !errors.Is(err, http.ErrNotSupported) {
		r.commitStatus(http.StatusOK)
	}
	return err
}

func (r *statusRecorder) Flush() { _ = r.FlushError() }

func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(r.ResponseWriter).Hijack()
	if err == nil {
		r.hijacked = true
	}
	return conn, rw, err
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
