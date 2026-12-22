// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// smallLogLimit is a rotation limit that the tests exceed with a few bytes.
const smallLogLimit = 8

// writeFile writes data to path and fails the test on an error.
func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// readFile returns the content of path and fails the test on an error.
func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// blockArchive makes the rotation of the log in dir fail by putting a
// non-empty directory at the archive path: the rename cannot replace it on
// any platform. On Windows the same rotation fails when another process
// holds the archive open (see TestOpenServiceLogKeepsArchiveHeldByAnotherHandle).
// It returns the archive path and the path of a file inside it.
func blockArchive(t *testing.T, dir string) (archive, inner string) {
	t.Helper()
	archive = filepath.Join(dir, logFile+".1")
	if err := os.Mkdir(archive, 0o700); err != nil {
		t.Fatal(err)
	}
	inner = filepath.Join(archive, "keep")
	writeFile(t, inner, "archive content")
	return archive, inner
}

// openLogForTest opens the log of dir, closes it when the test ends and
// returns its output.
func openLogForTest(t *testing.T, dir string, limit int64) logOutput {
	t.Helper()
	out, err := openLogFile(dir, limit)
	if err != nil {
		t.Fatalf("openLogFile: %v", err)
	}
	t.Cleanup(func() { _ = out.Close() })
	return out
}

// parseLogRecords parses data as JSON log lines. It returns an error for a
// nonempty line that is not a JSON object, including the JSON literal null,
// so that stray plain-text output fails the caller instead of being skipped.
func parseLogRecords(data string) ([]map[string]any, error) {
	var records []map[string]any
	for _, line := range strings.Split(data, "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			return nil, fmt.Errorf("log line %q is not a JSON object: %w", line, err)
		}
		// Unmarshaling the JSON literal null into a map succeeds and leaves
		// the map nil, but null is not an object. An empty object stays valid.
		if record == nil {
			return nil, fmt.Errorf("log line %q is not a JSON object", line)
		}
		records = append(records, record)
	}
	return records, nil
}

// recordLeaks returns an error when a decoded string of any record, a key, a
// value, or an element or member of a nested value, contains one of the
// forbidden strings. The JSON encoder escapes a backslash, so a check on the
// raw line cannot find a Windows path; this check looks at the decoded
// strings instead. An empty forbidden string is ignored.
func recordLeaks(records []map[string]any, forbidden ...string) error {
	var check func(path string, v any) error
	check = func(path string, v any) error {
		switch v := v.(type) {
		case string:
			for _, f := range forbidden {
				if f != "" && strings.Contains(v, f) {
					return fmt.Errorf("%s = %q contains %q", path, v, f)
				}
			}
		case map[string]any:
			for k, e := range v {
				if err := check(path+".key("+k+")", k); err != nil {
					return err
				}
				if err := check(path+"."+k, e); err != nil {
					return err
				}
			}
		case []any:
			for i, e := range v {
				if err := check(fmt.Sprintf("%s[%d]", path, i), e); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for i, r := range records {
		if err := check(fmt.Sprintf("record %d", i), r); err != nil {
			return err
		}
	}
	return nil
}

func TestRecordLeaksChecksDecodedFields(t *testing.T) {
	t.Parallel()
	const state = `C:\Users\x\state`
	for _, tc := range []struct {
		name   string
		record map[string]any
		leak   bool
	}{
		{name: "path-free record", record: map[string]any{"level": "ERROR", "msg": "invalid clock mode"}},
		{name: "message", record: map[string]any{"msg": "cannot open " + state + `\guest.log`}, leak: true},
		{name: "attribute", record: map[string]any{"msg": "m", "dir": state}, leak: true},
		{name: "nested attribute", record: map[string]any{"msg": "m", "group": map[string]any{"dirs": []any{"a", state}}}, leak: true},
		{name: "key", record: map[string]any{"msg": "m", state: 1}, leak: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Encode as the JSON log handler does: the encoder escapes each
			// backslash, so the raw line never contains the path.
			line, err := json.Marshal(tc.record)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(line), state) {
				t.Fatalf("raw line %s contains the unescaped path; the fixture is not a negative control", line)
			}
			records, err := parseLogRecords(string(line))
			if err != nil {
				t.Fatal(err)
			}
			if err := recordLeaks(records, "", state); (err != nil) != tc.leak {
				t.Fatalf("recordLeaks = %v, want a leak: %t", err, tc.leak)
			}
		})
	}
}

// appendedLogRecords checks that the log data starts with the seeded old
// bytes, which the helper must keep unchanged and which need not be JSON,
// and parses the rest, the output that the helper appended. Every nonempty
// appended line must be a JSON record.
func appendedLogRecords(t *testing.T, data, seeded string) []map[string]any {
	t.Helper()
	appended, kept := strings.CutPrefix(data, seeded)
	if !kept {
		t.Fatalf("the active log lost its content: %q", data)
	}
	records, err := parseLogRecords(appended)
	if err != nil {
		t.Fatalf("unexpected output appended to the active log: %v", err)
	}
	return records
}

func TestParseLogRecordsRejectsPlainText(t *testing.T) {
	const record = `{"level":"WARN","msg":"log rotation failed"}`
	got, err := parseLogRecords(record + "\n\n" + record + "\n")
	if err != nil || len(got) != 2 {
		t.Fatalf("JSON lines: got %d records, error %v; want 2 records", len(got), err)
	}
	if got, err := parseLogRecords("{}\n"); err != nil || len(got) != 1 {
		t.Fatalf("empty object: got %d records, error %v; want 1 record", len(got), err)
	}
	for name, data := range map[string]string{
		"plain text before a record": "diagnostic: rotation failed\n" + record + "\n",
		"plain text after a record":  record + "\nsomething went wrong\n",
		"non-object JSON":            record + "\n[1]\n",
		"null literal":               record + "\nnull\n",
		"null literal alone":         "null\n",
		"truncated record":           record + "\n{\"level\":\n",
	} {
		if _, err := parseLogRecords(data); err == nil {
			t.Errorf("%s: parseLogRecords accepted %q", name, data)
		}
	}
}

func TestAppendedLogRecordsKeepsTheSeededPrefixSeparate(t *testing.T) {
	const seeded = "old log line\n" // Plain text that the helper must keep.
	const record = `{"level":"WARN","msg":"log rotation failed"}`
	got := appendedLogRecords(t, seeded+record+"\n", seeded)
	if len(got) != 1 || got[0]["level"] != "WARN" {
		t.Fatalf("appendedLogRecords = %v, want the one appended record", got)
	}
}

func TestRotateLogThreshold(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logFile)
	if err := rotateLog(path, smallLogLimit); err != nil {
		t.Fatalf("missing log: %v", err)
	}
	if _, err := os.Stat(path + ".1"); err == nil {
		t.Fatal("a missing log created an archive")
	}

	writeFile(t, path, "12345678") // exactly the limit
	if err := rotateLog(path, smallLogLimit); err != nil {
		t.Fatalf("log at the limit: %v", err)
	}
	if got := readFile(t, path); got != "12345678" {
		t.Fatalf("log at the limit changed: %q", got)
	}
	if _, err := os.Stat(path + ".1"); err == nil {
		t.Fatal("a log at the limit was rotated")
	}

	writeFile(t, path, "123456789") // one byte over the limit
	writeFile(t, path+".1", "older archive")
	if err := rotateLog(path, smallLogLimit); err != nil {
		t.Fatalf("log over the limit: %v", err)
	}
	if got := readFile(t, path+".1"); got != "123456789" {
		t.Fatalf("archive %q, want the rotated log", got)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the rotated log is still at its path")
	}
}

func TestOpenLogFileAtExactlyRotateLimitWarnsNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logFile)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	// Close the seed handle on every path after the create: a failed
	// Truncate or WriteAt ends the test with t.Fatal, and an open handle blocks
	// the removal of the temporary directory on Windows. The cleanup runs
	// before the directory cleanup, which t.TempDir registered earlier.
	seedClosed := false
	closeSeed := func() error {
		if seedClosed {
			return nil
		}
		seedClosed = true
		return f.Close()
	}
	t.Cleanup(func() { _ = closeSeed() })
	if err := f.Truncate(logRotateBytes); err != nil {
		t.Fatal(err)
	}
	// End the file with a newline so that the open adds no separator.
	if _, err := f.WriteAt([]byte{'\n'}, logRotateBytes-1); err != nil {
		t.Fatal(err)
	}
	// The open below needs the file released; report a failed close.
	if err := closeSeed(); err != nil {
		t.Fatal(err)
	}
	out := openLogForTest(t, dir, logRotateBytes)
	if len(out.Notes) != 0 {
		t.Fatalf("a log of exactly %d bytes produced %d notes", logRotateBytes, len(out.Notes))
	}
	if _, err := os.Stat(path + ".1"); err == nil {
		t.Fatalf("a log of exactly %d bytes was rotated", logRotateBytes)
	}
	if _, err := out.W.Write([]byte("appended\n")); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := int64(logRotateBytes + len("appended\n")); st.Size() != want {
		t.Fatalf("log size %d, want %d (append to the existing file)", st.Size(), want)
	}
}

func TestOpenLogFileWarnsOnceWhenRotationFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logFile)
	writeFile(t, path, "old log line\n") // over the limit
	archive, inner := blockArchive(t, dir)

	out := openLogForTest(t, dir, smallLogLimit)
	if len(out.Notes) != 1 {
		t.Fatalf("got %d notes, want 1", len(out.Notes))
	}
	// The log works: the helper writes into the old active file.
	logger := slog.New(slog.NewJSONHandler(out.W, nil))
	for _, note := range out.Notes {
		note(logger)
	}
	logger.Info("later record")

	if got := readFile(t, inner); got != "archive content" {
		t.Fatalf("archive content %q after the failed rotation", got)
	}
	data := readFile(t, path)
	records := appendedLogRecords(t, data, "old log line\n")
	if len(records) != 2 {
		t.Fatalf("got %d records, want the warning and the later record: %q", len(records), data)
	}
	warning := records[0]
	if warning["level"] != "WARN" || warning["operation"] != "rotate" || warning["path"] != path || warning["archive"] != archive {
		t.Fatalf("unexpected warning: %v", warning)
	}
	if msg, _ := warning["msg"].(string); !strings.Contains(msg, "log rotation failed") {
		t.Fatalf("unexpected warning message %q", msg)
	}
	if text, _ := warning["error"].(string); text == "" {
		t.Fatalf("the warning has no error: %v", warning)
	}
}

func TestOpenLogFileRotatesOnTheNextStartAfterTheBlockEnds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logFile)
	writeFile(t, path, "old log line\n")
	archive, _ := blockArchive(t, dir)

	first := openLogForTest(t, dir, smallLogLimit)
	if len(first.Notes) != 1 {
		t.Fatalf("got %d notes, want 1", len(first.Notes))
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	// The block ends.
	if err := os.RemoveAll(archive); err != nil {
		t.Fatal(err)
	}
	second := openLogForTest(t, dir, smallLogLimit)
	if len(second.Notes) != 0 {
		t.Fatalf("got %d notes after the block ended, want none", len(second.Notes))
	}
	if got := readFile(t, archive); got != "old log line\n" {
		t.Fatalf("archive %q, want the rotated log", got)
	}
	if got := readFile(t, path); got != "" {
		t.Fatalf("the new active log %q is not empty", got)
	}
}

// TestOpenLogFileStartsTheFirstRecordOnItsOwnLine covers an active log whose
// last record has no newline: the first new record must not join it.
func TestOpenLogFileStartsTheFirstRecordOnItsOwnLine(t *testing.T) {
	const tail = `{"level":"INFO","msg":"cut o`
	for _, tc := range []struct {
		name   string
		seeded string
		want   string // the seeded bytes followed by what the helper added before the first record
	}{
		{"unterminated tail", "old line\n" + tail, "old line\n" + tail + "\n"},
		{"newline-terminated file", "old line\n", "old line\n"},
		{"empty file", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, logFile)
			if tc.seeded != "" {
				writeFile(t, path, tc.seeded)
			}
			out := openLogForTest(t, dir, logRotateBytes)
			logger := slog.New(slog.NewJSONHandler(out.W, nil))
			logger.Info("first new record")
			data := readFile(t, path)
			rest, ok := strings.CutPrefix(data, tc.want)
			if !ok {
				t.Fatalf("log %q does not start with %q", data, tc.want)
			}
			records, err := parseLogRecords(rest)
			if err != nil || len(records) != 1 || records[0]["msg"] != "first new record" {
				t.Fatalf("appended %q: records %v, error %v; want one record on its own line", rest, records, err)
			}
			if strings.HasPrefix(rest, "\n") {
				t.Fatalf("an extra blank line precedes the first record: %q", data)
			}
		})
	}
}

// TestOpenLogFileLeavesTheFileUnchangedUntilTheFirstWrite keeps the size of
// a log that a failed rotation leaves, so that a later rotation archives the
// old bytes only.
func TestOpenLogFileLeavesTheFileUnchangedUntilTheFirstWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logFile)
	const seeded = `{"level":"INFO","msg":"cut o`
	writeFile(t, path, seeded)
	out := openLogForTest(t, dir, logRotateBytes)
	if got := readFile(t, path); got != seeded {
		t.Fatalf("the open changed the log: %q", got)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != seeded {
		t.Fatalf("the close changed the log: %q", got)
	}
}

func TestOpenLogFileKeepsTheFailedRotationWarningOnItsOwnLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logFile)
	const seeded = `old line` + "\n" + `{"level":"INFO","msg":"cut o` // over the limit, no newline
	writeFile(t, path, seeded)
	blockArchive(t, dir)

	out := openLogForTest(t, dir, smallLogLimit)
	if len(out.Notes) != 1 {
		t.Fatalf("got %d notes, want 1", len(out.Notes))
	}
	logger := slog.New(slog.NewJSONHandler(out.W, nil))
	out.Notes[0](logger)

	data := readFile(t, path)
	if !strings.HasPrefix(data, seeded+"\n{") {
		t.Fatalf("the warning does not start on its own line after the old tail: %q", data)
	}
	records := appendedLogRecords(t, data, seeded+"\n")
	if len(records) != 1 || records[0]["level"] != "WARN" {
		t.Fatalf("got %v, want the one rotation warning", records)
	}
}

// shortWriter appends to data. A positive or zero entry of limits makes the
// matching write commit at most that many bytes and report a short write; a
// negative entry and every write after the list commit all bytes.
type shortWriter struct {
	data   []byte
	limits []int
}

func (w *shortWriter) Write(p []byte) (int, error) {
	limit := -1
	if len(w.limits) > 0 {
		limit, w.limits = w.limits[0], w.limits[1:]
	}
	if limit < 0 || limit >= len(p) {
		w.data = append(w.data, p...)
		return len(p), nil
	}
	w.data = append(w.data, p[:limit]...)
	return limit, io.ErrShortWrite
}

func TestTailTerminatingWriterSeparatesTheRecordAfterAShortWrite(t *testing.T) {
	const first, second = "{\"a\":1}\n", "{\"b\":2}\n"
	for _, tc := range []struct {
		name    string
		tail    string // unterminated bytes that the file holds at open
		limit   int    // bytes that the first underlying write commits
		wantN   int
		wantErr error
		want    string
	}{
		{name: "clean file, prefix", limit: 3, wantN: 3, wantErr: io.ErrShortWrite, want: first[:3] + "\n" + second},
		{name: "clean file, all but the newline", limit: len(first) - 1, wantN: len(first) - 1, wantErr: io.ErrShortWrite, want: first[:len(first)-1] + "\n" + second},
		{name: "clean file, nothing", limit: 0, wantN: 0, wantErr: io.ErrShortWrite, want: second},
		{name: "clean file, whole record", limit: -1, wantN: len(first), want: first + second},
		{name: "tail, separator and prefix", tail: "cut", limit: 4, wantN: 3, wantErr: io.ErrShortWrite, want: "cut\n" + first[:3] + "\n" + second},
		{name: "tail, separator only", tail: "cut", limit: 1, wantN: 0, wantErr: io.ErrShortWrite, want: "cut\n" + second},
		{name: "tail, nothing", tail: "cut", limit: 0, wantN: 0, wantErr: io.ErrShortWrite, want: "cut\n" + second},
		{name: "tail, whole record", tail: "cut", limit: -1, wantN: len(first), want: "cut\n" + first + second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			under := &shortWriter{data: []byte(tc.tail), limits: []int{tc.limit}}
			w := &tailTerminatingWriter{w: under, pending: tc.tail != ""}
			n, err := w.Write([]byte(first))
			if n != tc.wantN || !errors.Is(err, tc.wantErr) {
				t.Fatalf("first write = %d, %v; want %d, %v", n, err, tc.wantN, tc.wantErr)
			}
			// An empty write commits nothing and keeps the state.
			if n, err := w.Write(nil); n != 0 || err != nil {
				t.Fatalf("empty write = %d, %v", n, err)
			}
			if n, err := w.Write([]byte(second)); n != len(second) || err != nil {
				t.Fatalf("second write = %d, %v; want %d, nil", n, err, len(second))
			}
			if got := string(under.data); got != tc.want {
				t.Fatalf("data %q, want %q", got, tc.want)
			}
		})
	}
}

// TestOpenLogFileRotatesTheUnchangedTailAfterAQuietStart covers a start
// whose rotation fails and that writes no record: the unterminated log stays
// byte for byte, and the next successful rotation archives exactly it.
func TestOpenLogFileRotatesTheUnchangedTailAfterAQuietStart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logFile)
	const seeded = "old line\n" + `{"level":"INFO","msg":"cut o` // over the limit, no newline
	writeFile(t, path, seeded)
	archive, _ := blockArchive(t, dir)

	first := openLogForTest(t, dir, smallLogLimit)
	if len(first.Notes) != 1 {
		t.Fatalf("got %d notes, want 1", len(first.Notes))
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != seeded {
		t.Fatalf("the quiet start changed the log: %q", got)
	}

	// The block ends.
	if err := os.RemoveAll(archive); err != nil {
		t.Fatal(err)
	}
	second := openLogForTest(t, dir, smallLogLimit)
	if len(second.Notes) != 0 {
		t.Fatalf("got %d notes after the block ended, want none", len(second.Notes))
	}
	if got := readFile(t, archive); got != seeded {
		t.Fatalf("archive %q, want %q", got, seeded)
	}
	if got := readFile(t, path); got != "" {
		t.Fatalf("the new active log %q is not empty", got)
	}
}

func TestOpenLogFileReportsAnUnopenableLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logFile)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := openLogFile(dir, logRotateBytes)
	checkLogSetupError(t, err, openGuestLog, path)
}

func TestOpenLogFileReportsAnUncreatableStateDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	writeFile(t, path, "occupied")
	_, err := openLogFile(path, logRotateBytes)
	checkLogSetupError(t, err, createLogStateDir, path)
}

func checkLogSetupError(t *testing.T, err error, operation logSetupOperation, path string) {
	t.Helper()
	var setupErr *logSetupError
	if !errors.As(err, &setupErr) || setupErr.operation != operation {
		t.Fatalf("got %v, want log setup error for %q", err, operation)
	}
	var pathErr *os.PathError
	if !errors.As(err, &pathErr) || pathErr.Path != path {
		t.Fatalf("got %v, want wrapped filesystem error for %q", err, path)
	}
}

// TestRunReportsFailedLogRotationInTheActiveLog runs the helper over a log
// that cannot rotate: it starts, serves, and writes one rotation warning
// into the active log.
func TestRunReportsFailedLogRotationInTheActiveLog(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	for _, tc := range []struct {
		name        string
		flagLevel   string
		envLevel    string
		wantServing bool
	}{
		{name: "default", wantServing: true},
		{name: "info flag", flagLevel: "info", wantServing: true},
		{name: "error flag", flagLevel: "error"},
		{name: "error environment", envLevel: "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envLogLevel, tc.envLevel)
			processor := &guestLogProcessor{}
			stateDir := t.TempDir()
			path := filepath.Join(stateDir, logFile)
			const oldLog = "old log line\n"
			writeFile(t, path, oldLog)
			archive, inner := blockArchive(t, stateDir)
			sock := filepath.Join(shortSocketDir(t), "g.sock")

			args := startupFixtureArgs("unix://"+sock, stateDir)
			if tc.flagLevel != "" {
				args = append(args, "--log-level", tc.flagLevel)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			code := make(chan int, 1)
			go func() {
				code <- run(ctx, args, func(dir string) (logOutput, error) {
					return openLogFile(dir, smallLogLimit)
				}, processor)
			}()
			waitServing(t, sock, code, nil)
			cancel()
			select {
			case c := <-code:
				if c != 0 {
					t.Fatalf("helper exit code %d, want 0", c)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("helper did not exit")
			}

			data := readFile(t, path)
			if got := readFile(t, inner); got != "archive content" {
				t.Fatalf("archive content %q after the failed rotation", got)
			}

			const rotationMessage = "log rotation failed; appending to the active log"
			const servingMessage = "guest helper serving"
			records := appendedLogRecords(t, data, oldLog)
			wantCount := 1
			if tc.wantServing {
				wantCount++
			}
			if len(records) != wantCount {
				t.Fatalf("got %d records, want %d: %q", len(records), wantCount, data)
			}
			warning := records[0]
			errorText, _ := warning["error"].(string)
			if warning["msg"] != rotationMessage || warning["level"] != "WARN" ||
				warning["component"] != "ownsand-guest" || warning["operation"] != "rotate" ||
				warning["path"] != path || warning["archive"] != archive ||
				warning["limit_bytes"] != float64(smallLogLimit) || errorText == "" {
				t.Fatalf("unexpected first record: %v", warning)
			}
			if tc.wantServing && (records[1]["msg"] != servingMessage || records[1]["level"] != "INFO") {
				t.Fatalf("unexpected second record: %v", records[1])
			}
			var sdkServing bool
			for _, record := range processor.records {
				switch record.Body().AsString() {
				case rotationMessage:
					t.Error("rotation warning reached the Logs SDK")
				case servingMessage:
					sdkServing = true
				}
			}
			if sdkServing != tc.wantServing || !processor.closed {
				t.Fatalf("SDK serving record = %t, want %t, shutdown called = %t", sdkServing, tc.wantServing, processor.closed)
			}
		})
	}
}

// TestRunClosesTheLogWhenItReturns checks that run releases the log output
// on every return after the opener succeeded. A log file handle that stays
// open blocks the removal of the file on Windows.
func TestRunClosesTheLogWhenItReturns(t *testing.T) {
	var closed int
	// An invalid clock mode ends run after the logger exists and before the
	// helper listens.
	code := run(context.Background(), append([]string{"--state-dir", t.TempDir(), "--clock", "bogus"}, fixtureLogLevelArgs...),
		func(string) (logOutput, error) {
			return logOutput{W: io.Discard, Close: func() error { closed++; return nil }}, nil
		})
	if code != 2 {
		t.Fatalf("exit code %d, want 2", code)
	}
	if closed != 1 {
		t.Fatalf("the log was closed %d times, want once", closed)
	}
}
