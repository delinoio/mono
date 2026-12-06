// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strings"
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
	return checkedBearer(string(s), "API key")
}

type tokenCredential TokenSource

func (t tokenCredential) bearer(ctx context.Context) (string, error) {
	tok, err := t(ctx)
	if err != nil {
		if isTransientTokenError(err) {
			return "", errorf("token source: %w", err)
		}
		return "", localError(connect.CodeUnauthenticated, &CredentialError{err: err})
	}
	if tok == "" {
		return "", localError(connect.CodeUnauthenticated, &CredentialError{})
	}
	return checkedBearer(tok, "token source result")
}

// isTransientTokenError reports whether a token source failure is a context
// end or a network interruption, which follows the operation's retry and
// cancellation rules. Every other failure is terminal.
//
// A bare Timeout method does not identify a network error. Local filesystem
// errors such as *fs.PathError wrap a syscall.Errno, and both satisfy
// net.Error although they report false from Timeout for a missing or
// unreadable token file. Such an error is terminal unless it reports a
// timeout.
//
// A *net.OpError identifies a network failure even when it wraps an
// *os.SyscallError with a connection errno, as an HTTP client error does for
// a refused or reset connection. Check it before the local filesystem types.
func isTransientTokenError(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var opError *net.OpError
	if errors.As(err, &opError) {
		return true
	}
	var pathError *fs.PathError
	var syscallError *os.SyscallError
	var linkError *os.LinkError
	if errors.As(err, &pathError) || errors.As(err, &syscallError) || errors.As(err, &linkError) {
		return reportsTimeout(err)
	}
	var networkError net.Error
	if errors.As(err, &networkError) {
		return true
	}
	return reportsTimeout(err)
}

// reportsTimeout reports whether the first error in the chain with a Timeout
// method returns true.
func reportsTimeout(err error) bool {
	var timeoutError interface{ Timeout() bool }
	return errors.As(err, &timeoutError) && timeoutError.Timeout()
}

func checkedBearer(tok, source string) (string, error) {
	if !httpguts.ValidHeaderFieldValue("Bearer " + tok) {
		return "", localError(connect.CodeUnauthenticated, &CredentialError{
			message: source + " contains characters that are invalid in an HTTP Authorization header value",
		})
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
		return res, redact(err, tok)
	}
}

func (a *authInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		tok, err := a.client.credential.bearer(ctx)
		if err != nil {
			return &failedConn{StreamingClientConn: conn, err: &streamCredentialError{err: err}}
		}
		conn.RequestHeader().Set("Authorization", "Bearer "+tok)
		return &redactingConn{StreamingClientConn: conn, client: a.client, token: tok, start: time.Now(), ctx: ctx}
	}
}

func (a *authInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// streamCredentialError marks a credential failure before the stream sends a request.
type streamCredentialError struct{ err error }

func (e *streamCredentialError) Error() string { return e.err.Error() }
func (e *streamCredentialError) Unwrap() error { return e.err }

// failedConn reports a credential failure on the first send or receive.
type failedConn struct {
	connect.StreamingClientConn
	err error
}

func (f *failedConn) Send(any) error    { return f.err }
func (f *failedConn) Receive(any) error { return f.err }

// Connect treats EOF on send and receive as a stream boundary. Return the
// error on close too so a token source error that wraps EOF reaches callers.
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

func (r *redactingConn) Send(m any) error {
	return redact(r.StreamingClientConn.Send(m), r.token)
}

func (r *redactingConn) Receive(m any) error {
	err := r.StreamingClientConn.Receive(m)
	if err != nil && r.logged.CompareAndSwap(false, true) {
		logErr := err
		if errors.Is(err, io.EOF) {
			logErr = nil
		}
		r.client.logRPC(r.ctx, r.Spec().Procedure, r.start, logErr)
	}
	return redact(err, r.token)
}

// CloseResponse redacts the credential from an error that closing the response
// body reports. The caller-supplied HTTP transport owns the body and can put
// request details, including the credential, in its close error. A clean
// close stays nil.
func (r *redactingConn) CloseResponse() error {
	return redact(r.StreamingClientConn.CloseResponse(), r.token)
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

// redact removes the credential from an error message while keeping the
// Connect code, metadata, details and wire flag of a Connect error. It
// redacts the raw credential and its whitespace-trimmed form.
func redact(err error, secret string) error {
	if err == nil || secret == "" || scrubSecret(err.Error(), secret) == err.Error() {
		return err
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		msg := scrubSecret(ce.Message(), secret)
		var out *connect.Error
		if connect.IsWireError(ce) {
			out = connect.NewWireError(ce.Code(), errors.New(msg))
		} else {
			out = connect.NewError(ce.Code(), errors.New(msg))
		}
		for k, v := range ce.Meta() {
			out.Meta()[k] = v
		}
		for _, d := range ce.Details() {
			out.AddDetail(d)
		}
		return out
	}
	return errors.New(scrubSecret(err.Error(), secret))
}

// logRPC logs the procedure, duration and Connect code of one RPC at debug
// level. It never logs the request or response message.
func (c *Client) logRPC(ctx context.Context, procedure string, start time.Time, err error) {
	attrs := []any{"rpc", procedure, "duration", time.Since(start)}
	if err != nil {
		attrs = append(attrs, "code", connect.CodeOf(err).String())
		c.logger.DebugContext(ctx, "sandrun rpc failed", attrs...)
		return
	}
	c.logger.DebugContext(ctx, "sandrun rpc", attrs...)
}
