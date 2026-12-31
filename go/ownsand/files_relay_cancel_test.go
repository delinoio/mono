// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

func TestReadFileRelayDeliveryCancel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		secondChunk bool
		cancel      bool
		wantOffset  int64
		wantData    string
		wantWrites  int
		wantErr     error
	}{
		{name: "cancel_chunk", secondChunk: true, cancel: true, wantOffset: 4, wantData: "cd", wantWrites: 1, wantErr: context.Canceled},
		{name: "cancel_end", cancel: true, wantOffset: 4, wantData: "cd", wantWrites: 1, wantErr: context.Canceled},
		{name: "live_chunk", secondChunk: true, wantOffset: 6, wantData: "cdef", wantWrites: 2},
		{name: "live_end", wantOffset: 4, wantData: "cd", wantWrites: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			wire, cancelAfter := relayReadFixture(t, tc.secondChunk)
			body := &relayReadCancelBody{Reader: bytes.NewReader(wire), remainingAtCancel: len(wire) - cancelAfter}
			if tc.cancel {
				body.cancel = cancel
			}
			grant, err := proto.Marshal(&ownsandv1.AuthorizeRelayResponse{
				GrantId:   "test-grant",
				ExpiresIn: durationpb.New(15 * time.Minute),
			})
			if err != nil {
				t.Fatal(err)
			}
			var grants, reads int
			transport := relayReadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
				switch req.URL.Path {
				case ownsandv1connect.DataPathServiceAuthorizeRelayProcedure:
					if err := req.Body.Close(); err != nil {
						return nil, err
					}
					grants++
					resp.Header.Set("Content-Type", "application/proto")
					resp.Body = io.NopCloser(bytes.NewReader(grant))
				case ownsandv1connect.RelayServiceReadFileProcedure:
					raw, err := io.ReadAll(req.Body)
					if err != nil {
						return nil, err
					}
					if err := req.Body.Close(); err != nil {
						return nil, err
					}
					// The request is a single Connect envelope: a flag byte, a
					// four-byte payload length, then the ReadFileRequest.
					if len(raw) < 5 {
						return nil, fmt.Errorf("short ReadFile request body: %d bytes", len(raw))
					}
					var readReq ownsandv1.ReadFileRequest
					if err := proto.Unmarshal(raw[5:], &readReq); err != nil {
						return nil, err
					}
					if readReq.GetOffset() != 2 || readReq.GetReadId() != "0192f4b6-7c3a-7def-8abc-0123456789ad" || readReq.GetPath() != "/file" {
						return nil, fmt.Errorf("ReadFile request = (read_id %q, path %q, offset %d), want (%q, %q, 2)",
							readReq.GetReadId(), readReq.GetPath(), readReq.GetOffset(), "0192f4b6-7c3a-7def-8abc-0123456789ad", "/file")
					}
					reads++
					if reads > 1 {
						return nil, fmt.Errorf("unexpected relay continuation")
					}
					resp.Header.Set("Content-Type", "application/connect+proto")
					resp.Body = body
				default:
					return nil, fmt.Errorf("unexpected request path: %s", req.URL.Path)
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
			var writer prefixWriter
			offset, err := sandbox.ReadFileFrom(ctx, FileReadParams{
				ReadID: "0192f4b6-7c3a-7def-8abc-0123456789ad",
				Path:   "/file",
				Offset: 2,
			}, &writer)
			if body.canceled != tc.cancel || !body.closed {
				t.Errorf("response body canceled = %t, closed = %t, want %t, true", body.canceled, body.closed, tc.cancel)
			}
			if grants != 1 || reads != 1 {
				t.Errorf("got %d grant requests and %d relay reads, want 1 each", grants, reads)
			}
			if offset != tc.wantOffset || err != tc.wantErr {
				t.Errorf("ReadFileFrom = (%d, %v), want (%d, %v)", offset, err, tc.wantOffset, tc.wantErr)
			}
			if got := writer.buf.String(); got != tc.wantData || writer.calls != tc.wantWrites {
				t.Errorf("delivered %q in %d writes, want %q in %d writes", got, writer.calls, tc.wantData, tc.wantWrites)
			}
		})
	}
}

func relayReadFixture(t *testing.T, secondChunk bool) (wire []byte, cancelAfter int) {
	t.Helper()
	events := []*ownsandv1.FileReadEvent{
		{Event: &ownsandv1.FileReadEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}},
		{Event: &ownsandv1.FileReadEvent_Chunk{Chunk: &ownsandv1.FileChunk{Offset: 2, Data: []byte("cd")}}},
	}
	size := int64(4)
	if secondChunk {
		events = append(events, &ownsandv1.FileReadEvent{
			Event: &ownsandv1.FileReadEvent_Chunk{Chunk: &ownsandv1.FileChunk{Offset: 4, Data: []byte("ef")}},
		})
		size = 6
	}
	events = append(events, &ownsandv1.FileReadEvent{
		Event: &ownsandv1.FileReadEvent_End{End: &ownsandv1.FileReadEnd{SizeBytes: size}},
	})
	for i, event := range events {
		payload, err := proto.Marshal(&ownsandv1.ReadFileResponse{Event: event})
		if err != nil {
			t.Fatal(err)
		}
		// Each Connect envelope starts with a flag byte and a four-byte payload length.
		wire = binary.BigEndian.AppendUint32(append(wire, 0), uint32(len(payload)))
		wire = append(wire, payload...)
		if i == 2 {
			cancelAfter = len(wire)
		}
	}
	// End-of-stream envelope with empty Connect metadata and no error.
	wire = append(wire, 0x02, 0, 0, 0, 2, '{', '}')
	return wire, cancelAfter
}

type relayReadRoundTripFunc func(*http.Request) (*http.Response, error)

func (f relayReadRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type relayReadCancelBody struct {
	*bytes.Reader
	remainingAtCancel int
	cancel            context.CancelFunc
	canceled          bool
	closed            bool
}

func (b *relayReadCancelBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	// Cancel after filling the last payload read for the selected event.
	// Connect still receives these bytes successfully.
	if b.cancel != nil && !b.canceled && n > 0 && err == nil && b.Len() == b.remainingAtCancel {
		b.canceled = true
		b.cancel()
	}
	return n, err
}

func (b *relayReadCancelBody) Close() error {
	b.closed = true
	return nil
}

// relayWriteCancelBody serves a relay write acknowledgement and, when cancel
// is set, cancels the caller's context as it returns the last byte, so the
// acknowledgement is complete when the caller's context ends.
type relayWriteCancelBody struct {
	io.Reader
	cancel context.CancelFunc
}

func (b *relayWriteCancelBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if b.cancel != nil && (err == io.EOF || n == len(p)) {
		b.cancel()
		b.cancel = nil
	}
	return n, err
}

func (b *relayWriteCancelBody) Close() error { return nil }

func TestWriteChunkRelayLateAckAfterCancel(t *testing.T) {
	t.Parallel()
	const writeID = "0192f4b6-7c3a-7def-8abc-0123456789ad"
	for _, tc := range []struct {
		name            string
		cancelBefore    bool
		cancelOnCall    int // 1-based relay write call whose acknowledgement arrives after cancellation; 0 for none
		finish          bool
		invalidID       bool
		wrongFinishSize bool
		wantAcked       int
		wantErr         error
		wantWrites      int
		wantResOffset   int64 // expected offset of the response returned with wantErr; -1 when there is no response
		wantFinished    bool
	}{
		{name: "canceled_before_send", cancelBefore: true, wantErr: context.Canceled, wantWrites: 0, wantResOffset: -1},
		{name: "cancel_first_chunk", cancelOnCall: 1, wantErr: context.Canceled, wantWrites: 1, wantResOffset: 0},
		{name: "cancel_after_acknowledged_chunk", cancelOnCall: 2, wantAcked: 1, wantErr: context.Canceled, wantWrites: 2, wantResOffset: 2},
		{name: "cancel_finish", cancelOnCall: 1, finish: true, wantErr: context.Canceled, wantWrites: 1, wantResOffset: 0, wantFinished: true},
		{name: "cancel_invalid_id", cancelOnCall: 1, invalidID: true, wantErr: context.Canceled, wantWrites: 1, wantResOffset: -1},
		{name: "cancel_wrong_finish_size", cancelOnCall: 1, finish: true, wrongFinishSize: true, wantErr: context.Canceled, wantWrites: 1, wantResOffset: -1},
		{name: "live", wantAcked: 2, wantWrites: 2, wantResOffset: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			grant, err := proto.Marshal(&ownsandv1.AuthorizeRelayResponse{
				GrantId:   "test-grant",
				ExpiresIn: durationpb.New(15 * time.Minute),
			})
			if err != nil {
				t.Fatal(err)
			}
			var writes int
			transport := relayReadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if err := req.Body.Close(); err != nil {
					return nil, err
				}
				resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
				resp.Header.Set("Content-Type", "application/proto")
				switch req.URL.Path {
				case ownsandv1connect.DataPathServiceAuthorizeRelayProcedure:
					resp.Body = io.NopCloser(bytes.NewReader(grant))
				case ownsandv1connect.RelayServiceWriteFileProcedure:
					writes++
					if writes > tc.wantWrites {
						return nil, fmt.Errorf("unexpected relay write retry")
					}
					ackID := writeID
					if tc.invalidID {
						ackID = "0192f4b6-7c3a-7def-8abc-0123456789ae"
					}
					ackMsg := &ownsandv1.WriteFileResponse{
						WriteId: ackID,
						Offset:  int64(writes-1) * 2,
						Length:  2,
					}
					if tc.finish {
						sizeBytes := int64(2)
						if tc.wrongFinishSize {
							sizeBytes = 3
						}
						ackMsg.Finished, ackMsg.SizeBytes = true, sizeBytes
					}
					ack, err := proto.Marshal(ackMsg)
					if err != nil {
						return nil, err
					}
					body := &relayWriteCancelBody{Reader: bytes.NewReader(ack)}
					if writes == tc.cancelOnCall {
						body.cancel = cancel
					}
					resp.Body = body
				default:
					return nil, fmt.Errorf("unexpected request path: %s", req.URL.Path)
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
			fw, err := sandbox.OpenFileWrite(FileWriteParams{WriteID: writeID, Path: "/file"})
			if err != nil {
				t.Fatal(err)
			}
			if tc.cancelBefore {
				cancel()
			}
			calls := 2
			if tc.finish {
				calls = 1
			}
			acked := 0
			var lastRes *ownsandv1.WriteFileResponse
			var lastErr error
			for i := range calls {
				var res *ownsandv1.WriteFileResponse
				var err error
				wantOffset := int64(i) * 2
				if tc.finish {
					wantOffset = 0
					res, err = fw.Finish(ctx, 0, []byte("ab"), 2, 0o644)
				} else {
					res, err = fw.WriteChunk(ctx, wantOffset, []byte("ab"))
				}
				if err != nil {
					lastRes, lastErr = res, err
					break
				}
				if res.GetOffset() != wantOffset || res.GetLength() != 2 || res.GetFinished() != tc.finish || (tc.finish && res.GetSizeBytes() != 2) {
					t.Fatalf("call %d acknowledged %v", i, res)
				}
				acked++
			}
			if acked != tc.wantAcked || lastErr != tc.wantErr {
				t.Errorf("acknowledged %d chunks, error %v; want %d, %v", acked, lastErr, tc.wantAcked, tc.wantErr)
			}
			if tc.wantErr != nil {
				if tc.wantResOffset < 0 {
					if lastRes != nil {
						t.Errorf("got response %v with %v, want no response", lastRes, tc.wantErr)
					}
				} else if lastRes == nil || lastRes.GetOffset() != tc.wantResOffset || lastRes.GetLength() != 2 || lastRes.GetFinished() != tc.wantFinished || (tc.wantFinished && lastRes.GetSizeBytes() != 2) {
					t.Errorf("response with %v = %v, want offset %d length 2 finished %t", tc.wantErr, lastRes, tc.wantResOffset, tc.wantFinished)
				}
			}
			if writes != tc.wantWrites {
				t.Errorf("got %d relay writes, want %d (no retry after cancellation)", writes, tc.wantWrites)
			}
		})
	}
}
