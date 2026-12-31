// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// consoleFallbackOutput is larger than the pipe buffers, so a guest write of
// this size completes only while a drain consumes the pipe.
const consoleFallbackOutput = 512 << 10

// consolePipe returns a pipe that stands for the guest console output of one
// VM attempt.
func consolePipe(t *testing.T) (reader, writer *os.File) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		writer.Close()
		reader.Close()
	})
	return reader, writer
}

// attachTestConsole starts the drain of one attempt like attachConsole does,
// without the native serial attachment.
func attachTestConsole(r *Runtime, v *vm, reader *os.File) *consoleDrain {
	v.stopMu.Lock()
	defer v.stopMu.Unlock()
	v.consoleOut = r.startConsole(v, reader)
	return v.consoleOut
}

// guestWrite writes p to the console pipe and fails the test when the write
// does not complete, which is how a guest sees a console that is not drained.
func guestWrite(t *testing.T, w *os.File, p []byte) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := w.Write(p)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("guest console write: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the guest console write blocked")
	}
}

func TestVirtualizationFallbackConsoleDrainsWhileTheRestoreLogWriteIsPending(t *testing.T) {
	t.Parallel()
	const limit = 256 << 10
	// The log file is a pipe that nobody reads yet, so its writes stall.
	logReader, logWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	console, err := vmruntime.NewCappedLog(logWriter, limit, slog.Default(), "sandbox", vmruntime.ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	t.Cleanup(func() {
		if !released {
			logReader.Close()
		}
		console.Close()
	})
	r := &Runtime{logger: slog.Default()}
	v := &vm{id: "sandbox", console: console}

	restoreReader, restoreWriter := consolePipe(t)
	restore := attachTestConsole(r, v, restoreReader)
	// The write ends with an error when the stop closes the read end.
	go func() { _, _ = restoreWriter.Write(bytes.Repeat([]byte("r"), consoleFallbackOutput)) }()
	if err := r.stopVM(v); err != nil {
		t.Fatal(err)
	}
	select {
	case <-restore.done:
		t.Fatal("the restore log write did not stay pending past the drain deadline")
	default:
	}

	fallbackReader, fallbackWriter := consolePipe(t)
	fallback := attachTestConsole(r, v, fallbackReader)
	guestWrite(t, fallbackWriter, bytes.Repeat([]byte("d"), consoleFallbackOutput))
	select {
	case <-restore.done:
		t.Fatal("the restore log write ended before the fallback check")
	default:
	}

	// The file system returns the write: later fallback output is logged.
	logged := make(chan []byte, 1)
	released = true
	go func() {
		defer logReader.Close()
		data, _ := io.ReadAll(logReader)
		logged <- data
	}()
	select {
	case <-restore.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the abandoned drain did not end after its log write returned")
	}
	guestWrite(t, fallbackWriter, bytes.Repeat([]byte("f"), consoleFallbackOutput))
	fallbackWriter.Close()
	if fallback.finish(5 * time.Second) {
		t.Fatal("the fallback drain did not reach EOF")
	}
	if err := console.Close(); err != nil {
		t.Fatal(err)
	}
	var data []byte
	select {
	case data = <-logged:
	case <-time.After(5 * time.Second):
		t.Fatal("the log did not reach EOF")
	}
	if len(data) != limit {
		t.Fatalf("log holds %d bytes, want the shared cap %d", len(data), limit)
	}
	restored := len(data) - len(bytes.TrimLeft(data, "r"))
	if restored == 0 || restored == limit || len(bytes.Trim(data[restored:], "df")) != 0 ||
		!bytes.HasSuffix(data, []byte("f")) {
		t.Fatalf("log holds %d restore bytes, want restore output and then fallback output", restored)
	}
}

// TestVirtualizationFallbackConsoleSharesTheCapAfterATimelyRestore is the
// control: with a log that accepts writes, both attempts are logged under one
// cap.
func TestVirtualizationFallbackConsoleSharesTheCapAfterATimelyRestore(t *testing.T) {
	t.Parallel()
	const limit = 12
	path := filepath.Join(t.TempDir(), consoleFile)
	console, err := vmruntime.OpenCappedLog(path, limit, slog.Default(), "sandbox", vmruntime.ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { console.Close() })
	r := &Runtime{logger: slog.Default()}
	v := &vm{id: "sandbox", console: console}

	for _, output := range []string{"restore\n", "fallback\n"} {
		reader, writer := consolePipe(t)
		drain := attachTestConsole(r, v, reader)
		guestWrite(t, writer, []byte(output))
		writer.Close()
		if err := r.stopVM(v); err != nil {
			t.Fatal(err)
		}
		if drain.wasAbandoned() || v.consoleStalled != nil {
			t.Fatal("a timely drain was treated as stalled")
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "restore\nfall" {
		t.Fatalf("log = %q, want both attempts under the shared cap", got)
	}
}
