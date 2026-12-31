// SPDX-License-Identifier: Apache-2.0

package inbox

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
)

func TestNotifyReportsRenamedFiles(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	box, err := New(filepath.Join(stateDir, "inbox"))
	if err != nil {
		t.Fatal(err)
	}
	notifier, err := box.Notify()
	if err != nil {
		t.Fatalf("Notify() = %v", err)
	}
	defer func() {
		if err := notifier.Close(); err != nil {
			t.Error(err)
		}
	}()

	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	// WriteDevSessionFile writes a temporary file and renames it into the
	// inbox.
	tmp := filepath.Join(stateDir, "tmp")
	if err := os.WriteFile(tmp, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(box.Dir(), id+".json")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-notifier.C():
	case <-time.After(5 * time.Second):
		t.Fatal("no notification for the new inbox file")
	}
	items, err := box.List()
	if err != nil || len(items) != 1 || items[0].InputID != id {
		t.Fatalf("List() = %v, %v", items, err)
	}
}

func TestNotifyReportsLossWhenTheDirectoryIsReplaced(t *testing.T) {
	t.Parallel()
	skipWhereRenamingTheWatchedDirectoryIsSilent(t)
	stateDir := t.TempDir()
	box, err := New(filepath.Join(stateDir, "inbox"))
	if err != nil {
		t.Fatal(err)
	}
	notifier, err := box.Notify()
	if err != nil {
		t.Fatalf("Notify() = %v", err)
	}
	defer func() {
		if err := notifier.Close(); err != nil {
			t.Error(err)
		}
	}()

	if err := os.Rename(box.Dir(), filepath.Join(stateDir, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := box.Ensure(); err != nil {
		t.Fatalf("Ensure() = %v", err)
	}
	select {
	case <-notifier.Lost():
	case <-time.After(5 * time.Second):
		t.Fatal("no loss report for the replaced inbox directory")
	}
	select {
	case <-notifier.C():
	default:
		t.Error("the loss did not signal a rescan")
	}

	// A new notifier watches the new directory.
	next, err := box.Notify()
	if err != nil {
		t.Fatalf("Notify() after the loss = %v", err)
	}
	defer next.Close()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(box.Dir(), id+".json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-next.C():
	case <-time.After(5 * time.Second):
		t.Fatal("no notification for the file in the new inbox directory")
	}
}

func TestNotifyReportsLossWhenTheDirectoryIsRemoved(t *testing.T) {
	t.Parallel()
	box, err := New(filepath.Join(t.TempDir(), "inbox"))
	if err != nil {
		t.Fatal(err)
	}
	notifier, err := box.Notify()
	if err != nil {
		t.Fatalf("Notify() = %v", err)
	}
	defer notifier.Close()
	if err := os.Remove(box.Dir()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-notifier.Lost():
	case <-time.After(5 * time.Second):
		t.Fatal("no loss report for the removed inbox directory")
	}
}

func TestEnsureCreatesTheMissingDirectory(t *testing.T) {
	t.Parallel()
	box, err := New(filepath.Join(t.TempDir(), "inbox"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(box.Dir()); err != nil {
		t.Fatal(err)
	}
	if err := box.Ensure(); err != nil {
		t.Fatalf("Ensure() = %v", err)
	}
	if _, err := box.List(); err != nil {
		t.Fatalf("List() after Ensure = %v", err)
	}
}

// skipWhereRenamingTheWatchedDirectoryIsSilent skips a test that renames the
// watched inbox directory and expects a loss report.
//
// Workaround scope: Windows only. fsnotify watches a directory there through
// ReadDirectoryChangesW on an open directory handle, which follows the
// directory to its new name and reports no event for the rename. Only the
// removal of the directory is reported (the TestNotifyReportsLossWhenTheDirectoryIsRemoved
// test covers it). On Windows the bridge finds files in a recreated inbox
// directory with its regular scan, not with a restarted notifier.
// Remove the skip when fsnotify reports the rename of a watched directory on
// Windows.
func skipWhereRenamingTheWatchedDirectoryIsSilent(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps the directory watch after a rename and reports no event")
	}
}

// TestLostReportsASilentlyDroppedWatch removes the watch without an event,
// as kqueue does when it reports a rename together with a write.
func TestLostReportsASilentlyDroppedWatch(t *testing.T) {
	t.Parallel()
	box, err := New(filepath.Join(t.TempDir(), "inbox"))
	if err != nil {
		t.Fatal(err)
	}
	notifier, err := box.Notify()
	if err != nil {
		t.Fatalf("Notify() = %v", err)
	}
	defer notifier.Close()
	if err := notifier.watcher.Remove(box.Dir()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-notifier.Lost():
	case <-time.After(5 * time.Second):
		t.Fatal("no loss report for the dropped watch")
	}
	select {
	case <-notifier.C():
	default:
		t.Error("the loss did not signal a rescan")
	}
}

func TestReadRejectsADirectory(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "entry.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(Item{InputID: "entry", Path: path}, nil); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("Read() = %v, want ErrNotRegular", err)
	}
}
