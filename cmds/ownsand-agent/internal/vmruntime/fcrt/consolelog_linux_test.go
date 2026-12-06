// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// writeFakeFirecracker writes an executable shell script that stands in for
// the firecracker binary and runs body.
func writeFakeFirecracker(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "firecracker")
	writeExecutable(t, p, "#!/bin/sh\n"+body+"\n")
	return p
}

// runFake starts the fake binary through startProcess and waits for it to
// exit. The fake never opens the API socket, so startProcess itself reports
// "exited during start"; the log file is what is under test.
func runFake(t *testing.T, r *Runtime, v *vm) {
	t.Helper()
	_ = r.startProcess(context.Background(), v)
	select {
	case <-v.exited:
	case <-time.After(30 * time.Second):
		t.Fatal("fake firecracker did not exit")
	}
}

func TestStartProcessCapsFirecrackerLog(t *testing.T) {
	// Each stream writes 2 MB. Create the marker only after every write succeeds.
	// The launch counter file makes the two launches print distinct first
	// lines, so the test can tell retained first-boot bytes from rewritten ones.
	bin := writeFakeFirecracker(t, `set -e
if [ -f launch-count ]; then
    echo START-2
else
    echo START-1
    : > launch-count
fi
cat console-payload
tr a b < console-payload >&2
echo UNREACHABLE-TAIL
: > console-complete`)
	vmsDir := t.TempDir()
	r := bareRuntime(Options{Binary: bin, VMsDir: vmsDir})
	dir := r.vmDir("sbx")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "console-payload"), bytes.Repeat([]byte("a"), 2_000_000), 0o600); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "console-complete")
	v := &vm{id: "sbx", dir: dir}
	runFake(t, r, v)

	path := filepath.Join(dir, logFile)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(got)) != vmruntime.ConsoleLogLimit {
		t.Fatalf("log size = %d, want the cap %d", len(got), vmruntime.ConsoleLogLimit)
	}
	if !bytes.HasPrefix(got, []byte("START-1\naaaa")) {
		t.Fatalf("log does not keep the first bytes: %q", got[:16])
	}
	if bytes.Contains(got, []byte("UNREACHABLE-TAIL")) {
		t.Fatal("output beyond the cap was kept")
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat the capped log: %v", err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", st.Mode().Perm())
	}

	// Removing the first marker makes the fallback launch prove its own writes.
	if err := os.Remove(marker); err != nil {
		t.Fatalf("first launch did not mark its console writes complete: %v", err)
	}

	// A second launch in the same directory (boot fallback) cannot grow the
	// log beyond the cap.
	v2 := &vm{id: "sbx", dir: dir}
	runFake(t, r, v2)
	st, err = os.Stat(path)
	if err != nil {
		t.Fatalf("stat the log after a second launch: %v", err)
	}
	if st.Size() != vmruntime.ConsoleLogLimit {
		t.Fatalf("log size after a second launch = %d, want %d", st.Size(), vmruntime.ConsoleLogLimit)
	}
	// The fallback launch must keep the first-boot bytes unchanged: the log is
	// already at the cap, so nothing the second launch prints may land in it.
	afterFallback, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the log after a second launch: %v", err)
	}
	if !bytes.Equal(afterFallback, got) {
		t.Fatal("the second launch changed the retained first-boot log bytes")
	}
	if bytes.Contains(afterFallback, []byte("START-2")) {
		t.Fatal("the second launch output was kept beyond the cap")
	}
	if bytes.Contains(afterFallback, []byte("UNREACHABLE-TAIL")) {
		t.Fatal("output beyond the cap was kept after the second launch")
	}

	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("fallback launch did not mark its console writes complete: %v", err)
	}

	// The log lives and dies with the VM directory.
	if err := r.Delete(context.Background(), "sbx"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("log kept after Delete: %v", err)
	}
}

func TestStartProcessTrimsOversizedExistingLog(t *testing.T) {
	bin := writeFakeFirecracker(t, "echo late; exit 0")
	r := bareRuntime(Options{Binary: bin})
	dir := t.TempDir()
	path := filepath.Join(dir, logFile)
	// The retained prefix is distinctive (a position-dependent byte pattern) so
	// that a shifted window, a retained suffix or a changed byte is detected.
	// The over-cap suffix uses a byte that never appears in the prefix.
	limit := int(vmruntime.ConsoleLogLimit)
	wantPrefix := make([]byte, limit)
	for i := range wantPrefix {
		wantPrefix[i] = byte('a' + i%23)
	}
	seed := append(append([]byte{}, wantPrefix...), bytes.Repeat([]byte("Z"), 4096)...)
	if err := os.WriteFile(path, seed, 0o600); err != nil {
		t.Fatal(err)
	}
	runFake(t, r, &vm{id: "sbx", dir: dir})
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the trimmed log: %v", err)
	}
	if len(got) != limit {
		t.Fatalf("log size = %d, want %d", len(got), limit)
	}
	// Compare the whole trimmed file: this also rejects the over-cap suffix
	// and the fake's later output ("late"), which would differ from the prefix.
	if !bytes.Equal(got, wantPrefix) {
		t.Fatal("trimmed log is not exactly the first ConsoleLogLimit bytes of the seeded log")
	}
	if bytes.Contains(got, []byte("late")) || bytes.Contains(got, []byte("Z")) {
		t.Fatal("output beyond the cap was kept")
	}
}

func TestStartProcessKeepsShortOutput(t *testing.T) {
	bin := writeFakeFirecracker(t, "echo out; echo err >&2; exit 0")
	r := bareRuntime(Options{Binary: bin})
	dir := t.TempDir()
	runFake(t, r, &vm{id: "sbx", dir: dir})
	got, err := os.ReadFile(filepath.Join(dir, logFile))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(got); s != "out\nerr\n" {
		t.Fatalf("log = %q, want both streams in order", s)
	}
}
