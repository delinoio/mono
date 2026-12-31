// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// A removal that deletes part of the content and then fails must not leave a
// ready record next to the partial content. After a restart the snapshot is
// neither usable nor treated as ready by an import, a retry removes what is
// left, and another ready snapshot stays usable.
func TestPartiallyRemovedSnapshotStaysUnavailableAfterRestart(t *testing.T) { //nolint:paralleltest // Not parallel: replaces store.removeAll.
	for _, tc := range []struct {
		name    string
		restart bool
	}{
		{name: "retry_in_same_process"},
		{name: "cleanup_at_restart", restart: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			sandboxID := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			victim, _ := uuidv7.NewString()
			other, _ := uuidv7.NewString()
			for _, id := range []string{victim, other} {
				if _, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: id, SandboxId: sandboxID}); err != nil {
					t.Fatal(err)
				}
			}
			victimContent, _, ok := e.m.SnapshotContent(victim)
			if !ok {
				t.Fatal("victim snapshot is not ready")
			}
			victimDir, err := e.st.SnapshotDir(victim)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(victimContent, "disk")); err != nil {
				t.Fatalf("victim content: %v", err)
			}

			// The removal deletes one content file and then fails, as a
			// tree removal that is interrupted partway does.
			restore := store.SetRemoveAllForTest(func(path string) error {
				if err := os.Remove(filepath.Join(path, contentDir, "disk")); err != nil {
					return err
				}
				return errors.New("injected partial removal failure")
			})
			t.Cleanup(restore)
			var commandErr *CommandError
			err = e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: victim})
			if !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
				t.Fatalf("delete with a partial removal = %v, want INTERNAL", err)
			}
			if _, err := os.Stat(filepath.Join(victimDir, "record.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("ready record after the failed removal: %v, want absent", err)
			}

			if tc.restart {
				// The next start finds a directory without a record and removes it.
				restore()
				e.reopen(e.rt)
			}
			if _, release, ok := e.m.AcquireSnapshot(victim); ok {
				release()
				t.Fatal("partially removed snapshot is acquirable")
			}
			if tc.restart {
				if e.m.HasSnapshot(victim) {
					t.Fatal("partially removed snapshot is still listed after the restart")
				}
				if err := e.m.PrepareSnapshotImport(victim); err != nil {
					t.Fatalf("import of the removed snapshot is refused: %v", err)
				}
				if _, err := os.Stat(victimDir); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("partial snapshot directory after the restart: %v, want absent", err)
				}
			} else {
				// The entry stays listed but unusable until a retry succeeds.
				restore()
				if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: victim}); err != nil {
					t.Fatalf("retry delete: %v", err)
				}
				if e.m.HasSnapshot(victim) {
					t.Fatal("snapshot is still present after the retry")
				}
				if _, err := os.Stat(victimDir); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("snapshot directory after the retry: %v, want absent", err)
				}
			}
			if _, release, ok := e.m.AcquireSnapshot(other); !ok {
				t.Fatal("other ready snapshot is not usable")
			} else {
				release()
			}
		})
	}
}
