// SPDX-License-Identifier: Apache-2.0

//go:build windows

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// The tests of this file are not parallel: some of them replace package-level
// security calls.

// currentUserSID returns the SID of the user that runs the test.
func currentUserSID(t *testing.T) *windows.SID {
	t.Helper()
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatalf("read the token user: %v", err)
	}
	return user.User.Sid
}

// restrictFile gives path a protected DACL that grants only read access to
// the current user, which differs from the DACL that a new file in the same
// directory inherits.
func restrictFile(t *testing.T, path string) {
	t.Helper()
	sid := currentUserSID(t)
	entries := []windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		t.Fatalf("build the ACL: %v", err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatalf("protect %s: %v", path, err)
	}
}

// daclSDDL returns the DACL of path as SDDL, including the protection flag.
func daclSDDL(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("read the ACL of %s: %v", path, err)
	}
	s := sd.String()
	// Keep only the DACL part: the owner and group are not under test.
	if i := strings.Index(s, "D:"); i >= 0 {
		return s[i:]
	}
	return s
}

// restoreDownloadSecurityCalls puts the security calls back after the test.
func restoreDownloadSecurityCalls(t *testing.T) {
	t.Helper()
	get, create, set := getDownloadSecurity, createDownloadStaging, setDownloadSecurity
	t.Cleanup(func() {
		getDownloadSecurity, createDownloadStaging, setDownloadSecurity = get, create, set
	})
}

// setDACL replaces the DACL of path. A protected DACL holds only entries, and
// an unprotected DACL also gets the entries that the directory of path passes
// on.
func setDACL(t *testing.T, path string, protection windows.SECURITY_INFORMATION, entries ...windows.EXPLICIT_ACCESS) {
	t.Helper()
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		t.Fatalf("build the ACL: %v", err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|protection, nil, nil, acl, nil); err != nil {
		t.Fatalf("set the ACL of %s: %v", path, err)
	}
}

func entry(sid *windows.SID, mode windows.ACCESS_MODE, mask uint32, inheritance uint32) windows.EXPLICIT_ACCESS {
	return windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.ACCESS_MASK(mask),
		AccessMode:        mode,
		Inheritance:       inheritance,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}
}

// openForRead opens path as another reader would, with every share mode.
func openForRead(path string) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	return windows.CloseHandle(h)
}

// entriesAndProtection reduces a DACL in SDDL to the parts that decide access:
// whether it is protected and its entries. The auto-inherited mark is not one.
func entriesAndProtection(sddl string) string {
	flags, entries, _ := strings.Cut(sddl, "(")
	return fmt.Sprintf("protected=%t (%s", strings.Contains(flags, "P"), entries)
}

// The staging file must have the access restrictions of the destination from
// the create call on. A handle that opens earlier, under a wider DACL, keeps
// its access when the contents arrive. Each destination denies the current
// user read access that the directory grants, so that the current user stands
// for a principal whom the destination denies.
func TestDownloadStagingNeverExceedsWindowsACL(t *testing.T) { //nolint:paralleltest // Not parallel: see above.
	sid := currentUserSID(t)
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}
	const readData = 0x1 // FILE_READ_DATA
	denyRead := entry(sid, windows.DENY_ACCESS, readData, windows.NO_INHERITANCE)
	allowAll := entry(sid, windows.GRANT_ACCESS, windows.GENERIC_ALL, windows.NO_INHERITANCE)

	for name, restrict := range map[string]func(t *testing.T, dir, dest string){
		"protected": func(t *testing.T, _, dest string) {
			setDACL(t, dest, windows.PROTECTED_DACL_SECURITY_INFORMATION, denyRead, allowAll)
		},
		"inherited entries with an explicit deny": func(t *testing.T, _, dest string) {
			setDACL(t, dest, windows.UNPROTECTED_DACL_SECURITY_INFORMATION, denyRead)
		},
		// The directory became wider without propagation to its files, so the
		// inherited entries of the destination are narrower than those that the
		// directory passes to a new file.
		"inherited entries older than the directory DACL": func(t *testing.T, dir, dest string) {
			setDACL(t, dest, windows.UNPROTECTED_DACL_SECURITY_INFORMATION, denyRead)
			acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{
				entry(everyone, windows.GRANT_ACCESS, windows.GENERIC_ALL, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT),
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			sd, err := windows.NewSecurityDescriptor()
			if err != nil {
				t.Fatal(err)
			}
			if err := sd.SetDACL(acl, true, false); err != nil {
				t.Fatal(err)
			}
			p, err := windows.UTF16PtrFromString(dir)
			if err != nil {
				t.Fatal(err)
			}
			h, err := windows.CreateFile(p, windows.WRITE_DAC,
				windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
				nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = windows.CloseHandle(h) }()
			if err := windows.SetKernelObjectSecurity(h, windows.DACL_SECURITY_INFORMATION, sd); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			restoreDownloadSecurityCalls(t)
			dir := t.TempDir()
			dest := filepath.Join(dir, "out.txt")
			if err := os.WriteFile(dest, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			restrict(t, dir, dest)
			want := daclSDDL(t, dest)
			if err := openForRead(dest); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				t.Fatalf("open the destination for reading = %v, want access denied", err)
			}

			// Check the file as the create call leaves it, before any other call
			// can change its DACL.
			create := createDownloadStaging
			var atCreate []string
			createDownloadStaging = func(path *uint16, access, share uint32, sa *windows.SecurityAttributes, disposition, attributes uint32, template windows.Handle) (windows.Handle, error) {
				h, err := create(path, access, share, sa, disposition, attributes, template)
				if err == nil {
					staged := windows.UTF16PtrToString(path)
					atCreate = append(atCreate, daclSDDL(t, staged))
					if err := openForRead(staged); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
						t.Errorf("open the new staging file for reading = %v, want access denied", err)
					}
				}
				return h, err
			}

			d, err := openDownloadTarget(context.Background(), dest)
			if err != nil {
				t.Fatal(err)
			}
			if len(atCreate) != 1 || entriesAndProtection(atCreate[0]) != entriesAndProtection(want) {
				t.Errorf("staging DACL at creation = %q, want the entries of %q", atCreate, want)
			}
			if _, err := d.writer.Write([]byte("new")); err != nil {
				t.Fatal(err)
			}
			if got := daclSDDL(t, d.tmp); got != want {
				t.Errorf("staging DACL during the writes = %q, want %q", got, want)
			}
			if err := openForRead(d.tmp); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				t.Errorf("open the written staging file for reading = %v, want access denied", err)
			}
			if err := d.finish(nil); err != nil {
				t.Fatal(err)
			}
			if got := daclSDDL(t, dest); got != want {
				t.Errorf("DACL after replacement = %q, want %q", got, want)
			}
			setDACL(t, dest, windows.PROTECTED_DACL_SECURITY_INFORMATION, allowAll)
			if b, err := os.ReadFile(dest); err != nil || string(b) != "new" {
				t.Errorf("contents = %q, %v, want new", b, err)
			}
		})
	}
}

// The Windows create of the staging file does not go through os.OpenFile, so
// check two things that os.OpenFile handles for a new destination: a taken
// name leads to another name, and a path longer than MAX_PATH works.
func TestDownloadStagingWindowsCreatePaths(t *testing.T) { //nolint:paralleltest // Not parallel: see above.
	t.Run("name collision", func(t *testing.T) {
		restoreDownloadSecurityCalls(t)
		create := createDownloadStaging
		var names []string
		createDownloadStaging = func(path *uint16, access, share uint32, sa *windows.SecurityAttributes, disposition, attributes uint32, template windows.Handle) (windows.Handle, error) {
			names = append(names, windows.UTF16PtrToString(path))
			if len(names) == 1 {
				return windows.InvalidHandle, windows.ERROR_FILE_EXISTS
			}
			return create(path, access, share, sa, disposition, attributes, template)
		}
		dest := filepath.Join(t.TempDir(), "out.txt")
		if err := os.WriteFile(dest, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		d, err := openDownloadTarget(context.Background(), dest)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.finish(nil); err != nil {
			t.Fatal(err)
		}
		if len(names) != 2 || names[0] == names[1] {
			t.Errorf("staging names = %q, want two different names", names)
		}
	})

	t.Run("long path", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), strings.Repeat("a", 150), strings.Repeat("b", 150))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(dir, "out.txt")
		if err := os.WriteFile(dest, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		d, err := openDownloadTarget(context.Background(), dest)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.writer.Write([]byte("new")); err != nil {
			t.Fatal(err)
		}
		if err := d.finish(nil); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(dest); err != nil || string(b) != "new" {
			t.Errorf("contents = %q, %v, want new", b, err)
		}
	})
}

func TestDownloadReplacementKeepsWindowsACL(t *testing.T) { //nolint:paralleltest // Not parallel: see above.
	dest := filepath.Join(t.TempDir(), "out.txt")
	if err := os.WriteFile(dest, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	restrictFile(t, dest)
	want := daclSDDL(t, dest)
	if !strings.HasPrefix(want, "D:P") {
		t.Fatalf("fixture DACL %q is not protected", want)
	}

	d, err := openDownloadTarget(context.Background(), dest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.writer.Write([]byte("new")); err != nil {
		t.Fatal(err)
	}
	if err := d.finish(nil); err != nil {
		t.Fatal(err)
	}
	if got := daclSDDL(t, dest); got != want {
		t.Fatalf("DACL after replacement = %q, want %q", got, want)
	}
	if b, _ := os.ReadFile(dest); string(b) != "new" {
		t.Fatalf("contents = %q, want new", b)
	}
}

// The injected failures of TestDownloadReplacementACLFailureKeepsDestination.
// Each one is a distinct value, so that the test can tell the injected failure
// from any earlier failure of the staging steps.
var (
	errForcedACLRead   = errors.New("forced read failure")
	errForcedACLCreate = errors.New("forced create failure")
	errForcedACLApply  = errors.New("forced apply failure")
)

func TestDownloadReplacementACLFailureKeepsDestination(t *testing.T) { //nolint:paralleltest // Not parallel: see above.
	// Each case replaces one security call, counts its calls, and names the
	// error that openDownloadTarget must return.
	for name, tc := range map[string]struct {
		inject func(calls *int)
		want   error
	}{
		"read": {
			inject: func(calls *int) {
				getDownloadSecurity = func(string, windows.SE_OBJECT_TYPE, windows.SECURITY_INFORMATION) (*windows.SECURITY_DESCRIPTOR, error) {
					*calls++
					return nil, errForcedACLRead
				}
			},
			want: errForcedACLRead,
		},
		"create": {
			inject: func(calls *int) {
				createDownloadStaging = func(*uint16, uint32, uint32, *windows.SecurityAttributes, uint32, uint32, windows.Handle) (windows.Handle, error) {
					*calls++
					return windows.InvalidHandle, errForcedACLCreate
				}
			},
			want: errForcedACLCreate,
		},
		"apply": {
			inject: func(calls *int) {
				setDownloadSecurity = func(windows.Handle, windows.SECURITY_INFORMATION, *windows.SECURITY_DESCRIPTOR) error {
					*calls++
					return errForcedACLApply
				}
			},
			want: errForcedACLApply,
		},
	} {
		t.Run(name, func(t *testing.T) {
			restoreDownloadSecurityCalls(t)

			dir := t.TempDir()
			dest := filepath.Join(dir, "out.txt")
			if err := os.WriteFile(dest, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			restrictFile(t, dest)
			want := daclSDDL(t, dest)

			var calls int
			tc.inject(&calls)
			d, err := openDownloadTarget(context.Background(), dest)
			if err == nil {
				_ = d.finish(errors.New("cleanup"))
				t.Fatal("openDownloadTarget succeeded, want the forced failure")
			}
			// Any other error means that an earlier step failed and that the
			// selected security call never decided the result.
			if !errors.Is(err, tc.want) {
				t.Fatalf("openDownloadTarget error = %v, want it to wrap %v", err, tc.want)
			}
			if calls == 0 {
				t.Fatal("the injected security call did not run")
			}
			if b, _ := os.ReadFile(dest); string(b) != "old" {
				t.Fatalf("destination = %q, want old", b)
			}
			if got := daclSDDL(t, dest); got != want {
				t.Fatalf("destination DACL = %q, want %q", got, want)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Fatalf("directory holds %d entries, want only the destination", len(entries))
			}
		})
	}
}
