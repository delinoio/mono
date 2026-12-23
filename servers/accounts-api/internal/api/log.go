// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/servers/accounts-api/internal/auth"
)

// LogInterceptor writes one `rpc` record for every RPC: the procedure, the
// Connect code, the caller's Logto `sub` and the duration. It never logs
// requests or responses, which can hold invitation tokens and email
// addresses. It must run before the authentication interceptor so that it
// also logs rejected calls.
//
// A call whose handler does not return, because it panicked, still writes its
// record while the stack unwinds, with the fixed unwoundCode. The interceptor
// never recovers the panic.
//
// connect-go serializes the response of a unary call after the interceptors
// return, so a response that cannot be serialized reaches the client as
// `internal` although the handler returned no error. When the request goes
// through WrapMount, the interceptor therefore hands the record of a call that
// returned no error to WrapMount, which writes it after the response is
// complete, with the code that the client received.
//
// connect-go runs interceptors only after it has read and decoded the request
// message, so a request that fails earlier (an undecodable body or a message
// over the read limit) never reaches the interceptor. WrapMount closes that
// gap: Mounts wraps every Connect handler with it, and it writes the record
// of a request that the interceptor did not see.
type LogInterceptor struct {
	logger *slog.Logger
}

// NewLogInterceptor returns the RPC log interceptor.
func NewLogInterceptor(logger *slog.Logger) *LogInterceptor {
	return &LogInterceptor{logger: logger}
}

// callerSlot lets the authentication interceptor, which runs inside the log
// interceptor, report the caller back to it.
type callerSlot struct{ userID string }

type callerSlotKey struct{}

// CallerObserver is a connect.Interceptor that records the authenticated
// caller for the RPC log record. Install it after the authentication
// interceptor.
type CallerObserver struct{}

func (CallerObserver) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		observeCaller(ctx)
		return next(ctx, req)
	}
}

func (CallerObserver) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (CallerObserver) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		observeCaller(ctx)
		return next(ctx, conn)
	}
}

func observeCaller(ctx context.Context) {
	slot, _ := ctx.Value(callerSlotKey{}).(*callerSlot)
	// Only a user caller has a Logto user ID. The subject of a machine-to-machine
	// token is its application ID, which the `user_id` field must not hold.
	if caller, ok := auth.CallerFrom(ctx); ok && slot != nil && caller.Kind == auth.TokenKindUser {
		slot.userID = caller.UserID()
	}
}

// unwoundCode is the code that the record of a call without a completed
// Connect response has. It is fixed, so the record holds nothing of the panic
// value.
const unwoundCode = connect.CodeInternal

func (l *LogInterceptor) log(ctx context.Context, procedure, code, userID string, start time.Time) {
	l.logger.LogAttrs(ctx, slog.LevelInfo, "rpc",
		slog.String("procedure", procedure),
		slog.String("code", code),
		slog.String("user_id", userID),
		slog.Int64("duration_ms", time.Since(start).Milliseconds()))
}

// codeString is the Connect code that the log records for err.
func codeString(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.Canceled):
		return connect.CodeCanceled.String()
	case errors.Is(err, context.DeadlineExceeded):
		return connect.CodeDeadlineExceeded.String()
	}
	return connect.CodeOf(err).String()
}

func (l *LogInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		start := time.Now()
		markIntercepted(ctx)
		slot := &callerSlot{}
		// The deferred record covers a panicking handler. It does not recover,
		// so the panic continues to net/http unchanged.
		returned := false
		defer func() {
			if !returned {
				l.log(ctx, req.Spec().Procedure, unwoundCode.String(), slot.userID, start)
			}
		}()
		resp, err := next(context.WithValue(ctx, callerSlotKey{}, slot), req)
		returned = true
		// An error is the final answer. A success is not final until connect-go
		// has serialized the response, so WrapMount writes that record.
		if err == nil && deferRecord(ctx, pendingRecord{
			procedure: req.Spec().Procedure,
			code:      codeString(err),
			userID:    slot.userID,
			start:     start,
		}) {
			return resp, err
		}
		l.log(ctx, req.Spec().Procedure, codeString(err), slot.userID, start)
		return resp, err
	}
}

func (l *LogInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (l *LogInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		start := time.Now()
		markIntercepted(ctx)
		slot := &callerSlot{}
		returned := false
		defer func() {
			if !returned {
				l.log(ctx, conn.Spec().Procedure, unwoundCode.String(), slot.userID, start)
			}
		}()
		err := next(context.WithValue(ctx, callerSlotKey{}, slot), conn)
		returned = true
		l.log(ctx, conn.Spec().Procedure, codeString(err), slot.userID, start)
		return err
	}
}

// requestState is the per-request state that WrapMount shares with the
// interceptor methods through the request context.
type requestState struct {
	// intercepted is set when the request reached the interceptor, which then
	// writes the `rpc` record itself.
	intercepted atomic.Bool
	// deferred is set when the unary interceptor handed its record to WrapMount.
	deferred atomic.Bool

	mu      sync.Mutex
	pending *pendingRecord
}

// pendingRecord is the `rpc` record of a unary call that returned no error. The
// interceptor holds it back until WrapMount knows the response that the client
// got.
type pendingRecord struct {
	procedure string
	code      string
	userID    string
	start     time.Time
}

type requestStateKey struct{}

// deferRecord hands the record to WrapMount and reports whether it did. It
// reports false when the request did not pass WrapMount, so the interceptor
// writes the record itself.
func deferRecord(ctx context.Context, rec pendingRecord) bool {
	st, ok := ctx.Value(requestStateKey{}).(*requestState)
	if !ok {
		return false
	}
	st.mu.Lock()
	st.pending = &rec
	st.mu.Unlock()
	st.deferred.Store(true)
	return true
}

// takePending returns the record that the interceptor handed over, if any, and
// clears it so that it is written once.
func (s *requestState) takePending() *pendingRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.pending
	s.pending = nil
	return rec
}

// markIntercepted tells WrapMount that the interceptor logs this request.
func markIntercepted(ctx context.Context) {
	if st, ok := ctx.Value(requestStateKey{}).(*requestState); ok {
		st.intercepted.Store(true)
	}
}

// maxCapturedErrorBytes bounds how much of an early-failure response body
// WrapMount keeps to read the error code from. A Connect error body is a
// small JSON object whose message is a short fixed text.
const maxCapturedErrorBytes = 4 << 10

// WrapMount wraps a Connect handler so that a request which fails inside
// connect-go before the interceptors run still writes one `rpc` record. The
// record has the procedure, the Connect code read from the error response,
// an empty `user_id` (no caller was authenticated) and the duration. A
// request that reaches the interceptor is logged there and never here, so no
// request is logged twice. WrapMount never reads the request body, and it
// keeps only the error code of the response, never its message. A request that
// unwinds through WrapMount before it reaches the interceptor writes the record
// with unwoundCode, without recovering the panic.
//
// A unary call whose handler returned no error is logged here too, after
// connect-go wrote the response, because the serialization of the response can
// still fail. The record keeps the procedure, the caller and the start time of
// the interceptor, and its code is `ok` unless the response is an error.
func (l *LogInterceptor) WrapMount(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		st := &requestState{}
		rw := &statusRecorder{ResponseWriter: w, state: st}
		returned := false
		defer func() {
			if returned {
				return
			}
			// A panic while connect-go serializes or writes the response, after the
			// interceptor returned, still writes the one record of the call.
			if rec := st.takePending(); rec != nil {
				l.log(r.Context(), rec.procedure, unwoundCode.String(), rec.userID, rec.start)
			} else if !st.intercepted.Load() {
				l.log(r.Context(), r.URL.Path, unwoundCode.String(), "", start)
			}
		}()
		next.ServeHTTP(rw, r.WithContext(context.WithValue(r.Context(), requestStateKey{}, st)))
		returned = true
		if rec := st.takePending(); rec != nil {
			l.log(r.Context(), rec.procedure, rw.finalCode(rec.code), rec.userID, rec.start)
			return
		}
		if st.intercepted.Load() {
			return
		}
		code, ok := rw.errorCode()
		if !ok {
			return
		}
		l.log(r.Context(), r.URL.Path, code, "", start)
	})
}

// statusRecorder records the status and the first bytes of the body of a
// response that the interceptor did not see. It reads the code headers when
// the handler returns, because connect-go answers a gRPC error without an
// explicit WriteHeader call. connect-go stores the status of a native gRPC
// response under the http.TrailerPrefix key of the header map, which net/http
// sends as a trailer, so errorCode reads that key as well as the plain one.
type statusRecorder struct {
	http.ResponseWriter
	state  *requestState
	status int
	body   []byte
}

func (r *statusRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.WriteHeader(http.StatusOK)
	}
	// The interceptor runs before the response is written, so a handler that
	// reached it is already marked. Its body is captured only when the
	// interceptor handed its record to WrapMount, which reads the code of a
	// response that failed to serialize.
	if (!r.state.intercepted.Load() || r.state.deferred.Load()) && len(r.body) < maxCapturedErrorBytes {
		room := maxCapturedErrorBytes - len(r.body)
		r.body = append(r.body, p[:min(len(p), room)]...)
	}
	return r.ResponseWriter.Write(p)
}

// Flush keeps streaming responses working through the wrapper.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

var grpcWebStatus = regexp.MustCompile(`(?i)grpc-status:\s*(\d+)`)

// errorCode returns the Connect code of the response and whether the request
// is an RPC at all. A 404 without a Connect error is an unknown path under
// the service prefix, which is not a procedure and gets no `rpc` record.
func (r *statusRecorder) errorCode() (string, bool) {
	status := r.status
	if status == 0 {
		status = http.StatusOK
	}
	if code, ok := parseCode(r.Header().Get("Grpc-Status")); ok {
		return code, true
	}
	if code, ok := parseCode(r.trailerGRPCStatus()); ok {
		return code, true
	}
	contentType := strings.ToLower(r.Header().Get("Content-Type"))
	switch {
	case strings.HasPrefix(contentType, "application/json"):
		if code := jsonErrorCode(r.body); isConnectCode(code) {
			return code, true
		}
	case strings.HasPrefix(contentType, "application/grpc-web"):
		// A grpc-web error is a trailers frame in the body.
		if m := grpcWebStatus.FindSubmatch(r.body); m != nil {
			if code, ok := parseCode(string(m[1])); ok {
				return code, true
			}
		}
	}
	if status == http.StatusNotFound {
		return "", false
	}
	return httpStatusCode(status).String(), true
}

// finalCode returns the code of a unary call that returned no error, as the
// client received it: success is the fallback, and an error that connect-go
// wrote while it serialized the response replaces it. It reads only error
// signals. A Connect success body is never parsed, because a message can hold a
// field named `code`.
func (r *statusRecorder) finalCode(fallback string) string {
	if code, ok := parseCode(r.Header().Get("Grpc-Status")); ok {
		return code
	}
	if code, ok := parseCode(r.trailerGRPCStatus()); ok {
		return code
	}
	if r.status >= http.StatusMultipleChoices {
		// A Connect unary error has a non-2xx HTTP status.
		if code, ok := r.errorCode(); ok {
			return code
		}
		return fallback
	}
	// A gRPC-Web response is 200 for an error too. Its body starts with the
	// trailers frame (flag bit 0x80) only when no message frame was written,
	// which is the case of an error. A message frame is never searched, because
	// message bytes can contain text that looks like a status.
	if strings.HasPrefix(strings.ToLower(r.Header().Get("Content-Type")), "application/grpc-web") &&
		len(r.body) > 0 && r.body[0]&0x80 != 0 {
		if m := grpcWebStatus.FindSubmatch(r.body); m != nil {
			if code, ok := parseCode(string(m[1])); ok {
				return code
			}
		}
	}
	return fallback
}

// jsonErrorCode returns the top-level string "code" member of a captured JSON
// error body. The capture is bounded, so the body can end inside a later
// member such as a long message. The walk returns the code as soon as its
// value is complete and ignores everything after it. It returns an empty
// string when the code is missing, is not a string, or is itself truncated.
func jsonErrorCode(body []byte) string {
	dec := json.NewDecoder(bytes.NewReader(body))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return ""
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return ""
		}
		key, ok := keyTok.(string)
		if !ok {
			return ""
		}
		if key == "code" {
			var code string
			if err := dec.Decode(&code); err != nil {
				return ""
			}
			return code
		}
		var skipped json.RawMessage
		if err := dec.Decode(&skipped); err != nil {
			return ""
		}
	}
	return ""
}

// trailerGRPCStatus returns the native gRPC status that the handler stored
// in the trailer representation of the header map. Header().Get cannot find
// it, because it canonicalizes the key and the key holds a colon, so the
// lookup compares the keys of the map without regard to case.
func (r *statusRecorder) trailerGRPCStatus() string {
	const key = http.TrailerPrefix + "Grpc-Status"
	for k, v := range r.Header() {
		if len(v) > 0 && strings.EqualFold(k, key) {
			return v[0]
		}
	}
	return ""
}

func parseCode(s string) (string, bool) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 32)
	if err != nil {
		return "", false
	}
	code := connect.Code(n)
	if code == 0 {
		return "ok", true
	}
	if !isConnectCode(code.String()) {
		return "", false
	}
	return code.String(), true
}

func isConnectCode(s string) bool {
	var c connect.Code
	return c.UnmarshalText([]byte(s)) == nil && c != 0
}

// httpStatusCode maps the status of a response that has no Connect error
// body, such as a 405 or 415 that connect-go answers itself, to the code that
// the Connect protocol assigns to that status.
func httpStatusCode(status int) connect.Code {
	switch status {
	case http.StatusBadRequest:
		return connect.CodeInternal
	case http.StatusUnauthorized:
		return connect.CodeUnauthenticated
	case http.StatusForbidden:
		return connect.CodePermissionDenied
	case http.StatusNotFound:
		return connect.CodeUnimplemented
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return connect.CodeUnavailable
	}
	return connect.CodeUnknown
}
