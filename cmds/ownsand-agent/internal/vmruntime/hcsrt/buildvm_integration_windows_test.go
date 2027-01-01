// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Microsoft/go-winio/vhd"
	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmacl"
	"github.com/delinoio/mono/go/uuidv7"
)

// This test uses real HCS with disposable blank disks. Run it elevated on a
// Hyper-V host with OWNSAND_HV_TEST_BUILD_VM=1.
func TestBuildVMDuplicateIDKeepsExistingVM(t *testing.T) {
	t.Parallel()
	if os.Getenv("OWNSAND_HV_TEST_BUILD_VM") != "1" {
		t.Skip("set OWNSAND_HV_TEST_BUILD_VM=1 on an elevated Hyper-V host")
	}
	if err := CheckHost(); err != nil {
		t.Fatal(err)
	}

	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	opts := BuildVMOptions{ID: "ownsand-image-build-windows-" + id, VCPUs: 1, MemoryMiB: 512}
	newDisk := func() string {
		path := filepath.Join(t.TempDir(), "disk.vhdx")
		handle, err := vhd.CreateVirtualDisk(path, vhd.VirtualDiskAccessNone, vhd.CreateVirtualDiskFlagNone,
			&vhd.CreateVirtualDiskParameters{Version: 2, Version2: vhd.CreateVersion2{MaximumSize: 1 << 30}})
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.CloseHandle(handle); err != nil {
			t.Fatal(err)
		}
		return path
	}
	opts.Disk = newDisk()
	opts.Dir = filepath.Dir(opts.Disk)
	other := opts
	other.Disk = newDisk()
	other.Dir = filepath.Dir(other.Disk)
	firstDiskBefore := diskSDDL(t, opts.Disk)
	otherDiskBefore := diskSDDL(t, other.Disk)

	first, err := StartBuildVM(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	// Pause at UEFI so the original VM cannot exit on its own during the test.
	if err := first.sys.pause(time.Time{}); err != nil {
		t.Fatalf("pause original VM: %v", err)
	}
	// A successful build VM start grants its own staging disk to its worker.
	firstDisk := diskSDDL(t, opts.Disk)
	if firstDisk == firstDiskBefore {
		t.Errorf("successful build VM start did not change its staging disk ACL: %s", firstDisk)
	}
	if grants := diskWorkerGrants(t, opts.Disk); len(grants) != 1 || !hasBuildDiskWriteGrant(grants[0].mask) ||
		grants[0].flags&windows.INHERITED_ACE != 0 {
		t.Fatalf("successful build VM disk must have one explicit worker write grant: %+v", grants)
	}

	second, err := StartBuildVM(other)
	if second != nil {
		defer second.Close()
		t.Error("startup returned a VM for the duplicate ID")
	}
	var createErr *hcsError
	if !errors.As(err, &createErr) || createErr.op != "HcsCreateComputeSystem" ||
		(createErr.hr != uint32(windows.HCS_E_SYSTEM_ALREADY_EXISTS) &&
			createErr.hr != uint32(windows.ERROR_VMCOMPUTE_SYSTEM_ALREADY_EXISTS)) {
		t.Errorf("start with duplicate ID: %v, want HCS create collision", err)
	}
	if got := diskSDDL(t, other.Disk); got != otherDiskBefore {
		t.Errorf("rejected build VM changed its own staging disk security descriptor:\n got  %s\n want %s", got, otherDiskBefore)
	}
	if got := diskSDDL(t, opts.Disk); got != firstDisk {
		t.Errorf("rejected build VM changed the existing VM's disk security descriptor:\n got  %s\n want %s", got, firstDisk)
	}
	if err := first.sys.resume(time.Time{}); err != nil {
		t.Fatalf("resume original VM after the create error: %v", err)
	}
	select {
	case <-first.Exited():
		t.Fatal("original VM exited after the create error")
	default:
	}
}

type buildDiskGrant struct {
	mask  windows.ACCESS_MASK
	flags uint8
}

func diskWorkerGrants(t *testing.T, path string) []buildDiskGrant {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	var grants []buildDiskGrant
	for i := range uint32(acl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			t.Fatal(err)
		}
		if vmacl.Classify(vmacl.AllowSID(ace)) == vmacl.Worker {
			grants = append(grants, buildDiskGrant{mask: ace.Mask, flags: ace.Header.AceFlags})
		}
	}
	return grants
}

func hasBuildDiskWriteGrant(mask windows.ACCESS_MASK) bool {
	if mask&(windows.GENERIC_WRITE|windows.GENERIC_ALL) != 0 {
		return true
	}
	const dataWrite = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA
	return mask&dataWrite == dataWrite
}
