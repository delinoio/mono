// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"bytes"
	"errors"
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
