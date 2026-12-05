// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"connectrpc.com/connect"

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
