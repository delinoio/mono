// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// makeWedgedLog replaces the firecracker log of dir by a FIFO that nothing
// reads. A write to it blocks once the pipe buffer is full, like a write to
// stalled storage. The returned file keeps the FIFO open for reading and
// writing, which lets the agent open it for appending without blocking; the
// test never reads from it.
func makeWedgedLog(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, logFile)
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	hold, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open the FIFO: %v", err)
	}
	t.Cleanup(func() { _ = hold.Close() })
}

// A write to the console log that never returns must not keep the exit of a
// child unpublished: the child is reaped, the launch publishes its exit after
// a bounded wait for the output, and a later stop returns at once.
func TestStartProcessStalledLogWriteDoesNotHoldExit(t *testing.T) {
	// The fake prints more than the FIFO holds (64 KiB on Linux), so the copy
	// of its output blocks in a write to the FIFO, but less than the FIFO, the
	// copy buffer and the output pipe hold together (about 160 KiB), so the
	// child itself never blocks and exits while the write is still stalled.
	bin := writeFakeFirecracker(t, `head -c 120000 /dev/zero | tr '\0' a; exit 0`)
	r := bareRuntime(Options{Binary: bin, VMsDir: t.TempDir()})
	r.logDrainTimeout, r.logAbandonTimeout = 300*time.Millisecond, 300*time.Millisecond
	r.stopTimeout = 5 * time.Second
	dir := r.vmDir("sbx")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	makeWedgedLog(t, dir)
	v := &vm{id: "sbx", dir: dir}

	start := time.Now()
	// The fake never opens the API socket and exits, so startProcess fails;
	// the exit channel is what is under test.
	_ = r.startProcess(context.Background(), v)
	select {
	case <-v.exited:
	case <-time.After(15 * time.Second):
		t.Fatal("a stalled log write kept the exit of the reaped child unpublished")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("exit published after %s, want a bounded wait", elapsed)
	}
	begin := time.Now()
	if err := r.stop(v); err != nil {
		t.Fatalf("stop after the exit: %v", err)
	}
	if elapsed := time.Since(begin); elapsed > time.Second {
		t.Fatalf("stop took %s after the exit was published", elapsed)
	}
}

// A normal child whose log write completes keeps its output, and the exit is
// published only after the output drained.
func TestStartProcessPublishesExitAfterOutputDrained(t *testing.T) {
	bin := writeFakeFirecracker(t, `echo drained; exit 0`)
	r := bareRuntime(Options{Binary: bin, VMsDir: t.TempDir()})
	dir := r.vmDir("sbx")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	v := &vm{id: "sbx", dir: dir}
	runFake(t, r, v)
	got, err := os.ReadFile(filepath.Join(dir, logFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "drained\n" {
		t.Fatalf("log = %q, want the output of the child", got)
	}
}

// A descendant that keeps the output pipe open after the child exited ends
// the wait at the drain timeout: the exit is published, and the output that
// reached the log before is kept.
func TestStartProcessStrayDescendantDoesNotHoldExit(t *testing.T) {
	bin := writeFakeFirecracker(t, `echo before; sleep 3 & exit 0`)
	r := bareRuntime(Options{Binary: bin, VMsDir: t.TempDir()})
	r.logDrainTimeout, r.logAbandonTimeout = 200*time.Millisecond, 200*time.Millisecond
	dir := r.vmDir("sbx")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	v := &vm{id: "sbx", dir: dir}
	start := time.Now()
	runFake(t, r, v)
	if elapsed := time.Since(start); elapsed > 2500*time.Millisecond {
		t.Fatalf("exit published after %s, want the drain timeout to end the wait", elapsed)
	}
	got, err := os.ReadFile(filepath.Join(dir, logFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "before\n" {
		t.Fatalf("log = %q, want the output written before the exit", got)
	}
}
