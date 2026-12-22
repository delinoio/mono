// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"
)

// commitFaultSession is a fake dedicated session behind a
// sessionCommitFaultConn. Every COMMIT it receives gets one canned
// CommandComplete and ReadyForQuery response.
type commitFaultSession struct {
	conn     *sessionCommitFaultConn
	response []byte
}

func newCommitFaultSession(t *testing.T, spec *SessionCommitFault, commits int) *commitFaultSession {
	t.Helper()
	commit, err := (&pgproto3.Query{String: "commit"}).Encode(nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := (&pgproto3.CommandComplete{CommandTag: []byte("COMMIT")}).Encode(nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err = (&pgproto3.ReadyForQuery{TxStatus: 'I'}).Encode(response)
	if err != nil {
		t.Fatal(err)
	}
	return &commitFaultSession{
		conn: &sessionCommitFaultConn{
			reader: bytes.NewReader(bytes.Repeat(response, commits)),
			writer: io.Discard,
			commit: commit,
			spec:   spec,
		},
		response: response,
	}
}

// commit sends one COMMIT and reports whether its response was dropped.
func (s *commitFaultSession) commit(t *testing.T) (dropped bool) {
	t.Helper()
	if _, err := s.conn.Write(s.conn.commit); err != nil {
		t.Errorf("write COMMIT: %v", err)
		return false
	}
	buf := make([]byte, len(s.response))
	n, err := s.conn.Read(buf)
	switch {
	case errors.Is(err, io.EOF):
		return true
	case err != nil:
		t.Errorf("read COMMIT response: %v", err)
		return false
	case !bytes.Equal(buf[:n], s.response):
		t.Errorf("COMMIT response = %x, want %x", buf[:n], s.response)
	}
	return false
}

func TestSessionCommitFaultFiresOnceAcrossSequentialSessions(t *testing.T) {
	t.Parallel()
	spec := &SessionCommitFault{Nth: 2}
	first := newCommitFaultSession(t, spec, 2)
	second := newCommitFaultSession(t, spec, 2)

	if first.commit(t) {
		t.Fatal("first COMMIT of the first session was dropped, want the second")
	}
	if !first.commit(t) {
		t.Fatal("second COMMIT of the first session was not dropped")
	}
	if first.conn.commits != 2 {
		t.Fatalf("first session counted %d COMMITs, want 2", first.conn.commits)
	}
	if !spec.dropped.Load() {
		t.Fatal("dropped was not set after the response was dropped")
	}

	for i := 1; i <= 2; i++ {
		if second.commit(t) {
			t.Fatalf("COMMIT %d of the second session was dropped after the fault fired", i)
		}
	}
	if got := spec.Acknowledged.Load(); got != 1 {
		t.Fatalf("Acknowledged = %d, want 1", got)
	}
}

func TestSessionCommitFaultFiresOnceAcrossConcurrentSessions(t *testing.T) {
	t.Parallel()
	const sessions = 16
	spec := &SessionCommitFault{Nth: 2}
	all := make([]*commitFaultSession, sessions)
	for i := range all {
		all[i] = newCommitFaultSession(t, spec, 2)
	}

	var (
		firstDone sync.WaitGroup
		gate      = make(chan struct{})
		finished  sync.WaitGroup
		drops     atomic.Int32
	)
	firstDone.Add(sessions)
	finished.Add(sessions)
	for _, s := range all {
		go func() {
			defer finished.Done()
			if s.commit(t) {
				drops.Add(1)
			}
			firstDone.Done()
			// Hold every session at its second COMMIT so that all of them
			// select it at the same time.
			<-gate
			if s.commit(t) {
				drops.Add(1)
			}
		}()
	}
	firstDone.Wait()
	close(gate)
	finished.Wait()

	if got := drops.Load(); got != 1 {
		t.Fatalf("dropped responses = %d, want 1", got)
	}
	if got := spec.Acknowledged.Load(); got != 1 {
		t.Fatalf("Acknowledged = %d, want 1", got)
	}
}

func TestSessionCommitFaultAfterStatementFiresOnceAcrossSessions(t *testing.T) {
	t.Parallel()
	spec := &SessionCommitFault{AfterStatement: "delete from organizations"}
	sessions := []*commitFaultSession{
		newCommitFaultSession(t, spec, 1),
		newCommitFaultSession(t, spec, 1),
	}
	for _, s := range sessions {
		if _, err := s.conn.Write([]byte("Q delete from organizations\x00")); err != nil {
			t.Fatal(err)
		}
	}

	if !sessions[0].commit(t) {
		t.Fatal("COMMIT after the statement was not dropped on the first session")
	}
	if sessions[1].commit(t) {
		t.Fatal("COMMIT after the statement was dropped on the second session")
	}
	if got := spec.Acknowledged.Load(); got != 1 {
		t.Fatalf("Acknowledged = %d, want 1", got)
	}
}

func TestSessionCommitFaultKeepsFailLaterSessionsTrigger(t *testing.T) {
	t.Parallel()
	spec := &SessionCommitFault{Nth: 1, FailLaterSessions: true}
	if spec.dropped.Load() {
		t.Fatal("dropped is set before any COMMIT")
	}
	s := newCommitFaultSession(t, spec, 1)
	if _, err := s.conn.Write(s.conn.commit); err != nil {
		t.Fatal(err)
	}
	if spec.dropped.Load() {
		t.Fatal("dropped is set before the response is dropped")
	}
	if !s.commitResponseDropped(t) {
		t.Fatal("response was not dropped")
	}
	if !spec.dropped.Load() {
		t.Fatal("dropped is not set after the response is dropped, later sessions would not fail")
	}
}

// commitResponseDropped reads the response of a COMMIT that was already
// written.
func (s *commitFaultSession) commitResponseDropped(t *testing.T) bool {
	t.Helper()
	_, err := s.conn.Read(make([]byte, len(s.response)))
	return errors.Is(err, io.EOF)
}

// encodeBackend encodes backend messages into one byte stream.
func encodeBackend(t *testing.T, msgs ...pgproto3.BackendMessage) []byte {
	t.Helper()
	var out []byte
	for _, m := range msgs {
		var err error
		if out, err = m.Encode(out); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// chunkReader returns at most size bytes per Read, so a message arrives in
// several reads.
type chunkReader struct {
	data []byte
	size int
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := min(len(p), r.size, len(r.data))
	copy(p, r.data[:n])
	r.data = r.data[n:]
	return n, nil
}

func TestSessionCommitFaultRecognizesCommitReplyAfterNotices(t *testing.T) {
	t.Parallel()
	notice := &pgproto3.NoticeResponse{Severity: "NOTICE", Message: "ordinary notice"}
	commitComplete := &pgproto3.CommandComplete{CommandTag: []byte("COMMIT")}
	ready := &pgproto3.ReadyForQuery{TxStatus: 'I'}

	replies := []struct {
		name string
		msgs []pgproto3.BackendMessage
	}{
		{name: "immediate COMMIT", msgs: []pgproto3.BackendMessage{commitComplete, ready}},
		{name: "notice then COMMIT", msgs: []pgproto3.BackendMessage{notice, commitComplete, ready}},
		{name: "two notices then COMMIT", msgs: []pgproto3.BackendMessage{notice, notice, commitComplete, ready}},
	}
	selectors := []struct {
		name string
		spec func() *SessionCommitFault
		// prepare sends the statements that select the COMMIT.
		prepare func(t *testing.T, c *sessionCommitFaultConn)
	}{
		{
			name: "Nth",
			spec: func() *SessionCommitFault { return &SessionCommitFault{Nth: 1} },
		},
		{
			name: "AfterStatement",
			spec: func() *SessionCommitFault { return &SessionCommitFault{AfterStatement: "delete from organizations"} },
			prepare: func(t *testing.T, c *sessionCommitFaultConn) {
				if _, err := c.Write([]byte("Q delete from organizations\x00")); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	reads := []struct {
		name string
		size int
	}{
		{name: "combined reads", size: 1 << 16},
		{name: "split reads", size: 3},
	}

	for _, sel := range selectors {
		for _, reply := range replies {
			for _, read := range reads {
				for _, failLater := range []bool{true, false} {
					t.Run(fmt.Sprintf("%s/%s/%s/FailLaterSessions=%t", sel.name, reply.name, read.name, failLater), func(t *testing.T) {
						t.Parallel()
						spec := sel.spec()
						spec.FailLaterSessions = failLater
						conn := newSessionCommitFaultConn(
							&chunkReader{data: encodeBackend(t, reply.msgs...), size: read.size},
							io.Discard, commitBytes(t), spec)
						if sel.prepare != nil {
							sel.prepare(t, conn)
						}
						if _, err := conn.Write(conn.commit); err != nil {
							t.Fatal(err)
						}
						if _, err := conn.Read(make([]byte, 64)); !errors.Is(err, io.EOF) {
							t.Fatalf("Read error = %v, want io.EOF", err)
						}
						if got := spec.Acknowledged.Load(); got != 1 {
							t.Fatalf("Acknowledged = %d, want 1", got)
						}
						if !spec.dropped.Load() {
							t.Fatal("dropped is not set after the acknowledged COMMIT")
						}

						// A dedicated session opened after the drop.
						later := newSessionCommitFaultConn(
							bytes.NewReader([]byte("later")), io.Discard, commitBytes(t), spec)
						_, writeErr := later.Write([]byte("select 1"))
						buf := make([]byte, 5)
						n, readErr := later.Read(buf)
						if failLater {
							if !errors.Is(writeErr, io.ErrClosedPipe) || !errors.Is(readErr, io.ErrClosedPipe) {
								t.Fatalf("later session write/read errors = %v / %v, want io.ErrClosedPipe", writeErr, readErr)
							}
							return
						}
						if writeErr != nil || readErr != nil || string(buf[:n]) != "later" {
							t.Fatalf("later session write/read = %v / %v / %q, want a normal read", writeErr, readErr, buf[:n])
						}
						if got := spec.Acknowledged.Load(); got != 1 {
							t.Fatalf("Acknowledged after the later session = %d, want 1", got)
						}
					})
				}
			}
		}
	}
}

func commitBytes(t *testing.T) []byte {
	t.Helper()
	commit, err := (&pgproto3.Query{String: "commit"}).Encode(nil)
	if err != nil {
		t.Fatal(err)
	}
	return commit
}

func TestSessionCommitFaultKeepsSuccessStateUnsetWithoutCommitReply(t *testing.T) {
	t.Parallel()
	notice := &pgproto3.NoticeResponse{Severity: "NOTICE", Message: "ordinary notice"}
	cases := []struct {
		name string
		data []byte
		// wantEOF is true when the fixture drops the response with the
		// usual EOF; otherwise the input error is returned as is.
		wantEOF bool
	}{
		{
			name:    "notice then ROLLBACK result",
			data:    encodeBackend(t, notice, &pgproto3.CommandComplete{CommandTag: []byte("ROLLBACK")}, &pgproto3.ReadyForQuery{TxStatus: 'I'}),
			wantEOF: true,
		},
		{
			name:    "notice then error response",
			data:    encodeBackend(t, notice, &pgproto3.ErrorResponse{Severity: "ERROR", Code: "40001", Message: "serialization failure"}),
			wantEOF: true,
		},
		{name: "notice then end of input", data: encodeBackend(t, notice)},
		{name: "notice then partial message", data: encodeBackend(t, notice, &pgproto3.CommandComplete{CommandTag: []byte("COMMIT")})[:len(encodeBackend(t, notice))+3]},
		{name: "only notices", data: encodeBackend(t, notice, notice)},
	}
	selectors := map[string]*SessionCommitFault{
		"Nth":            {Nth: 1, FailLaterSessions: true},
		"AfterStatement": {AfterStatement: "delete from organizations", FailLaterSessions: true},
	}

	for selName, template := range selectors {
		for _, tc := range cases {
			t.Run(selName+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				spec := &SessionCommitFault{Nth: template.Nth, AfterStatement: template.AfterStatement, FailLaterSessions: true}
				conn := newSessionCommitFaultConn(bytes.NewReader(tc.data), io.Discard, commitBytes(t), spec)
				if spec.AfterStatement != "" {
					if _, err := conn.Write([]byte("Q delete from organizations\x00")); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := conn.Write(conn.commit); err != nil {
					t.Fatal(err)
				}
				_, err := conn.Read(make([]byte, 64))
				if err == nil {
					t.Fatal("Read returned no error for a dropped response")
				}
				if tc.wantEOF && !errors.Is(err, io.EOF) {
					t.Fatalf("Read error = %v, want io.EOF", err)
				}
				if got := spec.Acknowledged.Load(); got != 0 {
					t.Fatalf("Acknowledged = %d, want 0", got)
				}
				if spec.dropped.Load() {
					t.Fatal("dropped is set without an acknowledged COMMIT")
				}
				later := newSessionCommitFaultConn(bytes.NewReader([]byte("later")), io.Discard, commitBytes(t), spec)
				if later.broken {
					t.Fatal("a later session is broken although no COMMIT was acknowledged")
				}
			})
		}
	}
}
