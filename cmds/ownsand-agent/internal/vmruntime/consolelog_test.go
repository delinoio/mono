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
	"sync/atomic"
	"testing"
	"time"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// A log that exists with wider permissions (for example from an older agent
// version) is set to owner-only when it is opened, and the bytes below the cap
// stay as they are. A new log gets owner-only permissions under a permissive
// umask. Windows has no owner-only mode bits, so the mode is not checked there.
func TestOpenCappedLogSetsOwnerOnlyMode(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no owner-only mode bits")
	}
	const limit = 64
	assertMode := func(path string) {
		t.Helper()
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := st.Mode().Perm(); got != 0o600 {
			t.Fatalf("mode of %s = %o, want 600", filepath.Base(path), got)
		}
	}
	for _, kind := range []ConsoleLogKind{ConsoleLogKindFirecracker, ConsoleLogKindConsole} {
		t.Run("existing below the cap", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "log")
			if err := os.WriteFile(path, []byte("seed"), 0o644); err != nil {
				t.Fatal(err)
			}
			// WriteFile applies the umask, so set the wide mode explicitly.
			if err := os.Chmod(path, 0o666); err != nil {
				t.Fatal(err)
			}
			w, err := OpenCappedLog(path, limit, newTestLogger(io.Discard), "sbx", kind)
			if err != nil {
				t.Fatal(err)
			}
			assertMode(path)
			w.Write([]byte("-more"))
			w.Close()
			assertMode(path)
			got, _ := os.ReadFile(path)
			if string(got) != "seed-more" {
				t.Fatalf("file = %q, want %q", got, "seed-more")
			}
		})
		t.Run("existing oversized", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "log")
			if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 2*limit), 0o644); err != nil {
				t.Fatal(err)
			}
			w, err := OpenCappedLog(path, limit, newTestLogger(io.Discard), "sbx", kind)
			if err != nil {
				t.Fatal(err)
			}
			w.Close()
			assertMode(path)
			if st, _ := os.Stat(path); st.Size() != limit {
				t.Fatalf("size = %d, want %d", st.Size(), limit)
			}
		})
		t.Run("new file", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "log")
			w, err := OpenCappedLog(path, limit, newTestLogger(io.Discard), "sbx", kind)
			if err != nil {
				t.Fatal(err)
			}
			w.Close()
			assertMode(path)
		})
	}
}

// Stdout and stderr of one process write through the same value
// concurrently; run with -race.
func TestCappedLogConcurrentWriters(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// A first launch that fills the file exactly to the cap drops nothing and logs
// no event; the first overflow on the second launch logs the event once.
func TestCappedLogFirstOverflowOnSecondOpeningWarnsOnce(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

// capWarned reports whether the registry holds the cap-event entry of path.
func capWarned(path string) bool {
	capWarnedPaths.Lock()
	defer capWarnedPaths.Unlock()
	_, ok := capWarnedPaths.paths[capWarnedKey(path)]
	return ok
}

// overflowCappedLog opens the log at path with a 64-byte cap, writes more than
// the cap and closes it, so the registry holds the entry of the file.
func overflowCappedLog(t *testing.T, path string, rec *logRecords) {
	t.Helper()
	log, err := OpenCappedLog(path, 64, newTestLogger(rec), "sbx", ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	log.Write(bytes.Repeat([]byte("x"), 100))
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
}

// ForgetCappedLog releases the entry of one removed log, keeps the entry of
// another capped log, and does nothing for a path without an entry.
func TestForgetCappedLogReleasesOnlyThePathEntry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	retired := filepath.Join(dir, "retired", "console.log")
	kept := filepath.Join(dir, "kept", "console.log")
	for _, p := range []string{retired, kept} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	rec := &logRecords{}
	overflowCappedLog(t, retired, rec)
	overflowCappedLog(t, kept, rec)
	t.Cleanup(func() { ForgetCappedLog(retired); ForgetCappedLog(kept) })

	// Closing and reopening the same capped file keeps one warning.
	reopened, err := OpenCappedLog(retired, 64, newTestLogger(rec), "sbx", ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	reopened.Write([]byte("more"))
	reopened.Close()
	if caps := capRecords(rec.records(t)); len(caps) != 2 {
		t.Fatalf("got %d cap events for two files after a reopen, want 2", len(caps))
	}
	if !capWarned(retired) || !capWarned(kept) {
		t.Fatalf("entries before forget: retired=%v kept=%v, want both", capWarned(retired), capWarned(kept))
	}

	ForgetCappedLog(retired)
	if capWarned(retired) {
		t.Fatal("the entry of the forgotten log remains")
	}
	if !capWarned(kept) {
		t.Fatal("forgetting one log released the entry of another")
	}

	// A path that never had an entry, and a path forgotten twice, are no-ops.
	ForgetCappedLog(filepath.Join(dir, "never", "console.log"))
	ForgetCappedLog(retired)
	if !capWarned(kept) {
		t.Fatal("a no-op forget released an unrelated entry")
	}
}

// A log recreated at a forgotten path logs its own cap event, also when the
// new file already sits at the cap when it is opened.
func TestForgetCappedLogRecreatedLogWarnsAgain(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "console.log")
	rec := &logRecords{}
	overflowCappedLog(t, path, rec)
	t.Cleanup(func() { ForgetCappedLog(path) })

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	ForgetCappedLog(path)
	if err := os.WriteFile(path, bytes.Repeat([]byte("n"), 64), 0o600); err != nil {
		t.Fatal(err)
	}
	overflowCappedLog(t, path, rec)
	if caps := capRecords(rec.records(t)); len(caps) != 2 {
		t.Fatalf("got %d cap events across a retired path, want 2", len(caps))
	}
}

// A closed writer does not add its entry again, so a forget after the close
// is final even when a stalled write ends later.
func TestForgetCappedLogAfterCloseIsFinal(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "console.log")
	rec := &logRecords{}
	log, err := OpenCappedLog(path, 64, newTestLogger(rec), "sbx", ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	log.Write(bytes.Repeat([]byte("x"), 64))
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	log.Write([]byte("late"))
	if capWarned(path) {
		t.Fatal("a closed writer added an entry")
	}
}

// stalledPipeLog returns a CappedLog whose file is the write end of a pipe
// that nobody reads, and a function that starts collecting what the log wrote.
// A write larger than the pipe buffer stalls in the file write until collect
// runs. collect returns the bytes that reached the pipe once the log closed.
func stalledPipeLog(t *testing.T, limit int64) (log *CappedLog, collect func() func() []byte) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	log, err = NewCappedLog(w, limit, newTestLogger(io.Discard), "sbx", ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close(); _ = r.Close() })
	return log, func() func() []byte {
		var got bytes.Buffer
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = io.Copy(&got, r)
		}()
		return func() []byte {
			_ = log.Close()
			<-done
			return got.Bytes()
		}
	}
}

// TestCappedLogWriteUnlessEvaluatesTheGateInTheWriteOrder blocks one write in
// the file and queues a second write behind it. The gate flips while the
// second write waits; it must see the flip when it gets its turn, write
// nothing and leave the cap to the next writer.
func TestCappedLogWriteUnlessEvaluatesTheGateInTheWriteOrder(t *testing.T) {
	t.Parallel()
	const limit = 1 << 20
	log, collect := stalledPipeLog(t, limit)
	stalled := make([]byte, 200_000)
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		_, _ = log.Write(stalled)
	}()
	// Wait until the first write holds the write order and blocks in the file.
	waitFor(t, "the first write holds the write order", func() bool {
		if !log.writeMu.TryLock() {
			return true
		}
		log.writeMu.Unlock()
		return false
	})

	var canceled atomic.Bool
	var gateCalls atomic.Int32
	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		n, err := log.WriteUnless([]byte("late"), func() bool {
			gateCalls.Add(1)
			return canceled.Load()
		})
		if n != 4 || err != nil {
			t.Errorf("WriteUnless = (%d, %v), want (4, nil)", n, err)
		}
	}()
	// The gate has not run yet: the second write waits for its turn.
	time.Sleep(50 * time.Millisecond)
	if got := gateCalls.Load(); got != 0 {
		t.Fatalf("the gate ran %d times before the write got its turn, want 0", got)
	}
	canceled.Store(true)

	read := collect()
	for _, c := range []chan struct{}{firstDone, secondDone} {
		select {
		case <-c:
		case <-time.After(10 * time.Second):
			t.Fatal("a write did not return after the file write was released")
		}
	}
	if got := gateCalls.Load(); got != 1 {
		t.Fatalf("the gate ran %d times, want once", got)
	}
	// The cap is untouched: the next writer still gets its bytes.
	if _, err := log.Write([]byte("boot")); err != nil {
		t.Fatal(err)
	}
	got := read()
	want := append(append([]byte(nil), stalled...), "boot"...)
	if !bytes.Equal(got, want) {
		t.Fatalf("log bytes = %d, ends %q; want the stalled write and %q only", len(got), tail(got, 8), "boot")
	}
}

// TestCappedLogWriteUnlessWritesWhenTheGateStaysOpen is the control: a gate that
// never cancels leaves the log identical to Write, and a nil gate is allowed.
func TestCappedLogWriteUnlessWritesWhenTheGateStaysOpen(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "console.log")
	log, err := OpenCappedLog(path, 8, newTestLogger(io.Discard), "sbx", ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := log.WriteUnless([]byte("abc"), func() bool { return false }); n != 3 || err != nil {
		t.Fatalf("open gate = (%d, %v), want (3, nil)", n, err)
	}
	if n, err := log.WriteUnless([]byte("def"), nil); n != 3 || err != nil {
		t.Fatalf("nil gate = (%d, %v), want (3, nil)", n, err)
	}
	if n, err := log.WriteUnless([]byte("skipped"), func() bool { return true }); n != 7 || err != nil {
		t.Fatalf("canceled = (%d, %v), want (7, nil)", n, err)
	}
	if n, err := log.WriteUnless([]byte("ghijkl"), nil); n != 6 || err != nil {
		t.Fatalf("over the cap = (%d, %v), want (6, nil)", n, err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The canceled write took none of the 8 bytes of the cap.
	if string(got) != "abcdefgh" {
		t.Fatalf("console.log = %q, want %q", got, "abcdefgh")
	}
}

func tail(b []byte, n int) []byte {
	if len(b) > n {
		return b[len(b)-n:]
	}
	return b
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// The budget of a file follows the file, not a stale reservation: a write that
// failed gives its bytes back, and a file that was removed and recreated
// without ForgetCappedLog starts from its own size.
func TestCappedLogBudgetTracksTheFile(t *testing.T) {
	t.Parallel()
	logger := newTestLogger(io.Discard)
	path := filepath.Join(t.TempDir(), "firecracker.log")
	w1, err := OpenCappedLog(path, 64, logger, "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	w1.Write(bytes.Repeat([]byte("1"), 40))
	w1.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	w2, err := OpenCappedLog(path, 64, logger, "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	w2.Write(bytes.Repeat([]byte("2"), 100))
	w2.Close()
	got, _ := os.ReadFile(path)
	if want := strings.Repeat("2", 64); string(got) != want {
		t.Fatalf("recreated file = %q, want %q", got, want)
	}

	// A write that fails gives its reservation back.
	path3 := filepath.Join(t.TempDir(), "firecracker.log")
	w3, err := OpenCappedLog(path3, 64, logger, "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	w3.f.Close() // the next file write fails
	w3.Write(bytes.Repeat([]byte("3"), 40))
	w3.budget.mu.Lock()
	reserved, inflight := w3.budget.reserved, w3.budget.inflight
	w3.budget.mu.Unlock()
	if reserved != 0 || inflight != 0 {
		t.Fatalf("budget after a failed write = %d reserved, %d in flight, want 0 and 0", reserved, inflight)
	}
}

// Exactly the cap fills the file; the output after it is consumed without an
// error, and a later opening of the full file keeps it unchanged.
func TestCappedLogBoundaryAtExactlyTheCap(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "firecracker.log")
	logger := newTestLogger(io.Discard)
	w, err := OpenCappedLog(path, ConsoleLogLimit, logger, "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := w.Write(bytes.Repeat([]byte("a"), int(ConsoleLogLimit))); n != int(ConsoleLogLimit) || err != nil {
		t.Fatalf("Write at the cap = %d, %v", n, err)
	}
	if n, err := w.Write([]byte("extra")); n != 5 || err != nil {
		t.Fatalf("Write after the cap = %d, %v, want the bytes consumed and no error", n, err)
	}
	w.Close()
	w2, err := OpenCappedLog(path, ConsoleLogLimit, logger, "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := w2.Write([]byte("extra")); n != 5 || err != nil {
		t.Fatalf("Write on the later opening = %d, %v", n, err)
	}
	w2.Close()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != ConsoleLogLimit {
		t.Fatalf("file size = %d, want the cap %d", st.Size(), ConsoleLogLimit)
	}
}
