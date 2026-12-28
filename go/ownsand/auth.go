// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/net/http/httpguts"
)

// credential produces the bearer value of a request.
type credential interface {
	bearer(ctx context.Context) (string, error)
}

type staticCredential string

func (s staticCredential) bearer(context.Context) (string, error) {
	if err := checkBearer(string(s)); err != nil {
		return "", &errLocalCredential{cause: err}
	}
	return string(s), nil
}

// errInvalidCredential reports a credential that is not a valid HTTP header
// field value, for example one that contains a newline or another control
// character. Go's HTTP transport rejects such a header before it sends the
// request, and the Connect client reports that rejection as an unavailable
// status, which the SDK would take for a transport interruption: it would
// retry, start recovery or move the handle to the relay although every
// attempt fails the same way. The SDK therefore checks the value first and
// ends the operation with this error. The message never contains the
// credential.
var errInvalidCredential = errors.New("ownsand: the credential is not a valid HTTP Authorization header value: remove control characters such as newlines from the API key or the token")

// checkBearer returns errInvalidCredential when "Bearer "+tok cannot be sent
// as an Authorization header value. An empty token is the concern of the
// callers.
func checkBearer(tok string) error {
	if !httpguts.ValidHeaderFieldValue("Bearer " + tok) {
		return errInvalidCredential
	}
	return nil
}

type tokenCredential TokenSource

// errLocalCredential marks a failure to produce the bearer value on this
// machine: the token source returned an error, an empty token or a value that
// is not a valid Authorization header value (errInvalidCredential), or the
// fixed API key is not a valid header value. No request
// left the process, so the failure says nothing about the control plane or
// the data path. The data path router therefore ends the operation with it
// and neither falls back to the relay nor moves the handle off peer-to-peer;
// a later operation asks the token source again.
//
// secret is a credential that the failing token source returned together with
// its error. Error removes it from the message, so a diagnostic that an
// application logs does not retain it; the original cause stays reachable
// through Unwrap. The failure ends before the interceptor redacts responses,
// so this is the only place that scrubs it.
type errLocalCredential struct {
	cause  error
	secret string
}

func (e *errLocalCredential) Error() string { return scrubSecret(e.cause.Error(), e.secret) }

// Unwrap keeps errors.Is and errors.As working on the error that the token
// source returned.
func (e *errLocalCredential) Unwrap() error { return e.cause }

func isLocalCredentialError(err error) bool {
	var localErr *errLocalCredential
	return errors.As(err, &localErr)
}

func (t tokenCredential) bearer(ctx context.Context) (string, error) {
	tok, err := t(ctx)
	if err != nil {
		// A token source can return a token together with its error, and
		// the error text can contain it. A blank token is no secret, and
		// replacing it would corrupt the message.
		secret := tok
		if strings.TrimSpace(secret) == "" {
			secret = ""
		}
		return "", &errLocalCredential{cause: fmt.Errorf("ownsand: token source: %w", err), secret: secret}
	}
	if tok == "" {
		return "", &errLocalCredential{cause: errors.New("ownsand: token source returned an empty token")}
	}
	if err := checkBearer(tok); err != nil {
		return "", &errLocalCredential{cause: err}
	}
	return tok, nil
}

// authInterceptor sets the Authorization header. The Connect clients are
// bound to the configured origin and the HTTP client follows no redirects,
// so the credential reaches only that origin.
type authInterceptor struct {
	client *Client
}

func (a *authInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		tok, err := a.client.credential.bearer(ctx)
		if err != nil {
			return nil, err
		}
		req.Header().Set("Authorization", "Bearer "+tok)
		start := time.Now()
		res, err := next(ctx, req)
		a.client.logRPC(ctx, req.Spec().Procedure, start, err)
		return res, a.client.redact(err, tok)
	}
}

func (a *authInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		tok, err := a.client.credential.bearer(ctx)
		if err != nil {
			return &failedConn{StreamingClientConn: conn, err: err}
		}
		conn.RequestHeader().Set("Authorization", "Bearer "+tok)
		return &redactingConn{StreamingClientConn: conn, client: a.client, token: tok, start: time.Now(), ctx: ctx}
	}
}

func (a *authInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// failedConn reports a credential failure before any request is sent.
// Connect ignores EOF from Send on a server stream, so CloseRequest also
// returns the failure to preserve token source errors that wrap EOF.
type failedConn struct {
	connect.StreamingClientConn
	err error
}

func (f *failedConn) Send(any) error             { return f.err }
func (f *failedConn) Receive(any) error          { return f.err }
func (f *failedConn) CloseRequest() error        { return f.err }
func (f *failedConn) CloseResponse() error       { return nil }
func (f *failedConn) RequestHeader() http.Header { return http.Header{} }

type redactingConn struct {
	connect.StreamingClientConn
	client *Client
	token  string
	start  time.Time
	ctx    context.Context
	logged atomic.Bool
}

// Send logs a failure to send the request: the Connect client then closes the
// stream without a Receive call, and CloseResponse would otherwise record the
// stream as successful. Connect returns io.EOF when the server ended the stream
// early. That is not an outcome, because Receive reports the server's status.
func (r *redactingConn) Send(m any) error {
	err := r.StreamingClientConn.Send(m)
	if err != nil && !errors.Is(err, io.EOF) {
		r.logOnce(err)
	}
	return r.client.redact(err, r.token)
}

func (r *redactingConn) Receive(m any) error {
	err := r.StreamingClientConn.Receive(m)
	if err != nil {
		logErr := err
		if errors.Is(err, io.EOF) {
			logErr = nil
		}
		r.logOnce(logErr)
	}
	return r.client.redact(err, r.token)
}

// CloseResponse logs a stream that the caller stops at its terminal event
// without another Receive call: the relay Exec, AttachExec and ReadFile loops
// return at the terminal event and close the stream, so Receive never sees
// the end of the stream. The record has no error because the stream did not
// fail before the caller stopped it. A stream that already logged a failure of
// Send, or an error or the end of the stream in Receive, logs nothing more.
func (r *redactingConn) CloseResponse() error {
	err := r.StreamingClientConn.CloseResponse()
	r.logOnce(nil)
	return r.client.redact(err, r.token)
}

// logOnce logs the RPC of the stream for its first outcome only.
func (r *redactingConn) logOnce(err error) {
	if r.logged.CompareAndSwap(false, true) {
		r.client.logRPC(r.ctx, r.Spec().Procedure, r.start, err)
	}
}

// redactedMark replaces a credential in an error message.
const redactedMark = "[REDACTED]"

// scrubSecret replaces every form of the credential in text: the value as the
// caller gave it, and the value without whitespace at both ends. Go's HTTP
// transport trims leading and trailing whitespace of a header value before it
// sends the request, so a server, a proxy or the transport can echo the
// trimmed credential in a diagnostic. The raw form is replaced first, so a
// message that holds the padded value does not keep its padding.
func scrubSecret(text, secret string) string {
	if secret == "" {
		return text
	}
	text = strings.ReplaceAll(text, secret, redactedMark)
	if trimmed := strings.TrimSpace(secret); trimmed != "" && trimmed != secret {
		text = strings.ReplaceAll(text, trimmed, redactedMark)
	}
	return text
}

// holdsSecret reports whether text contains the credential in any form that
// scrubSecret replaces.
func holdsSecret(text, secret string) bool {
	return scrubSecret(text, secret) != text
}

// detailHoldsSecret reports whether the type URL or the serialized value of a
// Connect error detail contains the credential. A serialized protobuf string
// field keeps its bytes contiguous, so a byte search finds a credential in any
// string or bytes field of the detail, also in a detail whose message type the
// SDK does not know.
func detailHoldsSecret(d *connect.ErrorDetail, secret string) bool {
	return holdsSecret(d.Type(), secret) || holdsSecret(string(d.Bytes()), secret)
}

// connectHoldsSecret reports whether the message, a metadata key or value, or
// a detail of a Connect error contains the credential. Error() shows only the
// message, so the check of the formatted text alone misses the structure.
func connectHoldsSecret(ce *connect.Error, secret string) bool {
	if holdsSecret(ce.Message(), secret) {
		return true
	}
	for k, vs := range ce.Meta() {
		if holdsSecret(k, secret) {
			return true
		}
		for _, v := range vs {
			if holdsSecret(v, secret) {
				return true
			}
		}
	}
	for _, d := range ce.Details() {
		if detailHoldsSecret(d, secret) {
			return true
		}
	}
	return false
}

// redactedEOF keeps the end-of-stream classification without retaining the
// original error text or exposing an unsanitized cause.
type redactedEOF string

func (e redactedEOF) Error() string        { return string(e) }
func (e redactedEOF) Is(target error) bool { return target == io.EOF }

// redact removes the credential from an error while keeping the rest of a
// Connect error: its code, wire flag, and the metadata and details that do not
// contain the credential. It redacts the raw credential and its
// whitespace-trimmed form in the message, in every metadata key and value and
// in every detail. A metadata value is scrubbed. A metadata entry whose key
// contains the credential and a detail that contains it are dropped: the SDK
// cannot rewrite a detail of a message type that it does not know without
// corrupting it, and a dropped diagnostic is better than a leaked key. An error
// that contains no credential is returned unchanged.
func (c *Client) redact(err error, secret string) error {
	if err == nil || secret == "" {
		return err
	}
	var ce *connect.Error
	isConnect := errors.As(err, &ce)
	if isConnect {
		// Connect v1.21.1 shares the error for a clean stream end. Meta lazily
		// initializes a field, so inspect a copy until Connect makes that
		// access concurrency-safe. Only read the metadata map and details.
		copyForInspection := *ce
		ce = &copyForInspection
	}
	if !holdsSecret(err.Error(), secret) && (!isConnect || !connectHoldsSecret(ce, secret)) {
		return err
	}
	msg := err.Error()
	if isConnect {
		msg = ce.Message()
	}
	msg = scrubSecret(msg, secret)
	var cause error = errors.New(msg)
	if errors.Is(err, io.EOF) {
		cause = redactedEOF(msg)
	}
	if !isConnect {
		return cause
	}
	// connect.NewError drops the wire flag, and classify treats a wire
	// error as an explicit server status, so rebuild a wire error as a
	// wire error and a local error as a local error.
	var out *connect.Error
	if connect.IsWireError(ce) {
		out = connect.NewWireError(ce.Code(), cause)
	} else {
		out = connect.NewError(ce.Code(), cause)
	}
	for k, vs := range ce.Meta() {
		if holdsSecret(k, secret) {
			continue
		}
		scrubbed := make([]string, len(vs))
		for i, v := range vs {
			scrubbed[i] = scrubSecret(v, secret)
		}
		out.Meta()[k] = scrubbed
	}
	for _, d := range ce.Details() {
		if detailHoldsSecret(d, secret) {
			continue
		}
		out.AddDetail(d)
	}
	return out
}

func (c *Client) logRPC(ctx context.Context, procedure string, start time.Time, err error) {
	attrs := []any{"rpc", procedure, "duration", time.Since(start)}
	if err != nil {
		attrs = append(attrs, "code", connect.CodeOf(err).String())
		c.logger.DebugContext(ctx, "ownsand rpc failed", attrs...)
		return
	}
	c.logger.DebugContext(ctx, "ownsand rpc", attrs...)
}

// activity records the time of the last received response byte of one
// request, so that the relay can detect a stream that receives nothing for
// 90 seconds, also while one large frame is still in transit.
//
// It stores the elapsed time since base, not a Unix timestamp. base keeps the
// monotonic clock reading of time.Now, so time.Since(base) ignores a step of
// the wall clock (for example an NTP correction or a manual change): the step
// alone neither expires a live stream nor extends the limit of a stalled one.
// Do not rebuild base from a Unix time or call Round(0), Truncate(0) or
// UTC/Local conversions that strip the monotonic reading.
//
// The idle limit is enforced by the byte that arrives, not only by a sampling
// watcher: touch compares the arrival with the previous activity under the
// lock, so a read that finishes at or after the idle deadline can neither
// refresh the stream nor deliver its bytes, also when the watcher has not
// run yet. Expiry is final.
type activity struct {
	base time.Time
	// elapsed returns the monotonic time since base. Tests replace it with a
	// controlled clock; production code leaves it nil and uses time.Since.
	elapsed func() time.Duration
	// stall is the idle limit. Zero disables the check of touch, which then
	// only records the time (the watcher alone decides). stallContext sets it
	// and onExpire before the tracker is shared.
	stall time.Duration
	// onExpire runs once, without the lock, when touch finds the idle limit
	// passed. stallContext cancels the attempt with errStall there, so the
	// failed read and the cancellation cause agree.
	onExpire func()

	mu      sync.Mutex
	last    time.Duration // elapsed time since base of the last received byte
	expired bool
}

func newActivity() *activity {
	a := &activity{base: time.Now()}
	a.touch()
	return a
}

func (a *activity) now() time.Duration {
	if a.elapsed != nil {
		return a.elapsed()
	}
	return time.Since(a.base)
}

// touch records a received byte and reports whether the stream is still live.
// It returns false, and records nothing, when the idle limit had passed
// before the byte arrived (or an earlier touch found it passed): the byte
// belongs to an expired stream and the caller must discard it.
func (a *activity) touch() bool {
	a.mu.Lock()
	now := a.now()
	if a.expired || (a.stall > 0 && now-a.last >= a.stall) {
		first := !a.expired
		a.expired = true
		a.mu.Unlock()
		if first && a.onExpire != nil {
			a.onExpire()
		}
		return false
	}
	a.last = now
	a.mu.Unlock()
	return true
}

func (a *activity) idle() time.Duration {
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	return max(now-a.last, 0)
}

type activityKey struct{}

func withActivity(ctx context.Context, a *activity) context.Context {
	return context.WithValue(ctx, activityKey{}, a)
}

// activityTransport wraps response bodies of requests whose context carries
// an activity tracker.
type activityTransport struct {
	next http.RoundTripper
}

func (t *activityTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.next.RoundTrip(req)
	if err != nil {
		return res, err
	}
	if a, ok := req.Context().Value(activityKey{}).(*activity); ok && res.Body != nil {
		if !a.touch() {
			// The response headers arrived after the idle limit.
			_ = res.Body.Close()
			return nil, errStall
		}
		res.Body = &activityBody{ReadCloser: res.Body, a: a}
	}
	return res, nil
}

type activityBody struct {
	io.ReadCloser
	a *activity
}

func (b *activityBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 && !b.a.touch() {
		// The bytes arrived at or after the idle deadline. Deliver none of
		// them: the attempt counts as stalled, and the operation resumes
		// from the last offset that it delivered.
		return 0, errStall
	}
	return n, err
}
