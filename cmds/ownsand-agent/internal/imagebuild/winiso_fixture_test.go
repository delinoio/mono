// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// isoFixtureCleanupTimeout bounds the wait for the ISO path lock and the
// detach that a fixture runs during cleanup.
const isoFixtureCleanupTimeout = 3 * time.Minute

// isoMountRefusedErrorID identifies a Mount-DiskImage failure with
// ERROR_SHARING_VIOLATION. Microsoft documents that failure for an image that
// is already mounted. The mount command attached nothing in that case. Windows
// PowerShell writes this identifier to standard error in every display
// language, and the powershell runner keeps that text in its error.
const isoMountRefusedErrorID = "HRESULT 0x80070020,Mount-DiskImage"

// isoFixtureMedia tracks an attachment that a test fixture made itself, for
// example the pre-attached ISO of a real-media test, and detaches it during
// cleanup without taking an attachment that a later build owns.
//
// A build releases the ISO path lock when it finishes. From then on, another
// build can attach the same ISO and own that attachment. A fixture that
// detached the ISO unconditionally after the release would detach the media of
// that later owner. The fixture detaches the ISO only while it owns an
// attachment, and it holds the path lock from the attach-state read until the
// detach ends, like a build holds the lock through its last media operation.
//
// The type has no build tag, so portable tests cover the ownership decision
// with a fake host. The Windows real-media test wires it to PowerShell.
type isoFixtureMedia struct {
	path string
	run  isoRunner
	lock isoLocker
	// owned is set before the fixture issues a command that can attach the ISO
	// and stays set until a detach succeeds or the attach state shows a
	// detached ISO, so the fixture also cleans up its own partial attach. A
	// refused mount command restores the earlier value.
	owned bool
}

// attach attaches the ISO read-only on behalf of the fixture. The fixture owns
// the attachment from before the command runs, because a command that fails or
// times out may have attached the image already. The exception is a mount that
// Windows refuses: it attached nothing, so an attachment that exists then, for
// example one that another process made after the detached-state check, is not
// the fixture's. The attach state reads as attached in both cases, so only the
// error tells them apart.
func (f *isoFixtureMedia) attach(ctx context.Context) error {
	owned := f.owned
	f.owned = true
	if _, err := f.run(ctx, isoMountScript, "OWNSAND_ISO="+f.path); err != nil {
		if strings.Contains(err.Error(), isoMountRefusedErrorID) {
			f.owned = owned
		}
		return fmt.Errorf("attach the test ISO: %w", err)
	}
	return nil
}

// adopt takes over an attachment that a build left behind after a failed
// final detach: m owns it until a detach succeeds, so the fixture must detach
// it too. It does nothing for a build that owns no attachment.
func (f *isoFixtureMedia) adopt(m *mountedISO) {
	f.owned = f.owned || m.ours
}

// cleanup detaches the ISO while the fixture owns an attachment, under the ISO
// path lock. It leaves an attachment alone when the fixture owns none, and it
// stops owning the ISO when the attach state shows it detached.
func (f *isoFixtureMedia) cleanup(ctx context.Context) error {
	if !f.owned {
		return nil
	}
	unlock, err := f.lock(ctx, f.path)
	if err != nil {
		return fmt.Errorf("wait for the ISO path lock during cleanup: %w", err)
	}
	defer unlock()
	// The lock stays with unlock above, so the temporary mountedISO holds none:
	// its dismount only runs the detach and clears the ownership flag.
	m := &mountedISO{path: f.path, run: f.run, ours: true}
	attached, err := m.queryAttached(ctx)
	if err != nil {
		return fmt.Errorf("query the test ISO during cleanup: %w", err)
	}
	if !attached {
		f.owned = false
		return nil
	}
	if err := m.dismount(ctx); err != nil {
		return fmt.Errorf("detach the test ISO during cleanup: %w", err)
	}
	f.owned = false
	return nil
}

// assertISOPathUnlocked fails when a cleanup left the lock of path held.
func assertISOPathUnlocked(t *testing.T, path string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	unlock, err := lockTestISO(ctx, path)
	if err != nil {
		t.Fatalf("the cleanup left the ISO path lock held: %v", err)
	}
	unlock()
}
