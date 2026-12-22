// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmacl"
)

type vmACE struct {
	sid   string
	kind  vmacl.Principal
	mask  windows.ACCESS_MASK
	flags uint8
}

func vmACEs(t *testing.T, path string) []vmACE {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.KeepAlive(sd)
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	var entries []vmACE
	for i := range uint32(acl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			t.Fatal(err)
		}
		sid := vmacl.AllowSID(ace)
		if kind := vmacl.Classify(sid); kind != vmacl.Other {
			entries = append(entries, vmACE{sid: sid.String(), kind: kind, mask: ace.Mask, flags: ace.Header.AceFlags})
		}
	}
	return entries
}

// The fixture must count a worker grant for each allow ACE type, because an
// uncounted type lets an absence or exact-count assertion pass with a grant in
// place. Each case stores a real DACL on a temporary file.
func TestVMACEsCountsEveryAllowType(t *testing.T) {
	t.Parallel()
	const (
		worker    = "S-1-5-83-1-1-2-3-4"
		unrelated = "S-1-5-32-544"
		guid      = "11111111-2222-3333-4444-555555555555"
		condition = "(Member_of {SID(BA)})"
		fileAll   = windows.ACCESS_MASK(windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff)
	)
	for _, tc := range []struct {
		name    string
		aceType uint8
		// sddl is empty for the compound type, which SDDL cannot express.
		sddl    string
		trustee string
		want    vmacl.Principal
	}{
		{"allow", 0x00, "(A;;FA;;;" + worker + ")", worker, vmacl.Worker},
		{"compound allow", 0x04, "", worker, vmacl.Worker},
		{"object allow with object GUID", 0x05, "(OA;;FA;" + guid + ";;" + worker + ")", worker, vmacl.Worker},
		{"object allow with inherited GUID", 0x05, "(OA;;FA;;" + guid + ";" + worker + ")", worker, vmacl.Worker},
		{"object allow with both GUIDs", 0x05, "(OA;;FA;" + guid + ";" + guid + ";" + worker + ")", worker, vmacl.Worker},
		{"callback allow", 0x09, "(XA;;FA;;;" + worker + ";" + condition + ")", worker, vmacl.Worker},
		{"callback object allow", 0x0b, "(ZA;;FA;" + guid + ";;" + worker + ";" + condition + ")", worker, vmacl.Worker},
		{"worker group callback allow", 0x09, "(XA;;FA;;;" + vmacl.GroupSID + ";" + condition + ")", vmacl.GroupSID, vmacl.WorkerGroup},
		{"unrelated trustee", 0x05, "(OA;;FA;" + guid + ";;" + unrelated + ")", unrelated, vmacl.Other},
		{"deny", 0x01, "(D;;FA;;;" + worker + ")", worker, vmacl.Other},
		{"object deny", 0x06, "(OD;;FA;" + guid + ";;" + worker + ")", worker, vmacl.Other},
		{"callback deny", 0x0a, "(XD;;FA;;;" + worker + ";" + condition + ")", worker, vmacl.Other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "disk.vhdx")
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			var acl *windows.ACL
			if tc.sddl == "" {
				acl = compoundAllowACL(t, tc.trustee, fileAll)
			} else {
				sd, err := windows.SecurityDescriptorFromString("D:" + tc.sddl)
				if err != nil {
					t.Fatal(err)
				}
				defer runtime.KeepAlive(sd)
				if acl, _, err = sd.DACL(); err != nil {
					t.Fatal(err)
				}
			}
			if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
				t.Fatal(err)
			}
			// NTFS can rewrite an entry, so confirm the type under test is stored.
			if got := firstACEType(t, path); got != tc.aceType {
				t.Fatalf("stored ACE type = %#x, want %#x", got, tc.aceType)
			}
			var want []vmACE
			if tc.want != vmacl.Other {
				want = []vmACE{{sid: tc.trustee, kind: tc.want, mask: fileAll}}
			}
			if got := vmACEs(t, path); !slices.Equal(got, want) {
				t.Errorf("vmACEs = %+v, want %+v", got, want)
			}
		})
	}
}

// compoundAllowACL returns a DACL with one compound allow ACE that names
// trustee as both the server and the client.
func compoundAllowACL(t *testing.T, trustee string, mask windows.ACCESS_MASK) *windows.ACL {
	t.Helper()
	sid, err := windows.StringToSid(trustee)
	if err != nil {
		t.Fatal(err)
	}
	sidBytes := unsafe.Slice((*byte)(unsafe.Pointer(sid)), sid.Len())
	const aclHeader, aceHeader = 8, 12
	aceSize := aceHeader + 2*len(sidBytes)
	data := make([]byte, aclHeader+aceSize)
	data[0] = 4 // ACL_REVISION_DS
	binary.LittleEndian.PutUint16(data[2:], uint16(len(data)))
	binary.LittleEndian.PutUint16(data[4:], 1) // ACE count
	ace := data[aclHeader:]
	ace[0] = 0x04 // ACCESS_ALLOWED_COMPOUND_ACE_TYPE
	binary.LittleEndian.PutUint16(ace[2:], uint16(aceSize))
	binary.LittleEndian.PutUint32(ace[4:], uint32(mask))
	binary.LittleEndian.PutUint16(ace[8:], 1) // COMPOUND_ACE_IMPERSONATION
	copy(ace[aceHeader:], sidBytes)
	copy(ace[aceHeader+len(sidBytes):], sidBytes)
	return (*windows.ACL)(unsafe.Pointer(&data[0]))
}

func firstACEType(t *testing.T, path string) uint8 {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.KeepAlive(sd)
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(acl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	return ace.Header.AceType
}

func checkSandboxDiskACL(t *testing.T, dir, disk string) string {
	t.Helper()
	if aces := vmACEs(t, dir); len(aces) != 0 {
		t.Fatalf("VM directory grants Hyper-V workers access: %+v", aces)
	}
	aces := vmACEs(t, filepath.Join(dir, disk))
	if len(aces) != 1 || aces[0].kind != vmacl.Worker || !hasDiskWriteGrant(aces[0].mask) ||
		aces[0].flags&windows.INHERITED_ACE != 0 {
		t.Fatalf("VM disk must have one explicit per-VM write grant: %+v", aces)
	}
	return aces[0].sid
}

// hasDiskWriteGrant reports whether mask grants the data-write rights that a
// VM worker needs to write its disk. A mask that only differs from the
// read-only subset, for example one with delete or attribute-write rights,
// does not qualify. A generic write or all-access right also qualifies,
// because the system maps it to the specific data-write rights.
func hasDiskWriteGrant(mask windows.ACCESS_MASK) bool {
	if mask&(windows.GENERIC_WRITE|windows.GENERIC_ALL) != 0 {
		return true
	}
	const dataWrite = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA
	return mask&dataWrite == dataWrite
}
