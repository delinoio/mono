// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"encoding/binary"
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

func TestExecRelayDeliveryCancel(t *testing.T) {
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
			cancelAfter int // Number of frames read before cancellation. Zero keeps the context live.
			wantOutput  int
		}{
			{name: "cancel_second_stdout", cancelAfter: 4, wantOutput: 2},
			{name: "cancel_exit", cancelAfter: 5, wantOutput: 3},
			{name: "live", wantOutput: 3},
		} {
			t.Run(method.name+"/"+tc.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				body := execRelayResponseBody(t, method.path, tc.cancelAfter, cancel)
				grant, err := proto.Marshal(&ownsandv1.AuthorizeRelayResponse{
					GrantId:   "test-grant",
					ExpiresIn: durationpb.New(time.Hour),
				})
				if err != nil {
					t.Fatal(err)
				}
				wantRequests := []string{ownsandv1connect.DataPathServiceAuthorizeRelayProcedure, method.path}
				var requests []string
				transport := relayReadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					if err := req.Body.Close(); err != nil {
						return nil, err
					}
					path := req.URL.Path
					requests = append(requests, path)
					if len(requests) > len(wantRequests) || path != wantRequests[len(requests)-1] {
						return nil, fmt.Errorf("unexpected request %d to %s", len(requests), path)
					}
					resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
					if path == method.path {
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
				type outputChunk struct {
					kind   ExecEventKind
					offset int64
					data   string
				}
				var output []outputChunk
				onEvent := func(ev ExecEvent) error {
					output = append(output, outputChunk{ev.Kind, ev.Offset, string(ev.Data)})
					return nil
				}
				const execID = "0192f4b6-7c3a-7def-8abc-0123456789ad"
				var result *ExecResult
				if method.path == ownsandv1connect.RelayServiceExecProcedure {
					result, err = sandbox.Exec(ctx, ExecParams{ExecID: execID, Command: []string{"fixture-command"}, OnEvent: onEvent})
				} else {
					result, err = sandbox.AttachExec(ctx, execID, AttachParams{OnEvent: onEvent})
				}

				wantCancel := tc.cancelAfter != 0
				if body.canceled != wantCancel || !body.closed {
					t.Errorf("body canceled = %t, closed = %t, want %t, true", body.canceled, body.closed, wantCancel)
				}
				if !slices.Equal(requests, wantRequests) {
					t.Errorf("requests = %v, want %v", requests, wantRequests)
				}
				// The relay stream orders events as accepted, started, output, result.
				wantOutput := []outputChunk{{ExecEventStarted, 0, ""}, {ExecEventStdout, 0, "first"}, {ExecEventStdout, 5, "second"}}
				if !slices.Equal(output, wantOutput[:tc.wantOutput]) {
					t.Errorf("output = %v, want %v", output, wantOutput[:tc.wantOutput])
				}
				if wantCancel {
					if ctx.Err() != context.Canceled || result != nil || err != ctx.Err() {
						t.Errorf("result = %+v, error = %v, context error = %v, want nil result and context.Canceled", result, err, ctx.Err())
					}
				} else if ctx.Err() != nil || err != nil || result == nil || result.Kind != ExecResultExited ||
					result.ExitCode == nil || *result.ExitCode != 0 || result.Incomplete {
					t.Errorf("result = %+v, error = %v, context error = %v, want a complete exit with code zero", result, err, ctx.Err())
				}
			})
		}
	}
}

func execRelayResponseBody(t *testing.T, path string, cancelAfter int, cancel context.CancelFunc) *relayReadCancelBody {
	t.Helper()
	events := []*ownsandv1.ExecEvent{
		{Event: &ownsandv1.ExecEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}},
		{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{}}},
		{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte("first")}}},
		{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 5, Data: []byte("second")}}},
		exitedEvent(0),
	}
	var wire []byte
	var cancelAt int
	for i, event := range events {
		var msg proto.Message
		if path == ownsandv1connect.RelayServiceExecProcedure {
			msg = &ownsandv1.ExecResponse{Event: event}
		} else {
			msg = &ownsandv1.AttachExecResponse{Event: event}
		}
		payload, err := proto.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		// A Connect envelope has one flag byte and four payload length bytes.
		wire = binary.BigEndian.AppendUint32(append(wire, 0), uint32(len(payload)))
		wire = append(wire, payload...)
		if i+1 == cancelAfter {
			cancelAt = len(wire)
		}
	}
	// End-of-stream envelope with empty Connect metadata and no error.
	wire = append(wire, 0x02, 0, 0, 0, 2, '{', '}')
	body := &relayReadCancelBody{Reader: bytes.NewReader(wire)}
	if cancelAfter != 0 {
		body.cancel = cancel
		body.remainingAtCancel = len(wire) - cancelAt
	}
	return body
}
