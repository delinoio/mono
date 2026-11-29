// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

type heldFileWriter struct {
	bytes.Buffer
	entered chan struct{}
	release <-chan struct{}
}

func (w *heldFileWriter) Write(p []byte) (int, error) {
	if w.Len() == 0 {
		close(w.entered)
		<-w.release
	}
	return w.Buffer.Write(p)
}

type peerFileClosure struct {
	name   string
	before func(*testing.T, *Sandbox, context.CancelFunc)
	err    error
}

func peerFileClosures() []peerFileClosure {
	cases := []peerFileClosure{{name: "Open"}}
	for _, cc := range closeCases {
		cases = append(cases,
			peerFileClosure{name: cc.name, err: errHandleClosed, before: func(t *testing.T, s *Sandbox, _ context.CancelFunc) {
				cc.close(t, s)
			}},
			peerFileClosure{name: cc.name + "WithCallerCancellation", err: context.Canceled, before: func(t *testing.T, s *Sandbox, cancel context.CancelFunc) {
				cc.close(t, s)
				cancel()
			}},
		)
	}
	return cases
}

type peerFileResult struct {
	size int64
	ack  *ownsandv1.WriteFileResponse
	err  error
}

func waitPeerFileResult(t *testing.T, result <-chan peerFileResult) peerFileResult {
	t.Helper()
	select {
	case r := <-result:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("file operation did not return")
		return peerFileResult{}
	}
}

func waitForPeerFileQueue(t *testing.T, sess *p2pSession, streamID uint64, frames int) {
	t.Helper()
	if sess == nil {
		t.Fatal("no installed peer session")
	}
	waitFor(t, "file replies queued on the peer stream", func() bool {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		st := sess.streams[streamID]
		return st != nil && len(st.ch) == frames
	})
}

func requirePeerFilesWithoutRelay(t *testing.T, s *Sandbox, cp *fakeCP) {
	t.Helper()
	if tr, auth, reads, writes := s.Transport(), len(cp.authRequests()), cp.relayCount("ReadFile"), cp.relayCount("WriteFile"); tr != p2pTransport || auth != 0 || reads != 0 || writes != 0 {
		t.Fatalf("transport = %v, AuthorizeRelay = %d, relay reads = %d, relay writes = %d", tr, auth, reads, writes)
	}
}

func TestPeerReadFileCloseQueued(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportAuto, TransportPeerToPeer} {
		for _, cc := range peerFileClosures() {
			for _, tt := range []struct{ name, data string }{{"EndOnly", "a"}, {"ChunkAndEnd", "ab"}} {
				t.Run(tr.String()+"/"+cc.name+"/"+tt.name, func(t *testing.T) {
					cp := newFakeCP(t)
					cp.agent.readChunk = 1
					cp.agent.setFile("/f", []byte(tt.data))
					s := cp.handle(t, cp.client(t, tr))
					want := tt.data
					if cc.before != nil {
						want = "a"
					}
					checkQueuedPeerRead(t, s, cp, len(tt.data), false, cc, want)
				})
			}
		}
		t.Run(tr.String()+"/SessionEnd", func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.readChunk = 1
			cp.agent.setFile("/f", []byte("abc"))
			cp.p2pScript = func(n int) p2pAction {
				if n == 1 {
					return p2pAction{endAfter: 2, reason: ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED}
				}
				return p2pAction{}
			}
			s := cp.handle(t, cp.client(t, tr))
			checkQueuedPeerRead(t, s, cp, 1, true, peerFileClosure{}, "abc")
			checkReadRequests(t, cp, []int64{0, 2})
			t.Log("open handle drained the second byte and resumed at offset 2")
		})
	}
}

func checkQueuedPeerRead(t *testing.T, s *Sandbox, cp *fakeCP, pending int, sessionEnd bool, cc peerFileClosure, want string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	w := &heldFileWriter{entered: make(chan struct{}), release: release}
	result := make(chan peerFileResult, 1)
	go func() {
		n, err := s.ReadFile(ctx, "/f", w)
		result <- peerFileResult{size: n, err: err}
	}()
	select {
	case <-w.entered:
	case r := <-result:
		t.Fatalf("ReadFile returned before the first writer call: %+v", r)
	case <-time.After(10 * time.Second):
		t.Fatal("first peer chunk did not reach the writer")
	}
	sess := s.installedSession()
	waitForPeerFileQueue(t, sess, 1, pending)
	if sessionEnd {
		waitFor(t, "session-end frame processed", closed(sess.done))
	}
	if cc.before != nil {
		cc.before(t, s, cancel)
	}
	resume()
	r := waitPeerFileResult(t, result)
	if r.size != int64(len(want)) || r.err != cc.err || w.String() != want {
		t.Fatalf("ReadFile = (%d, %v), output = %q, want (%d, %v), output = %q", r.size, r.err, w.String(), len(want), cc.err, want)
	}
	requirePeerFilesWithoutRelay(t, s, cp)
	t.Logf("queued replies: %d, delivered bytes: %d, error: %v, relay calls: 0", pending, r.size, r.err)
}

// holdPeerWriteReply pauses the send just before it returns to the receiver.
// Borrow its turn token before it sends the single-message request. The real
// peer can reply, but the send's deferred release waits for the token to return.
func holdPeerWriteReply(t *testing.T, sess *p2pSession, streamID uint64) func() {
	t.Helper()
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	t.Cleanup(resume)
	amount := sess.bufferedAmount
	sess.bufferedAmount = func() uint64 {
		sess.mu.Lock()
		id := sess.nextID
		sess.mu.Unlock()
		if id != streamID {
			return amount()
		}
		<-sess.sendTurn
		go func() {
			<-release
			sess.sendTurn <- struct{}{}
		}()
		return 0
	}
	return resume
}

func TestPeerWriteFileCloseQueued(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportAuto, TransportPeerToPeer} {
		for _, cc := range peerFileClosures() {
			for _, operation := range []string{"WriteChunk", "Finish", "WriteFile"} {
				t.Run(tr.String()+"/"+cc.name+"/"+operation, func(t *testing.T) {
					checkQueuedPeerWrite(t, tr, cc, operation)
				})
			}
		}
	}
}

func checkQueuedPeerWrite(t *testing.T, tr Transport, cc peerFileClosure, operation string) {
	t.Helper()
	cp := newFakeCP(t)
	c := cp.client(t, tr)
	c.timing.writeAttemptDeadline = fullChunkWriteAttemptDeadline
	s := cp.handle(t, c)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sess, err := s.dp.route(ctx)
	if err != nil || sess == nil {
		t.Fatalf("open peer session: %v", err)
	}
	streamID := uint64(1)
	if operation == "WriteFile" {
		streamID = 2
	}
	resume := holdPeerWriteReply(t, sess, streamID)
	defer resume()
	result := make(chan peerFileResult, 1)
	var progress []int64
	go func() {
		r := peerFileResult{}
		if operation == "WriteFile" {
			data := bytes.Repeat([]byte("a"), datapath.MaxFileChunkSize+1)
			r.size, r.err = s.WriteFile(ctx, "/f", bytes.NewReader(data), WriteOptions{OnProgress: func(n int64) {
				progress = append(progress, n)
			}})
		} else {
			fw, err := s.OpenFileWrite(FileWriteParams{Path: "/f", WriteID: mustID(t)})
			switch {
			case err != nil:
				r.err = err
			case operation == "Finish":
				r.ack, r.err = fw.Finish(ctx, 0, []byte("a"), 1, 0)
			default:
				r.ack, r.err = fw.WriteChunk(ctx, 0, []byte("a"))
			}
		}
		result <- r
	}()
	waitForPeerFileQueue(t, sess, streamID, 1)
	if cc.before != nil {
		cc.before(t, s, cancel)
	}
	resume()
	r := waitPeerFileResult(t, result)
	if r.err != cc.err {
		t.Fatalf("%s = %+v, want error %v", operation, r, cc.err)
	}
	if operation == "WriteFile" {
		want := []int64{datapath.MaxFileChunkSize}
		if cc.err == nil {
			want = append(want, datapath.MaxFileChunkSize+1)
		}
		if r.size != want[len(want)-1] || !slices.Equal(progress, want) {
			t.Fatalf("WriteFile acknowledged %d bytes, progress = %v, want %v", r.size, progress, want)
		}
	} else if cc.err != nil {
		if r.ack != nil {
			t.Fatalf("%s returned an acknowledgement after closure: %v", operation, r.ack)
		}
	} else {
		reqs := cp.agent.writeRequests()
		if len(reqs) != 1 || r.ack.GetWriteId() != reqs[0].GetWriteId() || r.ack.GetOffset() != 0 || r.ack.GetLength() != 1 ||
			r.ack.GetFinished() != (operation == "Finish") || (operation == "Finish" && r.ack.GetSizeBytes() != 1) {
			t.Fatalf("%s returned an invalid acknowledgement: %v", operation, r.ack)
		}
	}
	requirePeerFilesWithoutRelay(t, s, cp)
	t.Logf("queued acknowledgement: 1, returned acknowledgement: %v, acknowledged bytes: %d, error: %v, relay calls: 0", r.ack != nil, r.size, r.err)
}
