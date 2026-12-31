// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

// confirmedRemovalDir writes a state directory that an earlier process left
// after the control plane confirmed the removal: the control plane origin
// points to a closed port, so any contact fails.
func confirmedRemovalDir(t *testing.T, removal store.RemovalRecord, withIdentity bool) string {
	t.Helper()
	// The fixture opens the store and startup finishes the removal in it; on
	// Windows both reject a state directory that a standard user owns.
	requireTrustedStatusFixture(t)
	clearAgentEnv(t)
	t.Setenv("OWNSAND_AGENT_RUNTIME", "process")
	t.Setenv("NO_COLOR", "1")
	dir := t.TempDir()
	t.Setenv("OWNSAND_AGENT_STATE_DIR", dir)
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if withIdentity {
		if err := st.SaveIdentity(&store.Identity{DeviceID: "fixture-device", OrganizationID: "fixture-org"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.UpdateAgent(func(a *store.AgentState) error {
		a.APIURL = "http://127.0.0.1:1"
		a.Removal = removal
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func requireOnlyLock(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != store.EnrollmentLockFile {
		t.Fatalf("state directory holds %v, want only %s", entries, store.EnrollmentLockFile)
	}
}

var confirmedRemoval = store.RemovalRecord{NoticeReceived: true, CleanupDone: true, Confirmed: true}

// Startup finishes a confirmed removal locally, with the identity still
// present, and exits as not enrolled.
func TestRunFinishesConfirmedRemovalWithIdentity(t *testing.T) { //nolint:paralleltest // Not parallel: confirmedRemovalDir changes the process environment.
	dir := confirmedRemovalDir(t, confirmedRemoval, true)
	var out, errb bytes.Buffer
	if code := run([]string{"run"}, nil, &out, &errb); code != exitNotEnrolled {
		t.Fatalf("run = %d, want %d (%q)", code, exitNotEnrolled, errb.String())
	}
	requireOnlyLock(t, dir)
}

// The identity was deleted and the record was not: startup still finishes the
// cleanup before the unenrolled exit.
func TestRunFinishesConfirmedRemovalWithoutIdentity(t *testing.T) { //nolint:paralleltest // Not parallel: confirmedRemovalDir changes the process environment.
	dir := confirmedRemovalDir(t, confirmedRemoval, false)
	var out, errb bytes.Buffer
	if code := run([]string{"run"}, nil, &out, &errb); code != exitNotEnrolled {
		t.Fatalf("run = %d, want %d (%q)", code, exitNotEnrolled, errb.String())
	}
	requireOnlyLock(t, dir)
	// The launchd mapping of the unenrolled exit.
	if code := run([]string{"run", "--service-manager", "launchd"}, nil, &out, &errb); code != exitOK {
		t.Fatalf("launchd run = %d, want %d", code, exitOK)
	}
}

// A record without the confirmation keeps the earlier flow: the identity and
// the record stay until the agent confirms the removal with the control plane.
func TestRunKeepsUnconfirmedRemovalRecord(t *testing.T) { //nolint:paralleltest // Not parallel: confirmedRemovalDir changes the process environment.
	dir := confirmedRemovalDir(t, store.RemovalRecord{NoticeReceived: true, CleanupDone: true}, false)
	var out, errb bytes.Buffer
	if code := run([]string{"run"}, nil, &out, &errb); code != exitNotEnrolled {
		t.Fatalf("run = %d, want %d", code, exitNotEnrolled)
	}
	if _, err := os.Stat(filepath.Join(dir, store.AgentFile)); err != nil {
		t.Fatalf("unconfirmed removal record deleted: %v", err)
	}
}
