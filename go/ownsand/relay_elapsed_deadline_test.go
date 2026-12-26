// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// relayElapsedClient returns a relay sandbox handle on an in-memory transport
// that serves one grant and one stream of streamPath with body. It records
// every request path, so a test can tell that no recovery or continuation
// followed.
func relayElapsedClient(t *testing.T, streamPath string, body io.ReadCloser, requests *[]string) *Sandbox {
	t.Helper()
	grant, err := proto.Marshal(&ownsandv1.AuthorizeRelayResponse{
		GrantId:   "test-grant",
		ExpiresIn: durationpb.New(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	wantRequests := []string{ownsandv1connect.DataPathServiceAuthorizeRelayProcedure, streamPath}
	transport := relayReadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		// Read the request before the response, as a server does.
		if _, err := io.Copy(io.Discard, req.Body); err != nil {
			return nil, err
		}
		if err := req.Body.Close(); err != nil {
			return nil, err
		}
		path := req.URL.Path
		*requests = append(*requests, path)
		if len(*requests) > len(wantRequests) || path != wantRequests[len(*requests)-1] {
			return nil, fmt.Errorf("unexpected request %d to %s", len(*requests), path)
		}
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
		if path == streamPath {
			resp.Header.Set("Content-Type", "application/connect+proto")
			resp.Body = body
		} else {
			resp.Header.Set("Content-Type", "application/proto")
			resp.Body = io.NopCloser(bytes.NewReader(grant))
		}
		return resp, nil
	})
	client, err := New(Options{
		BaseURL:        "http://ownsand.test",
		APIKey:         "test-key",
		OrganizationID: "0192f4b6-7c3a-7def-8abc-0123456789ab",
		HTTPClient:     &http.Client{Transport: transport},
		Transport:      TransportRelay,
	})
	if err != nil {
		t.Fatal(err)
	}
	sandbox, err := client.Sandbox("", "0192f4b6-7c3a-7def-8abc-0123456789ac")
	if err != nil {
		t.Fatal(err)
	}
	return sandbox
}

// TestExecRelayElapsedDeadline checks that Exec and AttachExec discard a relay
// event that they receive after the caller's deadline passed, also while the
// context does not report an error yet.
func TestExecRelayElapsedDeadline(t *testing.T) {
	t.Parallel()
	for _, method := range []struct {
		name string
		path string
	}{
		{"Exec", ownsandv1connect.RelayServiceExecProcedure},
		{"AttachExec", ownsandv1connect.RelayServiceAttachExecProcedure},
	} {
		for _, tc := range []struct {
			name        string
			endAfter    int  // Number of frames read before the deadline passes. Zero keeps it live.
			cancel      bool // Also publish a cancellation at that point.
			wantOutput  int
			wantErr     error
			wantSuccess bool
		}{
			{name: "elapsed_second_stdout", endAfter: 4, wantOutput: 2, wantErr: context.DeadlineExceeded},
			{name: "elapsed_exit", endAfter: 5, wantOutput: 3, wantErr: context.DeadlineExceeded},
			{name: "canceled_exit", endAfter: 5, cancel: true, wantOutput: 3, wantErr: context.Canceled},
			{name: "live_deadline", wantOutput: 3, wantSuccess: true},
		} {
			t.Run(method.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				parent, cancel := context.WithCancel(t.Context())
				defer cancel()
				ctx := &elapsedDeadlineCtx{Context: parent}
				body := execRelayResponseBody(t, method.path, tc.endAfter, func() {
					ctx.elapse()
					if tc.cancel {
						cancel()
					}
				})
				var requests []string
				sandbox := relayElapsedClient(t, method.path, body, &requests)

				var output []string
				onEvent := func(ev ExecEvent) error {
					output = append(output, string(ev.Data))
					return nil
				}
				const execID = "0192f4b6-7c3a-7def-8abc-0123456789ad"
				var result *ExecResult
				var err error
				if method.path == ownsandv1connect.RelayServiceExecProcedure {
					result, err = sandbox.Exec(ctx, ExecParams{ExecID: execID, Command: []string{"fixture-command"}, OnEvent: onEvent})
				} else {
					result, err = sandbox.AttachExec(ctx, execID, AttachParams{OnEvent: onEvent})
				}

				if body.canceled != (tc.endAfter != 0) || !body.closed {
					t.Errorf("body deadline reached = %t, closed = %t", body.canceled, body.closed)
				}
				if len(requests) != 2 {
					t.Errorf("requests = %v, want one grant and one stream", requests)
				}
				// The first callback is the started event, which has no data.
				if want := []string{"", "first", "second"}[:tc.wantOutput]; !slices.Equal(output, want) {
					t.Errorf("output = %q, want %q", output, want)
				}
				if tc.wantSuccess {
					if err != nil || result == nil || result.Kind != ExecResultExited {
						t.Errorf("result = %+v, error = %v, want an exit result", result, err)
					}
				} else if result != nil || !errors.Is(err, tc.wantErr) {
					t.Errorf("result = %+v, error = %v, want nil result and %v", result, err, tc.wantErr)
				}
			})
		}
	}
}

// TestReadFileRelayElapsedDeadline checks that a relay read writes no byte and
// reports no success for an event that it receives after the caller's deadline
// passed, and keeps the bytes that it delivered before.
func TestReadFileRelayElapsedDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		secondChunk bool
		elapse      bool
		wantOffset  int64
		wantData    string
		wantErr     error
	}{
		{name: "elapsed_chunk", secondChunk: true, elapse: true, wantOffset: 4, wantData: "cd", wantErr: context.DeadlineExceeded},
		{name: "elapsed_end", elapse: true, wantOffset: 4, wantData: "cd", wantErr: context.DeadlineExceeded},
		{name: "live_deadline", secondChunk: true, wantOffset: 6, wantData: "cdef"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx := &elapsedDeadlineCtx{Context: parent}
			wire, cutoff := relayReadFixture(t, tc.secondChunk)
			body := &relayReadCancelBody{Reader: bytes.NewReader(wire), remainingAtCancel: len(wire) - cutoff}
			if tc.elapse {
				body.cancel = ctx.elapse
			}
			var requests []string
			sandbox := relayElapsedClient(t, ownsandv1connect.RelayServiceReadFileProcedure, body, &requests)

			var writer prefixWriter
			offset, err := sandbox.ReadFileFrom(ctx, FileReadParams{
				ReadID: "0192f4b6-7c3a-7def-8abc-0123456789ad",
				Path:   "/file",
				Offset: 2,
			}, &writer)
			if body.canceled != tc.elapse || !body.closed {
				t.Errorf("body deadline reached = %t, closed = %t", body.canceled, body.closed)
			}
			if len(requests) != 2 {
				t.Errorf("requests = %v, want one grant and one stream", requests)
			}
			if offset != tc.wantOffset || !errors.Is(err, tc.wantErr) {
				t.Errorf("ReadFileFrom = (%d, %v), want (%d, %v)", offset, err, tc.wantOffset, tc.wantErr)
			}
			if got := writer.buf.String(); got != tc.wantData {
				t.Errorf("delivered %q, want %q", got, tc.wantData)
			}
		})
	}
}

// TestCheckStreamFrameElapsedDeadline checks that an elapsed caller deadline
// takes precedence over an expired recovery window and does not pause the
// recovery clock for the discarded acceptance.
func TestCheckStreamFrameElapsedDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		window time.Duration
	}{
		{name: "open window", window: time.Hour},
		{name: "expired window", window: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := &elapsedDeadlineCtx{Context: t.Context()}
			ctx.elapse()
			rec := newRecovery(tc.window)
			rec.fail(errStall)
			err := rec.checkStreamFrame(ctx, true)
			if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errRecoveryDeadline) {
				t.Fatalf("error = %v, want context.DeadlineExceeded", err)
			}
			if rec.paused {
				t.Fatal("a discarded acceptance paused the recovery clock")
			}
		})
	}
}
