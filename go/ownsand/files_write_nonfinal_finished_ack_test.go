// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestFileWriteRejectsFinishedAckForChunkWithoutFinish checks that
// FileWrite.WriteChunk returns a data-path error when the agent acknowledges a
// chunk without finish as finished, keeps the path and the salt for a retry
// after the rejected first acknowledgement, and still accepts valid
// acknowledgements.
func TestFileWriteRejectsFinishedAckForChunkWithoutFinish(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			// Only the first acknowledgement claims a completion.
			cp.agent.mutateWriteReply = func(attempt int, res *ownsandv1.WriteFileResponse) {
				if attempt == 1 {
					res.Finished, res.SizeBytes = true, res.GetOffset()+res.GetLength()
				}
			}
			s := cp.handle(t, cp.client(t, tr))
			fw, err := s.OpenFileWrite(FileWriteParams{WriteID: mustID(t), Path: "/retry"})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if res, err := fw.WriteChunk(ctx, 0, []byte("ab")); err == nil || !strings.Contains(err.Error(), "without finish was acknowledged as finished") || res != nil {
				t.Fatalf("first WriteChunk = %v, %v; want a finished-acknowledgement error", res, err)
			}
			// A valid non-final acknowledgement still succeeds on the retry.
			if res, err := fw.WriteChunk(ctx, 0, []byte("ab")); err != nil || res.GetFinished() {
				t.Fatalf("retried WriteChunk = %v, %v", res, err)
			}
			// A valid final completion still succeeds.
			if res, err := fw.Finish(ctx, 2, []byte("cd"), 4, 0); err != nil || !res.GetFinished() || res.GetSizeBytes() != 4 {
				t.Fatalf("Finish = %v, %v", res, err)
			}
			reqs := cp.agent.writeRequests()
			if len(reqs) != 3 {
				t.Fatalf("got %d write requests, want 3", len(reqs))
			}
			for i, r := range reqs {
				hasFields := r.GetPath() == "/retry" && len(r.GetBindingSalt()) > 0
				onlyAbsent := r.GetPath() == "" && len(r.GetBindingSalt()) == 0
				if i < 2 && !hasFields {
					t.Fatalf("request %d lacks the path and the salt", i)
				}
				if i == 2 && !onlyAbsent {
					t.Fatalf("request %d after a valid acknowledgement carries the first-write fields", i)
				}
			}
			if !bytes.Equal(reqs[0].GetBindingSalt(), reqs[1].GetBindingSalt()) {
				t.Fatal("the retry changed the binding salt")
			}
		})
	}
}

// TestWriteFileRejectsFinishedAckForIntermediateChunk checks that WriteFile
// stops with a data-path error, without counting the chunk, when the agent
// acknowledges a chunk without finish as finished.
func TestWriteFileRejectsFinishedAckForIntermediateChunk(t *testing.T) {
	t.Parallel()
	const chunk = datapath.MaxFileChunkSize
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.mutateWriteReply = func(attempt int, res *ownsandv1.WriteFileResponse) {
				if attempt == 1 {
					res.Finished, res.SizeBytes = true, res.GetOffset()+res.GetLength()
				}
			}
			// Only the first attempt gets the bad acknowledgement, so the
			// attempt deadline must not expire before it arrives.
			c := cp.client(t, tr)
			c.timing.writeAttemptDeadline = fullChunkWriteAttemptDeadline
			s := cp.handle(t, c)
			var progress []int64
			n, err := s.WriteFile(context.Background(), "/w", bytes.NewReader(make([]byte, chunk+1)), WriteOptions{
				Mode:       0o644,
				OnProgress: func(n int64) { progress = append(progress, n) },
			})
			if err == nil || !strings.Contains(err.Error(), "without finish was acknowledged as finished") {
				t.Fatalf("WriteFile error = %v, want a finished-acknowledgement error", err)
			}
			if n != 0 || len(progress) != 0 {
				t.Fatalf("counted %d bytes and progress %v for the rejected chunk", n, progress)
			}
			if got := len(cp.agent.writeRequests()); got != 1 {
				t.Fatalf("got %d write requests, want 1", got)
			}
		})
	}
}
