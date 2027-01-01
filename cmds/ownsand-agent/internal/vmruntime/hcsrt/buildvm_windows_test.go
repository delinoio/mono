// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

const testBuildVMID = "ownsand-image-build-windows-test"

// testBuildWorkerSID has the six subauthorities of a Hyper-V VM worker SID.
const testBuildWorkerSID = "S-1-5-83-1-1-2-3-4"

const diskSecurityInfo = windows.OWNER_SECURITY_INFORMATION | windows.GROUP_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION

func diskSDDL(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, diskSecurityInfo)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

// writeDiskDACL writes the descriptor's DACL and control flags through a
// handle, so the fixture state does not depend on how the runner's temp
// directory inherits entries.
func writeDiskDACL(t *testing.T, path string, sd *windows.SECURITY_DESCRIPTOR) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	if err := windows.SetKernelObjectSecurity(handle, windows.DACL_SECURITY_INFORMATION, sd); err != nil {
		t.Fatal(err)
	}
	runtime.KeepAlive(sd)
}

func newBuildTestDisk(t *testing.T, protected, autoInherited bool) string {
	t.Helper()
	disk := filepath.Join(t.TempDir(), "disk.vhdx")
	if err := os.WriteFile(disk, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(disk, windows.SE_FILE_OBJECT, diskSecurityInfo)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	if protected {
		info = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	if err := windows.SetNamedSecurityInfo(disk, windows.SE_FILE_OBJECT, info, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	runtime.KeepAlive(sd)
	if !autoInherited {
		sd, err = windows.GetNamedSecurityInfo(disk, windows.SE_FILE_OBJECT, diskSecurityInfo)
		if err != nil {
			t.Fatal(err)
		}
		if err := sd.SetControl(windows.SE_DACL_AUTO_INHERITED|windows.SE_DACL_AUTO_INHERIT_REQ, 0); err != nil {
			t.Fatal(err)
		}
		writeDiskDACL(t, disk, sd)
		runtime.KeepAlive(sd)
	}
	got, err := windows.GetNamedSecurityInfo(disk, windows.SE_FILE_OBJECT, diskSecurityInfo)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := got.Control()
	if err != nil {
		t.Fatal(err)
	}
	if gotProtected := control&windows.SE_DACL_PROTECTED != 0; gotProtected != protected {
		t.Fatalf("fixture protected=%v, want %v", gotProtected, protected)
	}
	if gotAutoInherited := control&windows.SE_DACL_AUTO_INHERITED != 0; gotAutoInherited != autoInherited {
		t.Fatalf("fixture auto-inherited=%v, want %v", gotAutoInherited, autoInherited)
	}
	return disk
}

// addBuildWorkerGrant adds the worker access entry that HcsGrantVmAccess adds
// to a build VM's disk, without a compute system.
func addBuildWorkerGrant(t *testing.T, path string) {
	t.Helper()
	worker, err := windows.StringToSid(testBuildWorkerSID)
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	granted, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.FILE_GENERIC_EXECUTE,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(worker),
		},
	}}, acl)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION,
		nil, nil, granted, nil); err != nil {
		t.Fatal(err)
	}
	runtime.KeepAlive(sd)
}

func TestStartBuildVMRejectedCreateRestoresStagingDiskACL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		protected     bool
		autoInherited bool
	}{
		{name: "unprotected-inherited", autoInherited: true},
		{name: "unprotected-explicit"},
		{name: "protected-inherited", protected: true, autoInherited: true},
		{name: "protected-explicit", protected: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			disk := newBuildTestDisk(t, tc.protected, tc.autoInherited)
			before := diskSDDL(t, disk)
			collision := &hcsError{op: "HcsCreateComputeSystem", hr: uint32(windows.HCS_E_SYSTEM_ALREADY_EXISTS)}
			creates := 0
			vm, err := startBuildVM(BuildVMOptions{ID: testBuildVMID, Disk: disk, Dir: filepath.Dir(disk), VCPUs: 1, MemoryMiB: 512},
				buildVMOps{
					checkHost: func() error { return nil },
					grantVM: func(id, path string) error {
						if id != testBuildVMID || path != disk {
							t.Errorf("grantVM(%q, %q), want (%q, %q)", id, path, testBuildVMID, disk)
						}
						addBuildWorkerGrant(t, path)
						return nil
					},
					createSystem: func(string, any) (*system, error) {
						creates++
						if got := diskSDDL(t, disk); got == before {
							t.Error("createSystem ran before the worker grant changed the disk ACL")
						}
						return nil, collision
					},
				})
			if vm != nil {
				t.Fatalf("startBuildVM returned a VM for the rejected create: %v", vm)
			}
			if creates != 1 {
				t.Fatalf("createSystem called %d times, want 1", creates)
			}
			var got *hcsError
			if !errors.As(err, &got) || got.op != collision.op || got.hr != collision.hr {
				t.Fatalf("startBuildVM error = %v, want the HcsCreateComputeSystem collision", err)
			}
			if after := diskSDDL(t, disk); after != before {
				t.Errorf("rejected create changed the staging disk security descriptor:\n got  %s\n want %s", after, before)
			}
		})
	}
}

func TestStartBuildVMGrantFailureRestoresStagingDiskACL(t *testing.T) {
	t.Parallel()
	disk := newBuildTestDisk(t, false, false)
	before := diskSDDL(t, disk)
	grantErr := errors.New("grant failed")
	creates := 0
	vm, err := startBuildVM(BuildVMOptions{ID: testBuildVMID, Disk: disk, Dir: filepath.Dir(disk), VCPUs: 1, MemoryMiB: 512},
		buildVMOps{
			checkHost: func() error { return nil },
			grantVM: func(_, path string) error {
				addBuildWorkerGrant(t, path)
				return grantErr
			},
			createSystem: func(string, any) (*system, error) {
				creates++
				return nil, errors.New("createSystem must not run after a grant failure")
			},
		})
	if vm != nil {
		t.Fatalf("startBuildVM returned a VM after a grant failure: %v", vm)
	}
	if !errors.Is(err, grantErr) {
		t.Fatalf("startBuildVM error = %v, want %v", err, grantErr)
	}
	if creates != 0 {
		t.Fatalf("createSystem called %d times after a grant failure, want 0", creates)
	}
	if after := diskSDDL(t, disk); after != before {
		t.Errorf("grant failure changed the staging disk security descriptor:\n got  %s\n want %s", after, before)
	}
}

func TestStartBuildVMRejectedCreateKeepsCollisionWhenRestoreFails(t *testing.T) {
	t.Parallel()
	disk := newBuildTestDisk(t, false, true)
	collision := &hcsError{op: "HcsCreateComputeSystem", hr: uint32(windows.HCS_E_SYSTEM_ALREADY_EXISTS)}
	vm, err := startBuildVM(BuildVMOptions{ID: testBuildVMID, Disk: disk, Dir: filepath.Dir(disk), VCPUs: 1, MemoryMiB: 512},
		buildVMOps{
			checkHost: func() error { return nil },
			grantVM: func(_, path string) error {
				addBuildWorkerGrant(t, path)
				return nil
			},
			createSystem: func(string, any) (*system, error) {
				if err := os.Remove(disk); err != nil {
					t.Fatal(err)
				}
				return nil, collision
			},
		})
	if vm != nil {
		t.Fatalf("startBuildVM returned a VM for the rejected create: %v", vm)
	}
	var got *hcsError
	if !errors.As(err, &got) || got.op != collision.op || got.hr != collision.hr {
		t.Fatalf("startBuildVM error = %v, want the collision cause retained with the restore failure", err)
	}
	if !strings.Contains(err.Error(), "restore the ACL") {
		t.Errorf("startBuildVM error = %v, want the restore failure joined to the collision", err)
	}
}
