// SPDX-License-Identifier: Apache-2.0

//go:build windows

package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// Not parallel: the failure test replaces package-level security calls.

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

func TestDownloadReplacementACLFailureKeepsDestination(t *testing.T) { //nolint:paralleltest // Not parallel: see above.
	for name, fail := range map[string]func(){
		"read": func() {
			getDownloadSecurity = func(string, windows.SE_OBJECT_TYPE, windows.SECURITY_INFORMATION) (*windows.SECURITY_DESCRIPTOR, error) {
				return nil, errors.New("forced read failure")
			}
		},
		"apply": func() {
			setDownloadSecurity = func(string, windows.SE_OBJECT_TYPE, windows.SECURITY_INFORMATION, *windows.SID, *windows.SID, *windows.ACL, *windows.ACL) error {
				return errors.New("forced apply failure")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			origGet, origSet := getDownloadSecurity, setDownloadSecurity
			t.Cleanup(func() { getDownloadSecurity, setDownloadSecurity = origGet, origSet })

			dir := t.TempDir()
			dest := filepath.Join(dir, "out.txt")
			if err := os.WriteFile(dest, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			restrictFile(t, dest)
			want := daclSDDL(t, dest)

			fail()
			if d, err := openDownloadTarget(context.Background(), dest); err == nil {
				_ = d.finish(errors.New("cleanup"))
				t.Fatal("openDownloadTarget succeeded, want the forced failure")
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
