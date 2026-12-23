// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// closeStream fails CloseResponse with one error.
type closeStream struct {
	connect.StreamingClientConn
	err error
}

func (s *closeStream) Spec() connect.Spec   { return connect.Spec{Procedure: "/test/Stream"} }
func (s *closeStream) CloseResponse() error { return s.err }

func TestRedactingConnRedactsCloseResponse(t *testing.T) {
	t.Parallel()
	in := connect.NewWireError(connect.CodeUnavailable, errors.New("close failed for "+trimmedKey))
	in.Meta().Set("X-Test", "1")
	conn := &redactingConn{StreamingClientConn: &closeStream{err: in}, client: &Client{logger: testLogger()}, token: paddedKey, ctx: context.Background()}
	err := conn.CloseResponse()
	if err == nil || strings.Contains(err.Error(), trimmedKey) || !strings.Contains(err.Error(), "close failed for [REDACTED]") {
		t.Fatalf("close error: %v", err)
	}
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeUnavailable || !connect.IsWireError(err) || ce.Meta().Get("X-Test") != "1" {
		t.Fatalf("code, wire flag or metadata lost: %v", err)
	}

	clean := &redactingConn{StreamingClientConn: &closeStream{}, client: &Client{logger: testLogger()}, token: paddedKey, ctx: context.Background()}
	if err := clean.CloseResponse(); err != nil {
		t.Fatalf("clean close: %v", err)
	}
}

// failingBody reports a configured error when the caller closes it.
type failingBody struct {
	io.ReadCloser
	closeErr error
}

func (b *failingBody) Close() error {
	err := b.ReadCloser.Close()
	if b.closeErr != nil {
		return b.closeErr
	}
	return err
}

// bodyCloseTransport replaces the close error of every response body.
type bodyCloseTransport struct {
	base     http.RoundTripper
	closeErr error
}

func (t *bodyCloseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	res.Body = &failingBody{ReadCloser: res.Body, closeErr: t.closeErr}
	return res, nil
}

type emptyWork struct {
	sandrunv1connect.UnimplementedWorkServiceHandler
}

func (emptyWork) WatchQueue(context.Context, *connect.Request[sandrunv1.WatchQueueRequest], *connect.ServerStream[sandrunv1.WatchQueueResponse]) error {
	return nil
}

// TestStreamCloseRedactsCredentialFromBodyCloseError closes a server stream
// whose caller-supplied transport fails to close the response body with an
// error that holds the credential. The close error reaches the caller only
// after redaction and keeps its Connect code, and a clean close stays nil.
func TestStreamCloseRedactsCredentialFromBodyCloseError(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.Handle(sandrunv1connect.NewWorkServiceHandler(emptyWork{}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	for name, tc := range map[string]struct {
		closeErr error
		wantErr  bool
	}{
		// CodeOf reports CodeUnknown for an error that lost its code, so the
		// injected code must differ from it.
		"failing close": {closeErr: connect.NewError(connect.CodeDataLoss, errors.New("body close failed for "+trimmedKey)), wantErr: true},
		"clean close":   {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			transport := &bodyCloseTransport{base: &http.Transport{}, closeErr: tc.closeErr}
			c, err := New(Options{BaseURL: srv.URL, APIKey: paddedKey, HTTPClient: &http.Client{Transport: transport}})
			if err != nil {
				t.Fatal(err)
			}
			stream, err := c.Work().WatchQueue(context.Background(), connect.NewRequest(&sandrunv1.WatchQueueRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			for stream.Receive() {
			}
			err = stream.Close()
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("clean close: %v", err)
				}
				return
			}
			if err == nil || strings.Contains(err.Error(), trimmedKey) || !strings.Contains(err.Error(), "[REDACTED]") {
				t.Fatalf("close error: %v", err)
			}
			if code := connect.CodeOf(err); code != connect.CodeDataLoss {
				t.Fatalf("code = %v, want %v: %v", code, connect.CodeDataLoss, err)
			}
		})
	}
}
