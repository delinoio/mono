// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package sandboxes

import (
	"testing"

	"golang.org/x/sys/windows"
)

// requireTrustedProcess skips a test that opens a production state store.
// store.Open on Windows accepts a state directory that is owned by SYSTEM or
// Administrators only, and it accepts the owner of a directory that the
// account created, such as the temporary directory of the test account, only
// for an elevated administrator. A standard user, or an administrator whose
// token is filtered, cannot satisfy the owner check, so the manager fixtures
// cannot run there. The production owner check stays unchanged; the fixtures
// run again on an elevated administrator, as the agent does.
//
// This mirrors requireTrustedProcess in the store package tests. Remove it
// when the store package exports a shared test fixture for the state store.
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
		t.Skip("the test process is not an elevated administrator, so the state store rejects its temporary directory owner")
	}
}
