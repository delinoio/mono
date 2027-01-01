// SPDX-License-Identifier: FSL-1.1-ALv2

package service

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

func TestLauncherRecoversInterruptedPayloadPublication(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		moveOld    bool
		publishNew bool
	}{
		{name: "after staging"},
		{name: "after moving the running executable", moveOld: true},
		{name: "after publication", moveOld: true, publishNew: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payloads := Payloads{Dir: t.TempDir(), Write: store.WriteFileAtomic}
			old, next := []byte("prior executable"), []byte("new executable")
			if err := payloads.Initialize(old); err != nil {
				t.Fatal(err)
			}
			running, err := payloads.Recover()
			if err != nil {
				t.Fatal(err)
			}
			stagePayload(t, running.Path, next, tc.moveOld, tc.publishNew)

			selected, err := payloads.Recover()
			if err != nil {
				t.Fatal(err)
			}
			if tc.publishNew {
				assertPayloadBytes(t, selected.Path, next)
			} else {
				assertPayloadBytes(t, selected.Path, old)
				// Retry the full publication sequence from the recovered path.
				stagePayload(t, selected.Path, next, true, true)
				selected, err = payloads.Recover()
				if err != nil {
					t.Fatal(err)
				}
				assertPayloadBytes(t, selected.Path, next)
			}
			if err := payloads.Prune(selected); err != nil {
				t.Fatal(err)
			}
			assertPayloadBytes(t, payloads.retained(running.Digest), old)
		})
	}
}

func TestLauncherRetriesRecordingCommittedPayload(t *testing.T) {
	t.Parallel()
	for _, point := range []string{"payload-", "run-", payloadSelection} {
		t.Run(point, func(t *testing.T) {
			payloads := Payloads{Dir: t.TempDir(), Write: store.WriteFileAtomic}
			old, next := []byte("prior executable"), []byte("new executable")
			if err := payloads.Initialize(old); err != nil {
				t.Fatal(err)
			}
			running, err := payloads.Recover()
			if err != nil {
				t.Fatal(err)
			}
			stagePayload(t, running.Path, next, true, true)

			interrupted := errors.New("launcher interrupted")
			payloads.Write = func(path string, data []byte, perm fs.FileMode) error {
				if filepath.Base(path) == point || filepath.Base(path) == point+digestBytes(next)+".exe" {
					return interrupted
				}
				return store.WriteFileAtomic(path, data, perm)
			}
			if _, err := payloads.Recover(); !errors.Is(err, interrupted) {
				t.Fatalf("Recover returned %v, want interruption", err)
			}
			assertPayloadBytes(t, payloads.retained(running.Digest), old)
			payloads.Write = store.WriteFileAtomic
			selected, err := payloads.Recover()
			if err != nil {
				t.Fatal(err)
			}
			assertPayloadBytes(t, selected.Path, next)
			// Simulate another startup after the launcher committed its record.
			restarted, err := payloads.Recover()
			if err != nil || restarted != selected {
				t.Fatalf("Recover after commit = %+v, %v, want %+v", restarted, err, selected)
			}
		})
	}
}

func stagePayload(t *testing.T, running string, data []byte, moveOld, publishNew bool) {
	t.Helper()
	if err := store.WriteFileAtomic(running+".new", data, 0o700); err != nil {
		t.Fatal(err)
	}
	if moveOld {
		_ = os.Remove(running + ".old")
		if err := os.Rename(running, running+".old"); err != nil {
			t.Fatal(err)
		}
	}
	if publishNew {
		if err := os.Rename(running+".new", running); err != nil {
			t.Fatal(err)
		}
	}
}

func assertPayloadBytes(t *testing.T, path string, want []byte) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != string(want) {
		t.Fatalf("read %s = %q, %v, want %q", path, got, err, want)
	}
}

func TestPrunePrunesAbandonedStagingFiles(t *testing.T) {
	t.Parallel()
	payloads := Payloads{Dir: t.TempDir(), Write: store.WriteFileAtomic}
	if err := payloads.Initialize([]byte("prior executable")); err != nil {
		t.Fatal(err)
	}
	selected, err := payloads.Recover()
	if err != nil {
		t.Fatal(err)
	}
	digest := selected.Digest
	stale := []string{
		".payload-" + digest + ".exe.tmp-123456",
		".run-" + digest + ".exe.tmp-7",
		".run-" + digest + ".exe.new.tmp-4294967295",
	}
	active := ".run-" + digest + ".exe.new.tmp-42"
	lookalike := ".payload-" + digest + ".exe.new.tmp-7"
	unrelated := []string{
		"notes.txt",
		".run-" + digest + ".exe.tmp-",
		".run-" + digest + ".exe.tmp-12x",
		".run-short.exe.tmp-1",
		".other-" + digest + ".exe.tmp-1",
		".payload-" + digest + ".exe.old.tmp-1",
		// The updater stages only run-<digest>.exe.new, so a retained payload
		// name with the .new suffix is not a staging file of this package.
		lookalike,
	}
	old := time.Now().Add(-time.Hour)
	for _, name := range append(append([]string{active}, stale...), unrelated...) {
		path := filepath.Join(payloads.Dir, name)
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if name != active {
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}

	if err := payloads.Prune(selected); err != nil {
		t.Fatal(err)
	}
	for _, name := range stale {
		if _, err := os.Stat(filepath.Join(payloads.Dir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: stat returned %v, want removal", name, err)
		}
	}
	kept := append([]string{active, payloadSelection, filepath.Base(payloads.retained(digest)), filepath.Base(payloads.working(digest))}, unrelated...)
	for _, name := range kept {
		if _, err := os.Stat(filepath.Join(payloads.Dir, name)); err != nil {
			t.Errorf("%s: %v, want it kept", name, err)
		}
	}
	assertPayloadBytes(t, filepath.Join(payloads.Dir, lookalike), []byte("x"))
	// The launcher still recovers after the interrupted writes.
	if _, err := payloads.Recover(); err != nil {
		t.Fatal(err)
	}
}

// publishPayload initializes payload A and publishes the different bytes B at
// A's working path, as the updater does before the launcher restarts.
func publishPayload(t *testing.T, payloads Payloads, a, b []byte) (Payload, Payload) {
	t.Helper()
	if err := payloads.Initialize(a); err != nil {
		t.Fatal(err)
	}
	running, err := payloads.Recover()
	if err != nil {
		t.Fatal(err)
	}
	stagePayload(t, running.Path, b, true, true)
	return running, Payload{Digest: digestBytes(b), Path: payloads.working(digestBytes(b))}
}

// writeAged creates a file with the given modification age.
func writeAged(t *testing.T, dir, name string, age time.Duration) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
	return path
}

var errNoCapacity = errors.New("no space left on device")

// limitedVolume wraps the production atomic writer. Every write fails with a
// capacity error while the watched file exists, as on a full volume that the
// abandoned staging file occupies. It records the first write it saw.
func limitedVolume(watched string, writes *[]string) func(string, []byte, fs.FileMode) error {
	return func(path string, data []byte, perm fs.FileMode) error {
		*writes = append(*writes, filepath.Base(path))
		if _, err := os.Stat(watched); err == nil {
			return errNoCapacity
		}
		return store.WriteFileAtomic(path, data, perm)
	}
}

func TestPrepareRemovesStaleStagingBeforeRecoveryWrites(t *testing.T) {
	t.Parallel()
	payloads := Payloads{Dir: t.TempDir(), Write: store.WriteFileAtomic}
	a, b := []byte("prior executable"), []byte("new executable")
	running, next := publishPayload(t, payloads, a, b)
	stale := writeAged(t, payloads.Dir, ".payload-"+next.Digest+".exe.tmp-123456", time.Hour)
	var writes []string
	payloads.Write = limitedVolume(stale, &writes)

	// Counterfactual: without the pre-recovery cleanup, recovery fails.
	if _, err := payloads.Recover(); !errors.Is(err, errNoCapacity) {
		t.Fatalf("Recover returned %v, want the capacity error", err)
	}
	writes = nil

	var warnings []string
	selected, err := payloads.Prepare(func(message string, err error) { warnings = append(warnings, message) })
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("Prepare warned %v, want no warning", warnings)
	}
	if _, err := os.Stat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stale staging file: stat returned %v, want removal", err)
	}
	if len(writes) == 0 || writes[0] != filepath.Base(payloads.retained(next.Digest)) {
		t.Errorf("writes = %v, want the first recovery write to retain the new payload", writes)
	}
	if selected.Path != next.Path {
		t.Errorf("selected path = %s, want %s", selected.Path, next.Path)
	}
	assertPayloadBytes(t, selected.Path, b)
	assertPayloadBytes(t, payloads.retained(next.Digest), b)
	assertPayloadBytes(t, payloads.retained(running.Digest), a)
	record, err := os.ReadFile(filepath.Join(payloads.Dir, payloadSelection))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"current":"` + next.Digest + `","previous":"` + running.Digest + `"}`
	if string(record) != want {
		t.Errorf("selection = %s, want %s", record, want)
	}
}

func TestPrepareKeepsFilesWhenRecoveryStillFails(t *testing.T) {
	t.Parallel()
	payloads := Payloads{Dir: t.TempDir(), Write: store.WriteFileAtomic}
	running, next := publishPayload(t, payloads, []byte("prior executable"), []byte("new executable"))
	stale := writeAged(t, payloads.Dir, ".run-"+next.Digest+".exe.new.tmp-9", time.Hour)
	recent := writeAged(t, payloads.Dir, ".payload-"+next.Digest+".exe.tmp-5", time.Minute)
	unrelated := writeAged(t, payloads.Dir, "notes.txt", time.Hour)
	// The volume stays full after the eligible cleanup: another file occupies it.
	full := writeAged(t, payloads.Dir, "full", time.Hour)
	var writes []string
	payloads.Write = limitedVolume(full, &writes)
	selectionBefore, err := os.ReadFile(filepath.Join(payloads.Dir, payloadSelection))
	if err != nil {
		t.Fatal(err)
	}

	var warnings []string
	payload, err := payloads.Prepare(func(message string, err error) { warnings = append(warnings, message) })
	// A zero payload means the launcher has no path to start.
	if !errors.Is(err, errNoCapacity) || payload != (Payload{}) {
		t.Fatalf("Prepare = %+v, %v, want the capacity error and no payload", payload, err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stale staging file: stat returned %v, want removal", err)
	}
	for _, path := range []string{recent, unrelated, full, payloads.retained(running.Digest), running.Path} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s: %v, want it kept", filepath.Base(path), err)
		}
	}
	selectionAfter, err := os.ReadFile(filepath.Join(payloads.Dir, payloadSelection))
	if err != nil || string(selectionAfter) != string(selectionBefore) {
		t.Errorf("selection = %s, %v, want it unchanged", selectionAfter, err)
	}
}

func TestPrepareRestoreRemovesStagedExecutableOnlyWhenTheWriteFails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// occupant names the file that keeps the volume full.
		occupant    string
		wantErr     error
		wantRemoved bool
	}{
		{name: "ordinary recovery"},
		{name: "staged executable fills the volume", occupant: "staged", wantRemoved: true},
		{name: "volume stays full", occupant: "other", wantErr: errNoCapacity, wantRemoved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payloads := Payloads{Dir: t.TempDir(), Write: store.WriteFileAtomic}
			current := []byte("prior executable")
			if err := payloads.Initialize(current); err != nil {
				t.Fatal(err)
			}
			running, err := payloads.Recover()
			if err != nil {
				t.Fatal(err)
			}
			// The updater state after a failed publication and rollback. The
			// staged file is recent, as at the restart that follows.
			stagePayload(t, running.Path, []byte("new executable"), true, false)
			staged := running.Path + ".new"
			previous := writeAged(t, payloads.Dir, "payload-"+digestBytes([]byte("older"))+".exe", time.Hour)
			unrelated := writeAged(t, payloads.Dir, "notes.txt", time.Hour)
			var writes []string
			switch tc.occupant {
			case "staged":
				payloads.Write = limitedVolume(staged, &writes)
			case "other":
				payloads.Write = limitedVolume(unrelated, &writes)
			}

			var warnings []string
			selected, err := payloads.Prepare(func(message string, err error) { warnings = append(warnings, message) })
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Prepare returned %v, want %v", err, tc.wantErr)
			}
			kept := []string{payloads.retained(running.Digest), running.Path + ".old", unrelated}
			if tc.wantErr == nil {
				assertPayloadBytes(t, selected.Path, current)
			} else {
				// Without a successful recovery nothing obsolete is pruned.
				kept = append(kept, previous)
			}
			for _, path := range kept {
				if _, err := os.Stat(path); err != nil {
					t.Errorf("%s: %v, want it kept", filepath.Base(path), err)
				}
			}
			_, statErr := os.Stat(staged)
			if removed := errors.Is(statErr, fs.ErrNotExist); removed != tc.wantRemoved {
				t.Errorf("staged executable removed = %t (%v), want %t", removed, statErr, tc.wantRemoved)
			}
			if got, want := len(warnings) == 1, tc.wantRemoved; got != want {
				t.Errorf("warnings = %v, want one only when the staged executable is removed", warnings)
			}
		})
	}
}

func TestPruneStagingKeepsVersionedPayloads(t *testing.T) {
	t.Parallel()
	payloads := Payloads{Dir: t.TempDir(), Write: store.WriteFileAtomic}
	running, next := publishPayload(t, payloads, []byte("prior executable"), []byte("new executable"))
	obsolete := digestBytes([]byte("obsolete executable"))
	obsoleteFiles := []string{"payload-" + obsolete + ".exe", "run-" + obsolete + ".exe.old"}
	for _, name := range obsoleteFiles {
		writeAged(t, payloads.Dir, name, time.Hour)
	}
	stale := writeAged(t, payloads.Dir, ".run-"+next.Digest+".exe.tmp-7", time.Hour)

	if err := payloads.PruneStaging(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stale staging file: stat returned %v, want removal", err)
	}
	for _, name := range obsoleteFiles {
		if _, err := os.Stat(filepath.Join(payloads.Dir, name)); err != nil {
			t.Errorf("%s: %v, want PruneStaging to keep it", name, err)
		}
	}
	assertPayloadBytes(t, payloads.retained(running.Digest), []byte("prior executable"))

	// The normal restart path with nothing to clean still starts the payload.
	selected, err := payloads.Prepare(func(message string, err error) { t.Errorf("unexpected warning %q: %v", message, err) })
	if err != nil {
		t.Fatal(err)
	}
	assertPayloadBytes(t, selected.Path, []byte("new executable"))
	for _, name := range obsoleteFiles {
		if _, err := os.Stat(filepath.Join(payloads.Dir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: stat returned %v, want Prune to remove it after recovery", name, err)
		}
	}
}

func TestPruneRemovesAbandonedSelectionFiles(t *testing.T) {
	t.Parallel()
	payloads := Payloads{Dir: t.TempDir(), Write: store.WriteFileAtomic}
	running, next := publishPayload(t, payloads, []byte("prior executable"), []byte("new executable"))
	selected, err := payloads.Recover()
	if err != nil {
		t.Fatal(err)
	}
	if selected.Digest != next.Digest || selected.previous != running.Digest {
		t.Fatalf("Recover = %+v, want current %s and previous %s", selected, next.Digest, running.Digest)
	}
	stale := writeAged(t, payloads.Dir, ".selected.tmp-123", time.Hour)
	// A pre-recovery cleanup must leave the selection staging file to Prune.
	if err := payloads.PruneStaging(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Errorf("PruneStaging removed the selection staging file: %v", err)
	}

	kept := []string{
		writeAged(t, payloads.Dir, ".selected.tmp-456", time.Minute),
		writeAged(t, payloads.Dir, ".selected.tmp-12x", time.Hour),
		writeAged(t, payloads.Dir, ".selected.tmp-", time.Hour),
		writeAged(t, payloads.Dir, ".selected.tmp", time.Hour),
		writeAged(t, payloads.Dir, "selected.tmp-1", time.Hour),
		filepath.Join(payloads.Dir, payloadSelection),
		payloads.retained(running.Digest),
		payloads.retained(next.Digest),
		payloads.working(next.Digest),
	}
	directory := filepath.Join(payloads.Dir, ".selected.tmp-789")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(directory, old, old); err != nil {
		t.Fatal(err)
	}
	kept = append(kept, directory)
	record, err := os.ReadFile(filepath.Join(payloads.Dir, payloadSelection))
	if err != nil {
		t.Fatal(err)
	}

	if err := payloads.Prune(selected); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stale selection staging file: stat returned %v, want removal", err)
	}
	for _, path := range kept {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s: %v, want it kept", filepath.Base(path), err)
		}
	}
	if after, err := os.ReadFile(filepath.Join(payloads.Dir, payloadSelection)); err != nil || string(after) != string(record) {
		t.Errorf("selection = %s, %v, want %s", after, err, record)
	}
	assertPayloadBytes(t, payloads.retained(running.Digest), []byte("prior executable"))
	assertPayloadBytes(t, selected.Path, []byte("new executable"))
	if again, err := payloads.Recover(); err != nil || again != selected {
		t.Errorf("Recover after Prune = %+v, %v, want %+v", again, err, selected)
	}
}

func TestPruneKeepsRecentUnselectedPayloads(t *testing.T) {
	t.Parallel()
	payloads := Payloads{Dir: t.TempDir(), Write: store.WriteFileAtomic}
	if err := payloads.Initialize([]byte("prior executable")); err != nil {
		t.Fatal(err)
	}
	selected, err := payloads.Recover()
	if err != nil {
		t.Fatal(err)
	}
	freshDigest := digestBytes([]byte("fresh executable"))
	oldDigest := digestBytes([]byte("obsolete executable"))
	fresh := []string{
		writeAged(t, payloads.Dir, "payload-"+freshDigest+".exe", time.Minute),
		writeAged(t, payloads.Dir, "run-"+freshDigest+".exe", time.Minute),
	}
	obsolete := []string{
		writeAged(t, payloads.Dir, "payload-"+oldDigest+".exe", time.Hour),
		writeAged(t, payloads.Dir, "run-"+oldDigest+".exe.old", time.Hour),
	}

	if err := payloads.Prune(selected); err != nil {
		t.Fatal(err)
	}
	for _, path := range fresh {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s: %v, want it kept", filepath.Base(path), err)
		}
	}
	for _, path := range obsolete {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: stat returned %v, want removal", filepath.Base(path), err)
		}
	}

	// A later start keeps an unreferenced payload that is still recent.
	fresh = append(fresh, writeAged(t, payloads.Dir, "payload-"+digestBytes([]byte("next executable"))+".exe", time.Minute))
	prepared, err := payloads.Prepare(func(message string, err error) {
		t.Errorf("unexpected warning %q: %v", message, err)
	})
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Digest != selected.Digest {
		t.Errorf("Prepare digest = %s, want %s", prepared.Digest, selected.Digest)
	}
	for _, path := range fresh {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s after Prepare: %v, want it kept", filepath.Base(path), err)
		}
	}
}

// TestInitializeKeepsFreshPayloadsDuringPrune reproduces a launcher start that
// overlaps setup: Prune runs after setup writes the run- executable and before
// setup writes the selection record.
func TestInitializeKeepsFreshPayloadsDuringPrune(t *testing.T) {
	t.Parallel()
	payloads := Payloads{Dir: t.TempDir(), Write: store.WriteFileAtomic}
	if err := payloads.Initialize([]byte("prior executable")); err != nil {
		t.Fatal(err)
	}
	running, err := payloads.Recover()
	if err != nil {
		t.Fatal(err)
	}
	next := []byte("new executable")
	nextDigest := digestBytes(next)
	runName := filepath.Base(payloads.working(nextDigest))
	payloads.Write = func(path string, data []byte, perm fs.FileMode) error {
		err := store.WriteFileAtomic(path, data, perm)
		if err == nil && filepath.Base(path) == runName {
			// Another start recovers the old selection and prunes while setup
			// has not written the selection record for the new digest.
			if err := payloads.Prune(running); err != nil {
				return err
			}
		}
		return err
	}

	if err := payloads.Initialize(next); err != nil {
		t.Fatal(err)
	}
	payloads.Write = store.WriteFileAtomic
	selected, err := payloads.Recover()
	if err != nil {
		t.Fatalf("Recover after pruning during Initialize = %v, want no error", err)
	}
	if selected.Digest != nextDigest || selected.Path != payloads.working(nextDigest) {
		t.Errorf("Recover = %+v, want digest %s at %s", selected, nextDigest, payloads.working(nextDigest))
	}
	assertPayloadBytes(t, selected.Path, next)
}
