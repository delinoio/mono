// SPDX-License-Identifier: Apache-2.0

package eventlog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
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
	closeReopened()
	data, _ := os.ReadFile(path)
	if !bytes.Equal(data, stdout.Bytes()) {
		t.Fatal("stdout and the log differ")
	}
	offset := 0
	for i, line := range strings.SplitAfter(strings.TrimSuffix(string(data), "\n"), "\n") {
		if !strings.HasSuffix(line, "\n") {
			line += "\n"
		}
		offset += len(line)
		event, err := Decode([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		if event.GetSequence() != uint64(i+1) || event.GetLogEndOffset() != uint64(offset) {
			t.Fatalf("line %d: sequence %d offset %d, want %d %d", i, event.GetSequence(), event.GetLogEndOffset(), i+1, offset)
		}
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

func TestCompleteLastEventWithoutNewlineCounts(t *testing.T) {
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
