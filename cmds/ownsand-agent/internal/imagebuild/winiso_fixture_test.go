// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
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

func TestISOFixtureCleanupDetachesItsOwnPartialAttach(t *testing.T) {
	path := `C:\iso\fixture-partial-attach.iso`
	host := &fakeISOHost{mountErr: errors.New("mount timed out"), mountAttachesOnError: true}
	fixture := &isoFixtureMedia{path: path, run: host.run, lock: lockTestISO}
	if err := fixture.attach(context.Background()); err == nil {
		t.Fatal("attach did not report the mount failure")
	}
	if !host.attached || !fixture.owned {
		t.Fatalf("after the partial attach: attached = %t, owned = %t", host.attached, fixture.owned)
	}
	if err := fixture.cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if host.attached || fixture.owned || host.count("dismount") != 1 {
		t.Fatalf("attached = %t, owned = %t, steps = %v", host.attached, fixture.owned, host.steps)
	}
	assertISOPathUnlocked(t, path)
}

func TestISOFixtureCleanupLeavesTheAttachmentThatRefusedItsMount(t *testing.T) {
	path := `C:\iso\fixture-mount-refused.iso`
	// Another process attaches the ISO after the detached-state check, so
	// Windows refuses the fixture's mount and keeps that attachment. The text
	// is what the powershell runner returns for the refusal.
	refusal := errors.New("exit status 1: Mount-DiskImage : The process cannot access the file because it is being used by another process.\r\n" +
		"    + FullyQualifiedErrorId : HRESULT 0x80070020,Mount-DiskImage")
	host := &fakeISOHost{mountErr: refusal, mountAttachesOnError: true}
	fixture := &isoFixtureMedia{path: path, run: host.run, lock: lockTestISO}
	if err := fixture.attach(context.Background()); !errors.Is(err, refusal) {
		t.Fatalf("attach error = %v, want the mount refusal", err)
	}
	if err := fixture.cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !host.attached || fixture.owned || host.count("dismount") != 0 {
		t.Fatalf("attached = %t, owned = %t, steps = %v", host.attached, fixture.owned, host.steps)
	}
	assertISOPathUnlocked(t, path)
}

func TestISOFixtureKeepsItsOwnAttachmentAfterARefusedMount(t *testing.T) {
	path := `C:\iso\fixture-second-mount-refused.iso`
	host := &fakeISOHost{}
	ctx := context.Background()
	fixture := &isoFixtureMedia{path: path, run: host.run, lock: lockTestISO}
	if err := fixture.attach(ctx); err != nil {
		t.Fatal(err)
	}
	host.mountErr = errors.New("FullyQualifiedErrorId : " + isoMountRefusedErrorID)
	host.mountAttachesOnError = true
	if err := fixture.attach(ctx); !errors.Is(err, host.mountErr) {
		t.Fatalf("attach error = %v, want the mount refusal", err)
	}
	if err := fixture.cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if host.attached || fixture.owned || host.count("dismount") != 1 {
		t.Fatalf("attached = %t, owned = %t, steps = %v", host.attached, fixture.owned, host.steps)
	}
}

func TestISOFixtureCleanupDetachesWhileHoldingThePathLock(t *testing.T) {
	path := `C:\iso\fixture-lock-held.iso`
	host := &fakeISOHost{}
	fixture := &isoFixtureMedia{path: path, run: host.run, lock: lockTestISO}
	if err := fixture.attach(context.Background()); err != nil {
		t.Fatal(err)
	}
	run := fixture.run
	fixture.run = func(ctx context.Context, script string, env ...string) ([]byte, error) {
		if script == isoDismountScript {
			// A later build that attaches the ISO needs the path lock first.
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			if unlock, err := lockTestISO(ctx, path); err == nil {
				unlock()
				t.Error("the path lock was free while the fixture detached the ISO")
			}
		}
		return run(ctx, script, env...)
	}
	if err := fixture.cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if host.attached || host.count("dismount") != 1 {
		t.Fatalf("attached = %t, steps = %v", host.attached, host.steps)
	}
	assertISOPathUnlocked(t, path)
}

func TestISOFixtureCleanupLeavesALaterOwnersAttachmentInPlace(t *testing.T) {
	path := `C:\iso\fixture-later-owner.iso`
	host := &fakeISOHost{}
	ctx := context.Background()
	first, err := mountTestISO(ctx, path, host.run)
	if err != nil {
		t.Fatal(err)
	}
	fixture := &isoFixtureMedia{path: path, run: host.run, lock: lockTestISO}
	// The build detached its own attachment and released the path lock. The
	// fixture attached nothing itself.
	first.finish(lockTestLogger())
	fixture.adopt(first)
	// A later build attaches the same ISO and keeps it attached.
	later, err := mountTestISO(ctx, path, host.run)
	if err != nil {
		t.Fatal(err)
	}
	defer later.finish(lockTestLogger())
	steps := len(host.steps)
	if err := fixture.cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if !host.attached || len(host.steps) != steps {
		t.Fatalf("the fixture touched the later owner's attachment: attached = %t, steps = %v", host.attached, host.steps[steps:])
	}
}

func TestISOFixtureCleanupWaitsForALaterBuildAndSeesTheDetachedISO(t *testing.T) {
	path := `C:\iso\fixture-detached-already.iso`
	host := &fakeISOHost{}
	ctx := context.Background()
	fixture := &isoFixtureMedia{path: path, run: host.run, lock: lockTestISO}
	if err := fixture.attach(ctx); err != nil {
		t.Fatal(err)
	}
	// Something else detached the ISO, and a later build attached it before the
	// cleanup took the lock.
	host.attached = false
	later, err := mountTestISO(ctx, path, host.run)
	if err != nil {
		t.Fatal(err)
	}
	// The later build holds the lock, so the cleanup cannot read or detach the
	// ISO until that build finishes. After that finish the ISO is detached too.
	done := make(chan error, 1)
	go func() { done <- fixture.cleanup(ctx) }()
	select {
	case err := <-done:
		t.Fatalf("the cleanup ran while a later build held the lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	later.finish(lockTestLogger())
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if host.attached || fixture.owned {
		t.Fatalf("attached = %t, owned = %t, steps = %v", host.attached, fixture.owned, host.steps)
	}
}

func TestISOFixtureCleanupReportsAFailedDetachAndKeepsOwnership(t *testing.T) {
	path := `C:\iso\fixture-detach-failure.iso`
	host := &fakeISOHost{}
	ctx := context.Background()
	fixture := &isoFixtureMedia{path: path, run: host.run, lock: lockTestISO}
	if err := fixture.attach(ctx); err != nil {
		t.Fatal(err)
	}
	host.dismountErr = errors.New("detach failed")
	err := fixture.cleanup(ctx)
	if err == nil || !errors.Is(err, host.dismountErr) {
		t.Fatalf("cleanup error = %v, want the detach failure", err)
	}
	if !host.attached || !fixture.owned {
		t.Fatalf("attached = %t, owned = %t", host.attached, fixture.owned)
	}
	assertISOPathUnlocked(t, path)
	host.dismountErr = nil
	if err := fixture.cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if host.attached || fixture.owned {
		t.Fatalf("a retry left attached = %t, owned = %t", host.attached, fixture.owned)
	}
}

func TestISOFixtureAdoptsAnAttachmentAfterAFailedFinalDetach(t *testing.T) {
	path := `C:\iso\fixture-adopt.iso`
	host := &fakeISOHost{}
	ctx := context.Background()
	first, err := mountTestISO(ctx, path, host.run)
	if err != nil {
		t.Fatal(err)
	}
	host.dismountErr = errors.New("detach failed")
	first.finish(lockTestLogger())
	host.dismountErr = nil
	fixture := &isoFixtureMedia{path: path, run: host.run, lock: lockTestISO}
	fixture.adopt(first)
	if !fixture.owned {
		t.Fatal("the fixture did not adopt the attachment that the build failed to detach")
	}
	if err := fixture.cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if host.attached || fixture.owned {
		t.Fatalf("attached = %t, owned = %t, steps = %v", host.attached, fixture.owned, host.steps)
	}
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
