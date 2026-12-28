// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"golang.org/x/sys/unix"
)

func addWriteWorkspaceACE(t *testing.T, path, entry string) {
	t.Helper()
	if output, err := exec.Command("/bin/chmod", "+a", entry, path).CombinedOutput(); err != nil {
		t.Fatalf("add workspace ACL: %v: %s", err, output)
	}
}

func TestWriteFileRejectsWorkspaceWithACL(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	req := newInterruptedWrite(t, h)
	workspace := h.srv.writes.reservationDir
	root, _, err := openWriteWorkspace(workspace, true)
	if err != nil {
		t.Fatalf("open private workspace: %v", err)
	}
	root.Close()

	addWriteWorkspaceACE(t, workspace, "everyone allow add_file,delete_child")
	if _, _, err := openWriteWorkspace(workspace, false); !errors.Is(err, errWriteWorkspaceRejected) || !errors.Is(err, fs.ErrPermission) {
		t.Errorf("workspace with ACL: got %v, want a rejected workspace and permission error", err)
	}
	if _, detail := h.write(req); detail.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED {
		t.Errorf("write with ACL-bearing workspace: got %v, want permission denied", detail)
	}
	if got, err := os.ReadFile(req.GetPath()); err != nil || string(got) != "old" {
		t.Fatalf("destination after rejected write: %q, %v", got, err)
	}

	if output, err := exec.Command("/bin/chmod", "-N", workspace).CombinedOutput(); err != nil {
		t.Fatalf("remove workspace ACL: %v: %s", err, output)
	}
	req.Finish = &ownsandv1.WriteFileFinish{SizeBytes: int64(len(req.Data))}
	if _, detail := h.write(req); detail != nil {
		t.Fatal(detail)
	}
	if got, err := os.ReadFile(req.GetPath()); err != nil || string(got) != string(req.Data) {
		t.Fatalf("destination after write in private workspace: %q, %v", got, err)
	}
}

func saveWorkspaceAcquisition(t *testing.T, h *harness) (workspace, reservation, record string) {
	t.Helper()
	req := newInterruptedWrite(t, h)
	m := h.srv.writes
	workspace = filepath.Join(filepath.Dir(req.GetPath()), m.reservationName)
	root, id, err := openWriteWorkspace(workspace, true)
	if err != nil {
		t.Fatal(err)
	}
	root.Close()
	reservation = filepath.Join(workspace, reservationPrefix+"fixture")
	if err := os.Mkdir(reservation, 0o700); err != nil {
		t.Fatal(err)
	}
	record = m.recordPath(req.GetWriteId())
	entry := &writeEntry{
		id: req.GetWriteId(), tmp: tempPath(req.GetPath(), req.GetWriteId()),
		lastChunk: h.clock.Now(), recordPath: record,
		reservation: &writeReservation{Dir: reservation, Workspace: &id, Acquiring: true},
	}
	if err := saveWriteRecord(entry, true); err != nil {
		t.Fatal(err)
	}
	return workspace, reservation, record
}

func TestWriteRecoveryWithWorkspaceACLs(t *testing.T) { //nolint:paralleltest // Replaces the workspace ACL inspection.
	h := newHarness(t, nil)
	rejected, rejectedReservation, rejectedRecord := saveWorkspaceAcquisition(t, h)
	unreadable, unreadableReservation, unreadableRecord := saveWorkspaceAcquisition(t, h)
	_, cleanReservation, cleanRecord := saveWorkspaceAcquisition(t, h)
	addWriteWorkspaceACE(t, rejected, "everyone allow add_file,delete_child")
	var unreadableStat unix.Stat_t
	if err := unix.Stat(unreadable, &unreadableStat); err != nil {
		t.Fatal(err)
	}
	inspect := inspectWriteWorkspaceACL
	defer func() { inspectWriteWorkspaceACL = inspect }()
	inspectWriteWorkspaceACL = func(fd int) error {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return err
		}
		if st.Dev == unreadableStat.Dev && st.Ino == unreadableStat.Ino {
			return unix.EACCES
		}
		return inspect(fd)
	}
	if _, _, err := openWriteWorkspace(unreadable, false); err != unix.EACCES {
		t.Fatalf("workspace ACL inspection: got %v, want raw EACCES", err)
	}

	h = restart(t, h, nil)
	if exists(t, rejectedRecord) || !exists(t, rejectedReservation) {
		t.Error("recovery must retire the rejected workspace record and preserve its reservation")
	}
	if exists(t, cleanRecord) || exists(t, cleanReservation) {
		t.Error("recovery must clean up the workspace without ACLs")
	}
	if !exists(t, unreadableRecord) || !exists(t, unreadableReservation) {
		t.Fatal("a failed ACL inspection must preserve the record and reservation")
	}

	inspectWriteWorkspaceACL = inspect
	h.clock.Advance(OperationRetention)
	h.srv.Sweep()
	if exists(t, unreadableRecord) || exists(t, unreadableReservation) {
		t.Fatal("cleanup retry must remove the record and reservation after inspection succeeds")
	}
}
