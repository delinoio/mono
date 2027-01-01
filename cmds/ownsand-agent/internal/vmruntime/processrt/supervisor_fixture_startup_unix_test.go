// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// decodeSupervisorStartupReply decodes the supervisor's startup reply from
// replyRead and returns the helper PID. done closes after the fixture
// supervisor returns, and startupErr returns the error that it stored before
// returning.
//
// A plain io.EOF is what an empty reply pipe yields, and it is also how a
// startup failure appears because the fixture stores that error instead of
// writing a reply. Only then wait for done and report the stored error with
// the reply and decode context. A malformed reply, an invalid PID or any other
// read error returns without waiting on a writer that may still be live.
func decodeSupervisorStartupReply(replyRead io.Reader, done <-chan struct{}, startupErr func() error) (int, error) {
	var reply supervisorReply
	err := json.NewDecoder(replyRead).Decode(&reply)
	if errors.Is(err, io.EOF) {
		<-done
		if stored := startupErr(); stored != nil {
			return 0, fmt.Errorf("supervisor startup reply = %+v, err = %v; supervisor startup error: %w", reply, err, stored)
		}
	}
	if err != nil {
		return 0, fmt.Errorf("supervisor startup reply = %+v, err = %w; want a helper PID", reply, err)
	}
	if reply.PID <= 0 {
		return 0, fmt.Errorf("supervisor startup reply = %+v, err = %v; want a helper PID", reply, err)
	}
	return reply.PID, nil
}

// eofSignalingReader reports when the wrapped pipe reader returns io.EOF.
type eofSignalingReader struct {
	r    io.Reader
	seen chan struct{}
	once sync.Once
}

func (r *eofSignalingReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if errors.Is(err, io.EOF) {
		r.once.Do(func() { close(r.seen) })
	}
	return n, err
}

type startupReplyResult struct {
	pid int
	err error
}

// TestDecodeSupervisorStartupReplyReportsStoredError checks that a startup
// failure, which closes the reply pipe without writing a reply, waits for the
// fixture to complete and reports the stored startup error.
func TestDecodeSupervisorStartupReplyReportsStoredError(t *testing.T) {
	t.Parallel()
	replyRead, replyWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer replyRead.Close()
	if err := replyWrite.Close(); err != nil {
		t.Fatal(err)
	}
	seen := make(chan struct{})
	reader := &eofSignalingReader{r: replyRead, seen: seen}
	done := make(chan struct{})
	startup := errors.New("helper startup failed")
	stored := error(nil)
	// The stored error is visible only after the completion notification, so
	// a premature read reports the missing-reply diagnostic instead.
	startupErr := func() error {
		select {
		case <-done:
			return stored
		default:
			return nil
		}
	}
	got := make(chan startupReplyResult, 1)
	go func() {
		pid, err := decodeSupervisorStartupReply(reader, done, startupErr)
		got <- startupReplyResult{pid: pid, err: err}
	}()
	// Delay the completion notification until the reader has seen EOF, and
	// check that the decoder does not return while completion is pending.
	<-seen
	select {
	case r := <-got:
		t.Fatalf("decode returned before fixture completion: pid = %d, err = %v", r.pid, r.err)
	case <-time.After(50 * time.Millisecond):
	}
	stored = startup
	close(done)
	r := <-got
	if r.pid != 0 {
		t.Fatalf("decoded PID = %d; want 0", r.pid)
	}
	if !errors.Is(r.err, startup) {
		t.Fatalf("decode error = %v; want it to report the stored startup error %v", r.err, startup)
	}
	for _, want := range []string{"supervisor startup reply = ", "err = EOF", "supervisor startup error: helper startup failed"} {
		if !strings.Contains(r.err.Error(), want) {
			t.Errorf("decode error = %q; want it to contain %q", r.err, want)
		}
	}
}

// TestDecodeSupervisorStartupReplyEmptyEOFKeepsMissingReplyDiagnostic checks
// that an empty reply pipe with no stored error keeps the missing-reply
// diagnostic.
func TestDecodeSupervisorStartupReplyEmptyEOFKeepsMissingReplyDiagnostic(t *testing.T) {
	t.Parallel()
	replyRead, replyWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer replyRead.Close()
	if err := replyWrite.Close(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	close(done)

	pid, err := decodeSupervisorStartupReply(replyRead, done, func() error { return nil })
	if pid != 0 {
		t.Fatalf("decoded PID = %d; want 0", pid)
	}
	if err == nil {
		t.Fatal("decode succeeded; want the missing-reply diagnostic")
	}
	for _, want := range []string{"supervisor startup reply = ", "err = EOF", "want a helper PID"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("decode error = %q; want it to contain %q", err, want)
		}
	}
}

// TestDecodeSupervisorStartupReplyReportsInvalidRepliesPromptly checks that an
// invalid PID and a malformed reply report without waiting for supervisor
// completion while the writer stays open.
func TestDecodeSupervisorStartupReplyReportsInvalidRepliesPromptly(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		payload string
		want    string
	}{
		{name: "invalid PID", payload: "{\"PID\":0}\n", want: "want a helper PID"},
		{name: "malformed reply", payload: "not-json\n", want: "invalid character"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			replyRead, replyWrite, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			t.Cleanup(func() {
				close(done)
				replyWrite.Close()
				replyRead.Close()
			})
			if _, err := io.WriteString(replyWrite, tc.payload); err != nil {
				t.Fatal(err)
			}
			var readStored atomic.Bool
			got := make(chan error, 1)
			go func() {
				_, err := decodeSupervisorStartupReply(replyRead, done, func() error {
					readStored.Store(true)
					return nil
				})
				got <- err
			}()
			select {
			case err := <-got:
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("decode error = %v; want it to contain %q", err, tc.want)
				}
				if readStored.Load() {
					t.Fatal("decode read the stored error for an invalid reply")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("decode waited on a live writer for an invalid reply")
			}
		})
	}
}

// TestDecodeSupervisorStartupReplyReadErrorIsPrompt checks that a read error
// reports without waiting for supervisor completion.
func TestDecodeSupervisorStartupReplyReadErrorIsPrompt(t *testing.T) {
	t.Parallel()
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	readErr := errors.New("reply pipe failed")
	var readStored atomic.Bool
	got := make(chan error, 1)
	go func() {
		_, err := decodeSupervisorStartupReply(errorReader{err: readErr}, done, func() error {
			readStored.Store(true)
			return nil
		})
		got <- err
	}()
	select {
	case err := <-got:
		if !errors.Is(err, readErr) {
			t.Fatalf("decode error = %v; want it to report the read error %v", err, readErr)
		}
		if readStored.Load() {
			t.Fatal("decode read the stored error after a read error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("decode waited for completion after a read error")
	}
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

// TestDecodeSupervisorStartupReplyPositivePIDWithoutCompletion checks that a
// valid PID is usable while the supervisor keeps the reply writer open.
func TestDecodeSupervisorStartupReplyPositivePIDWithoutCompletion(t *testing.T) {
	t.Parallel()
	replyRead, replyWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		close(done)
		replyWrite.Close()
		replyRead.Close()
	})
	const wantPID = 4242
	if err := json.NewEncoder(replyWrite).Encode(supervisorReply{PID: wantPID}); err != nil {
		t.Fatal(err)
	}
	var readStored atomic.Bool
	got := make(chan startupReplyResult, 1)
	go func() {
		pid, err := decodeSupervisorStartupReply(replyRead, done, func() error {
			readStored.Store(true)
			return nil
		})
		got <- startupReplyResult{pid: pid, err: err}
	}()
	select {
	case r := <-got:
		if r.err != nil {
			t.Fatalf("decode error = %v; want a helper PID", r.err)
		}
		if r.pid != wantPID {
			t.Fatalf("decoded PID = %d; want %d", r.pid, wantPID)
		}
		if readStored.Load() {
			t.Fatal("decode read the stored error for a valid PID")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("decode waited for supervisor completion after a valid PID")
	}
}
