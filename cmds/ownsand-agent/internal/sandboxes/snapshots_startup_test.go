// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestStartupRetriesUnpublishedSnapshotCleanup(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const incompleteID = "a-unpublished"
	incomplete := st.Path(store.SnapshotsDir, incompleteID)
	if err := st.StageSnapshot(incompleteID, SnapshotRecord{SnapshotID: incompleteID}); err != nil {
		t.Fatal(err)
	}
	const readyID = "b-ready"
	ready := SnapshotRecord{SnapshotID: readyID, State: ownsandv1.SnapshotState_SNAPSHOT_STATE_READY}
	if err := st.SaveSnapshot(readyID, ready); err != nil {
		t.Fatal(err)
	}
	const survivingVM = "surviving-vm"
	rt := newFakeRuntime(t)
	rt.vms[survivingVM] = &fakeVM{id: survivingVM, exited: make(chan struct{})}

	var logs bytes.Buffer
	opts := Options{
		Store:   st,
		Runtime: rt,
		Logger:  slog.New(slog.NewTextHandler(&logs, nil)),
		removeIncompleteSnapshot: func(path string) error {
			if path != incomplete {
				t.Fatalf("attempted cleanup of %s, want %s", path, incomplete)
			}
			return os.ErrPermission
		},
	}
	assertInventory := func(m *Manager) {
		t.Helper()
		entries := m.StateReport(1, nil).GetSnapshots()
		if len(entries) != 1 || entries[0].GetSnapshotId() != readyID || entries[0].GetState() != ready.State {
			t.Fatalf("state report snapshots = %v, want only %s READY", entries, readyID)
		}
	}
	m, err := New(t.Context(), opts)
	if err != nil {
		t.Fatalf("startup after removal failure: %v", err)
	}
	m.Close()
	assertInventory(m)
	if rt.deleteCalls != 1 {
		t.Fatalf("runtime deletes = %d, want 1 for the surviving VM", rt.deleteCalls)
	}
	for _, want := range []string{"remove unpublished snapshot failed", incompleteID, os.ErrPermission.Error()} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("startup log lacks %q: %s", want, logs.String())
		}
	}
	if _, err := os.Stat(incomplete); err != nil {
		t.Fatalf("unpublished snapshot directory after failed cleanup: %v", err)
	}

	opts.removeIncompleteSnapshot = nil
	m, err = New(t.Context(), opts)
	if err != nil {
		t.Fatalf("startup after cleanup recovers: %v", err)
	}
	defer m.Close()
	assertInventory(m)
	if _, err := os.Stat(incomplete); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unpublished snapshot directory after retry: stat error = %v, want not exist", err)
	}
}

func TestStartupFailsOnPublishedSnapshotRecordErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		setup func(string) error
	}{
		{"read", func(path string) error { return os.MkdirAll(path, 0o700) }},
		{"decode", func(path string) error {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return err
			}
			return os.WriteFile(path, []byte("{"), 0o600)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireTrustedProcess(t)
			st, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			record := st.Path(store.SnapshotsDir, "broken", "record.json")
			if err := tc.setup(record); err != nil {
				t.Fatal(err)
			}
			rt := newFakeRuntime(t)
			rt.runningErr = errors.New("reconciliation must not run")
			m, err := New(t.Context(), Options{Store: st, Runtime: rt})
			if m != nil {
				m.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "broken") || errors.Is(err, rt.runningErr) {
				t.Fatalf("startup = %v, want the published record %s error", err, tc.name)
			}
			if _, err := os.Stat(record); err != nil {
				t.Fatalf("published record after failed startup: %v", err)
			}
		})
	}
}

// A transfer archive that startup cannot remove is logged and does not stop
// startup, and the readable published snapshot still loads.
func TestStartupContinuesWhenTransferArchiveCleanupFails(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX directory permissions that the user cannot bypass")
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// The startup cleanup removes only archives whose ID is a UUID v7.
	readyID, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	ready := SnapshotRecord{SnapshotID: readyID, State: ownsandv1.SnapshotState_SNAPSHOT_STATE_READY}
	if err := st.SaveSnapshot(readyID, ready); err != nil {
		t.Fatal(err)
	}
	snapshotsDir := st.Path(store.SnapshotsDir)
	archive := filepath.Join(snapshotsDir, ".export-"+readyID+"-1.tar")
	if err := os.WriteFile(archive, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A directory without write permission makes the unlink fail, while the
	// directory stays readable.
	if err := os.Chmod(snapshotsDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(snapshotsDir, 0o700) })

	var logs bytes.Buffer
	m, err := New(t.Context(), Options{
		Store:   st,
		Runtime: newFakeRuntime(t),
		Logger:  slog.New(slog.NewTextHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatalf("startup with an undeletable transfer archive: %v", err)
	}
	defer m.Close()
	entries := m.StateReport(1, nil).GetSnapshots()
	if len(entries) != 1 || entries[0].GetSnapshotId() != readyID {
		t.Fatalf("state report snapshots = %v, want only %s", entries, readyID)
	}
	for _, want := range []string{"remove abandoned snapshot transfer archive failed", filepath.Base(archive)} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("startup log lacks %q: %s", want, logs.String())
		}
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatalf("archive after failed cleanup: %v", err)
	}
}
