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

func diskDACL(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

func newBuildTestDisk(t *testing.T, protected bool) string {
	t.Helper()
	disk := filepath.Join(t.TempDir(), "disk.vhdx")
	if err := os.WriteFile(disk, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if protected {
		sd, err := windows.GetNamedSecurityInfo(disk, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		acl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		if err := windows.SetNamedSecurityInfo(disk, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
			nil, nil, acl, nil); err != nil {
			t.Fatal(err)
		}
		runtime.KeepAlive(sd)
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
		name      string
		protected bool
	}{
		{name: "unprotected"},
		{name: "protected", protected: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			disk := newBuildTestDisk(t, tc.protected)
			before := diskDACL(t, disk)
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
						if got := diskDACL(t, disk); got == before {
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
			if after := diskDACL(t, disk); after != before {
				t.Errorf("rejected create changed the staging disk ACL:\n got  %s\n want %s", after, before)
			}
		})
	}
}

func TestStartBuildVMGrantFailureRestoresStagingDiskACL(t *testing.T) {
	t.Parallel()
	disk := newBuildTestDisk(t, false)
	before := diskDACL(t, disk)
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
	if after := diskDACL(t, disk); after != before {
		t.Errorf("grant failure changed the staging disk ACL:\n got  %s\n want %s", after, before)
	}
}

func TestStartBuildVMRejectedCreateKeepsCollisionWhenRestoreFails(t *testing.T) {
	t.Parallel()
	disk := newBuildTestDisk(t, false)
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
