// SPDX-License-Identifier: FSL-1.1-ALv2

package transcripts

import (
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
)

func TestReadReportsStoredRemainder(t *testing.T) {
	const large = 2 << 20
	for _, tc := range []struct {
		name string
		// Every flushed event is one chunk of its own.
		chunks, tail  int
		size          int
		after         uint64
		limit, events int
		more          bool
	}{
		{name: "last chunk ends a full page", chunks: 4, size: large, limit: 500, events: 4},
		{name: "event limit before a chunk", chunks: 4, size: large, limit: 2, events: 2, more: true},
		{name: "event limit at the last chunk", chunks: 4, size: large, limit: 4, events: 4},
		{name: "chunks below the byte limit", chunks: 3, size: large, limit: 500, events: 3},
		{name: "byte limit before a chunk", chunks: 5, size: large, limit: 500, events: 4, more: true},
		{name: "byte limit before the tail", chunks: 4, tail: 1, size: large, limit: 500, events: 4, more: true},
		{name: "after the chunks", chunks: 4, tail: 1, size: large, after: 4, limit: 500, events: 1},
		{name: "byte limit inside the tail", tail: 5, size: large, limit: 500, events: 4, more: true},
		{name: "last tail row ends a full page", tail: 4, size: large, limit: 500, events: 4},
		{name: "event limit inside the tail", tail: 3, size: 1, limit: 2, events: 2, more: true},
		{name: "whole tail", tail: 3, size: 1, limit: 500, events: 3},
		{name: "after the last event", chunks: 4, size: large, after: 4, limit: 500},
		{name: "no events", limit: 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := dbtest.New(t)
			ctx := t.Context()
			_, id := dbtest.Session(t, d)
			store := &memoryStore{objects: map[string][]byte{}}
			u := ChunkUploader{DB: d, Store: store}
			text := strings.Repeat("x", tc.size)
			insert := func(sequence int) {
				t.Helper()
				line, err := protojson.Marshal(&pb.TranscriptEvent{Sequence: uint64(sequence), Event: &pb.TranscriptEvent_AgentMessageChunk{
					AgentMessageChunk: &pb.ContentChunk{Content: &pb.ContentBlock{Block: &pb.ContentBlock_Text{Text: text}}}}})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := d.Pool.Exec(ctx, "INSERT INTO transcript_tail(session_id,sequence,event,size) VALUES ($1,$2,$3,$4)", id, sequence, line, len(line)); err != nil {
					t.Fatal(err)
				}
			}
			for i := range tc.chunks {
				insert(i + 1)
				// A small event does not reach FlushBytes, but Flush moves the
				// whole tail, so each call still writes one chunk.
				if _, err := u.Flush(ctx, id); err != nil {
					t.Fatal(err)
				}
			}
			for i := range tc.tail {
				insert(tc.chunks + i + 1)
			}
			events, more, err := (&Reader{DB: d, Store: store}).Read(ctx, id, tc.after, tc.limit)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, e := range events {
				got = append(got, fmt.Sprint(e.Sequence))
			}
			var want []string
			for i := range tc.events {
				want = append(want, fmt.Sprint(tc.after+uint64(i)+1))
			}
			if more != tc.more || strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("events %v, more %t; want %v, more %t", got, more, want, tc.more)
			}
		})
	}
}
