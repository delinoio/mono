// SPDX-License-Identifier: FSL-1.1-ALv2

package management

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestPipeSecurityAllowsOnlySystemAndDesktopOwner(t *testing.T) {
	t.Parallel()
	const principal = "S-1-5-21-123-456-789-1001"
	raw, err := pipeSecurity(principal)
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := windows.SecurityDescriptorFromString(raw)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := descriptor.Owner()
	if err != nil || !owner.IsWellKnown(windows.WinLocalSystemSid) {
		t.Fatalf("unexpected pipe owner: %v %v", owner, err)
	}
	acl, _, err := descriptor.DACL()
	if err != nil || acl == nil || acl.AceCount != 2 {
		t.Fatalf("unexpected pipe ACL: %v %v", acl, err)
	}
	var desktop, system bool
	for i := range acl.AceCount {
		var entry *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, uint32(i), &entry); err != nil {
			t.Fatal(err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&entry.SidStart))
		if entry.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			t.Fatal("expected an allow entry")
		}
		if sid.IsWellKnown(windows.WinLocalSystemSid) {
			system = true
		}
		if sid.String() == principal {
			desktop = true
			if entry.Mask != 0x0012019b || entry.Mask&windows.FILE_APPEND_DATA != 0 {
				t.Fatalf("unsafe client rights %x", entry.Mask)
			}
		}
	}
	if !desktop || !system {
		t.Fatal("unexpected pipe principals")
	}
	if _, err := pipeSecurity(principal + ")(A;;GA;;;WD"); err == nil {
		t.Fatal("noncanonical principal accepted")
	}
}
