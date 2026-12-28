// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/emptypb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// paddedKey is a synthetic credential with whitespace at both ends. Go's HTTP
// transport trims that whitespace from the header value, so a server can echo
// the trimmed form.
const paddedKey = " \t" + testAPIKey + "  "

func TestRedactCoversRawAndTrimmedForms(t *testing.T) {
	t.Parallel()
	c := &Client{}
	detail, err := connect.NewErrorDetail(&ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE})
	if err != nil {
		t.Fatal(err)
	}
	messages := map[string]string{
		"raw":                "bad credential " + paddedKey + " end",
		"trimmed":            "bad credential " + testAPIKey + " end",
		"header with raw":    "rejected Bearer " + paddedKey,
		"header and trimmed": "rejected Bearer " + testAPIKey,
		"both forms":         "raw " + paddedKey + " then trimmed " + testAPIKey,
	}
	for name, msg := range messages {
		for _, wire := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				cause := errors.New(msg)
				var in *connect.Error
				if wire {
					in = connect.NewWireError(connect.CodeUnauthenticated, cause)
				} else {
					in = connect.NewError(connect.CodeUnauthenticated, cause)
				}
				in.AddDetail(detail)
				in.Meta().Set("X-Test", "1")
				out := c.redact(in, paddedKey)
				if strings.Contains(out.Error(), testAPIKey) {
					t.Fatalf("wire=%v: error contains the credential: %v", wire, out)
				}
				if !strings.Contains(out.Error(), "[REDACTED]") {
					t.Fatalf("wire=%v: error lacks the redaction mark: %v", wire, out)
				}
				var ce *connect.Error
				if !errors.As(out, &ce) {
					t.Fatalf("wire=%v: not a connect error", wire)
				}
				if connect.IsWireError(out) != wire {
					t.Fatalf("wire=%v: IsWireError=%v", wire, connect.IsWireError(out))
				}
				if ce.Code() != connect.CodeUnauthenticated || len(ce.Details()) != 1 || ce.Meta().Get("X-Test") != "1" {
					t.Fatalf("wire=%v: code, details or meta lost: %v", wire, ce)
				}
			})
		}
	}
	// A plain error loses nothing but the credential.
	out := c.redact(errors.New("plain "+testAPIKey), paddedKey)
	if out.Error() != "plain [REDACTED]" {
		t.Fatalf("plain error: %v", out)
	}
	// An error without the credential keeps its identity.
	clean := errors.New("nothing to redact")
	if got := c.redact(clean, paddedKey); got != clean {
		t.Fatalf("clean error replaced: %v", got)
	}
}

// TestCredentialPaddedFormRedactedInUnaryError sends the padded API key
// through the real client. The fake control plane echoes the Authorization
// header as the HTTP/2 transport sent it, which keeps the padding.
func TestCredentialPaddedFormRedactedInUnaryError(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.mu.Lock()
	cp.echoToken = true
	cp.mu.Unlock()
	c, err := New(Options{BaseURL: cp.srv.URL, APIKey: paddedKey, OrganizationID: cp.orgID, Transport: TransportRelay, LookupEnv: func(string) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Organizations().Get(context.Background(), nil)
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), testAPIKey) {
		t.Fatalf("error contains the credential: %v", err)
	}
	if !strings.Contains(err.Error(), "rejected credential Bearer [REDACTED]") {
		t.Fatalf("error lacks the redacted message: %v", err)
	}
	if connect.CodeOf(err) != connect.CodeUnauthenticated || !connect.IsWireError(err) {
		t.Fatalf("code %v, wire %v", connect.CodeOf(err), connect.IsWireError(err))
	}
}

// TestCredentialTrimmedFormRedactedInRelayExecStream ends a relay stream with
// an error that holds only the trimmed key.
func TestCredentialTrimmedFormRedactedInRelayExecStream(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	const code = connect.CodePermissionDenied
	cp.relayScript = func(method string, _ int) relayAction {
		if method == "Exec" {
			return relayAction{err: connect.NewError(code, errors.New("relay rejected credential "+testAPIKey))}
		}
		return relayAction{}
	}
	// The fake control plane trims the header value, like a server that
	// normalizes optional whitespace, so it accepts the padded key.
	c, err := New(Options{BaseURL: cp.srv.URL, APIKey: testAPIKey + " \t", OrganizationID: cp.orgID, Transport: TransportRelay, LookupEnv: func(string) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	c.timing = testTiming()
	s := cp.handle(t, c)
	_, err = s.Exec(context.Background(), ExecParams{Command: []string{"echo"}})
	if got := connect.CodeOf(err); got != code {
		t.Fatalf("relay Exec code = %v, want %v (%v)", got, code, err)
	}
	if strings.Contains(err.Error(), testAPIKey) {
		t.Fatalf("relay Exec error contains the trimmed credential: %v", err)
	}
	if !strings.Contains(err.Error(), "relay rejected credential [REDACTED]") {
		t.Fatalf("relay Exec error lacks the redacted message: %v", err)
	}
}

// stubStream fails Send, Receive and CloseResponse with one error.
type stubStream struct {
	connect.StreamingClientConn
	err error
}

func (s *stubStream) Spec() connect.Spec   { return connect.Spec{Procedure: "/test/Stream"} }
func (s *stubStream) Send(any) error       { return s.err }
func (s *stubStream) Receive(any) error    { return s.err }
func (s *stubStream) CloseResponse() error { return s.err }

func TestRedactingConnRedactsTrimmedForm(t *testing.T) {
	t.Parallel()
	in := connect.NewWireError(connect.CodeResourceExhausted, errors.New("limit for "+testAPIKey))
	in.Meta().Set("X-Test", "1")
	conn := &redactingConn{
		StreamingClientConn: &stubStream{err: in},
		client:              &Client{logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
		token:               paddedKey,
		ctx:                 context.Background(),
	}
	for name, err := range map[string]error{
		"send":           conn.Send(nil),
		"receive":        conn.Receive(nil),
		"close response": conn.CloseResponse(),
	} {
		if strings.Contains(err.Error(), testAPIKey) || !strings.Contains(err.Error(), "limit for [REDACTED]") {
			t.Errorf("%s: %v", name, err)
		}
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Code() != connect.CodeResourceExhausted || !connect.IsWireError(err) || ce.Meta().Get("X-Test") != "1" {
			t.Errorf("%s: code, wire flag or metadata lost: %v", name, err)
		}
	}
}

func TestConcurrentCleanStreamReceive(t *testing.T) {
	t.Parallel()
	const procedure = "/test.StreamService/Stream"
	const streams = 8
	server := httptest.NewServer(connect.NewServerStreamHandler(procedure,
		func(_ context.Context, _ *connect.Request[emptypb.Empty], stream *connect.ServerStream[emptypb.Empty]) error {
			return stream.Send(&emptypb.Empty{})
		},
	))
	t.Cleanup(server.Close)
	for _, tc := range []struct{ name, token string }{
		{name: "credential", token: testAPIKey},
		{name: "no credential"},
		{name: "credential matches EOF message", token: "EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &Client{credential: staticCredential(tc.token), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
			rpc := connect.NewClient[emptypb.Empty, emptypb.Empty](server.Client(), server.URL+procedure,
				connect.WithInterceptors(&authInterceptor{client: client}))
			var ready, done sync.WaitGroup
			ready.Add(streams)
			receiveEOF := make(chan struct{})
			for range streams {
				done.Go(func() {
					stream, err := rpc.CallServerStream(t.Context(), connect.NewRequest(&emptypb.Empty{}))
					if err != nil {
						ready.Done()
						t.Errorf("open stream: %v", err)
						return
					}
					defer stream.Close()
					conn, err := stream.Conn()
					if err == nil {
						err = conn.Receive(&emptypb.Empty{})
					}
					ready.Done()
					if err != nil {
						t.Errorf("receive first message: %v", err)
						return
					}
					<-receiveEOF
					err = conn.Receive(&emptypb.Empty{})
					if !errors.Is(err, io.EOF) {
						t.Errorf("end of stream: got %v, want EOF", err)
					} else if tc.token != "" && strings.Contains(err.Error(), tc.token) {
						t.Error("end of stream contains the fixture credential")
					}
				})
			}
			ready.Wait()
			close(receiveEOF)
			done.Wait()
		})
	}
}

// TestAuthInterceptorRedactsTrimmedFormInUnaryError returns an error that
// holds only the trimmed key, as a server or proxy that trims the header value
// would produce.
func TestAuthInterceptorRedactsTrimmedFormInUnaryError(t *testing.T) {
	t.Parallel()
	c := &Client{credential: staticCredential(paddedKey), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	in := connect.NewWireError(connect.CodeUnauthenticated, errors.New("rejected Bearer "+testAPIKey))
	in.Meta().Set("X-Test", "1")
	next := func(context.Context, connect.AnyRequest) (connect.AnyResponse, error) { return nil, in }
	var seen string
	_, err := (&authInterceptor{client: c}).WrapUnary(func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		seen = req.Header().Get("Authorization")
		return next(ctx, req)
	})(context.Background(), connect.NewRequest(&ownsandv1.GetOrganizationRequest{}))
	if seen != "Bearer "+paddedKey {
		t.Fatalf("Authorization header %q", seen)
	}
	var ce *connect.Error
	if err == nil || strings.Contains(err.Error(), testAPIKey) || !strings.Contains(err.Error(), "rejected Bearer [REDACTED]") {
		t.Fatalf("unary error: %v", err)
	}
	if !errors.As(err, &ce) || ce.Code() != connect.CodeUnauthenticated || !connect.IsWireError(err) || ce.Meta().Get("X-Test") != "1" {
		t.Fatalf("code, wire flag or metadata lost: %v", err)
	}
}

// detailWithMessage returns a Connect error detail whose message field holds
// text.
func detailWithMessage(t *testing.T, text string) *connect.ErrorDetail {
	t.Helper()
	d, err := connect.NewErrorDetail(&ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: text})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// leakyError returns a Connect error that holds the credential only in its
// structure: the message is clean, a metadata value and a detail hold the
// trimmed key, and one metadata entry and one detail hold nothing secret.
func leakyError(t *testing.T, wire bool) *connect.Error {
	t.Helper()
	var in *connect.Error
	if wire {
		in = connect.NewWireError(connect.CodeUnauthenticated, errors.New("rejected"))
	} else {
		in = connect.NewError(connect.CodeUnauthenticated, errors.New("rejected"))
	}
	in.Meta().Set("X-Safe", "1")
	in.Meta().Set("X-Echo", "token "+testAPIKey+" seen")
	in.Meta().Add("X-Echo", "second")
	in.Meta().Set("X-Raw", paddedKey)
	in.AddDetail(detailWithMessage(t, "limit reached"))
	in.AddDetail(detailWithMessage(t, "echo "+testAPIKey))
	in.AddDetail(detailWithMessage(t, "echo "+paddedKey))
	return in
}

// assertNoCredential fails when any part of err holds the credential.
func assertNoCredential(t *testing.T, err error) {
	t.Helper()
	if strings.Contains(err.Error(), testAPIKey) {
		t.Errorf("message holds the credential: %v", err)
	}
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return
	}
	for k, vs := range ce.Meta() {
		for _, s := range append([]string{k}, vs...) {
			if strings.Contains(s, testAPIKey) {
				t.Errorf("metadata %q holds the credential: %q", k, s)
			}
		}
	}
	for _, d := range ce.Details() {
		if strings.Contains(d.Type(), testAPIKey) || strings.Contains(string(d.Bytes()), testAPIKey) {
			t.Errorf("a detail holds the credential")
		}
	}
}

// assertSafeStructureKept fails unless err keeps the code, the wire flag and
// the entries and details that hold no credential.
func assertSafeStructureKept(t *testing.T, err error, wire bool) {
	t.Helper()
	var ce *connect.Error
	if !errors.As(err, &ce) {
		t.Fatalf("not a connect error: %v", err)
	}
	if ce.Code() != connect.CodeUnauthenticated || connect.IsWireError(err) != wire {
		t.Errorf("code %v, wire %v; want %v, %v", ce.Code(), connect.IsWireError(err), connect.CodeUnauthenticated, wire)
	}
	if ce.Meta().Get("X-Safe") != "1" {
		t.Errorf("safe metadata lost: %v", ce.Meta())
	}
	if got := ce.Meta().Values("X-Echo"); len(got) != 2 || got[0] != "token [REDACTED] seen" || got[1] != "second" {
		t.Errorf("scrubbed metadata = %q", got)
	}
	if got := ce.Meta().Get("X-Raw"); got != "[REDACTED]" {
		t.Errorf("padded metadata value = %q", got)
	}
	if len(ce.Details()) != 1 {
		t.Fatalf("details = %d, want the one safe detail", len(ce.Details()))
	}
	msg, mErr := ce.Details()[0].Value()
	if mErr != nil {
		t.Fatal(mErr)
	}
	if got := msg.(*ownsandv1.ErrorDetail).GetMessage(); got != "limit reached" {
		t.Errorf("safe detail message = %q", got)
	}
}

func TestRedactScrubsStructuredErrorFields(t *testing.T) {
	t.Parallel()
	c := &Client{}
	for _, wire := range []bool{true, false} {
		for name, secret := range map[string]string{"raw": paddedKey, "trimmed": testAPIKey} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				out := c.redact(leakyError(t, wire), secret)
				assertNoCredential(t, out)
				if name == "raw" {
					// The padded form is also an exact secret: both forms go.
					assertSafeStructureKept(t, out, wire)
				}
			})
		}
	}
	// A metadata entry whose key holds the credential is dropped.
	in := connect.NewError(connect.CodeInternal, errors.New("clean"))
	in.Meta()["X-"+testAPIKey] = []string{"v"} // not canonicalized, as in a hostile header map
	in.Meta().Set("X-Other", "w")
	out := c.redact(in, testAPIKey)
	assertNoCredential(t, out)
	var ce *connect.Error
	if !errors.As(out, &ce) || ce.Meta().Get("X-Other") != "w" || len(ce.Meta()) != 1 {
		t.Errorf("metadata after a secret key: %v", out)
	}
	// An error that holds no credential anywhere keeps its identity.
	clean := connect.NewWireError(connect.CodeInternal, errors.New("clean"))
	clean.Meta().Set("X-Safe", "1")
	clean.AddDetail(detailWithMessage(t, "limit reached"))
	if got := c.redact(clean, paddedKey); got != error(clean) {
		t.Errorf("clean connect error replaced: %v", got)
	}
	// A wrapped Connect error with a clean message and a leaking detail is
	// rebuilt as a Connect error without the detail.
	wrapped := fmt.Errorf("call: %w", func() error {
		e := connect.NewWireError(connect.CodeUnavailable, errors.New("down"))
		e.AddDetail(detailWithMessage(t, testAPIKey))
		return e
	}())
	got := c.redact(wrapped, testAPIKey)
	assertNoCredential(t, got)
	if connect.CodeOf(got) != connect.CodeUnavailable || !connect.IsWireError(got) {
		t.Errorf("wrapped error: code %v, wire %v", connect.CodeOf(got), connect.IsWireError(got))
	}
}

func TestRedactingConnScrubsStructuredErrorFields(t *testing.T) {
	t.Parallel()
	for _, wire := range []bool{true, false} {
		conn := &redactingConn{
			StreamingClientConn: &stubStream{err: leakyError(t, wire)},
			client:              &Client{logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
			token:               paddedKey,
			ctx:                 context.Background(),
		}
		for name, err := range map[string]error{
			"send":           conn.Send(nil),
			"receive":        conn.Receive(nil),
			"close response": conn.CloseResponse(),
		} {
			assertNoCredential(t, err)
			assertSafeStructureKept(t, err, wire)
			_ = name
		}
	}
}

func TestRedactingConnScrubsStructuredErrorWrappingEOF(t *testing.T) {
	t.Parallel()
	conn := &redactingConn{
		StreamingClientConn: &stubStream{err: fmt.Errorf("%w: %w", io.EOF, leakyError(t, false))},
		client:              &Client{logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
		token:               paddedKey,
		ctx:                 t.Context(),
	}
	err := conn.Receive(nil)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("wrapped EOF lost: %v", err)
	}
	assertNoCredential(t, err)
	assertSafeStructureKept(t, err, false)
}

func TestAuthInterceptorScrubsStructuredUnaryErrorFields(t *testing.T) {
	t.Parallel()
	c := &Client{credential: staticCredential(paddedKey), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	in := leakyError(t, true)
	_, err := (&authInterceptor{client: c}).WrapUnary(func(context.Context, connect.AnyRequest) (connect.AnyResponse, error) {
		return nil, in
	})(context.Background(), connect.NewRequest(&ownsandv1.GetOrganizationRequest{}))
	assertNoCredential(t, err)
	assertSafeStructureKept(t, err, true)
}

// TestCredentialScrubbedFromRelayExecStreamStructure ends a relay Exec stream
// with a server status whose clean message carries the key in a metadata value
// and a detail, next to a safe entry and a safe detail, through the real
// client and the fake control plane.
func TestCredentialScrubbedFromRelayExecStreamStructure(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.relayScript = func(method string, _ int) relayAction {
		if method != "Exec" {
			return relayAction{}
		}
		e := connect.NewError(connect.CodeUnauthenticated, errors.New("rejected"))
		e.Meta().Set("X-Safe", "1")
		e.Meta().Set("X-Echo", "token "+testAPIKey+" seen")
		e.AddDetail(detailWithMessage(t, "limit reached"))
		e.AddDetail(detailWithMessage(t, "echo "+testAPIKey))
		return relayAction{err: e}
	}
	c, err := New(Options{BaseURL: cp.srv.URL, APIKey: testAPIKey, OrganizationID: cp.orgID, Transport: TransportRelay, LookupEnv: func(string) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	c.timing = testTiming()
	s := cp.handle(t, c)
	_, err = s.Exec(context.Background(), ExecParams{Command: []string{"echo"}})
	if err == nil {
		t.Fatal("want an error")
	}
	assertNoCredential(t, err)
	var ce *connect.Error
	if !errors.As(err, &ce) {
		t.Fatalf("not a connect error: %v", err)
	}
	if ce.Code() != connect.CodeUnauthenticated || !connect.IsWireError(err) {
		t.Errorf("code %v, wire %v", ce.Code(), connect.IsWireError(err))
	}
	if ce.Meta().Get("X-Safe") != "1" || ce.Meta().Get("X-Echo") != "token [REDACTED] seen" || len(ce.Details()) != 1 {
		t.Errorf("safe structure lost: meta %v, details %d", ce.Meta(), len(ce.Details()))
	}
}
