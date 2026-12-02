// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"testing"

	"golang.org/x/sys/windows"
)

// requireTrustedStatusFixture skips a store-backed status test when the
// process is neither SYSTEM nor an elevated administrator. On Windows,
// store.Open (and the status command, which opens the same store) rejects a
// state directory owned by a standard user, and t.TempDir is owned by the
// test user, so the fixture could not be set up. It runs before the fixture
// opens a store. It mirrors the process check of the store: the process must
// be a member of Administrators with an elevated token, which is true for
// SYSTEM too. An error while it inspects the token fails the test.
func requireTrustedStatusFixture(t *testing.T) {
	t.Helper()
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatalf("resolve the Administrators SID: %v", err)
	}
	member, err := windows.Token(0).IsMember(admins)
	if err != nil {
		t.Fatalf("check the Administrators membership: %v", err)
	}
	if !member || !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("the status fixture opens the state store, which on Windows accepts a state directory only when the process is SYSTEM or an elevated administrator")
	}
}
