// SPDX-License-Identifier: Apache-2.0

package credwatch

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"
)

func TestCheckReportsContentChangesOnly(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := New(path, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	check := func(wantChanged bool, wantRevision uint64) {
		t.Helper()
		changed, revision, err := w.Check()
		if err != nil || changed != wantChanged || revision != wantRevision {
			t.Fatalf("Check() = %v, %d, %v; want %v, %d", changed, revision, err, wantChanged, wantRevision)
		}
	}
	check(false, 0)
	if err := os.WriteFile(path, []byte("two"), 0o600); err != nil {
		t.Fatalf("write updated fixture: %v", err)
	}
	check(true, 1)
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatalf("set fixture timestamps: %v", err)
	}
	check(false, 1)
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove fixture: %v", err)
	}
	check(false, 1)
	if err := os.WriteFile(path, []byte("two"), 0o600); err != nil {
		t.Fatalf("write updated fixture: %v", err)
	}
	check(false, 1)
	if err := os.WriteFile(path, []byte("three"), 0o600); err != nil {
		t.Fatalf("write updated fixture: %v", err)
	}
	check(true, 2)
}

func TestCheckFindsARewriteWithTheSameTimeAndSize(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	w, err := New(path, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// A quick rewrite can keep the modification time, for example on
	// Windows.
	if err := os.WriteFile(path, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if changed, revision, err := w.Check(); err != nil || !changed || revision != 1 {
		t.Fatalf("Check() = %v, %d, %v; want a change with revision 1", changed, revision, err)
	}
}

func TestRunReportsTheFirstErrorOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	if err := os.WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatalf("write initial fixture: %v", err)
	}
	w, err := New(path, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	// A directory in place of the file fails every read.
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove fixture: %v", err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatalf("create directory in place of fixture: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	errorsSeen := 0
	w.Run(ctx, Handlers{
		Change: func(uint64) { t.Error("change reported") },
		Error:  func(error) { errorsSeen++ },
	})
	if errorsSeen != 1 {
		t.Fatalf("errors reported %d times, want once", errorsSeen)
	}
}

func TestRunReportsAChangeSinceNew(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := New(path, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// The agent refreshes the file before Run starts.
	if err := os.WriteFile(path, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var revision uint64
	w.Run(ctx, Handlers{
		Change: func(r uint64) { revision = r; cancel() },
		Error:  func(err error) { t.Errorf("check failed: %v", err) },
	})
	if revision != 1 {
		t.Fatalf("revision %d, want 1", revision)
	}
}

func TestRunChecksAfterNotifications(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The interval check never runs in this test, so only a notification
	// finds the change.
	w, err := New(path, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	w.debounce = 10 * time.Millisecond
	ready := make(chan struct{})
	w.started = func() { close(ready) }
	ctx, cancel := context.WithCancel(context.Background())
	changes := make(chan uint64, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Run(ctx, Handlers{
			Change:      func(revision uint64) { changes <- revision },
			Error:       func(err error) { t.Errorf("check failed: %v", err) },
			PollingOnly: func(err error) { t.Errorf("no file system notifications: %v", err) },
		})
	}()
	// Join the watcher goroutine on every exit path, including t.Fatal.
	defer func() {
		cancel()
		<-done
	}()
	deadline := time.After(5 * time.Second)
	// Wait until Run registered the watch and finished its first check, so
	// the write below can only be found through a notification.
	select {
	case <-ready:
	case <-deadline:
		t.Fatal("watcher did not finish starting")
	}
	if err := os.WriteFile(path, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case revision := <-changes:
		if revision != 1 {
			t.Fatalf("revision %d, want 1", revision)
		}
	case <-deadline:
		t.Fatal("no change reported after an in-place write")
	}
	// A rename over the file is a change too.
	tmp := filepath.Join(filepath.Dir(path), "auth.json.tmp")
	if err := os.WriteFile(tmp, []byte("three"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	select {
	case revision := <-changes:
		if revision != 2 {
			t.Fatalf("revision %d, want 2", revision)
		}
	case <-deadline:
		t.Fatal("no change reported after a rename")
	}
}

func TestRunSkipsPollsAndDiscardsReadsDuringSettling(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		initial := state{exists: true, digest: sha256.Sum256([]byte("initial"))}
		partial := state{exists: true, digest: sha256.Sum256([]byte("partial"))}
		final := state{exists: true, digest: sha256.Sum256([]byte("partial and complete"))}
		w := &Watcher{path: "auth.json", last: initial, debounce: Debounce}
		event := fsnotify.Event{Name: w.path, Op: fsnotify.Write}
		events := make(chan fsnotify.Event, 1)
		ticks := make(chan time.Time, 1)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var scans atomic.Int32
		revisions := make(chan uint64, 4)
		done := make(chan struct{})
		go func() {
			defer close(done)
			w.run(ctx, Handlers{
				Change: func(revision uint64) { revisions <- revision },
				Error:  func(err error) { t.Errorf("scan failed: %v", err) },
			}, ticks, events, nil, func() (state, error) {
				switch scans.Add(1) {
				case 1:
					return initial, nil
				case 2:
					// Finish the write during the first scan after debounce.
					events <- event
					return partial, nil
				default:
					return final, nil
				}
			})
		}()
		synctest.Wait()

		events <- event
		synctest.Wait()
		time.Sleep(Debounce / 2)
		ticks <- time.Now()
		synctest.Wait()
		if scans.Load() != 1 || len(revisions) != 0 {
			t.Fatalf("poll during debounce: %d scans, %d published revisions", scans.Load(), len(revisions))
		}

		time.Sleep(Debounce / 2)
		synctest.Wait()
		if scans.Load() != 2 || len(revisions) != 0 {
			t.Fatalf("notification during scan: %d scans, %d published revisions", scans.Load(), len(revisions))
		}

		time.Sleep(Debounce - time.Nanosecond)
		synctest.Wait()
		if scans.Load() != 2 {
			t.Fatalf("scanned before the new quiet period ended: %d scans", scans.Load())
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		cancel()
		<-done
		if scans.Load() != 3 || w.last != final || len(revisions) != 1 || <-revisions != 1 {
			t.Fatalf("after settling: %d scans, final digest recorded %t, last revision %d", scans.Load(), w.last == final, w.revision)
		}
	})
}

func TestRunConfirmsPollChangeWhenNotificationsAreActive(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := &Watcher{path: "auth.json", debounce: Debounce}
		events := make(chan fsnotify.Event)
		ticks := make(chan time.Time, 1)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var current atomic.Pointer[state]
		current.Store(&state{})
		revisions := make(chan uint64, 4)
		done := make(chan struct{})
		go func() {
			defer close(done)
			w.run(ctx, Handlers{
				Change: func(revision uint64) { revisions <- revision },
				Error:  func(err error) { t.Errorf("scan failed: %v", err) },
			}, ticks, events, nil, func() (state, error) { return *current.Load(), nil })
		}()
		synctest.Wait()

		// The scan sees the first part of the write before any notification.
		current.Store(&state{exists: true, digest: sha256.Sum256([]byte("partial"))})
		ticks <- time.Now()
		synctest.Wait()
		if len(revisions) != 0 {
			t.Fatalf("poll published %d revisions before settling", len(revisions))
		}

		final := state{exists: true, digest: sha256.Sum256([]byte("partial and complete"))}
		current.Store(&final)
		time.Sleep(Debounce)
		synctest.Wait()
		cancel()
		<-done
		if w.last != final || len(revisions) != 1 || <-revisions != 1 {
			t.Fatalf("after settling: final digest recorded %t, last revision %d", w.last == final, w.revision)
		}
	})
}

func TestRunPollsWhenNotificationsAreUnavailable(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "missing-at-start")
	path := filepath.Join(dir, "auth.json")
	w, err := New(path, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pollingOnly := false
	var revisions []uint64
	w.Run(ctx, Handlers{
		Change: func(revision uint64) {
			revisions = append(revisions, revision)
			if revision == 1 {
				// Change the file again after the first scan. Only a poll can find it.
				if err := os.WriteFile(path, []byte("updated"), 0o600); err != nil {
					t.Fatal(err)
				}
				return
			}
			cancel()
		},
		Error: func(err error) { t.Errorf("scan failed: %v", err) },
		PollingOnly: func(error) {
			pollingOnly = true
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("created"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	})
	if !pollingOnly || len(revisions) != 2 || revisions[0] != 1 || revisions[1] != 2 {
		t.Fatalf("polling only %t, published %v, want revisions 1 and 2", pollingOnly, revisions)
	}
}

// failOpen returns an open hook that fails with err while *fail is set.
func failOpen(fail *bool, err error) func(string) (*os.File, error) {
	return func(path string) (*os.File, error) {
		if *fail {
			return nil, &os.PathError{Op: "open", Path: path, Err: err}
		}
		return os.Open(path)
	}
}

func TestNewTreatsAnOpenNotExistAsAbsent(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	fail := true
	w, err := newWatcher(path, time.Millisecond, failOpen(&fail, os.ErrNotExist))
	if err != nil {
		t.Fatalf("newWatcher() error = %v, want the absent baseline", err)
	}
	if w.last.exists {
		t.Fatal("baseline exists, want absent")
	}
	// The same content that the baseline never recorded is a change once
	// the file opens again.
	fail = false
	changed, revision, err := w.Check()
	if err != nil || !changed || revision != 1 {
		t.Fatalf("Check() = %v, %d, %v; want true, 1, nil", changed, revision, err)
	}
}

func TestCheckKeepsTheLastDigestWhenOpenNotExist(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	fail := false
	w, err := newWatcher(path, time.Millisecond, failOpen(&fail, os.ErrNotExist))
	if err != nil {
		t.Fatal(err)
	}
	check := func(wantChanged bool, wantRevision uint64) {
		t.Helper()
		changed, revision, err := w.Check()
		if err != nil || changed != wantChanged || revision != wantRevision {
			t.Fatalf("Check() = %v, %d, %v; want %v, %d, nil", changed, revision, err, wantChanged, wantRevision)
		}
	}
	fail = true
	check(false, 0)
	fail = false
	check(false, 0) // identical content reappearing is not a change
	fail = true
	check(false, 0)
	if err := os.WriteFile(path, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	fail = false
	check(true, 1) // different content is reported
}

func TestRunDoesNotReportAnOpenNotExist(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := New(path, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	fail := true
	w.open = failOpen(&fail, os.ErrNotExist)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	w.Run(ctx, Handlers{
		Change: func(uint64) { t.Error("change reported") },
		Error:  func(err error) { t.Errorf("error reported: %v", err) },
	})
	if w.revision != 0 || !w.last.exists {
		t.Fatalf("revision %d, last exists %v; want 0 and true", w.revision, w.last.exists)
	}
}

func TestOpenPermissionErrorStillFails(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	fail := true
	w, err := newWatcher(path, time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	w.open = failOpen(&fail, os.ErrPermission)
	if _, err := w.read(); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("read() error = %v, want a permission error", err)
	}
	if _, _, err := w.Check(); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Check() error = %v, want a permission error", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	errorsSeen := 0
	w.Run(ctx, Handlers{Error: func(error) { errorsSeen++ }})
	if errorsSeen != 1 {
		t.Fatalf("errors reported %d times, want once", errorsSeen)
	}
}

// A change that Run still holds in its quiet period when its context ends is
// not recorded, so the next Check reports it once with the next revision.
func TestCheckReportsAChangeThatRunDiscardedAtStop(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := New(path, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// The quiet period outlasts the test, so Run never publishes the change.
	w.debounce = time.Hour
	ready := make(chan struct{})
	w.started = func() { close(ready) }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Run(ctx, Handlers{
			Change:      func(uint64) { t.Error("Run published a change inside the quiet period") },
			Error:       func(err error) { t.Errorf("check failed: %v", err) },
			PollingOnly: func(err error) { t.Errorf("no file system notifications: %v", err) },
		})
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		cancel()
		<-done
		t.Fatal("watcher did not finish starting")
	}
	if err := os.WriteFile(path, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-done
	changed, revision, err := w.Check()
	if err != nil || !changed || revision != 1 {
		t.Fatalf("Check = %v, %d, %v; want a change with revision 1", changed, revision, err)
	}
	// The change is reported once.
	changed, revision, err = w.Check()
	if err != nil || changed || revision != 1 {
		t.Fatalf("second Check = %v, %d, %v; want no change at revision 1", changed, revision, err)
	}
}

// Check is safe while Run is active: the race detector finds an unguarded
// access, and every content change gets one revision.
//
// The test rewrites the file in place with one write of the same size and
// no truncation. os.WriteFile truncates the file first, so the running
// watcher can read the empty file between the truncation and the write and
// report it as an extra content change (revision 21 after 20 contents).
// A one-byte write replaces the content in one step for every reader.
func TestCheckRunsSafelyWhileRunIsActive(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte{'a'}, 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := New(path, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	w.debounce = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	var published atomic.Uint64
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Run(ctx, Handlers{
			Change:      func(revision uint64) { published.Store(revision) },
			Error:       func(err error) { t.Errorf("check failed: %v", err) },
			PollingOnly: func(error) {},
		})
	}()
	defer func() {
		cancel()
		<-done
	}()
	var last uint64
	for i := 1; i <= 20; i++ {
		if err := overwriteInPlace(path, []byte{byte('a' + i)}); err != nil {
			t.Fatal(err)
		}
		if _, revision, err := w.Check(); err != nil {
			t.Fatal(err)
		} else if revision < last {
			t.Fatalf("revision went from %d to %d", last, revision)
		} else {
			last = revision
		}
	}
	if last != 20 {
		t.Fatalf("revision %d after 20 distinct contents, want 20", last)
	}
	if got := published.Load(); got > last {
		t.Fatalf("published revision %d is above the checked revision %d", got, last)
	}
}

// overwriteInPlace replaces the content of an existing file without
// truncating it. With content of the same size as the old content, a
// concurrent reader sees either the old or the new content, never an empty
// file.
func overwriteInPlace(path string, content []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if _, err := f.Write(content); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func TestCheckFinalSkipsIncompleteContent(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"tokens":"one"}`)
	w, err := New(path, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"", " \n", `{"tokens":`, `{"tokens":"two"}{`, `[1]`, `"two"`, "null"} {
		write(content)
		if changed, revision, err := w.CheckFinal(); changed || revision != 0 || !errors.Is(err, ErrIncomplete) {
			t.Errorf("CheckFinal() of %q = %v, %d, %v, want ErrIncomplete", content, changed, revision, err)
		}
	}
	write("\n {\"tokens\":\"two\"}\n")
	if changed, revision, err := w.CheckFinal(); err != nil || !changed || revision != 1 {
		t.Fatalf("CheckFinal() of a complete object = %v, %d, %v, want revision 1", changed, revision, err)
	}
	if changed, revision, err := w.CheckFinal(); err != nil || changed || revision != 1 {
		t.Fatalf("CheckFinal() of unchanged content = %v, %d, %v, want no change", changed, revision, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if changed, _, err := w.CheckFinal(); err != nil || changed {
		t.Fatalf("CheckFinal() of a missing file = %v, %v, want no change", changed, err)
	}
}

// CheckFinal reports through ReadFailure.Reported whether its failing period
// was reported already, so the caller writes one report per period.
func TestCheckFinalTellsWhetherAFailingPeriodWasReported(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte(`{"tokens":"one"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := New(path, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	fail := false
	w.open = failOpen(&fail, os.ErrPermission)
	reported := func(t *testing.T) bool {
		t.Helper()
		_, _, err := w.CheckFinal()
		var failure *ReadFailure
		if !errors.As(err, &failure) || !errors.Is(err, os.ErrPermission) {
			t.Fatalf("CheckFinal() error = %v, want a read failure with a permission error", err)
		}
		return failure.Reported
	}

	// Every earlier check succeeded: the final check starts the period.
	fail = true
	if reported(t) {
		t.Fatal("the first failure of a period is marked as reported")
	}
	// A second final check of the same uninterrupted period is reported.
	if !reported(t) {
		t.Fatal("a failure inside a reported period is not marked as reported")
	}
	// A successful check, also of a missing file, ends the period.
	fail = false
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.CheckFinal(); err != nil {
		t.Fatalf("CheckFinal() of a missing file = %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"tokens":"one"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fail = true
	if reported(t) {
		t.Fatal("a failure after a successful check is marked as reported")
	}

	// A failure that Run reported belongs to the same period.
	w2, err := New(path, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	fail2 := true
	w2.open = failOpen(&fail2, os.ErrPermission)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	seen := 0
	w2.Run(ctx, Handlers{Error: func(error) { seen++ }})
	if seen != 1 {
		t.Fatalf("Run reported %d failures, want 1", seen)
	}
	_, _, err = w2.CheckFinal()
	var failure *ReadFailure
	if !errors.As(err, &failure) || !failure.Reported {
		t.Fatalf("CheckFinal() after a reported failure = %v, want a reported failure", err)
	}
}
