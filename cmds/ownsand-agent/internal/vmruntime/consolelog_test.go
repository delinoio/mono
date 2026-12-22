// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// logRecords collects the JSON records of a test logger.
type logRecords struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logRecords) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func newTestLogger(w io.Writer) *slog.Logger { return slog.New(slog.NewJSONHandler(w, nil)) }

func (l *logRecords) records(t *testing.T) []map[string]any {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(l.buf.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func TestCappedLogKeepsPrefixAndConsumesRest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firecracker.log")
	rec := &logRecords{}
	w, err := OpenCappedLog(path, 64, newTestLogger(rec), "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	var want []byte
	var sent int
	for i := 0; i < 10; i++ {
		chunk := bytes.Repeat([]byte{byte('a' + i)}, 20)
		n, err := w.Write(chunk)
		if err != nil || n != len(chunk) {
			t.Fatalf("write %d = %d, %v: the writer must consume every byte", i, n, err)
		}
		sent += n
		want = append(want, chunk...)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want[:64]) {
		t.Fatalf("file = %q, want the first 64 bytes %q (sent %d)", got, want[:64], sent)
	}
	st, _ := os.Stat(path)
	// Windows reports 0666 for every writable file; POSIX modes do not apply.
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", st.Mode().Perm())
	}
	var capEvents int
	for _, r := range rec.records(t) {
		if r["sandbox_id"] != "sbx" {
			t.Fatalf("record without the sandbox ID: %v", r)
		}
		if strings.Contains(r["msg"].(string), "reached the cap") {
			capEvents++
		}
		if strings.Contains(string(mustJSON(t, r)), "aaaa") {
			t.Fatalf("console content in a log record: %v", r)
		}
	}
	if capEvents != 1 {
		t.Fatalf("%d cap events logged, want exactly 1", capEvents)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCappedLogBelowCapIsCaptured(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firecracker.log")
	rec := &logRecords{}
	w, err := OpenCappedLog(path, 64, newTestLogger(rec), "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("boot ok\n"))
	w.Write([]byte("ready\n"))
	w.Close()
	got, _ := os.ReadFile(path)
	if string(got) != "boot ok\nready\n" {
		t.Fatalf("file = %q", got)
	}
	if n := len(rec.records(t)); n != 0 {
		t.Fatalf("%d log records below the cap", n)
	}
}

// An oversized log (written by a version without a cap) is trimmed on open,
// and a later launch in the same directory counts what is already there.
func TestCappedLogTrimsAndCountsExistingBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firecracker.log")
	// The bytes below the cap depend on their position and differ from every
	// byte above it, so a trim that keeps other bytes at the right length
	// fails the comparisons.
	seed := bytes.Repeat([]byte{0xff}, 128)
	for i := range 64 {
		seed[i] = byte(i + 1)
	}
	if err := os.WriteFile(path, seed, 0o644); err != nil {
		t.Fatal(err)
	}
	assertPrefix := func(when string) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, seed[:64]) {
			t.Fatalf("file %s = %x, want the original first 64 bytes %x", when, got, seed[:64])
		}
	}
	rec := &logRecords{}
	w, err := OpenCappedLog(path, 64, newTestLogger(rec), "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	assertPrefix("after open")
	w.Write([]byte("more"))
	w.Close()
	assertPrefix("after a write at the cap")

	// First launch writes 40 bytes, a second launch (boot fallback) may add 24.
	path2 := filepath.Join(t.TempDir(), "firecracker.log")
	w1, _ := OpenCappedLog(path2, 64, newTestLogger(io.Discard), "sbx", ConsoleLogKindFirecracker)
	w1.Write(bytes.Repeat([]byte("1"), 40))
	w1.Close()
	w2, err := OpenCappedLog(path2, 64, newTestLogger(io.Discard), "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	w2.Write(bytes.Repeat([]byte("2"), 100))
	w2.Close()
	got, _ := os.ReadFile(path2)
	want := strings.Repeat("1", 40) + strings.Repeat("2", 24)
	if string(got) != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

// Stdout and stderr of one process write through the same value
// concurrently; run with -race.
func TestCappedLogConcurrentWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firecracker.log")
	w, err := OpenCappedLog(path, 1000, newTestLogger(io.Discard), "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				if n, err := w.Write([]byte("0123456789")); n != 10 || err != nil {
					t.Errorf("write = %d, %v", n, err)
				}
			}
		}()
	}
	wg.Wait()
	w.Close()
	if st, _ := os.Stat(path); st.Size() != 1000 {
		t.Fatalf("size = %d, want 1000", st.Size())
	}
}

// A failing file write is logged once with the sandbox ID and the error; the
// writer keeps consuming, so the child never blocks.
func TestCappedLogWriteFailureIsLoggedOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firecracker.log")
	rec := &logRecords{}
	w, err := OpenCappedLog(path, 64, newTestLogger(rec), "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	w.f.Close() // every later file write fails
	oversized := bytes.Repeat([]byte("x"), 100)
	for i := 0; i < 2; i++ {
		if n, err := w.Write(oversized); n != len(oversized) || err != nil {
			t.Fatalf("write = %d, %v", n, err)
		}
	}
	records := rec.records(t)
	if len(records) != 1 {
		t.Fatalf("got %d log records, want only the write failure", len(records))
	}
	r := records[0]
	if r["msg"] != "firecracker log write failed; discarding further output" ||
		r["sandbox_id"] != "sbx" || r["error"] == nil || r["error"] == "" {
		t.Fatalf("unexpected failure record: %v", r)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != 0 {
		t.Fatalf("file size = %d, want 0", st.Size())
	}
}

// The event text comes from the kind: the Firecracker wording is stable, and
// the Hyper-V console uses its own noun.
func TestCappedLogEventTextFollowsKind(t *testing.T) {
	cases := []struct {
		kind ConsoleLogKind
		noun string
	}{
		{ConsoleLogKindFirecracker, "firecracker log"},
		{ConsoleLogKindConsole, "console log"},
	}
	for _, tc := range cases {
		t.Run(tc.noun, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "x.log")
			if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 100), 0o600); err != nil {
				t.Fatal(err)
			}
			rec := &logRecords{}
			w, err := OpenCappedLog(path, 64, newTestLogger(rec), "sbx", tc.kind)
			if err != nil {
				t.Fatal(err)
			}
			w.Write([]byte("more"))
			w.f.Close()
			w.Write([]byte("more")) // the cap is already reached: no failure event
			w.Close()
			var msgs []string
			for _, r := range rec.records(t) {
				msgs = append(msgs, r["msg"].(string))
			}
			want := []string{
				"oversized " + tc.noun + " trimmed to the cap",
				tc.noun + " reached the cap; discarding further output",
			}
			if strings.Join(msgs, "|") != strings.Join(want, "|") {
				t.Fatalf("messages = %q, want %q", msgs, want)
			}
		})
	}
}

func TestOpenCappedLogRejectsUnspecifiedKind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	if _, err := OpenCappedLog(path, 64, newTestLogger(io.Discard), "sbx", ConsoleLogKindUnspecified); err == nil {
		t.Fatal("unspecified kind accepted")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file created for a rejected kind: %v", err)
	}
}

// A write after Close (a producer that outlives the copy) is consumed
// without an error or a log event, even when it exceeds the free space.
func TestCappedLogWriteAfterCloseIsConsumed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	rec := &logRecords{}
	w, err := OpenCappedLog(path, 64, newTestLogger(rec), "sbx", ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	prefix := strings.Repeat("a", 60)
	w.Write([]byte(prefix))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("second Close = %v", err)
	}
	if n, err := w.Write([]byte("0123456789")); n != 10 || err != nil {
		t.Fatalf("write after Close = %d, %v", n, err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != prefix {
		t.Fatalf("file = %q", got)
	}
	if n := len(rec.records(t)); n != 0 {
		t.Fatalf("%d log records for a write after Close", n)
	}
}

func TestCappedLogOpenWriteBeyondLimitReportsCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	rec := &logRecords{}
	w, err := OpenCappedLog(path, 64, newTestLogger(rec), "sbx", ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })

	prefix := strings.Repeat("a", 60)
	w.Write([]byte(prefix))
	if n, err := w.Write([]byte("0123456789")); n != 10 || err != nil {
		t.Fatalf("write = %d, %v", n, err)
	}
	records := rec.records(t)
	if len(records) != 1 || records[0]["msg"] != "console log reached the cap; discarding further output" ||
		records[0]["limit_bytes"] != float64(64) {
		t.Fatalf("cap records = %v, want one cap record with limit_bytes 64", records)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != prefix+"0123" {
		t.Fatalf("file = %q, want the first 64 bytes", got)
	}
}

// capRecords returns the cap events of the records.
func capRecords(records []map[string]any) []map[string]any {
	var out []map[string]any
	for _, r := range records {
		if msg, _ := r["msg"].(string); strings.HasSuffix(msg, "reached the cap; discarding further output") {
			out = append(out, r)
		}
	}
	return out
}

// A restore writer that reaches the cap and the cold-boot fallback writer on
// the same file log the cap event once, and the kept prefix does not change.
func TestCappedLogCapEventIsLoggedOncePerFileAcrossOpenings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firecracker.log")
	rec := &logRecords{}
	logger := newTestLogger(rec)

	restore, err := OpenCappedLog(path, 64, logger, "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	restore.Write(bytes.Repeat([]byte("r"), 100))
	restore.Close()

	fallback, err := OpenCappedLog(path, 64, logger, "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := fallback.Write(bytes.Repeat([]byte("f"), 100)); n != 100 || err != nil {
		t.Fatalf("fallback write = %d, %v", n, err)
	}
	fallback.Close()

	if caps := capRecords(rec.records(t)); len(caps) != 1 {
		t.Fatalf("got %d cap events, want 1: %v", len(caps), caps)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Repeat("r", 64); string(got) != want {
		t.Fatalf("file = %q, want the prefix of the first writer", got)
	}
}

// A first launch that fills the file exactly to the cap drops nothing and logs
// no event; the first overflow on the second launch logs the event once.
func TestCappedLogFirstOverflowOnSecondOpeningWarnsOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "console.log")
	rec := &logRecords{}
	logger := newTestLogger(rec)

	first, err := OpenCappedLog(path, 64, logger, "sbx", ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	first.Write(bytes.Repeat([]byte("1"), 64))
	first.Close()
	if caps := capRecords(rec.records(t)); len(caps) != 0 {
		t.Fatalf("got %d cap events after an exact fill, want 0", len(caps))
	}

	second, err := OpenCappedLog(path, 64, logger, "sbx", ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	second.Write([]byte("overflow"))
	second.Write([]byte("overflow"))
	second.Close()
	if caps := capRecords(rec.records(t)); len(caps) != 1 {
		t.Fatalf("got %d cap events, want 1: %v", len(caps), caps)
	}

	third, err := OpenCappedLog(path, 64, logger, "sbx", ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	third.Write([]byte("overflow"))
	third.Close()
	if caps := capRecords(rec.records(t)); len(caps) != 1 {
		t.Fatalf("got %d cap events after a third opening, want 1", len(caps))
	}
}

// A file that is recreated below the cap is a new file: its cap event is not
// hidden by the entry of the file that was at the path before.
func TestCappedLogRecreatedFileWarnsAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "console.log")
	rec := &logRecords{}
	logger := newTestLogger(rec)

	old, err := OpenCappedLog(path, 64, logger, "sbx", ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	old.Write(bytes.Repeat([]byte("a"), 100))
	old.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	fresh, err := OpenCappedLog(path, 64, logger, "sbx", ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	fresh.Write(bytes.Repeat([]byte("b"), 100))
	fresh.Close()
	if caps := capRecords(rec.records(t)); len(caps) != 2 {
		t.Fatalf("got %d cap events for two files, want 2", len(caps))
	}
}
