// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

const capTestLimit = 64

func overflowConsole(t *testing.T, path string) {
	t.Helper()
	t.Cleanup(func() { vmruntime.ForgetCappedLog(path) })
	log, err := vmruntime.OpenCappedLog(path, capTestLimit, slog.New(slog.NewTextHandler(io.Discard, nil)), "sbx", vmruntime.ConsoleLogKindConsole)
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
	log, err := vmruntime.OpenCappedLog(path, capTestLimit, slog.New(slog.NewTextHandler(&out, nil)), "sbx", vmruntime.ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	log.Write([]byte("overflow"))
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	return strings.Contains(out.String(), "reached the cap")
}

// A removed VM directory releases the cap entry of its console log, and the
// entry of another sandbox's log stays.
func TestRemoveVMFilesReleasesCapWarning(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "sb1")
	otherDir := filepath.Join(root, "sb2")
	for _, d := range []string{dir, otherDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, consoleFile)
	other := filepath.Join(otherDir, consoleFile)
	overflowConsole(t, path)
	overflowConsole(t, other)

	if err := removeVMFiles(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("VM directory kept: %v", err)
	}
	if !warnsOnOverflow(t, path) {
		t.Fatal("the cap entry of the removed console log remains")
	}
	if warnsOnOverflow(t, other) {
		t.Fatal("removing one VM released the cap entry of another")
	}
	// A directory that is already gone is removed successfully.
	if err := removeVMFiles(filepath.Join(root, "absent")); err != nil {
		t.Fatalf("remove an absent directory: %v", err)
	}
}

// A removal that fails keeps the log and its cap entry.
func TestRemoveVMFilesFailureKeepsCapWarning(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a read-only directory does not block removal here")
	}
	dir := filepath.Join(t.TempDir(), "sb1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, consoleFile)
	overflowConsole(t, path)
	// A read-only directory refuses the removal of the log inside it.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })

	if err := removeVMFiles(dir); err == nil {
		t.Fatal("removeVMFiles succeeded in a read-only directory")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the log did not stay: %v", err)
	}
	if warnsOnOverflow(t, path) {
		t.Fatal("a failed removal released the cap entry of a log that stays")
	}
}
