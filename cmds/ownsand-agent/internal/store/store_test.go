// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
)

func wipeLocalData(t *testing.T, s *Store) error {
	t.Helper()
	cleanup, err := s.LockCleanup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup.Close()
	return cleanup.WipeLocalData()
}

func TestIdentityAndAgentState(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadIdentity(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing identity: %v", err)
	}
	id := &Identity{DeviceID: "d", PrivateKeySeed: make([]byte, 32)}
	if err := s.SaveIdentity(id); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(s.Path(IdentityFile))
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("identity mode %v", st.Mode())
		}
	}
	got, err := s.LoadIdentity()
	if err != nil || got.DeviceID != "d" {
		t.Fatalf("identity %v %v", got, err)
	}
	st, err := s.UpdateAgent(func(a *AgentState) error { a.RevisionCounter = 5; a.APIURL = "http://x"; return nil })
	if err != nil || st.RevisionCounter != 5 {
		t.Fatal(err)
	}
	if _, err := s.UpdateAgent(func(a *AgentState) error { a.RevisionCounter++; return nil }); err != nil {
		t.Fatal(err)
	}
	a, _ := s.LoadAgent()
	if a.RevisionCounter != 6 || a.APIURL != "http://x" {
		t.Fatalf("agent state %+v", a)
	}
	// Wiping local data keeps the identity.
	if err := wipeLocalData(t, s); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadIdentity(); err != nil {
		t.Fatal("identity lost by WipeLocalData")
	}
	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadIdentity(); !errors.Is(err, ErrNotFound) {
		t.Fatal("identity kept by Reset")
	}
}

// A top-level null in agent.json is an error, not an empty state, and
// UpdateAgent never overwrites the file. An empty object stays valid.
func TestLoadAgentRejectsNull(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := s.Path(AgentFile)
	if _, err := s.LoadAgent(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("absent agent.json: %v, want ErrNotFound", err)
	}
	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = s.LoadAgent()
	const want = "store: decode agent.json: expected an agent object, got null"
	if err == nil || !strings.Contains(err.Error(), want) || errors.Is(err, ErrNotFound) {
		t.Fatalf("null agent.json: %v, want %q", err, want)
	}
	called := false
	if _, err := s.UpdateAgent(func(*AgentState) error { called = true; return nil }); err == nil || called {
		t.Fatalf("UpdateAgent on null: err %v, fn called %v", err, called)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "null" {
		t.Fatalf("agent.json = %q, %v; want it unchanged", got, err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := s.LoadAgent(); err != nil || got == nil {
		t.Fatalf("empty object: %v, %v", got, err)
	}
}

func TestLoadSandboxesSkipsRecordDeletedAfterListing(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err := s.SaveSandbox(id, id); err != nil {
			t.Fatal(err)
		}
	}
	var loaded []string
	// ReadDir returns entries sorted by name, so b is already listed when a
	// is decoded. Delete b before the scan opens it.
	err = s.LoadSandboxes(func(data []byte) error {
		var id string
		if err := json.Unmarshal(data, &id); err != nil {
			return err
		}
		loaded = append(loaded, id)
		if id == "a" {
			return s.DeleteSandbox("b")
		}
		return nil
	})
	if err != nil || !reflect.DeepEqual(loaded, []string{"a"}) {
		t.Fatalf("LoadSandboxes loaded %v, err = %v; want [a] and no error", loaded, err)
	}
}

func TestSandboxAndSnapshotRecords(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	type rec struct{ ID string }
	// loadIDs decodes every saved record and returns the sorted record IDs. It
	// fails the test on any load or decode error.
	loadIDs := func(load func(func([]byte) error) error) []string {
		t.Helper()
		ids := []string{}
		err := load(func(b []byte) error {
			var r rec
			if err := json.Unmarshal(b, &r); err != nil {
				return err
			}
			ids = append(ids, r.ID)
			return nil
		})
		if err != nil {
			t.Fatalf("load records: %v", err)
		}
		sort.Strings(ids)
		return ids
	}
	for _, id := range []string{"a", "b"} {
		if err := s.SaveSandbox(id, rec{id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveSandbox("../x", rec{}); err == nil {
		t.Fatal("path traversal accepted")
	}
	if got := loadIDs(s.LoadSandboxes); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("sandboxes before delete %v", got)
	}
	if err := s.DeleteSandbox("a"); err != nil {
		t.Fatalf("delete sandbox: %v", err)
	}
	if _, err := os.Stat(s.Path(SandboxesDir, "a.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted sandbox record kept: stat error is not ErrNotExist")
	}
	if got := loadIDs(s.LoadSandboxes); !reflect.DeepEqual(got, []string{"b"}) {
		t.Fatalf("sandboxes after delete %v", got)
	}
	if err := s.SaveSnapshot("s1", rec{"s1"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.Path(SnapshotsDir, "partial"), 0o700); err != nil {
		t.Fatal(err)
	}
	var incomplete []string
	got := loadIDs(func(decode func([]byte) error) error {
		return s.LoadSnapshots(decode, func(path string) { incomplete = append(incomplete, path) }, func(path string, err error) {
			t.Errorf("unexpected archive error %s: %v", path, err)
		})
	})
	if !reflect.DeepEqual(got, []string{"s1"}) {
		t.Fatalf("snapshots %v", got)
	}
	if want := []string{s.Path(SnapshotsDir, "partial")}; !reflect.DeepEqual(incomplete, want) {
		t.Fatalf("incomplete snapshot directories = %v, want %v", incomplete, want)
	}
}

func TestLoadSnapshotsRemovesAbandonedTransferArchives(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := s.Path(SnapshotsDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const (
		id      = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
		otherID = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c"
	)
	abandoned := []string{".export-" + id + "-456.tar", ".import-" + id + "-123.tar", ".import-" + otherID + "-7.tar"}
	// The lookalikes keep their place: a non-ID label, a UUID of version 4, a
	// non-numeric suffix, a missing prefix dot and a missing ID.
	kept := []string{
		"notes.txt",
		".export-note-123.tar",
		".export--123.tar",
		".import-snap1-123.tar",
		".export-6ba7b810-9dad-41d1-80b4-00c04fd430c8-1.tar",
		".export-" + id + "-abc.tar",
		".import-.tar",
		"export-" + id + "-1.tar",
	}
	for _, n := range append(append([]string{}, abandoned...), kept...) {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveSnapshot("ready", map[string]string{"id": "ready"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		n := 0
		if err := s.LoadSnapshots(func([]byte) error { n++; return nil }, func(path string) {
			t.Errorf("unexpected incomplete directory %s", path)
		}, func(path string, err error) {
			t.Errorf("unexpected archive error %s: %v", path, err)
		}); err != nil {
			t.Fatalf("load %d: %v", i, err)
		}
		if n != 1 {
			t.Fatalf("load %d: snapshots %d", i, n)
		}
		for _, name := range abandoned {
			if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				t.Fatalf("load %d: %s kept", i, name)
			}
		}
		for _, name := range kept {
			if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
				t.Fatalf("load %d: %s removed: %v", i, name, err)
			}
		}
	}
}

// A transfer archive that cannot be removed is reported and does not stop the
// load, while an undecodable published record still fails it.
func TestLoadSnapshotsContinuesWhenArchiveRemovalFails(t *testing.T) { //nolint:paralleltest // Not parallel: replaces removeFile.
	requireTrustedProcess(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := s.Path(SnapshotsDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stuck := filepath.Join(dir, ".export-0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b-1.tar")
	if err := os.WriteFile(stuck, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSnapshot("ready", map[string]string{"id": "ready"}); err != nil {
		t.Fatal(err)
	}
	orig := removeFile
	t.Cleanup(func() { removeFile = orig })
	removeErr := errors.New("injected unlink failure")
	removeFile = func(string) error { return removeErr }

	var reported []string
	handle := func(path string, err error) {
		if !errors.Is(err, removeErr) {
			t.Errorf("archive error = %v, want injected failure", err)
		}
		reported = append(reported, path)
	}
	n := 0
	if err := s.LoadSnapshots(func([]byte) error { n++; return nil }, func(string) {}, handle); err != nil {
		t.Fatalf("load: %v", err)
	}
	if n != 1 {
		t.Fatalf("snapshots %d, want 1", n)
	}
	if want := []string{stuck}; !reflect.DeepEqual(reported, want) {
		t.Fatalf("reported archives %v, want %v", reported, want)
	}
	decodeErr := errors.New("malformed record")
	if err := s.LoadSnapshots(func([]byte) error { return decodeErr }, func(string) {}, handle); !errors.Is(err, decodeErr) {
		t.Fatalf("load with malformed record = %v, want decode failure", err)
	}
}

// Reset keeps deleting the other entries when one entry cannot be deleted,
// so that a stuck log file never keeps identity.json on disk, and it reports
// the failure.
func TestResetDeletesIdentityWhenAnotherEntryFails(t *testing.T) { //nolint:paralleltest // Not parallel: replaces removeAll.
	requireTrustedProcess(t)
	// Open resolves the state directory, so seam the removal with the physical path
	// (macOS resolves /var to /private/var).
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// "a-stuck" sorts first, so the failure comes before every other entry,
	// as the first failing entry of a lexical removal order. The removal of
	// a tree makes its read-only directories writable, so a read-only
	// directory no longer makes the removal fail; a seam does.
	stuck := filepath.Join(dir, "a-stuck")
	if err := os.Mkdir(stuck, 0o700); err != nil {
		t.Fatal(err)
	}
	errStuck := errors.New("stuck entry")
	orig := removeAll
	t.Cleanup(func() { removeAll = orig })
	removeAll = func(path string) error {
		if path == stuck {
			return errStuck
		}
		return orig(path)
	}
	for _, name := range []string{AgentFile, IdentityFile, "agent.log"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Reset(); !errors.Is(err, errStuck) {
		t.Fatalf("Reset error = %v, want the injected removal error", err)
	}
	if _, err := os.Stat(stuck); err != nil {
		t.Errorf("the entry that failed to delete is gone after Reset: %v", err)
	}
	for _, name := range []string{AgentFile, IdentityFile, "agent.log"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists after Reset: %v", name, err)
		}
	}
}

func TestResetAndWipeRemoveSandboxCleanupMarkers(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	for _, action := range []string{"wipe", "reset"} {
		t.Run(action, func(t *testing.T) {
			st, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if ids, err := st.LoadSandboxCleanups(); err != nil || len(ids) != 0 {
				t.Fatalf("markers in an existing store without inventory = %v, %v", ids, err)
			}
			if err := st.SaveSandboxCleanup("sandbox", struct{}{}); err != nil {
				t.Fatal(err)
			}
			if ids, err := st.LoadSandboxCleanups(); err != nil || !reflect.DeepEqual(ids, []string{"sandbox"}) {
				t.Fatalf("saved cleanup inventory = %v, %v", ids, err)
			}
			if action == "reset" {
				err = st.Reset()
			} else {
				err = wipeLocalData(t, st)
			}
			if err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(st.Dir())
			if err != nil {
				t.Fatal(err)
			}
			if ids, err := reopened.LoadSandboxCleanups(); err != nil || len(ids) != 0 {
				t.Fatalf("remaining cleanup inventory = %v, %v", ids, err)
			}
		})
	}
}

// DeleteSnapshot removes the published record before the content, so a removal
// that fails partway leaves a directory that LoadSnapshots treats as
// incomplete, never a published record with partial content.
func TestDeleteSnapshotRemovesRecordBeforeContent(t *testing.T) { //nolint:paralleltest // Not parallel: replaces store.removeAll.
	requireTrustedProcess(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSnapshot("snap", map[string]string{"id": "snap"}); err != nil {
		t.Fatal(err)
	}
	dir, err := s.SnapshotDir("snap")
	if err != nil {
		t.Fatal(err)
	}
	content := filepath.Join(dir, "content", "disk")
	if err := os.MkdirAll(filepath.Dir(content), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(content, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	restore := SetRemoveAllForTest(func(string) error { return errors.New("injected removal failure") })
	t.Cleanup(restore)
	if err := s.DeleteSnapshot("snap"); err == nil {
		t.Fatal("DeleteSnapshot did not report the failed removal")
	}
	if _, err := os.Stat(filepath.Join(dir, "record.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("record after the failed removal: %v, want absent", err)
	}
	if _, err := os.Stat(content); err != nil {
		t.Fatalf("content after the failed removal: %v", err)
	}
	var decoded, incomplete int
	err = s.LoadSnapshots(func([]byte) error { decoded++; return nil }, func(string) { incomplete++ }, func(string, error) {})
	if err != nil || decoded != 0 || incomplete != 1 {
		t.Fatalf("LoadSnapshots = decoded %d, incomplete %d, %v; want 0, 1, nil", decoded, incomplete, err)
	}
	// A retry finishes the removal even though the record is already gone.
	restore()
	if err := s.DeleteSnapshot("snap"); err != nil {
		t.Fatalf("retry DeleteSnapshot: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("snapshot directory after the retry: %v, want absent", err)
	}
}
