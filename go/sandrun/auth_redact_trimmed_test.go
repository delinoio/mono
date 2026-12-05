// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/wrapperspb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// Synthetic credential. It is padded with whitespace at both ends. Go's
// HTTP/1.1 transport trims the whitespace from the header value, so a server
// echoes the trimmed form.
const (
	trimmedKey = "srk_synthetic-padded-credential"
	paddedKey  = " \t" + trimmedKey + "  "
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestRedactCoversRawAndTrimmedForms(t *testing.T) {
	t.Parallel()
	detail, err := connect.NewErrorDetail(wrapperspb.String("detail"))
	if err != nil {
		t.Fatal(err)
	}
	messages := map[string]string{
		"raw":                "bad credential " + paddedKey + " end",
		"trimmed":            "bad credential " + trimmedKey + " end",
		"header with raw":    "rejected Bearer " + paddedKey,
		"header and trimmed": "rejected Bearer " + trimmedKey,
		"both forms":         "raw " + paddedKey + " then trimmed " + trimmedKey,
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
				out := redact(in, paddedKey)
				if strings.Contains(out.Error(), trimmedKey) || !strings.Contains(out.Error(), "[REDACTED]") {
					t.Fatalf("wire=%v: %v", wire, out)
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
	if out := redact(errors.New("plain "+trimmedKey), paddedKey); out.Error() != "plain [REDACTED]" {
		t.Fatalf("plain error: %v", out)
	}
	// An error without the credential keeps its identity.
	clean := errors.New("nothing to redact")
	if got := redact(clean, paddedKey); got != clean {
		t.Fatalf("clean error replaced: %v", got)
	}
}

func TestAuthInterceptorRedactsTrimmedFormInUnaryError(t *testing.T) {
	t.Parallel()
	c := &Client{credential: staticCredential(paddedKey), logger: testLogger()}
	in := connect.NewWireError(connect.CodeUnauthenticated, errors.New("rejected Bearer "+trimmedKey))
	in.Meta().Set("X-Test", "1")
	var seen string
	_, err := (&authInterceptor{client: c}).WrapUnary(func(_ context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		seen = req.Header().Get("Authorization")
		return nil, in
	})(context.Background(), connect.NewRequest(&sandrunv1.GetOrganizationRequest{}))
	if seen != "Bearer "+paddedKey {
		t.Fatalf("Authorization header %q", seen)
	}
	var ce *connect.Error
	if err == nil || strings.Contains(err.Error(), trimmedKey) || !strings.Contains(err.Error(), "rejected Bearer [REDACTED]") {
		t.Fatalf("unary error: %v", err)
	}
	if !errors.As(err, &ce) || ce.Code() != connect.CodeUnauthenticated || !connect.IsWireError(err) || ce.Meta().Get("X-Test") != "1" {
		t.Fatalf("code, wire flag or metadata lost: %v", err)
	}
}

// stubStream fails Send and Receive with one error.
type stubStream struct {
	connect.StreamingClientConn
	err error
}

func (s *stubStream) Spec() connect.Spec { return connect.Spec{Procedure: "/test/Stream"} }
func (s *stubStream) Send(any) error     { return s.err }
func (s *stubStream) Receive(any) error  { return s.err }

func TestRedactingConnRedactsTrimmedForm(t *testing.T) {
	t.Parallel()
	in := connect.NewWireError(connect.CodeResourceExhausted, errors.New("limit for "+trimmedKey))
	in.Meta().Set("X-Test", "1")
	conn := &redactingConn{StreamingClientConn: &stubStream{err: in}, client: &Client{logger: testLogger()}, token: paddedKey, ctx: context.Background()}
	for name, err := range map[string]error{"send": conn.Send(nil), "receive": conn.Receive(nil)} {
		if strings.Contains(err.Error(), trimmedKey) || !strings.Contains(err.Error(), "limit for [REDACTED]") {
			t.Errorf("%s: %v", name, err)
		}
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Code() != connect.CodeResourceExhausted || !connect.IsWireError(err) || ce.Meta().Get("X-Test") != "1" {
			t.Errorf("%s: code, wire flag or metadata lost: %v", name, err)
		}
	}
}

// echoOrganizations and echoWork answer every call with an error that holds
// the Authorization header exactly as the server received it.
type echoOrganizations struct {
	sandrunv1connect.UnimplementedOrganizationServiceHandler
}

func (echoOrganizations) ListOrganizations(_ context.Context, req *connect.Request[sandrunv1.ListOrganizationsRequest]) (*connect.Response[sandrunv1.ListOrganizationsResponse], error) {
	return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("rejected "+req.Header().Get("Authorization")))
}

type echoWork struct {
	sandrunv1connect.UnimplementedWorkServiceHandler
}

func (echoWork) WatchQueue(_ context.Context, req *connect.Request[sandrunv1.WatchQueueRequest], _ *connect.ServerStream[sandrunv1.WatchQueueResponse]) error {
	return connect.NewError(connect.CodePermissionDenied, errors.New("rejected "+req.Header().Get("Authorization")))
}

// TestPaddedCredentialRedactedOverHTTP sends a padded API key through the
// real client and an in-memory server that speaks HTTP/1.1 and h2c. The
// HTTP/1.1 transport trims the header value, so the server echoes only the
// trimmed form; the default h2c transport keeps the padding, so the server
// echoes the raw form. (The transport trims only the end of the header
// value, so the leading padding stays in the echo; it is not part of the
// secret.) Both forms are redacted in a unary error and in a
// stream error.
func TestPaddedCredentialRedactedOverHTTP(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.Handle(sandrunv1connect.NewOrganizationServiceHandler(echoOrganizations{}))
	mux.Handle(sandrunv1connect.NewWorkServiceHandler(echoWork{}))
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)

	for name, httpClient := range map[string]*http.Client{
		"trimmed by HTTP/1.1": {Transport: &http.Transport{}},
		"raw over h2c":        nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, err := New(Options{BaseURL: srv.URL, APIKey: paddedKey, HTTPClient: httpClient})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()

			_, err = c.Organizations().ListOrganizations(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{}))
			if err == nil || strings.Contains(err.Error(), trimmedKey) || !strings.Contains(err.Error(), "[REDACTED]") {
				t.Fatalf("unary error: %v", err)
			}
			if connect.CodeOf(err) != connect.CodeUnauthenticated || !connect.IsWireError(err) {
				t.Fatalf("unary code %v, wire %v", connect.CodeOf(err), connect.IsWireError(err))
			}

			stream, err := c.Work().WatchQueue(ctx, connect.NewRequest(&sandrunv1.WatchQueueRequest{}))
			if err == nil {
				defer stream.Close()
				for stream.Receive() {
				}
				err = stream.Err()
			}
			if err == nil || strings.Contains(err.Error(), trimmedKey) || !strings.Contains(err.Error(), "[REDACTED]") {
				t.Fatalf("stream error: %v", err)
			}
			if connect.CodeOf(err) != connect.CodePermissionDenied || !connect.IsWireError(err) {
				t.Fatalf("stream code %v, wire %v", connect.CodeOf(err), connect.IsWireError(err))
			}
		})
	}
}
