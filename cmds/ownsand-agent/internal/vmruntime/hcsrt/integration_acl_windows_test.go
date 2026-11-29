// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"encoding/binary"
	"path/filepath"
	"runtime"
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
		if entry, ok := workerAllowACE(ace); ok {
			entries = append(entries, entry)
		}
	}
	return entries
}

func workerAllowACE(ace *windows.ACCESS_ALLOWED_ACE) (vmACE, bool) {
	sid := vmacl.AllowSID(ace)
	kind := vmacl.Classify(sid)
	if kind == vmacl.Other {
		return vmACE{}, false
	}
	return vmACE{sid: sid.String(), kind: kind, mask: ace.Mask, flags: ace.Header.AceFlags}, true
}

func TestWorkerAllowACE(t *testing.T) {
	t.Parallel()

	const worker = "S-1-5-83-1-1-2-3-4"
	tests := []struct {
		name      string
		aceType   uint8
		sidOffset int
		prefix    uint32
		trustee   string
		wantKind  vmacl.Principal
	}{
		{"allow", windows.ACCESS_ALLOWED_ACE_TYPE, 8, 0, worker, vmacl.Worker},
		{"compound allow", 0x04, 12, 1, worker, vmacl.Worker},
		{"object allow without GUIDs", 0x05, 12, 0, worker, vmacl.Worker},
		{"object allow with object GUID", 0x05, 28, 1, worker, vmacl.Worker},
		{"object allow with inherited object GUID", 0x05, 28, 2, worker, vmacl.Worker},
		{"object allow with both GUIDs", 0x05, 44, 3, worker, vmacl.Worker},
		{"callback allow", 0x09, 8, 0, worker, vmacl.Worker},
		{"callback object allow", 0x0b, 44, 3, worker, vmacl.Worker},
		{"worker group allow", 0x09, 8, 0, "S-1-5-83-0", vmacl.WorkerGroup},
		{"unrelated trustee", 0x05, 28, 1, "S-1-5-32-544", vmacl.Other},
		{"deny", windows.ACCESS_DENIED_ACE_TYPE, 8, 0, worker, vmacl.Other},
		{"object deny", 0x06, 28, 1, worker, vmacl.Other},
		{"callback deny", 0x0a, 8, 0, worker, vmacl.Other},
		{"callback object deny", 0x0c, 44, 3, worker, vmacl.Other},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sid, err := windows.StringToSid(tc.trustee)
			if err != nil {
				t.Fatal(err)
			}
			data := make([]byte, tc.sidOffset+sid.Len())
			if tc.sidOffset > 8 {
				binary.LittleEndian.PutUint32(data[8:], tc.prefix)
			}
			copy(data[tc.sidOffset:], unsafe.Slice((*byte)(unsafe.Pointer(sid)), sid.Len()))
			ace := (*windows.ACCESS_ALLOWED_ACE)(unsafe.Pointer(&data[0]))
			ace.Header = windows.ACE_HEADER{
				AceType:  tc.aceType,
				AceSize:  uint16(len(data)),
				AceFlags: windows.INHERITED_ACE,
			}
			ace.Mask = windows.FILE_GENERIC_WRITE

			got, ok := workerAllowACE(ace)
			if ok != (tc.wantKind != vmacl.Other) {
				t.Fatalf("workerAllowACE included = %t, want %t", ok, tc.wantKind != vmacl.Other)
			}
			if ok {
				want := vmACE{sid: tc.trustee, kind: tc.wantKind, mask: ace.Mask, flags: ace.Header.AceFlags}
				if got != want {
					t.Errorf("workerAllowACE = %+v, want %+v", got, want)
				}
			}
		})
	}
}

func checkSandboxDiskACL(t *testing.T, dir, disk string) string {
	t.Helper()
	if aces := vmACEs(t, dir); len(aces) != 0 {
		t.Fatalf("VM directory grants Hyper-V workers access: %+v", aces)
	}
	aces := vmACEs(t, filepath.Join(dir, disk))
	if len(aces) != 1 || aces[0].kind != vmacl.Worker || vmacl.ReadOnly(aces[0].mask) ||
		aces[0].flags&windows.INHERITED_ACE != 0 {
		t.Fatalf("VM disk must have one explicit per-VM write grant: %+v", aces)
	}
	return aces[0].sid
}
