// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func chunkEvent(off int64, data string) *ownsandv1.FileReadEvent {
	return &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{
		Chunk: &ownsandv1.FileChunk{Offset: off, Data: []byte(data)},
	}}
}

// TestReadOpHandleEventChunkOffsets checks the chunk offset rules of a file
// read: resumed chunks that overlap the delivered bytes keep the overlap
// handling, and a negative or overflowing offset fails the read before any
// byte of the chunk reaches the writer.
func TestReadOpHandleEventChunkOffsets(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		next      int64
		off       int64
		data      string
		wantNext  int64
		wantWrite string
		wantErr   error
		// wantStop reports that handleEvent ends the attempt.
		wantStop bool
	}{
		{name: "chunk at the next offset", next: 4, off: 4, data: "efg", wantNext: 7, wantWrite: "efg"},
		{name: "partly overlapping chunk", next: 4, off: 2, data: "cdefg", wantNext: 7, wantWrite: "efg"},
		{name: "wholly overlapping chunk is dropped", next: 4, off: 0, data: "abcd", wantNext: 4},
		{name: "chunk that ends before the next offset is dropped", next: 4, off: 1, data: "bc", wantNext: 4},
		{name: "empty chunk at the next offset", next: 4, off: 4, data: "", wantNext: 4},
		{name: "gap", next: 4, off: 6, data: "gh", wantNext: 4, wantErr: errReadGap, wantStop: true},
		{name: "negative offset", next: 0, off: -5, data: "0123456789", wantNext: 0, wantErr: errReadInvalidOffset, wantStop: true},
		{name: "negative offset with a resumed read", next: 4, off: -1, data: "0123456789", wantNext: 4, wantErr: errReadInvalidOffset, wantStop: true},
		{name: "minimum offset", next: 0, off: math.MinInt64, data: "abc", wantNext: 0, wantErr: errReadInvalidOffset, wantStop: true},
		{name: "negative offset with empty data", next: 0, off: -1, data: "", wantNext: 0, wantErr: errReadInvalidOffset, wantStop: true},
		{name: "end offset overflows", next: 0, off: math.MaxInt64 - 2, data: "abc", wantNext: 0, wantErr: errReadInvalidOffset, wantStop: true},
		{name: "maximum offset with data", next: 0, off: math.MaxInt64, data: "a", wantNext: 0, wantErr: errReadInvalidOffset, wantStop: true},
		{name: "end offset overflows on a resumed read", next: math.MaxInt64 - 10, off: math.MaxInt64 - 2, data: "abc", wantNext: math.MaxInt64 - 10, wantErr: errReadInvalidOffset, wantStop: true},
		{name: "end offset at the maximum is valid", next: math.MaxInt64 - 3, off: math.MaxInt64 - 3, data: "abc", wantNext: math.MaxInt64, wantWrite: "abc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var w bytes.Buffer
			op := &readOp{w: &w, next: tc.next, rec: newRecovery(time.Minute)}
			var at readAttempt
			stop := op.handleEvent(chunkEvent(tc.off, tc.data), &at)
			if stop != tc.wantStop {
				t.Fatalf("handleEvent stop = %v, want %v", stop, tc.wantStop)
			}
			if tc.wantErr == nil {
				if at.err != nil {
					t.Fatalf("attempt error = %v, want none", at.err)
				}
			} else {
				if !errors.Is(at.err, tc.wantErr) {
					t.Fatalf("attempt error = %v, want %v", at.err, tc.wantErr)
				}
				if kind, _ := classify(context.Background(), at.err); kind != failTerminal {
					t.Fatalf("classify = %v, want failTerminal", kind)
				}
			}
			if got := w.String(); got != tc.wantWrite {
				t.Fatalf("writer got %q, want %q", got, tc.wantWrite)
			}
			if op.next != tc.wantNext {
				t.Fatalf("next = %d, want %d", op.next, tc.wantNext)
			}
		})
	}
}

// TestReadFileRejectsInvalidChunkOffsets checks on both transports that a
// chunk with a negative offset, or with an offset whose end overflows an int64,
// ends the read with a data path error, delivers no byte and is not retried.
func TestReadFileRejectsInvalidChunkOffsets(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		offset func(real int64) int64
	}{
		{name: "negative", offset: func(real int64) int64 { return real - 5 }},
		{name: "overflow", offset: func(int64) int64 { return math.MaxInt64 - 2 }},
	}
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		for _, tc := range cases {
			t.Run(tr.String()+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				cp := newFakeCP(t)
				cp.agent.readChunk = 10
				cp.agent.setFile("/f", randomBytes(t, 25))
				s := cp.handle(t, cp.client(t, tr))

				cp.agent.setMutateReadChunk(func(c *ownsandv1.FileChunk) { c.Offset = tc.offset(c.GetOffset()) })
				var out bytes.Buffer
				size, err := s.ReadFile(context.Background(), "/f", &out)
				var dp *DataPathError
				if !errors.As(err, &dp) {
					t.Fatalf("want a DataPathError, got %v", err)
				}
				if !errors.Is(err, errReadInvalidOffset) {
					t.Fatalf("error %v does not wrap errReadInvalidOffset", err)
				}
				if size != 0 || out.Len() != 0 {
					t.Fatalf("delivered %d bytes (returned %d), want none", out.Len(), size)
				}
				if n := len(cp.agent.readRequests()); n != 1 {
					t.Fatalf("%d read requests, want 1: an invalid offset must not retry", n)
				}

				cp.agent.setMutateReadChunk(nil)
				want := randomBytes(t, 25)
				cp.agent.setFile("/g", want)
				got, err := s.ReadFileBytes(context.Background(), "/g")
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("valid chunks after the failure: %d bytes, %v", len(got), err)
				}
			})
		}
	}
}
