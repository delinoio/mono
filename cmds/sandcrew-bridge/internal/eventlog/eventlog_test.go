// SPDX-License-Identifier: Apache-2.0

package eventlog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func accepted(id string) *sandcrewv1.BridgeEvent {
	return &sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_InputAccepted{InputAccepted: &sandcrewv1.InputAccepted{InputId: id}}}
}

// closeOnCleanup registers a cleanup that closes the log when the test ends,
// including after a fatal assertion. Windows cannot delete the TempDir while
// the log file is open. The returned function closes the log once and returns
// its result, so a test keeps its explicit close and error assertion while the
// cleanup does not close the handle a second time.
func closeOnCleanup(t *testing.T, log *Log) func() error {
	t.Helper()
	var once sync.Once
	var err error
	closeOnce := func() error {
		once.Do(func() { err = log.Close() })
		return err
	}
	t.Cleanup(func() { _ = closeOnce() })
	return closeOnce
}

func TestSequenceAndOffsetsAcrossReopen(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	var stdout bytes.Buffer
	log, err := Open(path, Options{Stdout: &stdout})
	if err != nil {
		t.Fatal(err)
	}
	closeLog := closeOnCleanup(t, log)
	// Enough events that the offset gains digits.
	for i := range 120 {
		if err := log.Append(accepted(strings.Repeat("x", i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := closeLog(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path, Options{Stdout: &stdout})
	if err != nil {
		t.Fatal(err)
	}
	closeReopened := closeOnCleanup(t, reopened)
	if reopened.LastSequence() != 120 || !reopened.HasInput(strings.Repeat("x", 7)) || reopened.HasInput("other") {
		t.Fatalf("recovered sequence %d", reopened.LastSequence())
	}
	if err := reopened.Append(accepted("after")); err != nil {
		t.Fatal(err)
	}
	if err := closeReopened(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, stdout.Bytes()) {
		t.Fatal("stdout and the log differ")
	}
	// Every physical event line ends in a newline, so the final byte must be
	// one. The lines are split without trimming or reconstructing a delimiter,
	// so a missing final newline fails here and offsets count physical bytes.
	if !bytes.HasSuffix(data, []byte("\n")) {
		t.Fatal("the log does not end with a newline")
	}
	lines := strings.SplitAfter(string(data), "\n")
	lines = lines[:len(lines)-1] // the empty tail after the final newline
	const wantRecords = 121      // 120 before the reopen plus the "after" append
	if len(lines) != wantRecords {
		t.Fatalf("log has %d physical records, want %d", len(lines), wantRecords)
	}
	offset := 0
	var last *sandcrewv1.BridgeEvent
	for i, line := range lines {
		if !strings.HasSuffix(line, "\n") {
			t.Fatalf("line %d does not end with a newline", i)
		}
		offset += len(line)
		event, err := Decode([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		if event.GetSequence() != uint64(i+1) || event.GetLogEndOffset() != uint64(offset) {
			t.Fatalf("line %d: sequence %d offset %d, want %d %d", i, event.GetSequence(), event.GetLogEndOffset(), i+1, offset)
		}
		last = event
	}
	if last.GetSequence() != wantRecords || last.GetInputAccepted().GetInputId() != "after" {
		t.Fatalf("final event sequence %d input %q, want %d %q", last.GetSequence(), last.GetInputAccepted().GetInputId(), wantRecords, "after")
	}
	if reopened.LastSequence() != wantRecords || !reopened.HasInput("after") {
		t.Fatalf("reopened log sequence %d after the append, want %d", reopened.LastSequence(), wantRecords)
	}
}

func TestRecoveryWarnsWithoutMalformedEventContents(t *testing.T) {
	t.Parallel()

	const before = "{\"sequence\":\"1\",\"inputAccepted\":{\"inputId\":\"before\"}}\n"
	const malformed = "{\"inputAccepted\":\"synthetic_transcript_marker\"}\n"
	const after = "{\"sequence\":\"3\",\"inputRejected\":{\"inputId\":\"after\"}}\n"
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte(before+malformed+after), 0o600); err != nil {
		t.Fatal(err)
	}

	var warnings bytes.Buffer
	log, err := Open(path, Options{Logger: slog.New(slog.NewJSONHandler(&warnings, nil))})
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	if got := log.LastSequence(); got != 3 {
		t.Fatalf("LastSequence() = %d, want 3", got)
	}
	if !log.HasInput("before") || !log.HasInput("after") {
		t.Fatal("recovery did not remember inputs on both sides of the malformed line")
	}

	var warning map[string]any
	if err := json.Unmarshal(warnings.Bytes(), &warning); err != nil {
		t.Fatalf("expected one JSON warning, got %q: %v", warnings.String(), err)
	}
	if len(warning) != 4 || warning[slog.TimeKey] == nil ||
		warning[slog.LevelKey] != "WARN" || warning[slog.MessageKey] != "event log line does not parse" ||
		warning["log_end_offset"] != float64(len(before)+len(malformed)) {
		t.Fatalf("expected only the fixed warning and line-end offset, got %q", warnings.String())
	}
}

func TestPartialLastLineIsTerminated(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	closeLog := closeOnCleanup(t, log)
	if err := log.Append(accepted("a")); err != nil {
		t.Fatal(err)
	}
	closeLog()
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"sequence":"2","inpu`)
	f.Close()

	log, err = Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	closeLog = closeOnCleanup(t, log)
	if err := log.Append(accepted("b")); err != nil {
		t.Fatal(err)
	}
	closeLog()
	data, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 3 || lines[1] != `{"sequence":"2","inpu` {
		t.Fatalf("log lines %q", lines)
	}
	last, err := Decode([]byte(lines[2]))
	if err != nil || last.GetSequence() != 2 || last.GetLogEndOffset() != uint64(len(data)) {
		t.Fatalf("last event %v %v, log size %d", last, err, len(data))
	}
}

// stdoutWriters returns the number of live stdout writer goroutines.
func stdoutWriters() int {
	stacks := make([]byte, 1<<20)
	stacks = stacks[:runtime.Stack(stacks, true)]
	return bytes.Count(stacks, []byte("(*Log).writeStdoutLines("))
}

// waitForStdoutWriters fails the test when more than want writer goroutines
// stay alive: a goroutine that was told to end needs a moment to do so.
func waitForStdoutWriters(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for stdoutWriters() > want {
		if time.Now().After(deadline) {
			t.Errorf("%d stdout writer goroutines stay alive, want at most %d", stdoutWriters(), want)
			return
		}
		time.Sleep(time.Millisecond)
	}
}

// unwritableFile fails every write with err.
type unwritableFile struct {
	flakyFile
	err error
}

func (f *unwritableFile) Write([]byte) (int, error) { return 0, f.err }

// countingWriter counts writes, including writes of no bytes.
type countingWriter struct {
	mu     sync.Mutex
	writes int
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes++
	return len(p), nil
}

func (w *countingWriter) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writes
}

// The two tests below count the writer goroutines of the whole process, so
// they do not run in parallel with other tests.

func TestFailedTerminationLeavesNoStdoutWriter(t *testing.T) { //nolint:paralleltest // Not parallel: checks goroutine stacks across the process.
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte(`{"sequence":"1","inpu`), 0o600); err != nil {
		t.Fatal(err)
	}
	writeErr := errors.New("no space left")
	stdout := &countingWriter{}
	before := stdoutWriters()

	log, err := Open(path, Options{
		Stdout:   stdout,
		OpenFile: func(string) (File, error) { return &unwritableFile{err: writeErr}, nil },
	})
	if log != nil || !errors.Is(err, writeErr) {
		t.Fatalf("Open() = %v, %v, want no log and the write error", log, err)
	}
	waitForStdoutWriters(t, before)
	if got := stdout.count(); got != 0 {
		t.Errorf("stdout saw %d writes, want none", got)
	}
}

func TestTerminatedLogEndsItsStdoutWriterOnClose(t *testing.T) { //nolint:paralleltest // Not parallel: checks goroutine stacks across the process.
	const partial = `{"sequence":"1","inpu`
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte(partial), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	before := stdoutWriters()

	log, err := Open(path, Options{Stdout: &stdout})
	if err != nil {
		t.Fatal(err)
	}
	closeLog := closeOnCleanup(t, log)
	if err := log.Append(accepted("a")); err != nil {
		t.Fatal(err)
	}
	if err := closeLog(); err != nil {
		t.Fatal(err)
	}
	waitForStdoutWriters(t, before)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Only the event line reaches stdout, not the terminator of the partial
	// line.
	if string(data) != partial+"\n"+stdout.String() || strings.Count(stdout.String(), "\n") != 1 {
		t.Fatalf("log %q, stdout %q", data, stdout.String())
	}
}

func TestCompleteLastEventWithoutNewlineCounts(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	closeLog := closeOnCleanup(t, log)
	if err := log.Append(accepted("a")); err != nil {
		t.Fatal(err)
	}
	closeLog()
	// An interrupted append wrote the whole event but not its newline.
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"sequence":"2","inputAccepted":{"inputId":"b"}}`)
	f.Close()

	log, err = Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	closeLog = closeOnCleanup(t, log)
	if got := log.LastSequence(); got != 2 {
		t.Fatalf("LastSequence() = %d, want 2", got)
	}
	if !log.HasInput("b") {
		t.Fatal("the input of the complete last event is not remembered")
	}
	if err := log.Append(accepted("c")); err != nil {
		t.Fatal(err)
	}
	closeLog()
	data, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("log lines %q", lines)
	}
	last, err := Decode([]byte(lines[2]))
	if err != nil || last.GetSequence() != 3 || last.GetLogEndOffset() != uint64(len(data)) {
		t.Fatalf("last event %v %v, log size %d", last, err, len(data))
	}
}

// flakyFile writes at most limit bytes per call and fails the first
// failures calls.
type flakyFile struct {
	buf      bytes.Buffer
	failures int
	limit    int
	syncs    int
}

func (f *flakyFile) Write(p []byte) (int, error) {
	if f.failures > 0 {
		f.failures--
		n := min(len(p), f.limit)
		f.buf.Write(p[:n])
		return n, errors.New("transient")
	}
	return f.buf.Write(p)
}
func (f *flakyFile) Sync() error  { f.syncs++; return nil }
func (f *flakyFile) Close() error { return nil }

func TestRetriedAppendContinuesAPartialWrite(t *testing.T) {
	t.Parallel()
	file := &flakyFile{failures: 2, limit: 5}
	log, err := Open(filepath.Join(t.TempDir(), "events.jsonl"), Options{
		OpenFile:   func(string) (File, error) { return file, nil },
		RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(accepted("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(file.buf.Bytes()); err != nil || bytes.Count(file.buf.Bytes(), []byte("\n")) != 1 {
		t.Fatalf("log content %q", file.buf.String())
	}
}

func TestFailedAppendWritesTheFailureToStdout(t *testing.T) {
	t.Parallel()
	file := &flakyFile{failures: 100, limit: 0}
	var stdout bytes.Buffer
	log, err := Open(filepath.Join(t.TempDir(), "events.jsonl"), Options{
		Stdout:     &stdout,
		OpenFile:   func(string) (File, error) { return file, nil },
		RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(accepted("a")); !errors.Is(err, ErrWriteFailed) {
		t.Fatalf("error %v", err)
	}
	if file.failures != 100-1-appendRetries {
		t.Fatalf("%d attempts, want %d", 100-file.failures, 1+appendRetries)
	}
	event, err := Decode(stdout.Bytes())
	if err != nil || event.GetBridgeError().GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED || event.GetSequence() != 0 {
		t.Fatalf("stdout %q", stdout.String())
	}
	if err := log.Append(accepted("b")); !errors.Is(err, ErrWriteFailed) {
		t.Fatal("the log accepted an event after a failure")
	}
}

func TestTurnEndedIsSynced(t *testing.T) {
	t.Parallel()
	file := &flakyFile{}
	log, err := Open(filepath.Join(t.TempDir(), "events.jsonl"), Options{OpenFile: func(string) (File, error) { return file, nil }})
	if err != nil {
		t.Fatal(err)
	}
	log.Append(accepted("a"))
	if file.syncs != 0 {
		t.Fatal("synced before turn_ended")
	}
	log.Append(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_TurnEnded{TurnEnded: &sandcrewv1.TurnEnded{}}})
	if file.syncs != 1 {
		t.Fatalf("syncs %d after turn_ended", file.syncs)
	}
}

func TestStdoutOnlyEventsRepeatTheLastSequence(t *testing.T) {
	t.Parallel()
	file := &flakyFile{}
	var stdout bytes.Buffer
	log, err := Open(filepath.Join(t.TempDir(), "events.jsonl"), Options{Stdout: &stdout, OpenFile: func(string) (File, error) { return file, nil }})
	if err != nil {
		t.Fatal(err)
	}
	log.Append(accepted("a"))
	logged := file.buf.Len()
	stdout.Reset()
	if err := log.WriteStdoutOnly(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_CredentialUpdate{CredentialUpdate: &sandcrewv1.CredentialUpdate{Revision: 1}}}); err != nil {
		t.Fatal(err)
	}
	event, err := Decode(stdout.Bytes())
	if err != nil || event.GetSequence() != 1 || event.GetLogEndOffset() != uint64(logged) || file.buf.Len() != logged {
		t.Fatalf("stdout-only event %v %v", event, err)
	}
}

func TestAgentExitedSealsBothOutputsUntilReopen(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	var stdout bytes.Buffer
	log, err := Open(path, Options{Stdout: &stdout})
	if err != nil {
		t.Fatal(err)
	}
	closeLog := closeOnCleanup(t, log)
	exit := &sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_AgentExited{AgentExited: &sandcrewv1.AgentExited{}}}
	if err := log.Append(exit); err != nil {
		t.Fatal(err)
	}
	terminalLine := stdout.String()
	if err := log.Append(accepted("late")); err != nil {
		t.Fatal(err)
	}
	if err := log.Append(exit); err != nil {
		t.Fatal(err)
	}
	if err := log.WriteStdoutOnly(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_CredentialUpdate{CredentialUpdate: &sandcrewv1.CredentialUpdate{}}}); err != nil {
		t.Fatal(err)
	}
	if err := closeLog(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != terminalLine || stdout.String() != terminalLine || log.LastSequence() != 1 {
		t.Fatalf("terminal event did not seal the outputs: disk %q, stdout %q", data, stdout.String())
	}
	reopened, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	closeOnCleanup(t, reopened)
	if err := reopened.Append(accepted("reopened")); err != nil {
		t.Fatal(err)
	}
	if reopened.LastSequence() != 2 || !reopened.HasInput("reopened") || reopened.HasInput("late") {
		t.Fatal("reopen did not resume publication from the terminal event")
	}
}

func TestEncodeFailureChangesNoState(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	var stdout bytes.Buffer
	log, err := Open(path, Options{Stdout: &stdout})
	if err != nil {
		t.Fatal(err)
	}
	// Windows cannot delete the TempDir while the log file is open.
	defer log.Close()
	if err := log.Append(accepted("a")); err != nil {
		t.Fatal(err)
	}
	stdoutBefore := stdout.String()
	size := int64(len(stdoutBefore))
	bad := accepted("bad\xff")
	err = log.Append(bad)
	if !errors.Is(err, ErrEncode) || errors.Is(err, ErrWriteFailed) {
		t.Fatalf("error %v, want ErrEncode only", err)
	}
	if err := log.WriteStdoutOnly(accepted("bad\xff")); !errors.Is(err, ErrEncode) {
		t.Fatalf("stdout-only error %v, want ErrEncode", err)
	}
	if log.LastSequence() != 1 || stdout.String() != stdoutBefore {
		t.Fatalf("sequence %d, stdout %q", log.LastSequence(), stdout.String())
	}
	if info, err := os.Stat(path); err != nil || info.Size() != size {
		t.Fatalf("log size %v, want %d (%v)", info, size, err)
	}
	// The log stays usable and continues without a gap or a wrong offset.
	next := accepted("b")
	if err := log.Append(next); err != nil {
		t.Fatalf("append after an encode failure: %v", err)
	}
	if next.GetSequence() != 2 || next.GetLogEndOffset() != uint64(stdout.Len()) {
		t.Fatalf("sequence %d, offset %d, want 2 and %d", next.GetSequence(), next.GetLogEndOffset(), stdout.Len())
	}
}

// recordingFile accepts the first write, rejects every later one and records
// the order of Sync and Close calls.
type recordingFile struct {
	writes  int
	calls   []string
	syncErr error
}

func (f *recordingFile) Write(p []byte) (int, error) {
	f.writes++
	if f.writes > 1 {
		return 0, errors.New("permanent")
	}
	f.calls = append(f.calls, "write")
	return len(p), nil
}

func (f *recordingFile) Sync() error {
	f.calls = append(f.calls, "sync")
	return f.syncErr
}

func (f *recordingFile) Close() error {
	f.calls = append(f.calls, "close")
	return nil
}

// failedLog returns a log with one dirty event followed by a permanent append
// failure.
func failedLog(t *testing.T, file *recordingFile, logs *bytes.Buffer) *Log {
	t.Helper()
	log, err := Open(filepath.Join(t.TempDir(), "events.jsonl"), Options{
		OpenFile:   func(string) (File, error) { return file, nil },
		Logger:     slog.New(slog.NewTextHandler(logs, nil)),
		RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(accepted("a")); err != nil {
		t.Fatal(err)
	}
	if err := log.Append(accepted("b")); !errors.Is(err, ErrWriteFailed) {
		t.Fatalf("error %v", err)
	}
	return log
}

func TestCloseSyncsEarlierEventsAfterAnAppendFailure(t *testing.T) {
	t.Parallel()
	file := &recordingFile{}
	log := failedLog(t, file, &bytes.Buffer{})
	sequence, offset := log.LastSequence(), log.offset
	if err := log.Append(accepted("c")); !errors.Is(err, ErrWriteFailed) {
		t.Fatal("the log accepted an event after a failure")
	}
	if log.LastSequence() != sequence || log.offset != offset || sequence != 1 {
		t.Fatalf("sequence %d offset %d changed from %d %d", log.LastSequence(), log.offset, sequence, offset)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(file.calls, ","), "write,sync,close"; got != want {
		t.Fatalf("calls %s, want %s", got, want)
	}
	if log.dirty {
		t.Fatal("a successful sync left the log dirty")
	}
	// A clean log does not sync again.
	log.Sync()
	if got := strings.Join(file.calls, ","); got != "write,sync,close" {
		t.Fatalf("calls %s after a second sync", got)
	}
}

func TestCloseOfACleanFailedLogDoesNotSync(t *testing.T) {
	t.Parallel()
	file := &recordingFile{}
	log := failedLog(t, file, &bytes.Buffer{})
	log.Sync()
	log.Sync()
	if got := strings.Join(file.calls, ","); got != "write,sync" {
		t.Fatalf("calls %s, want one sync", got)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(file.calls, ","); got != "write,sync,close" {
		t.Fatalf("calls %s", got)
	}
}

func TestCloseStillClosesAfterAFailedSync(t *testing.T) {
	t.Parallel()
	file := &recordingFile{syncErr: errors.New("sync broke")}
	var logs bytes.Buffer
	log := failedLog(t, file, &logs)
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(file.calls, ","); got != "write,sync,close" {
		t.Fatalf("calls %s", got)
	}
	if !log.dirty || !strings.Contains(logs.String(), "event log sync failed") {
		t.Fatalf("dirty %v, logs %q", log.dirty, logs.String())
	}
}

func TestSyncedAppendFailsUntilTheLogParentIsSynced(t *testing.T) {
	t.Parallel()
	file := &recordingFile{}
	path := filepath.Join(t.TempDir(), "events.jsonl")
	var stdout bytes.Buffer
	parentAttempts := 0
	log, err := Open(path, Options{
		Stdout:   &stdout,
		OpenFile: func(string) (File, error) { return file, nil },
		SyncParent: func(got string) error {
			if got != path {
				t.Errorf("log path = %s, want %s", got, path)
			}
			file.calls = append(file.calls, "sync-parent")
			parentAttempts++
			if parentAttempts == 1 {
				return errors.New("injected parent sync failure")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	closeLog := closeOnCleanup(t, log)
	if err := log.AppendSynced(accepted("cancel")); !errors.Is(err, ErrWriteFailed) {
		t.Fatalf("append error = %v, want ErrWriteFailed", err)
	}
	if log.HasInput("cancel") || !strings.Contains(stdout.String(), "EVENT_LOG_WRITE_FAILED") || strings.Contains(stdout.String(), "input_accepted") {
		t.Fatalf("failed acceptance was recorded or published: %s", stdout.String())
	}
	if err := closeLog(); err != nil {
		t.Fatal(err)
	}
	want := []string{"write", "sync", "sync-parent", "sync", "sync-parent", "close"}
	if !slices.Equal(file.calls, want) {
		t.Fatalf("calls = %v, want %v", file.calls, want)
	}
}

// blockingWriter blocks every write until release is closed, like a full
// stdout pipe that nobody reads.
type blockingWriter struct {
	release chan struct{}
	started chan struct{}
	mu      sync.Mutex
	written bytes.Buffer
}

func newBlockingWriter() *blockingWriter {
	return &blockingWriter{release: make(chan struct{}), started: make(chan struct{}, 16)}
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	w.started <- struct{}{}
	<-w.release
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.written.Write(p)
}

func (w *blockingWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.written.String()
}

func TestBlockedStdoutIsAbandonedAtShutdown(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	stdout := newBlockingWriter()
	defer close(stdout.release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log, err := Open(path, Options{Stdout: stdout, Context: ctx, StdoutGrace: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	appended := make(chan error, 1)
	go func() { appended <- log.Append(accepted("first")) }()
	<-stdout.started
	select {
	case err := <-appended:
		t.Fatalf("Append returned %v while stdout was blocked and no shutdown was requested", err)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-appended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Append stayed blocked on stdout after the shutdown")
	}
	// Later events still reach the log file, without a stdout write.
	if err := log.Append(accepted("second")); err != nil {
		t.Fatal(err)
	}
	if err := log.WriteStdoutOnly(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_CredentialUpdate{CredentialUpdate: &sandcrewv1.CredentialUpdate{Revision: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if lines := strings.Count(string(data), "\n"); lines != 2 {
		t.Fatalf("log holds %d lines, want 2: %q", lines, data)
	}
	select {
	case <-stdout.started:
		t.Fatal("an abandoned stdout received another write")
	default:
	}
}

func TestSlowStdoutAfterShutdownKeepsItsLineWithinTheGrace(t *testing.T) {
	t.Parallel()
	stdout := newBlockingWriter()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	log, err := Open(filepath.Join(t.TempDir(), "events.jsonl"), Options{Stdout: stdout, Context: ctx, StdoutGrace: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		<-stdout.started
		time.Sleep(50 * time.Millisecond)
		close(stdout.release)
	}()
	if err := log.Append(accepted("only")); err != nil {
		t.Fatal(err)
	}
	log.Close()
	if !strings.Contains(stdout.String(), `"only"`) {
		t.Fatalf("a stdout that drains within the grace lost its line: %q", stdout.String())
	}
}

func TestStdoutKeepsTheOrderOfLines(t *testing.T) {
	t.Parallel()
	var stdout bytes.Buffer
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log, err := Open(path, Options{Stdout: &stdout})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		if err := log.Append(accepted(fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
	}
	log.Close()
	data, _ := os.ReadFile(path)
	if !bytes.Equal(data, stdout.Bytes()) {
		t.Fatal("stdout and the log differ")
	}
}

// guardedFile is a log file that rejects use after Close and a write that
// overlaps a sync, and counts the bytes that were written and synced.
type guardedFile struct {
	mu      sync.Mutex
	inSync  bool
	closed  bool
	errs    []string
	written int
	synced  int
	syncs   chan struct{}
	failing bool
}

func newGuardedFile() *guardedFile {
	return &guardedFile{syncs: make(chan struct{}, 64)}
}

func (f *guardedFile) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		f.errs = append(f.errs, "write after close")
	}
	if f.inSync {
		f.errs = append(f.errs, "write during sync")
	}
	if f.failing {
		return 0, errors.New("disk full")
	}
	f.written += len(p)
	return len(p), nil
}

func (f *guardedFile) Sync() error {
	f.mu.Lock()
	if f.closed {
		f.errs = append(f.errs, "sync after close")
	}
	f.inSync = true
	covered := f.written
	f.mu.Unlock()
	// Give a concurrent Append the chance to write while the sync runs.
	time.Sleep(time.Millisecond)
	f.mu.Lock()
	f.inSync = false
	f.synced = covered
	f.mu.Unlock()
	select {
	case f.syncs <- struct{}{}:
	default:
	}
	return nil
}

func (f *guardedFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *guardedFile) problems() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.errs)
}

func openGuarded(t *testing.T, file *guardedFile, opts Options) *Log {
	t.Helper()
	opts.OpenFile = func(string) (File, error) { return file, nil }
	log, err := Open(filepath.Join(t.TempDir(), "events.jsonl"), opts)
	if err != nil {
		t.Fatal(err)
	}
	return log
}

func TestSyncReachesTheFileWhileStdoutIsBlocked(t *testing.T) {
	t.Parallel()
	file := newGuardedFile()
	stdout := newBlockingWriter()
	// The context stays live: this is backpressure, not a shutdown.
	log := openGuarded(t, file, Options{Stdout: stdout, StdoutGrace: 50 * time.Millisecond})
	defer log.Close()
	defer close(stdout.release)
	appended := make(chan error, 1)
	go func() { appended <- log.Append(accepted("first")) }()
	<-stdout.started

	synced := make(chan struct{})
	go func() {
		log.Sync()
		close(synced)
	}()
	select {
	case <-synced:
	case <-time.After(5 * time.Second):
		t.Fatal("Sync waited for the blocked stdout")
	}
	select {
	case <-file.syncs:
	default:
		t.Fatal("Sync did not reach the file while stdout was blocked")
	}
	// The reads of the state do not wait for stdout either.
	if log.LastSequence() != 1 || !log.HasInput("first") {
		t.Fatalf("sequence %d", log.LastSequence())
	}
	select {
	case err := <-appended:
		t.Fatalf("Append returned %v while stdout was blocked", err)
	default:
	}
	file.mu.Lock()
	defer file.mu.Unlock()
	if file.synced != file.written || file.written == 0 {
		t.Fatalf("synced %d of %d written bytes", file.synced, file.written)
	}
}

func TestBlockedStdoutKeepsTheOrderOfLinesAndTheDiskFirst(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	stdout := newBlockingWriter()
	log, err := Open(path, Options{Stdout: stdout, StdoutGrace: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	errs := make(chan error, 2)
	go func() { errs <- log.Append(accepted("first")) }()
	<-stdout.started
	// A second append waits for the first line on stdout: its sequence and
	// its line follow the first one.
	go func() { errs <- log.Append(accepted("second")) }()
	time.Sleep(50 * time.Millisecond)
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "second") {
		t.Fatal("the second event reached the log before the first line left stdout")
	}
	close(stdout.release)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(path)
	if got := stdout.String(); got != string(data) || strings.Index(got, "first") > strings.Index(got, "second") {
		t.Fatalf("stdout %q, log %q", got, data)
	}
}

func TestSyncNeverRunsDuringAWriteOrAfterClose(t *testing.T) {
	t.Parallel()
	file := newGuardedFile()
	var stdout bytes.Buffer
	var stdoutMu sync.Mutex
	log := openGuarded(t, file, Options{Stdout: lockedWriter{&stdoutMu, &stdout}})
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				_ = log.Append(accepted(fmt.Sprint(w, "-", i)))
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 100 {
			log.Sync()
		}
	}()
	wg.Wait()
	log.Sync()
	file.mu.Lock()
	if file.synced != file.written {
		t.Fatalf("synced %d of %d written bytes", file.synced, file.written)
	}
	file.mu.Unlock()
	if log.dirty {
		t.Fatal("the log is dirty after a covering sync")
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	log.Sync()
	if err := log.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := log.Append(accepted("late")); err != nil {
		t.Fatal(err)
	}
	if problems := file.problems(); len(problems) != 0 {
		t.Fatalf("file misuse: %v", problems)
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}

func TestCloseDoesNotWaitForBlockedStdout(t *testing.T) {
	t.Parallel()
	file := newGuardedFile()
	stdout := newBlockingWriter()
	defer close(stdout.release)
	log := openGuarded(t, file, Options{Stdout: stdout, StdoutGrace: 50 * time.Millisecond})
	appended := make(chan error, 1)
	go func() { appended <- log.Append(accepted("first")) }()
	<-stdout.started
	closed := make(chan error, 1)
	go func() { closed <- log.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited for the blocked stdout")
	}
	// Close bounds the wait that was open: the append ends within the grace.
	select {
	case err := <-appended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Append stayed blocked on stdout after Close")
	}
	file.mu.Lock()
	defer file.mu.Unlock()
	if !file.closed || file.synced != file.written || file.written == 0 || len(file.errs) != 0 {
		t.Fatalf("closed %v, synced %d of %d, problems %v", file.closed, file.synced, file.written, file.errs)
	}
}

// TestFailureDiagnosticIsBoundedWhileTheContextIsLive covers a failed append
// with a stdout that nobody reads and a context that does not end.
func TestFailureDiagnosticIsBoundedWhileTheContextIsLive(t *testing.T) {
	t.Parallel()
	file := newGuardedFile()
	stdout := newBlockingWriter()
	defer close(stdout.release)
	log := openGuarded(t, file, Options{Stdout: stdout, StdoutGrace: 50 * time.Millisecond, RetryDelay: time.Millisecond})
	defer log.Close()
	file.mu.Lock()
	file.failing = true
	file.mu.Unlock()
	failed := make(chan error, 1)
	go func() { failed <- log.Append(accepted("lost")) }()
	select {
	case err := <-failed:
		if !errors.Is(err, ErrWriteFailed) {
			t.Fatalf("error %v, want ErrWriteFailed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the failure diagnostic held Append on a blocked stdout")
	}
	// A later stdout-only event neither waits for the reader nor writes.
	later := make(chan error, 1)
	go func() {
		later <- log.WriteStdoutOnly(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_CredentialUpdate{CredentialUpdate: &sandcrewv1.CredentialUpdate{Revision: 1}}})
	}()
	select {
	case err := <-later:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a stdout-only event waited for a blocked stdout after the log failed")
	}
	if err := log.Append(accepted("again")); !errors.Is(err, ErrWriteFailed) {
		t.Fatalf("error %v, want ErrWriteFailed", err)
	}
	<-stdout.started // the one diagnostic
	select {
	case <-stdout.started:
		t.Fatal("stdout received a second write")
	default:
	}
}

func TestFailureDiagnosticReachesAWritableStdoutOnce(t *testing.T) {
	t.Parallel()
	file := newGuardedFile()
	var stdout bytes.Buffer
	log := openGuarded(t, file, Options{Stdout: &stdout, RetryDelay: time.Millisecond})
	defer log.Close()
	if err := log.Append(accepted("kept")); err != nil {
		t.Fatal(err)
	}
	offset := log.offset
	file.mu.Lock()
	file.failing = true
	file.mu.Unlock()
	if err := log.Append(accepted("lost")); !errors.Is(err, ErrWriteFailed) {
		t.Fatalf("error %v, want ErrWriteFailed", err)
	}
	if err := log.Append(accepted("again")); !errors.Is(err, ErrWriteFailed) {
		t.Fatalf("error %v, want ErrWriteFailed", err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("stdout lines %q, want the event and one diagnostic", lines)
	}
	diagnostic, err := Decode([]byte(lines[1]))
	if err != nil {
		t.Fatal(err)
	}
	if diagnostic.GetBridgeError().GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED ||
		diagnostic.GetSequence() != 1 || diagnostic.GetLogEndOffset() != offset {
		t.Fatalf("diagnostic %v, want sequence 1 and offset %d", diagnostic, offset)
	}
}
