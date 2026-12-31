// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// capTestLimit is the small cap of the cap-warning tests.
const capTestLimit = 64

// overflowConsole opens console.log at path with a small cap and writes past
// it, so the process-wide registry holds the cap-event entry of the file.
func overflowConsole(t *testing.T, path string) {
	t.Helper()
	t.Cleanup(func() { vmruntime.ForgetCappedLog(path) })
	log, err := vmruntime.OpenCappedLog(path, capTestLimit, slog.New(slog.NewTextHandler(io.Discard, nil)), "sb", vmruntime.ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	log.Write(bytes.Repeat([]byte("x"), 2*capTestLimit))
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
}

// warnsOnOverflow reports whether a log opened at path with its file at the
// cap logs the cap event, which it does exactly when the registry holds no
// entry of the path.
func warnsOnOverflow(t *testing.T, path string) bool {
	t.Helper()
	t.Cleanup(func() { vmruntime.ForgetCappedLog(path) })
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Size() != capTestLimit {
		if err := os.WriteFile(path, bytes.Repeat([]byte("n"), capTestLimit), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	log, err := vmruntime.OpenCappedLog(path, capTestLimit, slog.New(slog.NewTextHandler(&out, nil)), "sb", vmruntime.ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	log.Write([]byte("overflow"))
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	return strings.Contains(out.String(), "reached the cap")
}

// Delete releases the cap-event entry of console.log only after the VM
// directory was removed: a delete whose stop is unconfirmed keeps the log and
// its entry, and a log recreated at the removed path logs its own event.
func TestDeleteReleasesCapWarningAfterRemoval(t *testing.T) { //nolint:paralleltest // Not parallel: replaces stopSystemTimeout.
	shortStopTimeout(t)
	r, dir := newDeleteTestRuntime(t, "sb")
	path := filepath.Join(dir, consoleFile)
	overflowConsole(t, path)

	terminate := neverExits
	openFakeSystem(t, func() (*system, error) { return fakeSystem(terminate), nil })
	if err := r.Delete(t.Context(), "sb"); !errors.Is(err, errStopUnconfirmed) {
		t.Fatalf("Delete = %v, want errStopUnconfirmed", err)
	}
	if warnsOnOverflow(t, path) {
		t.Fatal("a failed Delete released the cap entry of a log that stays")
	}

	terminate = exitsOnTerminate
	if err := r.Delete(t.Context(), "sb"); err != nil {
		t.Fatalf("retry Delete = %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the VM directory still exists: %v", err)
	}
	if !warnsOnOverflow(t, path) {
		t.Fatal("Delete kept the cap entry of the removed log")
	}
}

// Delete keeps the cap entry of the console log of another sandbox.
func TestDeleteKeepsCapWarningOfOtherLog(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	r, _ := newDeleteTestRuntime(t, "sb")
	otherDir := r.vmDir("other")
	if err := os.MkdirAll(otherDir, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(otherDir, consoleFile)
	overflowConsole(t, other)

	failOpenSystem(t, &hcsError{op: "HcsOpenComputeSystem", hr: hrSystemNotFound})
	if err := r.Delete(t.Context(), "sb"); err != nil {
		t.Fatalf("Delete = %v", err)
	}
	if warnsOnOverflow(t, other) {
		t.Fatal("Delete of one sandbox released the cap entry of another")
	}
}
