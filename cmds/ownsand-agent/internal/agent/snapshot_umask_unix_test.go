// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// snapshotUmaskEnv selects the umask of the subprocess of
// TestSnapshotUnderOwnerMaskingUmask. The umask belongs to the whole process,
// so the capture under it runs in its own test process.
const snapshotUmaskEnv = "OWNSAND_AGENT_TEST_SNAPSHOT_UMASK"

// A umask that removes owner access from new directories, such as 0100, must
// not stop a snapshot: the capture directory stays usable by the agent and
// private, and a failed capture still publishes no snapshot.
func TestSnapshotUnderOwnerMaskingUmask(t *testing.T) {
	if mask := os.Getenv(snapshotUmaskEnv); mask != "" {
		snapshotUnderUmask(t, mask)
		return
	}
	t.Parallel()
	for _, mask := range []string{"0100", "0077"} {
		t.Run(mask, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSnapshotUnderOwnerMaskingUmask$", "-test.v")
			cmd.Env = append(os.Environ(), snapshotUmaskEnv+"="+mask, guestBinaryEnv+"="+guestBinary)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("snapshot under umask %s: %v\n%s", mask, err, out)
			}
		})
	}
}

// failingSnapshotRuntime fails every capture after the manager prepared its
// directory.
type failingSnapshotRuntime struct {
	vmruntime.Runtime
	fail *bool
}

func (r failingSnapshotRuntime) Snapshot(ctx context.Context, vm vmruntime.VM, dir string) (vmruntime.SnapshotInfo, error) {
	if *r.fail {
		return vmruntime.SnapshotInfo{}, errors.New("injected capture failure")
	}
	return r.Runtime.Snapshot(ctx, vm, dir)
}

func snapshotUnderUmask(t *testing.T, mask string) {
	value, err := strconv.ParseUint(mask, 8, 32)
	if err != nil {
		t.Fatal(err)
	}
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	fail := false
	a := newAgent(t, cp, st, id, func(o *Options) {
		o.Runtime = failingSnapshotRuntime{Runtime: o.Runtime, fail: &fail}
	})
	t.Cleanup(a.shutdown)
	a.Sandboxes.SetLimits(limits)
	sandboxID, _ := uuidv7.NewString()
	if _, err := a.Sandboxes.Create(t.Context(), createCommand(sandboxID).GetCreateSandbox()); err != nil {
		t.Fatal(err)
	}
	// Restore the umask before the cleanups remove the directories.
	old := syscall.Umask(int(value))
	defer syscall.Umask(old)

	snapshotID, _ := uuidv7.NewString()
	entry, err := a.Sandboxes.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapshotID, SandboxId: sandboxID})
	if err != nil || entry.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("snapshot = %v, %v, want READY", entry, err)
	}
	dir, err := st.SnapshotDir(snapshotID)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Fatalf("snapshot directory mode = %o, want 700", mode)
	}
	if _, err := os.ReadDir(filepath.Join(dir, "content", "disk")); err != nil {
		t.Fatalf("read the snapshot content: %v", err)
	}
	records := 0
	if err := st.LoadSnapshots(
		func([]byte) error { records++; return nil },
		func(path string) { t.Errorf("incomplete snapshot: %s", path) },
		func(path string, err error) { t.Errorf("snapshot archive %s: %v", path, err) },
	); err != nil || records != 1 {
		t.Fatalf("snapshot records = %d, %v, want the published one", records, err)
	}

	fail = true
	failedID, _ := uuidv7.NewString()
	entry, err = a.Sandboxes.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: failedID, SandboxId: sandboxID})
	if err == nil || entry != nil {
		t.Fatalf("failed capture = %v, %v, want an error", entry, err)
	}
	if a.Sandboxes.HasSnapshot(failedID) {
		t.Fatal("the failed capture published a snapshot")
	}
	if _, err := os.Stat(st.Path(store.SnapshotsDir, failedID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory of the failed capture: %v, want absent", err)
	}
}
