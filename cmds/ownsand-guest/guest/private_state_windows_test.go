// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestWindowsStateRepairsInheritedACL(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	addWindowsUsersWrite(t, parent)
	dir := filepath.Join(parent, "state")
	writes := filepath.Join(dir, "writes")
	if err := os.MkdirAll(writes, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(writes, "keep")
	unrelated := filepath.Join(dir, "unrelated")
	for _, path := range []string{keep, unrelated, filepath.Join(dir, "guest.log"), filepath.Join(dir, "guest.lock")} {
		if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	original := windowsStateSecurity(t, unrelated).String()
	if !strings.Contains(original, ";;;BU)") {
		t.Fatalf("fixture did not inherit the Users ACE: %s", original)
	}

	srv, err := New(Config{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	assertPrivateWindowsStateACL(t, dir, true, true)
	name, err := windows.UTF16PtrFromString(extendedPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	// FILE_ADD_FILE and FILE_ADD_SUBDIRECTORY use the file access bits
	// FILE_WRITE_DATA and FILE_APPEND_DATA on a directory.
	parentHandle, err := windows.CreateFile(name, windows.FILE_WRITE_DATA|windows.FILE_APPEND_DATA,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatalf("open prepared parent for child renames: %v", err)
	}
	windows.CloseHandle(parentHandle)
	for _, path := range []string{writes, filepath.Join(dir, "reads"), filepath.Join(dir, readIDDirName)} {
		assertPrivateWindowsStateACL(t, path, true, false)
	}
	for _, path := range []string{keep, filepath.Join(dir, "guest.lock"), filepath.Join(dir, "guest.log")} {
		assertPrivateWindowsStateACL(t, path, false, false)
	}
	if got := windowsStateSecurity(t, unrelated).String(); got != original {
		t.Fatalf("unrelated entry changed: %s, originally %s", got, original)
	}
}

func TestWindowsStateDiscardsLinkedEntries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writes := filepath.Join(root, "writes")
	if err := os.Mkdir(writes, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	sentinel := filepath.Join(outside, "sentinel")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	original := windowsStateSecurity(t, sentinel).String()
	linkedFile := filepath.Join(writes, "linked")
	if err := os.Link(sentinel, linkedFile); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(writes, "junction")
	createJunction(t, junction, outside)

	srv, err := New(Config{StateDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	for _, path := range []string{linkedFile, junction} {
		if exists(t, path) {
			t.Errorf("state entry still exists: %s", path)
		}
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
		t.Fatalf("sentinel contents = %q, %v", data, err)
	}
	if got := windowsStateSecurity(t, sentinel).String(); got != original {
		t.Fatalf("sentinel descriptor changed: %s, originally %s", got, original)
	}
}

func TestWindowsStateRejectsJunctionRoot(t *testing.T) {
	t.Parallel()
	target := t.TempDir()
	original := windowsStateSecurity(t, target).String()
	junction := filepath.Join(t.TempDir(), "state")
	createJunction(t, junction, target)
	if srv, err := New(Config{StateDir: junction}); err == nil {
		srv.Close()
		t.Fatal("helper started with a junction state directory")
	} else if !strings.Contains(err.Error(), "reparse point") {
		t.Fatal(err)
	}
	if got := windowsStateSecurity(t, target).String(); got != original || exists(t, filepath.Join(target, stateLockName)) {
		t.Fatal("junction target changed")
	}
}

func TestWindowsStateRepairsUnreadableReadMarker(t *testing.T) {
	t.Parallel()
	// The standard library can open files with backup intent. Exercise the
	// marker's ordinary read permissions before and after repair.
	disableWindowsFixtureBackupPrivileges(t)
	state := t.TempDir()
	markers := &readManager{idDir: filepath.Join(state, readIDDirName)}
	if err := os.Mkdir(markers.idDir, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := markers.readIDMarker("old")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	denyReadCleanupAccess(t, marker, windows.FILE_READ_DATA)
	if _, err := os.ReadFile(marker); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("read fixture before startup = %v, want access denied", err)
	}
	id, err := identityOfPath(marker)
	if err != nil {
		t.Fatal(err)
	}

	h := newHarness(t, func(cfg *Config) { cfg.StateDir = state })
	if got, err := identityOfPath(marker); err != nil || got != id {
		t.Fatalf("marker identity = %v, %v, want %v", got, err, id)
	}
	if _, err := os.ReadFile(marker); err != nil {
		t.Fatalf("read repaired marker: %v", err)
	}
	assertPrivateWindowsStateACL(t, marker, false, false)
	h.clock.Advance(inheritedMarkerRetention - time.Second)
	h.srv.Sweep()
	if !exists(t, marker) {
		t.Fatal("inherited marker expired before the retention period")
	}
	h.clock.Advance(time.Second)
	h.srv.Sweep()
	if exists(t, marker) {
		t.Fatal("inherited marker was not retired after retention")
	}
}

func TestWindowsStateRejectsForeignOwners(t *testing.T) {
	t.Parallel()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("assigning a different fixture owner requires an elevated Windows process")
	}
	t.Run("root", func(t *testing.T) {
		dir := t.TempDir()
		setWindowsForeignOwner(t, dir)
		original := windowsStateSecurity(t, dir).String()
		if srv, err := New(Config{StateDir: dir}); err == nil {
			srv.Close()
			t.Fatal("helper started with a foreign-owned state directory")
		} else if !strings.Contains(err.Error(), "untrusted owner") {
			t.Fatal(err)
		}
		if got := windowsStateSecurity(t, dir).String(); got != original || exists(t, filepath.Join(dir, stateLockName)) {
			t.Fatal("foreign-owned directory changed")
		}
	})
	t.Run("record", func(t *testing.T) {
		h := newHarness(t, nil)
		target, partial := startPartialWrite(t, h)
		record := h.srv.writes.recordPath(partial.GetWriteId())
		staging := tempPath(target, partial.GetWriteId())
		denyReadCleanupAccess(t, record, windows.FILE_READ_DATA)
		setWindowsForeignOwner(t, record)

		h = restart(t, h, nil)
		if exists(t, record) {
			t.Fatal("foreign-owned record survived startup")
		}
		h.clock.Advance(OperationRetention)
		h.srv.Sweep()
		if !exists(t, staging) {
			t.Fatal("sweep removed staging after discarding its foreign-owned record")
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
			t.Fatalf("destination contents = %q, %v", got, err)
		}
	})
	t.Run("unknown marker owner", func(t *testing.T) {
		dir := t.TempDir()
		markers := filepath.Join(dir, readIDDirName)
		if err := os.Mkdir(markers, 0o700); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(markers, "existing")
		if err := os.WriteFile(marker, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		setWindowsForeignOwner(t, marker)
		restore := denyReadCleanupAccess(t, marker, windows.READ_CONTROL)
		srv, err := New(Config{StateDir: dir})
		if err == nil {
			srv.Close()
			t.Fatal("helper started with an unverified marker")
		}
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Fatalf("start with unverified marker = %v, want access denied", err)
		}
		if !exists(t, marker) {
			t.Fatal("helper removed the marker without verifying its owner")
		}
		restore()
		srv, err = New(Config{StateDir: dir})
		if err != nil {
			t.Fatalf("start after restoring metadata access: %v", err)
		}
		defer srv.Close()
		if exists(t, marker) {
			t.Fatal("marker still exists after its owner could be verified")
		}
	})
}

func TestWindowsStatePreservesUploadReservationOnRestart(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	target, partial := startPartialWrite(t, h)
	workspace := h.srv.writes.reservationDir
	before := windowsStateSecurity(t, workspace).String()
	entry := h.srv.writes.entries[partial.GetWriteId()]
	reservation := entry.reservation.Dir
	seed := entry.reservation.file()
	seedBefore := windowsStateSecurity(t, seed).String()

	h = restart(t, h, nil)
	assertWriteLostAfterRestart(t, h, partial)
	if got := windowsStateSecurity(t, workspace).String(); got != before {
		t.Fatalf("workspace descriptor changed: %s, originally %s", got, before)
	}
	if got := windowsStateSecurity(t, seed).String(); got != seedBefore {
		t.Fatalf("seed descriptor changed: %s, originally %s", got, seedBefore)
	}
	h.clock.Advance(OperationRetention)
	h.srv.Sweep()
	if exists(t, reservation) || exists(t, tempPath(target, partial.GetWriteId())) {
		t.Fatal("recovered upload did not expire")
	}
	fresh := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: newID(t), Path: target, BindingSalt: make([]byte, 32),
		Data: []byte("fresh"), Finish: &ownsandv1.WriteFileFinish{SizeBytes: 5},
	}
	if response, errd := h.write(fresh); errd != nil || !response.GetFinished() {
		t.Fatalf("finish after restart: %v, %v", response, errd)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "fresh" {
		t.Fatalf("published contents = %q, %v", data, err)
	}
}

func windowsStateSecurity(t *testing.T, path string) *windows.SECURITY_DESCRIPTOR {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd
}

func addWindowsUsersWrite(t *testing.T, path string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FW;;;BU)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	runtime.KeepAlive(sd)
}

func assertPrivateWindowsStateACL(t *testing.T, path string, directory, root bool) {
	t.Helper()
	sd := windowsStateSecurity(t, path)
	defer runtime.KeepAlive(sd)
	control, _, err := sd.Control()
	if err != nil || (control&windows.SE_DACL_PROTECTED != 0) != root {
		t.Fatalf("%s protection = %x, %v", path, control, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("%s has no DACL: %v", path, err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"S-1-5-18": true, "S-1-5-32-544": true, user.User.Sid.String(): true}
	var flags uint8
	if directory {
		flags = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	}
	if !root {
		flags |= windows.INHERITED_ACE
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != flags || ace.Mask != 0x001F01FF {
			t.Fatalf("%s ACL entry %d = %v", path, i, ace)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
		if !want[sid] {
			t.Fatalf("%s unexpected SID %s", path, sid)
		}
		delete(want, sid)
	}
	if len(want) != 0 {
		t.Fatalf("%s missing SIDs %v", path, want)
	}
}

func setWindowsForeignOwner(t *testing.T, path string) {
	t.Helper()
	// Enable the owner-assignment privilege only on this fixture's thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.ImpersonateSelf(windows.SecurityImpersonation); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := windows.RevertToSelf(); err != nil {
			t.Fatal(err)
		}
	}()
	var token windows.Token
	if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, true, &token); err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	var privilege windows.LUID
	if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr("SeRestorePrivilege"), &privilege); err != nil {
		t.Fatal(err)
	}
	enable := windows.Tokenprivileges{PrivilegeCount: 1, Privileges: [1]windows.LUIDAndAttributes{
		{Luid: privilege, Attributes: windows.SE_PRIVILEGE_ENABLED},
	}}
	if err := windows.AdjustTokenPrivileges(token, false, &enable, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	owner, err := windows.CreateWellKnownSid(windows.WinLocalServiceSid)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, owner, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
}
