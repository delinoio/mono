// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// reservationQuiet is how long a test watches a download that must wait for a
// reservation. It is a negative check, so it can only make the test slower,
// never flaky: a download that wrongly proceeds still does so within it.
const reservationQuiet = 300 * time.Millisecond

type reservationFixture struct {
	client    *Client
	org       string
	session   *sandrunv1.DevSession
	workspace string
}

func newReservationFixture(t *testing.T) *reservationFixture {
	t.Helper()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	return &reservationFixture{client: c, org: org, session: ds, workspace: ds.GetWorkspacePath()}
}

func (f *reservationFixture) writeGuest(t *testing.T, rel, content string) {
	t.Helper()
	path := filepath.Join(f.workspace, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// startedDownload is a download that runs in its own goroutine.
type startedDownload struct {
	phases      chan TransferPhase
	downloading chan struct{}
	release     chan struct{}
	done        chan error
	cancel      context.CancelFunc
	releaseOnce sync.Once
}

// start runs a download. With gate set, it pauses inside the first
// TransferDownloading report, where the download holds its staging directory,
// until the test calls resume.
func (f *reservationFixture) start(t *testing.T, guest, local string, gate bool) *startedDownload {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	d := &startedDownload{
		phases:      make(chan TransferPhase, 64),
		downloading: make(chan struct{}),
		release:     make(chan struct{}),
		done:        make(chan error, 1),
		cancel:      cancel,
	}
	var once sync.Once
	t.Cleanup(func() {
		d.resume()
		cancel()
	})
	go func() {
		_, err := f.client.Download(ctx, DownloadParams{
			OrganizationID: f.org, DevSessionID: f.session.GetDevSessionId(),
			GuestPath: guest, LocalPath: local,
			Progress: func(tp TransferProgress) {
				d.phases <- tp.Phase
				if gate && tp.Phase == TransferDownloading {
					once.Do(func() {
						close(d.downloading)
						select {
						case <-d.release:
						case <-ctx.Done():
						}
					})
				}
			},
		})
		d.done <- err
	}()
	return d
}

func (d *startedDownload) resume() { d.releaseOnce.Do(func() { close(d.release) }) }

// waitDownloading waits until the download pauses in TransferDownloading.
func (d *startedDownload) waitDownloading(t *testing.T) {
	t.Helper()
	select {
	case <-d.downloading:
	case err := <-d.done:
		t.Fatalf("download ended before it reached the transfer: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("download did not reach the transfer")
	}
}

// waitPreparing waits for the first report, which precedes the reservation.
func (d *startedDownload) waitPreparing(t *testing.T) {
	t.Helper()
	select {
	case phase := <-d.phases:
		if phase != TransferPreparing {
			t.Fatalf("first phase = %v, want preparing", phase)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("download did not start")
	}
}

// assertWaiting checks that the download neither ends nor starts its
// transfer for a while.
func (d *startedDownload) assertWaiting(t *testing.T, what string) {
	t.Helper()
	timer := time.NewTimer(reservationQuiet)
	defer timer.Stop()
	for {
		select {
		case phase := <-d.phases:
			if phase == TransferDownloading || phase == TransferDone {
				t.Fatalf("%s: download reached %v while it had to wait for the reservation", what, phase)
			}
		case err := <-d.done:
			t.Fatalf("%s: download ended while it had to wait for the reservation: %v", what, err)
		case <-timer.C:
			return
		}
	}
}

func (d *startedDownload) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-d.done:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("download did not end")
		return nil
	}
}

// leftovers lists the staging and backup entries below root.
func leftovers(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name := entry.Name(); strings.HasPrefix(name, ".sandrun-download-") || strings.HasPrefix(name, ".sandrun-old-") {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func assertContent(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("%s = %q, %v, want %q", path, got, err, want)
	}
}

func assertMissing(t *testing.T, path, why string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s exists (%v): %s", path, err, why)
	}
}

// TestDownloadAncestorWaitsForDescendantStage checks that a directory
// download whose destination contains a paused descendant download waits
// before it creates anything, and that it cannot remove the descendant's
// staging directory or backup when it replaces the tree afterwards.
func TestDownloadAncestorWaitsForDescendantStage(t *testing.T) {
	t.Parallel()
	f := newReservationFixture(t)
	f.writeGuest(t, "tree/inner/file.txt", "ancestor")
	f.writeGuest(t, "tree/other.txt", "other")
	f.writeGuest(t, "leaf.txt", "descendant")
	root := t.TempDir()
	tree := filepath.Join(root, "tree")
	leaf := filepath.Join(tree, "inner", "file.txt")
	if err := os.MkdirAll(filepath.Dir(leaf), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leaf, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	descendant := f.start(t, "leaf.txt", leaf, true)
	descendant.waitDownloading(t)
	stages := leftovers(t, root)
	if len(stages) != 1 {
		t.Fatalf("staging while the descendant is paused = %v, want one", stages)
	}

	ancestor := f.start(t, "tree", tree, false)
	ancestor.waitPreparing(t)
	ancestor.assertWaiting(t, "ancestor")
	if got := leftovers(t, root); len(got) != 1 || got[0] != stages[0] {
		t.Errorf("staging while the ancestor waits = %v, want only %v", got, stages)
	}
	if _, err := os.Stat(stages[0]); err != nil {
		t.Errorf("the descendant staging directory vanished while paused: %v", err)
	}

	descendant.resume()
	if err := descendant.wait(t); err != nil {
		t.Fatalf("descendant download: %v", err)
	}
	if err := ancestor.wait(t); err != nil {
		t.Fatalf("ancestor download: %v", err)
	}
	// The ancestor ran second, so its tree replaces the descendant's file.
	assertContent(t, leaf, "ancestor")
	assertContent(t, filepath.Join(tree, "other.txt"), "other")
	if got := leftovers(t, root); len(got) != 0 {
		t.Errorf("leftovers = %v, want none", got)
	}
}

// TestDownloadDescendantWaitsForAncestorStage checks the reverse order: a
// file download below a paused directory download creates no parent
// directories and no staging directory until the tree is in place.
func TestDownloadDescendantWaitsForAncestorStage(t *testing.T) {
	t.Parallel()
	f := newReservationFixture(t)
	f.writeGuest(t, "tree/kept.txt", "kept")
	f.writeGuest(t, "leaf.txt", "descendant")
	root := t.TempDir()
	tree := filepath.Join(root, "tree")
	missing := filepath.Join(tree, "new", "deep")
	leaf := filepath.Join(missing, "file.txt")
	if err := os.MkdirAll(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "stale.txt"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}

	ancestor := f.start(t, "tree", tree, true)
	ancestor.waitDownloading(t)

	descendant := f.start(t, "leaf.txt", leaf, false)
	descendant.waitPreparing(t)
	descendant.assertWaiting(t, "descendant")
	assertMissing(t, filepath.Join(tree, "new"), "the waiting descendant created a parent directory")
	if got := leftovers(t, tree); len(got) != 0 {
		t.Errorf("the waiting descendant left %v inside the tree", got)
	}

	ancestor.resume()
	if err := ancestor.wait(t); err != nil {
		t.Fatalf("ancestor download: %v", err)
	}
	if err := descendant.wait(t); err != nil {
		t.Fatalf("descendant download: %v", err)
	}
	assertContent(t, leaf, "descendant")
	assertContent(t, filepath.Join(tree, "kept.txt"), "kept")
	assertMissing(t, filepath.Join(tree, "stale.txt"), "the ancestor did not replace the old tree")
	if got := leftovers(t, root); len(got) != 0 {
		t.Errorf("leftovers = %v, want none", got)
	}
}

// TestDownloadCanceledWaitLeavesNothing checks that a download that is
// canceled while it waits for a reservation returns the cancellation and has
// created nothing.
func TestDownloadCanceledWaitLeavesNothing(t *testing.T) {
	t.Parallel()
	f := newReservationFixture(t)
	f.writeGuest(t, "tree/kept.txt", "kept")
	f.writeGuest(t, "leaf.txt", "descendant")
	root := t.TempDir()
	tree := filepath.Join(root, "tree")
	leaf := filepath.Join(tree, "new", "file.txt")
	if err := os.MkdirAll(tree, 0o755); err != nil {
		t.Fatal(err)
	}

	ancestor := f.start(t, "tree", tree, true)
	ancestor.waitDownloading(t)
	descendant := f.start(t, "leaf.txt", leaf, false)
	descendant.waitPreparing(t)
	descendant.assertWaiting(t, "descendant")
	descendant.cancel()
	if err := descendant.wait(t); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled download error = %v, want context cancellation", err)
	}
	assertMissing(t, filepath.Join(tree, "new"), "the canceled download created a parent directory")
	if got := leftovers(t, tree); len(got) != 0 {
		t.Errorf("the canceled download left %v", got)
	}

	ancestor.resume()
	if err := ancestor.wait(t); err != nil {
		t.Fatalf("ancestor download: %v", err)
	}
	assertContent(t, filepath.Join(tree, "kept.txt"), "kept")
	assertMissing(t, leaf, "the canceled download published")
	if got := leftovers(t, root); len(got) != 0 {
		t.Errorf("leftovers = %v, want none", got)
	}
}

// TestDownloadIndependentDestinationsStayConcurrent checks that downloads
// whose destinations do not contain one another do not wait for a paused
// download, including a sibling in the same directory and a sibling whose
// directory does not exist yet.
func TestDownloadIndependentDestinationsStayConcurrent(t *testing.T) {
	t.Parallel()
	f := newReservationFixture(t)
	f.writeGuest(t, "tree/kept.txt", "kept")
	f.writeGuest(t, "one.txt", "one")
	f.writeGuest(t, "two.txt", "two")
	root := t.TempDir()
	tree := filepath.Join(root, "tree")
	if err := os.MkdirAll(tree, 0o755); err != nil {
		t.Fatal(err)
	}

	paused := f.start(t, "tree", tree, true)
	paused.waitDownloading(t)
	sibling := filepath.Join(root, "sibling.txt")
	elsewhere := filepath.Join(root, "other", "deeper", "elsewhere.txt")
	for _, tc := range []struct{ guest, local, want string }{
		{"one.txt", sibling, "one"},
		{"two.txt", elsewhere, "two"},
	} {
		d := f.start(t, tc.guest, tc.local, false)
		if err := d.wait(t); err != nil {
			t.Fatalf("independent download to %s: %v", tc.local, err)
		}
		assertContent(t, tc.local, tc.want)
	}

	paused.resume()
	if err := paused.wait(t); err != nil {
		t.Fatalf("paused download: %v", err)
	}
	assertContent(t, filepath.Join(tree, "kept.txt"), "kept")
	if got := leftovers(t, root); len(got) != 0 {
		t.Errorf("leftovers = %v, want none", got)
	}
}
