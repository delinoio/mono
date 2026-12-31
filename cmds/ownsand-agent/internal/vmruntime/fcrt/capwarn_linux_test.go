// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// capTestLimit is the small cap of the cap-warning tests.
const capTestLimit = 64

// overflowLog opens the log at path with a small cap and writes past it, so
// the process-wide registry holds the cap-event entry of the file. It also
// registers the cleanup that releases the entry when the test ends.
func overflowLog(t *testing.T, path string) {
	t.Helper()
	t.Cleanup(func() { vmruntime.ForgetCappedLog(path) })
	log, err := vmruntime.OpenCappedLog(path, capTestLimit, slog.New(slog.NewTextHandler(io.Discard, nil)), "sbx", vmruntime.ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	log.Write(bytes.Repeat([]byte("x"), 2*capTestLimit))
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
}

// warnsOnOverflow reports whether a log that is opened at path, with its file
// at the cap, logs the cap event. It logs the event exactly when the registry
// holds no entry of the path.
func warnsOnOverflow(t *testing.T, path string) bool {
	t.Helper()
	t.Cleanup(func() { vmruntime.ForgetCappedLog(path) })
	if st, err := os.Stat(path); err != nil || st.Size() != capTestLimit {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, bytes.Repeat([]byte("n"), capTestLimit), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	log, err := vmruntime.OpenCappedLog(path, capTestLimit, slog.New(slog.NewTextHandler(&out, nil)), "sbx", vmruntime.ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	log.Write([]byte("overflow"))
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	return strings.Contains(out.String(), "reached the cap")
}

// Delete releases the cap-event entry of firecracker.log only after the VM
// directory was removed: a delete that fails keeps the log and its entry, and
// a log that is recreated at the removed path logs its own event.
func TestDeleteReleasesCapWarningAfterRemoval(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir, p := f.orphan("sb1", 10)
	p.immortal = true
	path := filepath.Join(dir, logFile)
	overflowLog(t, path)

	if err := f.r.Delete(context.Background(), "sb1"); err == nil {
		t.Fatal("Delete of a surviving process succeeded")
	}
	if !f.exists(path) {
		t.Fatal("the log was removed although the process survived")
	}
	if warnsOnOverflow(t, path) {
		t.Fatal("a failed Delete released the cap entry of a log that stays")
	}

	f.host.mu.Lock()
	p.alive = false
	f.host.mu.Unlock()
	if err := f.r.Delete(context.Background(), "sb1"); err != nil {
		t.Fatalf("Delete after the exit: %v", err)
	}
	if f.exists(dir) {
		t.Fatal("VM directory kept after the exit")
	}
	if !warnsOnOverflow(t, path) {
		t.Fatal("Delete kept the cap entry of the removed log")
	}
}

// Delete of a sandbox without a capped log leaves the entry of another
// sandbox's capped log alone.
func TestDeleteKeepsCapWarningOfOtherLog(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.orphan("sb1", 10)
	otherDir, _ := f.orphan("sb2", 11)
	other := filepath.Join(otherDir, logFile)
	overflowLog(t, other)

	if err := f.r.Delete(context.Background(), "sb1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if warnsOnOverflow(t, other) {
		t.Fatal("Delete of one sandbox released the cap entry of another")
	}
}

// A failed create that stops its process and removes its directory releases
// the cap-event entry of firecracker.log.
func TestFailedCreateReleasesCapWarning(t *testing.T) { //nolint:paralleltest // Not parallel: newCreateFixture changes the process environment.
	f := newCreateFixture(t, loadFail)
	path := filepath.Join(f.spec.Dir, logFile)
	kill := f.r.signalGroup
	removeSnapshot := sync.OnceFunc(func() {
		if err := os.Remove(filepath.Join(f.spec.Snapshot.Dir, snapDisk)); err != nil {
			t.Errorf("remove snapshot before fallback: %v", err)
		}
		// The log of the failing VM reached the cap while it ran.
		overflowLog(t, path)
	})
	f.r.signalGroup = func(pid int) error {
		removeSnapshot()
		return kill(pid)
	}
	if _, err := f.r.Create(context.Background(), f.spec); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("create error = %v, want missing snapshot disk", err)
	}
	requireReleased(t, f)
	if !warnsOnOverflow(t, path) {
		t.Fatal("the failed create kept the cap entry of the removed log")
	}
}
