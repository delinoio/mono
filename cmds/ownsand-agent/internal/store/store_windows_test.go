// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/lockfile"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmacl"
	"github.com/delinoio/mono/internal/atomicfile"
)

// requireTrustedProcess skips a test that needs the privileges of the
// agent: the state directory is owned by SYSTEM or Administrators, so a
// process that is not an elevated administrator cannot restrict it.
func requireTrustedProcess(t *testing.T) {
	t.Helper()
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	member, err := windows.Token(0).IsMember(admins)
	if err != nil {
		t.Fatalf("check the Administrators membership: %v", err)
	}
	if !member {
		t.Skip("the test process is not an elevated administrator")
	}
}

func wellKnown(t *testing.T, kind windows.WELL_KNOWN_SID_TYPE) *windows.SID {
	t.Helper()
	sid, err := windows.CreateWellKnownSid(kind)
	if err != nil {
		t.Fatal(err)
	}
	return sid
}

// dacl returns the entries of the DACL of path and whether it is protected.
func dacl(t *testing.T, path string) ([]aceInfo, bool) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	aces, protected, _, release, err := readDACL(path, sd)
	if err != nil {
		t.Fatal(err)
	}
	// The SIDs of the entries point into the security descriptor; copy them.
	out := make([]aceInfo, len(aces))
	for i, a := range aces {
		out[i] = a
		if a.sid != nil {
			c, err := a.sid.Copy()
			if err != nil {
				t.Fatal(err)
			}
			out[i].sid = c
		}
	}
	release()
	return out, protected
}

// assertOnlyTrusted fails unless every entry of aces grants access to
// SYSTEM or Administrators only, and both are present.
func assertOnlyTrusted(t *testing.T, path string, aces []aceInfo) {
	t.Helper()
	system := wellKnown(t, windows.WinLocalSystemSid)
	admins := wellKnown(t, windows.WinBuiltinAdministratorsSid)
	seenSystem, seenAdmins := false, false
	for _, a := range aces {
		if a.aceType != windows.ACCESS_ALLOWED_ACE_TYPE || a.sid == nil {
			t.Errorf("%s: unexpected ACE type %d", path, a.aceType)
			continue
		}
		switch {
		case a.sid.Equals(system):
			seenSystem = true
		case a.sid.Equals(admins):
			seenAdmins = true
		default:
			t.Errorf("%s: ACE for %s", path, a.sid)
		}
	}
	if !seenSystem || !seenAdmins {
		t.Errorf("%s: SYSTEM present %v, Administrators present %v", path, seenSystem, seenAdmins)
	}
}

// fullControlMask is the access mask of full control on a file or directory
// (STANDARD_RIGHTS_REQUIRED | SYNCHRONIZE | 0x1FF). It is a literal on
// purpose: the tests must not take the expectation from the production
// constant that they verify.
const fullControlMask windows.ACCESS_MASK = 0x001F01FF

// fullControlMaskError returns an error that names the path, the principal
// and both masks when an allow entry for SYSTEM or Administrators in aces
// grants a mask other than want, or when either principal has no such entry.
// Entries of other principals are not checked: they have no blanket mask
// requirement, because an explicit entry that Open preserves may differ.
func fullControlMaskError(path string, aces []aceInfo, system, admins *windows.SID, want windows.ACCESS_MASK) error {
	var errs []error
	for _, principal := range []struct {
		name string
		sid  *windows.SID
	}{{"SYSTEM", system}, {"Administrators", admins}} {
		count := 0
		for _, a := range aces {
			if a.aceType != windows.ACCESS_ALLOWED_ACE_TYPE || a.sid == nil || !a.sid.Equals(principal.sid) {
				continue
			}
			count++
			if a.mask != want {
				errs = append(errs, fmt.Errorf("%s: %s has access mask %#x, want %#x", path, principal.name, uint32(a.mask), uint32(want)))
			}
		}
		if count != 1 {
			errs = append(errs, fmt.Errorf("%s: %d allow entries for %s, want 1", path, count, principal.name))
		}
	}
	return errors.Join(errs...)
}

// assertFullControlMasks fails unless aces holds exactly one allow entry
// each for SYSTEM and Administrators and both grant full control.
func assertFullControlMasks(t *testing.T, path string, aces []aceInfo) {
	t.Helper()
	system := wellKnown(t, windows.WinLocalSystemSid)
	admins := wellKnown(t, windows.WinBuiltinAdministratorsSid)
	if err := fullControlMaskError(path, aces, system, admins, fullControlMask); err != nil {
		t.Error(err)
	}
}

// addExplicitACE adds an explicit allowed entry for sid to the DACL of path.
func addExplicitACE(t *testing.T, path string, sid *windows.SID, mask windows.ACCESS_MASK, inherit uint32) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: mask,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       inherit,
		Trustee:           trustee(sid),
	}}, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

func hasSID(aces []aceInfo, sid *windows.SID) bool {
	for _, a := range aces {
		if a.sid != nil && a.sid.Equals(sid) {
			return true
		}
	}
	return false
}

// hasInheritedSID reports whether aces holds an inherited entry for sid.
func hasInheritedSID(aces []aceInfo, sid *windows.SID) bool {
	for _, a := range aces {
		if a.inherited && a.sid != nil && a.sid.Equals(sid) {
			return true
		}
	}
	return false
}

// A fresh state directory is protected, and the files that the store
// creates later inherit the two entries.
func TestOpenRestrictsStateDirACL(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	dir := filepath.Join(t.TempDir(), "state")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveIdentity(&Identity{DeviceID: "d", PrivateKeySeed: make([]byte, 32)}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSandbox("sb1", map[string]string{"id": "sb1"}); err != nil {
		t.Fatal(err)
	}

	aces, protected := dacl(t, dir)
	if !protected {
		t.Error("the DACL of the state directory inherits from its parent")
	}
	assertOnlyTrusted(t, dir, aces)
	assertFullControlMasks(t, dir, aces)
	if len(aces) != 2 {
		t.Errorf("state directory has %d ACEs, want 2", len(aces))
	}
	for _, rel := range []string{IdentityFile, SandboxesDir, filepath.Join(SandboxesDir, "sb1.json"), VMsDir} {
		path := filepath.Join(dir, rel)
		aces, _ := dacl(t, path)
		assertOnlyTrusted(t, path, aces)
		for _, a := range aces {
			if !a.inherited {
				t.Errorf("%s: explicit ACE for %s, want inherited", path, a.sid)
			}
		}
	}
	for _, sid := range []*windows.SID{
		wellKnown(t, windows.WinBuiltinUsersSid),
		wellKnown(t, windows.WinWorldSid),
		wellKnown(t, windows.WinAuthenticatedUserSid),
	} {
		if hasSID(aces, sid) {
			t.Errorf("state directory grants access to %s", sid)
		}
	}
}

// Open corrects a state directory that exists with a wider ACL: inherited
// entries of the parent, a protected child and an explicit entry of
// another account on a child. The Hyper-V group's inheritable grant is
// removed, and a service log that another process holds open stays deletable.
func TestOpenCorrectsExistingStateDirACL(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	// The ACL of the temporary directory differs between machines, so the
	// parent gets an unwanted inheritable grant that the state directory
	// receives when it is created.
	parent := t.TempDir()
	users := wellKnown(t, windows.WinBuiltinUsersSid)
	addExplicitACE(t, parent, users, 0x001200A9, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
	dir := filepath.Join(parent, "state")
	if err := os.MkdirAll(filepath.Join(dir, VMsDir, "sb1"), 0o700); err != nil {
		t.Fatal(err)
	}
	everyone := wellKnown(t, windows.WinWorldSid)
	vmGroup, err := windows.StringToSid(vmacl.GroupSID)
	if err != nil {
		t.Fatal(err)
	}
	identity := filepath.Join(dir, IdentityFile)
	if err := os.WriteFile(identity, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	addExplicitACE(t, identity, everyone, 0x001200A9, windows.NO_INHERITANCE)
	vmDir := filepath.Join(dir, VMsDir, "sb1")
	addExplicitACE(t, vmDir, vmGroup, fileAllAccess, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
	disk := filepath.Join(vmDir, "disk.vhdx")
	if err := os.WriteFile(disk, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A protected child: it ignores the parent until Open resets it.
	protectedFile := filepath.Join(dir, "protected.json")
	if err := os.WriteFile(protectedFile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: fileAllAccess,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee:           trustee(everyone),
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(protectedFile, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	// The service log, held open while Open restricts the directory.
	logPath := filepath.Join(dir, "agent.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()

	if before, _ := dacl(t, dir); !hasInheritedSID(before, users) {
		t.Fatal("the state directory has no inherited Users grant before Open")
	}

	for i := 0; i < 2; i++ { // the second Open leaves the corrected ACL alone
		if _, err := Open(dir); err != nil {
			t.Fatalf("Open %d: %v", i, err)
		}
		aces, protected := dacl(t, dir)
		if !protected || len(aces) != 2 {
			t.Fatalf("Open %d: root protected %v with %d ACEs", i, protected, len(aces))
		}
		assertOnlyTrusted(t, dir, aces)
		if hasSID(aces, users) {
			t.Errorf("Open %d: the state directory still grants Users", i)
		}

		idAces, _ := dacl(t, identity)
		assertOnlyTrusted(t, identity, idAces)
		if hasSID(idAces, everyone) {
			t.Errorf("Open %d: identity.json still grants Everyone", i)
		}
		pAces, pProtected := dacl(t, protectedFile)
		if pProtected || hasSID(pAces, everyone) {
			t.Errorf("Open %d: protected child protected=%v everyone=%v", i, pProtected, hasSID(pAces, everyone))
		}
		assertOnlyTrusted(t, protectedFile, pAces)

		vmAces, _ := dacl(t, vmDir)
		diskAces, _ := dacl(t, disk)
		if hasSID(vmAces, vmGroup) || hasSID(diskAces, vmGroup) {
			t.Errorf("Open %d: the legacy worker group grant remains on the VM directory or disk", i)
		}
		if hasSID(diskAces, everyone) || hasSID(vmAces, everyone) {
			t.Errorf("Open %d: a VM entry grants Everyone", i)
		}
	}

	// A device reset and a service removal delete everything, the open log
	// included, and the identity key too.
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := logFile.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Reset(); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	for _, p := range []string{identity, logPath, disk} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still exists after Reset: %v", p, err)
		}
	}
}

// setEmptyDACL gives path a present, unprotected DACL without entries.
// SetKernelObjectSecurity stores the descriptor as written, while the
// SetNamedSecurityInfo family adds the inherited entries of the parent. The
// auto-inherit request keeps the list marked as inheriting; without it Windows
// reports the empty list as protected.
func setEmptyDACL(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString("D:AI")
	if err != nil {
		t.Fatal(err)
	}
	if err := sd.SetControl(windows.SE_DACL_AUTO_INHERIT_REQ, windows.SE_DACL_AUTO_INHERIT_REQ); err != nil {
		t.Fatal(err)
	}
	h, _, err := openStateEntry(path, windows.WRITE_DAC)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	if err := windows.SetKernelObjectSecurity(h, windows.DACL_SECURITY_INFORMATION, sd); err != nil {
		t.Fatal(err)
	}
	aces, protected := dacl(t, path)
	if protected || len(aces) != 0 {
		t.Fatalf("%s: protected %v with %d ACEs, want an empty unprotected DACL", path, protected, len(aces))
	}
}

// openForRead opens path for reading without backup semantics, so an enabled
// backup privilege cannot bypass the DACL.
func openForRead(t *testing.T, path string) error {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, shareReadWrite, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	return windows.CloseHandle(h)
}

// The walk of Open repairs a trusted file or directory whose DACL is present,
// unprotected and empty. Such a DACL denies all access, and it has no entry
// that marks it as noncompliant. Another child keeps its allowed explicit
// entry. The test trusts the test user in addition to SYSTEM and
// Administrators, so it needs no elevation.
func TestResetChildrenRepairsEmptyDACL(t *testing.T) {
	t.Parallel()
	user, _, err := processIdentity()
	if err != nil {
		t.Fatal(err)
	}
	p, err := newPrincipals(user, true)
	if err != nil {
		t.Fatal(err)
	}
	p.trusted = append(p.trusted, user)
	root := t.TempDir()
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: fileAllAccess,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       inheritFlags,
		Trustee:           trustee(user),
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(root, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	identity := filepath.Join(root, IdentityFile)
	directory := filepath.Join(root, SandboxesDir)
	record := filepath.Join(directory, "record.json")
	other := filepath.Join(root, "other.json")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{identity, record, other} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	addExplicitACE(t, other, p.vmGroup, vmacl.ReadExecute, windows.NO_INHERITANCE)
	otherBefore := securityDescriptorString(t, other)
	setEmptyDACL(t, identity)
	setEmptyDACL(t, directory)
	if err := openForRead(t, identity); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("read with an empty DACL = %v, want access denied", err)
	}

	// Open checks each required directory before the walk can repair it.
	if err := prepareStateSubdir(directory); err != nil {
		t.Errorf("prepare the directory with an empty DACL: %v", err)
	}
	if err := resetChildren(root, p); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{identity, record} {
		if b, err := os.ReadFile(path); err != nil || string(b) != "fixture" {
			t.Fatalf("%s after the repair = %q, %v", path, b, err)
		}
	}
	for _, path := range []string{identity, directory} {
		aces, protected := dacl(t, path)
		if protected || len(aces) != 1 || !aces[0].inherited || aces[0].sid == nil || !aces[0].sid.Equals(user) {
			t.Fatalf("%s: protected %v, entries %+v, want the inherited entry of the parent", path, protected, aces)
		}
	}
	if after := securityDescriptorString(t, other); after != otherBefore {
		t.Fatalf("the repair changed another child from %q to %q", otherBefore, after)
	}
	before := securityDescriptorString(t, identity)
	if err := resetChildren(root, p); err != nil {
		t.Fatal(err)
	}
	if after := securityDescriptorString(t, identity); after != before {
		t.Fatalf("a second walk changed the security descriptor from %q to %q", before, after)
	}
}

func setReadControlOnlyDACL(t *testing.T, path string, user *windows.SID) {
	t.Helper()
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.READ_CONTROL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee:           trustee(user),
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

func requireStateEntryDenied(t *testing.T, path string) {
	t.Helper()
	if h, _, err := openStateEntry(path, 0); err == nil {
		windows.CloseHandle(h)
		t.Skip("an enabled backup privilege bypasses the DACL")
	} else if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatal(err)
	}
}

// The open for an empty DACL does not apply to an entry that denies access
// through its entries.
func TestResetChildKeepsAccessDeniedForOtherDACL(t *testing.T) {
	t.Parallel()
	user, _, err := processIdentity()
	if err != nil {
		t.Fatal(err)
	}
	p, err := newPrincipals(user, true)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), IdentityFile)
	if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	setReadControlOnlyDACL(t, path, user)
	requireStateEntryDenied(t, path)
	before := securityDescriptorString(t, path)
	if _, err := resetChild(path, p, false); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("resetChild = %v, want access denied", err)
	}
	if after := securityDescriptorString(t, path); after != before {
		t.Fatalf("resetChild changed the security descriptor from %q to %q", before, after)
	}
}

func TestOpenRepairsEmptyFixedSubdirectoryDACL(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	for _, sub := range stateSubdirs {
		t.Run(sub, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "state")
			s, err := Open(root)
			if err != nil {
				t.Fatal(err)
			}
			path := s.Path(sub)
			record := s.Path(sub, "record.json")
			if err := os.WriteFile(record, []byte("fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
			setEmptyDACL(t, path)
			requireStateEntryDenied(t, path)
			if _, err := Open(root); err != nil {
				t.Fatal(err)
			}
			aces, protected := dacl(t, path)
			assertOnlyTrusted(t, path, aces)
			assertFullControlMasks(t, path, aces)
			if protected || !hasInheritedSID(aces, wellKnown(t, windows.WinLocalSystemSid)) ||
				!hasInheritedSID(aces, wellKnown(t, windows.WinBuiltinAdministratorsSid)) {
				t.Fatalf("%s: want an unprotected DACL with inherited SYSTEM and Administrators entries", path)
			}
			before := securityDescriptorString(t, path)
			if _, err := Open(root); err != nil {
				t.Fatal(err)
			}
			if after := securityDescriptorString(t, path); after != before {
				t.Fatalf("second Open changed the security descriptor from %q to %q", before, after)
			}
			if b, err := os.ReadFile(record); err != nil || string(b) != "fixture" {
				t.Fatalf("record after reopening = %q, %v", b, err)
			}
		})
	}
}

func TestPrepareStateSubdirKeepsAccessDenied(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), SandboxesDir)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	checkFixedSubdirectoryAccessDenied(t, path, func() error { return prepareStateSubdir(path) })
}

func TestOpenKeepsAccessDeniedForFixedSubdirectory(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	root := filepath.Join(t.TempDir(), "state")
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	checkFixedSubdirectoryAccessDenied(t, s.Path(SandboxesDir), func() error {
		_, err := Open(root)
		return err
	})
}

func checkFixedSubdirectoryAccessDenied(t *testing.T, path string, open func() error) {
	t.Helper()
	user, _, err := processIdentity()
	if err != nil {
		t.Fatal(err)
	}
	setReadControlOnlyDACL(t, path, user)
	requireStateEntryDenied(t, path)
	before := securityDescriptorString(t, path)
	if err := open(); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("open = %v, want access denied", err)
	}
	if after := securityDescriptorString(t, path); after != before {
		t.Fatalf("open changed the security descriptor from %q to %q", before, after)
	}
}

// Open restores access to identity.json when its DACL is empty below a state
// root that is already compliant, and another child keeps its allowed explicit
// entry.
func TestOpenRepairsEmptyChildDACL(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	dir := filepath.Join(t.TempDir(), "state")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveIdentity(&Identity{DeviceID: "d", PrivateKeySeed: make([]byte, 32)}); err != nil {
		t.Fatal(err)
	}
	vmGroup, err := windows.StringToSid(vmacl.GroupSID)
	if err != nil {
		t.Fatal(err)
	}
	kernel := s.Path(ImagesDir, "vmlinux")
	if err := os.WriteFile(kernel, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	addExplicitACE(t, kernel, vmGroup, vmacl.ReadExecute, windows.NO_INHERITANCE)
	identity := s.Path(IdentityFile)
	setEmptyDACL(t, identity)

	for i := 0; i < 2; i++ {
		s, err := Open(dir)
		if err != nil {
			t.Fatalf("Open %d: %v", i, err)
		}
		if id, err := s.LoadIdentity(); err != nil || id.DeviceID != "d" {
			t.Fatalf("Open %d: load the identity: %v", i, err)
		}
		aces, protected := dacl(t, identity)
		if protected {
			t.Errorf("Open %d: identity.json has a protected DACL", i)
		}
		assertOnlyTrusted(t, identity, aces)
		for _, a := range aces {
			if !a.inherited {
				t.Errorf("Open %d: identity.json has an explicit ACE for %s", i, a.sid)
			}
		}
		if kAces, _ := dacl(t, kernel); !hasSID(kAces, vmGroup) {
			t.Errorf("Open %d: the kernel lost its explicit worker group entry", i)
		}
	}
}

// Wiping the local data recreates the subdirectories with the inherited
// entries.
func TestWipeLocalDataKeepsACL(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	s, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	// The sentinel is still there if the wipe keeps the directory.
	sentinel := s.Path(VMsDir, "sentinel")
	if err := os.WriteFile(sentinel, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := wipeLocalData(t, s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sentinel); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("sentinel after the wipe: %v, want absent", err)
	}
	aces, protected := dacl(t, s.Path(VMsDir))
	if protected {
		t.Errorf("%s: protected DACL, want inherited entries", s.Path(VMsDir))
	}
	assertOnlyTrusted(t, s.Path(VMsDir), aces)
	for _, a := range aces {
		if !a.inherited {
			t.Errorf("%s: explicit ACE for %s, want inherited", s.Path(VMsDir), a.sid)
		}
	}
}

func TestOwnerAllowed(t *testing.T) {
	t.Parallel()
	p, err := loadPrincipals()
	if err != nil {
		t.Fatal(err)
	}
	users := wellKnown(t, windows.WinBuiltinUsersSid)
	everyone := wellKnown(t, windows.WinWorldSid)
	for _, tc := range []struct {
		name    string
		owner   *windows.SID
		allowed []*windows.SID
		want    bool
	}{
		{"system", p.system, p.trusted, true},
		{"administrators", p.admins, p.trusted, true},
		{"users", users, p.trusted, false},
		{"everyone", everyone, p.trusted, false},
		{"nil owner", nil, p.trusted, false},
		{"virtual machines as root owner", p.vmGroup, p.trusted, false},
		{"virtual machines as child owner", p.vmGroup, p.childOwners, true},
	} {
		if got := ownerAllowed(tc.owner, tc.allowed); got != tc.want {
			t.Errorf("%s: ownerAllowed = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestOpenKeepsPerVMEntriesAndDropsGroupWrite(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	dir := filepath.Join(t.TempDir(), "state")
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	vmGroup, err := windows.StringToSid(vmacl.GroupSID)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := windows.StringToSid("S-1-5-83-1-1-2-3-4")
	if err != nil {
		t.Fatal(err)
	}
	image := st.Path(ImagesDir, images.WindowsDir)
	vmDisk := st.Path(VMsDir, "sandbox", "disk.vhdx")
	imageDisk := filepath.Join(image, images.WindowsDisk)
	buildDisk := filepath.Join(images.BuildDir(image), images.WindowsDisk)
	kernel := st.Path(ImagesDir, "linux", "vmlinux")
	for _, path := range []string{vmDisk, imageDisk, buildDisk, kernel} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	addExplicitACE(t, vmDisk, worker, fileAllAccess, windows.NO_INHERITANCE)
	addExplicitACE(t, buildDisk, worker, fileAllAccess, windows.NO_INHERITANCE)
	addExplicitACE(t, imageDisk, worker, fileAllAccess, windows.NO_INHERITANCE)
	addExplicitACE(t, imageDisk, vmGroup, fileAllAccess, windows.NO_INHERITANCE)
	addExplicitACE(t, kernel, vmGroup, vmacl.ReadExecute, windows.NO_INHERITANCE)
	lock, err := images.TryLock(image)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if lock != nil {
			_ = lock.Release()
		}
	}()
	checkACE := func(path string, sid *windows.SID, mask windows.ACCESS_MASK, want bool) {
		t.Helper()
		aces, _ := dacl(t, path)
		for _, a := range aces {
			if a.sid != nil && a.sid.Equals(sid) {
				if !want || a.aceType != windows.ACCESS_ALLOWED_ACE_TYPE || a.inherited || a.mask != mask {
					t.Errorf("%s: unexpected ACE for %v with mask %#x", path, sid, a.mask)
				}
				return
			}
		}
		if want {
			t.Errorf("%s: missing ACE for %v", path, sid)
		}
	}
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	checkACE(vmDisk, worker, fileAllAccess, true)
	checkACE(buildDisk, worker, fileAllAccess, true)
	checkACE(imageDisk, worker, 0, false)
	checkACE(imageDisk, vmGroup, 0, false)
	checkACE(kernel, vmGroup, vmacl.ReadExecute, true)

	err = lock.Release()
	lock = nil
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	checkACE(buildDisk, worker, 0, false)
	checkACE(vmDisk, worker, fileAllAccess, true)
}

func TestVMWorkerACERetention(t *testing.T) {
	t.Parallel()
	p, err := newPrincipals(nil, false)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := windows.StringToSid("S-1-5-83-1-1-2-3-4")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		sid        *windows.SID
		mask       windows.ACCESS_MASK
		flags      uint8
		keepWorker bool
		want       bool
	}{
		{"disk worker", worker, fileAllAccess, 0, true, true},
		{"worker outside vms", worker, fileAllAccess, 0, false, false},
		{"kernel group", p.vmGroup, vmacl.ReadExecute, 0, false, true},
		{"generic read group", p.vmGroup, windows.GENERIC_READ, 0, false, true},
		{"generic write group", p.vmGroup, windows.GENERIC_WRITE, 0, true, false},
		{"delete group", p.vmGroup, windows.DELETE, 0, true, false},
		{"change ACL group", p.vmGroup, windows.WRITE_DAC, 0, true, false},
		{"inheritable group", p.vmGroup, vmacl.ReadExecute, windows.OBJECT_INHERIT_ACE, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := aceInfo{aceType: windows.ACCESS_ALLOWED_ACE_TYPE, flags: tc.flags, mask: tc.mask, sid: tc.sid}
			if got := p.keepACE(a, tc.keepWorker); got != tc.want {
				t.Errorf("keepACE = %v, want %v", got, tc.want)
			}
		})
	}
}

// The user of an elevated administrator process may own the state directory
// and its entries (the account that the hosted Windows CI runner uses owns
// its temporary directories), and no process gets that allowance for another
// account or without elevation.
func TestPrincipalsProcessUserOwner(t *testing.T) {
	t.Parallel()
	user := wellKnown(t, windows.WinBuiltinGuestsSid) // stands for the process user
	other := wellKnown(t, windows.WinBuiltinUsersSid) // stands for another account
	for _, tc := range []struct {
		name     string
		elevated bool
		owner    *windows.SID
		child    bool
		want     bool
	}{
		{"elevated, root owned by the process user", true, user, false, true},
		{"elevated, child owned by the process user", true, user, true, true},
		{"not elevated, root owned by the process user", false, user, false, false},
		{"not elevated, child owned by the process user", false, user, true, false},
		{"elevated, root owned by another account", true, other, false, false},
		{"elevated, child owned by another account", true, other, true, false},
		{"not elevated, root owned by another account", false, other, false, false},
	} {
		p, err := newPrincipals(user, tc.elevated)
		if err != nil {
			t.Fatal(err)
		}
		allowed := p.rootOwners
		if tc.child {
			allowed = p.childOwners
		}
		if got := ownerAllowed(tc.owner, allowed); got != tc.want {
			t.Errorf("%s: ownerAllowed = %v, want %v", tc.name, got, tc.want)
		}
		// The owner allowance never adds an entry to a DACL or keeps an
		// explicit entry of the process user on a child.
		if p.keepACE(aceInfo{aceType: windows.ACCESS_ALLOWED_ACE_TYPE, sid: user, mask: fileAllAccess}, true) {
			t.Errorf("%s: the process user is a trusted or retained principal", tc.name)
		}
	}
	// SYSTEM and Administrators stay accepted without elevation.
	p, err := newPrincipals(user, false)
	if err != nil {
		t.Fatal(err)
	}
	if !ownerAllowed(p.system, p.rootOwners) || !ownerAllowed(p.admins, p.rootOwners) {
		t.Error("SYSTEM or Administrators is not an allowed root owner")
	}
}

// A directory that the test process owns passes the owner check only when
// the process is treated as elevated: the check reads the real owner of a
// real directory with the real process user.
func TestCheckOwnerProcessUser(t *testing.T) {
	t.Parallel()
	user, _, err := processIdentity()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	if base, err := newPrincipals(user, false); err != nil {
		t.Fatal(err)
	} else if sidIn(user, base.trusted) {
		t.Skipf("the process user %s is SYSTEM or Administrators, which are always trusted", user)
	}
	if !owner.Equals(user) {
		// An elevated administrator usually creates objects that the
		// Administrators group owns; only a user-owned directory proves
		// the process-user rule.
		t.Skipf("the temporary directory is owned by %s, not by the process user %s", owner, user)
	}
	for _, elevated := range []bool{true, false} {
		p, err := newPrincipals(user, elevated)
		if err != nil {
			t.Fatal(err)
		}
		h, _, err := openStateEntry(dir, windows.READ_CONTROL)
		if err != nil {
			t.Fatal(err)
		}
		err = checkHandleOwner(dir, h, p.rootOwners)
		windows.CloseHandle(h)
		if elevated && err != nil {
			t.Errorf("elevated: owner %s rejected: %v", owner, err)
		}
		if !elevated && err == nil {
			t.Errorf("not elevated: owner %s accepted", owner)
		}
	}
}

// Open fails closed, with a message that names the owner, when the owner of
// the state directory is not trusted.
func TestCheckOwnerRejectsUntrustedOwner(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	// Allow only an unrelated SID, so the real owner of the directory is
	// untrusted whoever it is.
	other := wellKnown(t, windows.WinNullSid)
	h, _, err := openStateEntry(dir, windows.READ_CONTROL)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	err = checkHandleOwner(dir, h, []*windows.SID{other})
	if err == nil {
		t.Fatalf("owner %s accepted", owner)
	}
	if !strings.Contains(err.Error(), "must be owned by") || !strings.Contains(err.Error(), owner.String()) {
		t.Errorf("error does not name the owner and the rule: %v", err)
	}
}

// openHeld opens path with the given share mode and keeps it open, as a
// concurrent reader does.
func openHeld(t *testing.T, path string, share uint32) windows.Handle {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, share, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	return h
}

const shareReadWrite = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE

// A reader that holds the file open (os.Open and os.ReadFile, an older CLI,
// antivirus) blocks the rename. The replacement succeeds when the
// reader closes within the retry window. The fixture releases the reader right
// after it observes the first failed rename of the writer, so no sleep decides
// whether the writer needs a retry: a writer limited to one attempt fails it.
func TestWriteFileAtomicRetriesWhileReaderHoldsFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "status.json")
	if err := WriteFileAtomic(path, []byte("old report"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := openHeld(t, path, shareReadWrite)
	released := false
	release := func() {
		if !released {
			released = true
			windows.CloseHandle(h)
		}
	}
	defer release()
	// The observer runs on the writer goroutine, after every rename attempt.
	var attempts []error
	err := writeFileAtomicObserved(path, []byte("new report"), 0o600, func(attempt int, err error) {
		attempts = append(attempts, err)
		if err != nil {
			release()
		}
	})
	if err != nil {
		t.Fatalf("replace after the reader closed: %v (attempts %v)", err, attempts)
	}
	if len(attempts) < 2 {
		t.Fatalf("rename attempts = %v, want a failed attempt and a later successful one", attempts)
	}
	if !atomicfile.IsTransientReplaceError(attempts[0]) {
		t.Fatalf("first rename error = %v, want a transient error while the reader holds the file", attempts[0])
	}
	if last := attempts[len(attempts)-1]; last != nil {
		t.Fatalf("last rename error = %v, want success", last)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "new report" {
		t.Fatalf("read after replace: %q, %v", got, err)
	}
}

// A reader that never closes makes the replacement fail after the bounded
// retry, keeps the old file complete and leaves no temporary file. The fixture
// observes the writer's rename attempts, so a writer that gives up after one
// attempt fails it, not only a writer that never fails.
func TestWriteFileAtomicGivesUpOnStuckReader(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "status.json")
	if err := WriteFileAtomic(path, []byte("old report"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := openHeld(t, path, shareReadWrite)
	defer windows.CloseHandle(h)
	var attempts []error
	var first, last time.Time
	err := writeFileAtomicObserved(path, []byte("new report"), 0o600, func(attempt int, err error) {
		last = time.Now()
		if attempt == 1 {
			first = last
		}
		attempts = append(attempts, err)
	})
	if err == nil {
		t.Fatal("replace succeeded while a handle was open")
	}
	if !atomicfile.IsTransientReplaceError(err) {
		t.Fatalf("unexpected error: %v", err)
	}
	// The retry interval is 10 ms and the bound one second, so a retrying
	// writer makes dozens of attempts. Two attempts spread over half the bound
	// leave room for a loaded runner and still fail a one-attempt writer.
	if len(attempts) < 2 {
		t.Fatalf("rename attempts = %d, want several within the retry bound", len(attempts))
	}
	for i, attemptErr := range attempts {
		if !atomicfile.IsTransientReplaceError(attemptErr) {
			t.Fatalf("rename attempt %d error = %v, want a transient error", i+1, attemptErr)
		}
	}
	if span := last.Sub(first); span < replaceRetryTimeout/2 {
		t.Fatalf("the writer retried for %v over %d attempts, want most of the %v bound", span, len(attempts), replaceRetryTimeout)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "old report" {
		t.Fatalf("old file after failed replace: %q, %v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v, %v", entries, err)
	}
}

// The status command uses a separate Store from the writer. The test only
// needs a writable directory, so it also runs without elevation.
func TestConcurrentStatusReadsDoNotLoseWrites(t *testing.T) {
	t.Parallel()
	// The writer below publishes 300 reports back to back. A reader that
	// rechecks under the shared lock polls LockFileEx with
	// LOCKFILE_FAIL_IMMEDIATELY, which grants no fairness: the writer can take
	// the exclusive lock again before the next poll, so on a loaded Windows
	// runner the reader can miss every gap for longer than statusWait. The
	// product writer publishes every 15 seconds and on state changes, so a
	// product reader waits for one publication, not a stream of them. This
	// test checks that reads never lose or reorder reports, not the one-second
	// bound (TestStatusReadTimesOutDuringStuckPublication checks that), so the
	// reader gets a wait that covers the whole write loop. A starved reader
	// gets the lock at the latest when the loop ends; the loop took 16 seconds
	// on a loaded runner.
	const readerWait = 2 * time.Minute
	// A publication with the product statusWait (one second) can fail on a
	// loaded runner before its lock retry begins, while the lock file is
	// opened or the writer waits for the CPU: the deadline expires and the
	// error names no lock violation. This test checks that concurrent reads
	// keep the reports, not the one-second publication bound, so each write
	// gets a wait that only a hung publication exceeds.
	const writerWait = 30 * time.Second
	dir := t.TempDir()
	s := &Store{dir: dir}
	reader := &Store{dir: dir}
	path := reader.Path(StatusFile)
	type report struct {
		Seq     int    `json:"seq"`
		Padding string `json:"padding"`
	}
	padding := strings.Repeat("x", 4096)
	write := func(seq int) error {
		data, err := encodeJSON(report{Seq: seq, Padding: padding})
		if err != nil {
			return err
		}
		return writeStatusFileObserved(context.Background(), s.Path(StatusFile), data, writerWait, nil)
	}
	if err := write(0); err != nil {
		t.Fatal(err)
	}
	// The reader signals firstRead after its first successful read, and the
	// writer waits for that signal before it publishes the remaining reports.
	// Without it, a starved reader could return only the last report and the
	// test would pass without a read that overlaps the writes. The reader
	// records whether it saw a report between the first and the last one.
	//
	// The first signal alone does not make the read overlap the writes: the
	// reader can be starved for the whole loop and still pass the first-read
	// gate. So the writer also pauses after it publishes report checkpoint,
	// before it publishes the next one, until the reader has read and
	// validated that report. The reader then provably observed a report
	// between the first and the last one while the writes were still going.
	const (
		firstReadWait = time.Minute
		checkpoint    = 150
		// A starved reader gets the lock at the latest when the writer stops
		// publishing, which it does at the checkpoint, so the wait only has to
		// cover one read under a loaded runner.
		checkpointWait = time.Minute
	)
	stop := make(chan struct{})
	firstRead := make(chan struct{})
	checkpointRead := make(chan struct{})
	readerErr := make(chan error, 1)
	var intermediate atomic.Bool
	go func() {
		defer close(readerErr)
		last := 0
		signaled := false
		checkpointSignaled := false
		for {
			select {
			case <-stop:
				return
			default:
			}
			var r report
			data, err := readWindowsStatus(path, readerWait, os.ReadFile)
			err = decodeJSON(path, data, err, &r)
			if err != nil || r.Padding != padding || r.Seq < last || r.Seq > 300 {
				readerErr <- fmt.Errorf("invalid report: %v (sequence %d, previous %d, padding %d bytes)", err, r.Seq, last, len(r.Padding))
				return
			}
			last = r.Seq
			if r.Seq > 0 && r.Seq < 300 {
				intermediate.Store(true)
			}
			if !signaled {
				signaled = true
				close(firstRead)
			}
			if r.Seq >= checkpoint && !checkpointSignaled {
				checkpointSignaled = true
				close(checkpointRead)
			}
		}
	}()
	// stopReader ends the reader, waits for it to return and returns its
	// error, if any. Every exit must pass through it or receive from
	// readerErr: a reader that outlives the test can hold the report open
	// while the temporary directory is removed. The wait is bounded, because
	// readerWait bounds the lock wait of a read that is in progress.
	stopReader := func() error {
		close(stop)
		return <-readerErr
	}
	deadline := time.NewTimer(firstReadWait)
	defer deadline.Stop()
	select {
	case <-firstRead:
	case err := <-readerErr:
		if err == nil {
			err = errors.New("the reader stopped before its first read")
		}
		t.Fatalf("reader failed before its first read: %v", err)
	case <-deadline.C:
		err := stopReader()
		t.Fatalf("the reader made no successful read within %s (reader error: %v)", firstReadWait, err)
	}
	for i := 1; i <= 300; i++ {
		if err := write(i); err != nil {
			stopReader()
			t.Fatalf("write %d failed: %v", i, err)
		}
		if i == checkpoint {
			// Hold the writer until the reader has validated report 150, so
			// reports 151 to 300 are written after an overlapping read.
			checkpointTimer := time.NewTimer(checkpointWait)
			select {
			case <-checkpointRead:
				checkpointTimer.Stop()
			case err := <-readerErr:
				checkpointTimer.Stop()
				if err == nil {
					err = errors.New("the reader stopped before it read the checkpoint report")
				}
				t.Fatalf("reader failed before it read report %d: %v", checkpoint, err)
			case <-checkpointTimer.C:
				err := stopReader()
				t.Fatalf("the reader did not read report %d within %s (reader error: %v)", checkpoint, checkpointWait, err)
			}
		}
		select {
		case err := <-readerErr:
			if err == nil {
				err = errors.New("the reader stopped during the writes")
			}
			t.Fatalf("reader failed after write %d: %v", i, err)
		default:
		}
	}
	if err := stopReader(); err != nil {
		t.Fatal(err)
	}
	if !intermediate.Load() {
		t.Fatal("the reader never observed a report between the first and the last one, so no read overlapped the writes")
	}
	var last report
	if err := reader.LoadStatus(&last); err != nil || last.Seq != 300 || last.Padding != padding {
		t.Fatalf("last report: %v (sequence %d, padding %d bytes)", err, last.Seq, len(last.Padding))
	}
}

func junction(t *testing.T, path, target string) {
	t.Helper()
	output, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", path, target).CombinedOutput()
	if err != nil {
		t.Fatalf("create fixture junction: %v: %s", err, output)
	}
	t.Cleanup(func() {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("remove fixture junction: %v", err)
		}
	})
}

func requireStatePathReason(t *testing.T, err error, path string, reason StatePathReason) {
	t.Helper()
	var rejected *StatePathError
	if !errors.Is(err, ErrUntrustedStateDir) || !errors.As(err, &rejected) || rejected.Path != path || rejected.Reason != reason {
		t.Fatalf("state path error = %v, want %s at %q", err, reason, path)
	}
}

func securityDescriptorString(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

func TestWindowsStateRejectsRootJunction(t *testing.T) {
	t.Parallel()
	target := t.TempDir()
	sentinel := filepath.Join(target, IdentityFile)
	if err := os.WriteFile(sentinel, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := securityDescriptorString(t, target)
	root := filepath.Join(t.TempDir(), "state")
	junction(t, root, target)

	requireStatePathReason(t, PrepareDir(root), root, StatePathReparsePoint)
	s, err := OpenForRead(root)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := s.LockImageBuild(t.Context())
	if unlock != nil {
		unlock()
	}
	requireStatePathReason(t, err, root, StatePathReparsePoint)
	_, err = Open(root)
	requireStatePathReason(t, err, root, StatePathReparsePoint)
	requireStatePathReason(t, ResetDir(root), root, StatePathReparsePoint)

	entries, err := os.ReadDir(target)
	if err != nil || len(entries) != 1 || entries[0].Name() != IdentityFile {
		t.Fatalf("junction target entries = %v, %v", entries, err)
	}
	if b, err := os.ReadFile(sentinel); err != nil || string(b) != "fixture" {
		t.Fatalf("junction target sentinel = %q, %v", b, err)
	}
	if after := securityDescriptorString(t, target); before != after {
		t.Fatal("junction target security descriptor changed")
	}
}

func TestWindowsStateRejectsUntrustedRootOwner(t *testing.T) {
	t.Parallel()
	user, elevated, err := processIdentity()
	if err != nil {
		t.Fatal(err)
	}
	p, err := newPrincipals(user, elevated)
	if err != nil {
		t.Fatal(err)
	}
	if ownerAllowed(user, p.rootOwners) {
		t.Skip("requires an account outside the list of trusted owners")
	}

	root := t.TempDir()
	before := securityDescriptorString(t, root)
	requireStatePathReason(t, PrepareDir(root), root, StatePathUntrustedOwner)
	_, err = Open(root)
	requireStatePathReason(t, err, root, StatePathUntrustedOwner)
	requireStatePathReason(t, ResetDir(root), root, StatePathUntrustedOwner)
	if after := securityDescriptorString(t, root); before != after {
		t.Fatal("untrusted root security descriptor changed")
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("untrusted root entries = %v, %v", entries, err)
	}
}

func TestWindowsStateRejectsFixedDirectoryJunctionBeforeOpen(t *testing.T) {
	t.Parallel()
	testFixedDirectoryJunctions(t, false)
}

func TestOpenRejectsFixedSubdirectoryJunction(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	testFixedDirectoryJunctions(t, true)
}

func testFixedDirectoryJunctions(t *testing.T, fullOpen bool) {
	t.Helper()
	for _, sub := range stateSubdirs {
		t.Run(sub, func(t *testing.T) {
			root, target := t.TempDir(), t.TempDir()
			before := securityDescriptorString(t, target)
			path := filepath.Join(root, sub)
			if fullOpen {
				if _, err := Open(root); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			junction(t, path, target)

			var err error
			if fullOpen {
				_, err = Open(root)
			} else {
				err = prepareStateSubdir(path)
			}
			requireStatePathReason(t, err, path, StatePathReparsePoint)
			if fullOpen {
				if err := ResetDir(root); err != nil {
					t.Fatalf("ResetDir with damaged layout: %v", err)
				}
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("junction after ResetDir = %v, want absent", err)
				}
			}
			if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
				t.Fatalf("junction target entries = %v, %v", entries, err)
			}
			if after := securityDescriptorString(t, target); before != after {
				t.Fatal("junction target security descriptor changed")
			}
		})
	}
}

func TestWindowsStateChecksDeepJunctionOwner(t *testing.T) {
	t.Parallel()
	root, target := t.TempDir(), t.TempDir()
	content := filepath.Join(root, SnapshotsDir, "record", "content")
	if err := os.MkdirAll(content, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(content, "link")
	junction(t, path, target)
	targetBefore := securityDescriptorString(t, target)
	readJunction := func() (uint32, *windows.SECURITY_DESCRIPTOR) {
		t.Helper()
		h, info, err := openStateEntry(path, windows.READ_CONTROL)
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(h)
		sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatalf("read junction security descriptor: %v", err)
		}
		return info.FileAttributes, sd
	}
	attributesBefore, sd := readJunction()
	if attributesBefore&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		t.Fatalf("fixture is missing the reparse point attribute: %#x", attributesBefore)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	p, err := loadPrincipals()
	if err != nil {
		t.Fatal(err)
	}
	p.childOwners = []*windows.SID{wellKnown(t, windows.WinNullSid)}
	_, err = resetChild(path, p, false)
	requireStatePathReason(t, err, path, StatePathUntrustedOwner)
	var rejection *StatePathError
	if !errors.As(err, &rejection) || rejection.OwnerSID != owner.String() {
		t.Fatalf("junction owner = %v, want %s", err, owner)
	}
	p.childOwners = []*windows.SID{owner}
	reparse, err := resetChild(path, p, false)
	if err != nil || !reparse {
		t.Fatalf("reset trusted junction: reparse point %v, error %v", reparse, err)
	}
	attributes, after := readJunction()
	if attributes != attributesBefore {
		t.Fatalf("resetChild changed junction attributes from %#x to %#x", attributesBefore, attributes)
	}
	if after.String() != sd.String() {
		t.Fatalf("resetChild changed the junction security descriptor from %q to %q", sd.String(), after.String())
	}

	// Windows can update inherited ACEs on the junction when the walk
	// repairs an ancestor's DACL.
	if err := resetChildren(root, p); err != nil {
		t.Fatalf("walk with a trusted junction: %v", err)
	}
	h, info, err := openStateEntry(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	windows.CloseHandle(h)
	if info.FileAttributes != attributesBefore {
		t.Fatalf("walk changed junction attributes from %#x to %#x", attributesBefore, info.FileAttributes)
	}
	if after := securityDescriptorString(t, target); targetBefore != after {
		t.Fatalf("walk changed the junction target security descriptor from %q to %q", targetBefore, after)
	}
}

// checkJunction returns an error unless path is still a directory reparse
// point, which is what the fixture creates with mklink /J. It opens the entry
// itself, as the state checks do, so an ordinary directory or a regular file
// at the path fails, which os.Lstat with IsRegular does not detect for a
// directory.
func checkJunction(path string) error {
	h, info, err := openStateEntry(path, 0)
	if err != nil {
		return err
	}
	windows.CloseHandle(h)
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return fmt.Errorf("%q is not a reparse point: attributes %#x", path, info.FileAttributes)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return fmt.Errorf("%q is not a directory reparse point: attributes %#x", path, info.FileAttributes)
	}
	return nil
}

func TestOpenKeepsTrustedDeepJunction(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	root, target := t.TempDir(), t.TempDir()
	if _, err := Open(root); err != nil {
		t.Fatal(err)
	}
	content := filepath.Join(root, SnapshotsDir, "record", "content")
	if err := os.MkdirAll(content, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(content, "link")
	junction(t, path, target)
	before := securityDescriptorString(t, target)
	if _, err := Open(root); err != nil {
		t.Fatal(err)
	}
	if err := checkJunction(path); err != nil {
		t.Fatalf("trusted junction was lost: %v", err)
	}
	if after := securityDescriptorString(t, target); before != after {
		t.Fatal("Open changed the deep junction target security descriptor")
	}
	if err := ResetDir(root); err != nil {
		t.Fatalf("ResetDir with a deep junction: %v", err)
	}
	if after := securityDescriptorString(t, target); before != after {
		t.Fatal("ResetDir changed the deep junction target security descriptor")
	}
}

func TestOpenEnrollmentLockAcquiresRegularFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	release, err := acquireEnrollmentLock(t.Context(), root, lockfile.Exclusive)
	if err != nil {
		t.Fatal(err)
	}
	release()

	release, err = acquireEnrollmentLock(t.Context(), root, lockfile.Exclusive)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestOpenEnrollmentLockRejectsReparsePoint(t *testing.T) {
	t.Parallel()
	root, target := t.TempDir(), t.TempDir()
	path := filepath.Join(root, EnrollmentLockFile)
	junction(t, path, target)
	before := securityDescriptorString(t, target)
	if f, err := openEnrollmentLock(root); err == nil || f != nil {
		if f != nil {
			f.Close()
		}
		t.Fatalf("openEnrollmentLock on a junction = %v, %v", f, err)
	}
	if after := securityDescriptorString(t, target); before != after {
		t.Fatal("enrollment lock changed the junction target security descriptor")
	}
}

func TestOpenEnrollmentLockRejectsFileSymlink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, EnrollmentLockFile)
	target := filepath.Join(t.TempDir(), "fixture")
	if err := os.WriteFile(target, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Skipf("file symlink creation is unavailable: %v", err)
		}
		t.Fatal(err)
	}
	f, err := openEnrollmentLock(root)
	if f != nil {
		f.Close()
		t.Fatal("openEnrollmentLock returned a handle for a symlink")
	}
	requireStatePathReason(t, err, path, StatePathReparsePoint)
}

func TestOpenEnrollmentLockRejectsHardLink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "fixture")
	if err := os.WriteFile(target, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, EnrollmentLockFile)
	if err := os.Link(target, path); err != nil {
		t.Fatal(err)
	}
	unlock, err := acquireEnrollmentLock(t.Context(), root, lockfile.Exclusive)
	// If acquisition unexpectedly succeeds, release the handle before the
	// temporary-directory cleanup, because an open handle blocks deletion on
	// Windows.
	if unlock != nil {
		t.Cleanup(unlock)
	}
	requireStatePathReason(t, err, path, StatePathMultipleLinks)
	if b, err := os.ReadFile(target); err != nil || string(b) != "fixture" {
		t.Fatalf("hard-link target = %q, %v", b, err)
	}
}

func TestIsVolumeRootPath(t *testing.T) {
	t.Parallel()
	const guid = `\\?\Volume{00000000-0000-0000-0000-000000000000}`
	for path, want := range map[string]bool{
		`C:\`:                           true,
		`c:/`:                           true,
		`C:\.`:                          true,
		`C:\state\..`:                   true,
		`\\server\share`:                true,
		`\\server\share\`:               true,
		`\\?\C:\`:                       true,
		`\\?\UNC\server\share`:          true,
		`\\?\UNC\server\share\`:         true,
		`//?/unc/server/share`:          true,
		guid + `\`:                      true,
		`C:\state`:                      false,
		`\\server\share\state`:          false,
		`\\?\C:\state`:                  false,
		`\\?\UNC\server\share\state`:    false,
		guid + `\state`:                 false,
		filepath.Join(t.TempDir(), "s"): false,
	} {
		got, err := isVolumeRootPath(path)
		if err != nil || got != want {
			t.Errorf("isVolumeRootPath(%q) = %v, %v, want %v", path, got, err, want)
		}
	}
}

// The handle check catches the forms of a volume root that the path check does
// not see. It only reads attributes, so it is safe on the real system volume.
func TestIsVolumeRootHandle(t *testing.T) {
	t.Parallel()
	drive := os.Getenv("SystemDrive")
	name, err := windows.UTF16PtrFromString(drive)
	if err != nil {
		t.Fatal(err)
	}
	device := make([]uint16, windows.MAX_PATH)
	if _, err := windows.QueryDosDevice(name, &device[0], uint32(len(device))); err != nil {
		t.Fatal(err)
	}
	// The path check does not see a volume root in this form.
	alias := `\\?\GLOBALROOT` + windows.UTF16ToString(device) + `\`
	if root, err := isVolumeRootPath(alias); err != nil || root {
		t.Fatalf("isVolumeRootPath(%q) = %v, %v, want false", alias, root, err)
	}
	for path, want := range map[string]bool{drive + `\`: true, alias: true, t.TempDir(): false} {
		h, _, err := openStateEntry(path, 0)
		if err != nil {
			t.Fatal(err)
		}
		got, err := isVolumeRootHandle(h)
		windows.CloseHandle(h)
		if err != nil || got != want {
			t.Errorf("isVolumeRootHandle(%q) = %v, %v, want %v", path, got, err, want)
		}
	}
}

// substDrive maps an unused drive letter to dir and returns the root of that
// drive. It stands in for a volume root, so that a failing check can only
// change a directory that the test owns. Never run state preparation on a real
// volume root.
func substDrive(t *testing.T, dir string) string {
	t.Helper()
	used, err := windows.GetLogicalDrives()
	if err != nil {
		t.Fatal(err)
	}
	for letter := 'Z'; letter > 'C'; letter-- {
		if used&(1<<(letter-'A')) != 0 {
			continue
		}
		device, err := windows.UTF16PtrFromString(string(letter) + ":")
		if err != nil {
			t.Fatal(err)
		}
		target, err := windows.UTF16PtrFromString(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := windows.DefineDosDevice(0, device, target); err != nil {
			t.Fatalf("map drive %c: %v", letter, err)
		}
		t.Cleanup(func() {
			if err := windows.DefineDosDevice(windows.DDD_REMOVE_DEFINITION, device, nil); err != nil {
				t.Errorf("remove drive %c: %v", letter, err)
			}
		})
		return string(letter) + `:\`
	}
	t.Skip("no unused drive letter")
	return ""
}

func TestWindowsStateRejectsVolumeRoot(t *testing.T) {
	t.Parallel()
	target := t.TempDir()
	sentinel := filepath.Join(target, IdentityFile)
	if err := os.WriteFile(sentinel, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := securityDescriptorString(t, target)
	root := substDrive(t, target)

	requireStatePathReason(t, PrepareDir(root), root, StatePathVolumeRoot)
	s, err := OpenForRead(root)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := s.LockImageBuild(t.Context())
	if unlock != nil {
		unlock()
	}
	requireStatePathReason(t, err, root, StatePathVolumeRoot)
	_, err = Open(root)
	requireStatePathReason(t, err, root, StatePathVolumeRoot)
	requireStatePathReason(t, ResetDir(root), root, StatePathVolumeRoot)

	entries, err := os.ReadDir(target)
	if err != nil || len(entries) != 1 || entries[0].Name() != IdentityFile {
		t.Fatalf("volume root entries = %v, %v", entries, err)
	}
	if b, err := os.ReadFile(sentinel); err != nil || string(b) != "fixture" {
		t.Fatalf("volume root sentinel = %q, %v", b, err)
	}
	if after := securityDescriptorString(t, target); before != after {
		t.Fatal("volume root security descriptor changed")
	}
}
