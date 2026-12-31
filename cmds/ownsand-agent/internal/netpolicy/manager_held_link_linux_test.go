// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"errors"
	"testing"
)

// A held link survives the detach of its sandbox: no other sandbox gets it, and
// the sandbox attaches to it again.
func TestHeldLinkStaysReserved(t *testing.T) {
	t.Parallel()
	m, _ := newFakeManager(t)
	link := mustAttach(t, m, "paused")
	if err := m.HoldLink("paused", link.Index); err != nil {
		t.Fatal(err)
	}
	m.Detach("paused")
	if other := mustAttach(t, m, "other"); other.Index == link.Index {
		t.Fatalf("another sandbox got the held link %d", link.Index)
	}
	if again := mustAttach(t, m, "paused"); again != link {
		t.Fatalf("restored link = %+v, want %+v", again, link)
	}
	// The end of the hold leaves the link in use until the detach.
	m.ReleaseLink("paused")
	if err := m.HoldLink("third", link.Index); err == nil {
		t.Fatal("a second sandbox could hold the link of an attached one")
	}
	m.Detach("paused")
	if third := mustAttach(t, m, "third"); third.Index != link.Index {
		t.Fatalf("index = %d, want the released index %d", third.Index, link.Index)
	}
}

// A new manager can reserve the links of paused sandboxes before any attach,
// and ReleaseLink frees the link of a paused sandbox that ended.
func TestHoldLinkBeforeAttach(t *testing.T) {
	t.Parallel()
	m, _ := newFakeManager(t)
	if err := m.HoldLink("paused", 1); err != nil {
		t.Fatal(err)
	}
	if err := m.HoldLink("paused", 1); err != nil {
		t.Fatalf("repeated hold: %v", err)
	}
	if err := m.HoldLink("other", 1); err == nil {
		t.Fatal("two sandboxes hold one link")
	}
	if err := m.HoldLink("other", 0); err == nil {
		t.Fatal("an invalid index was accepted")
	}
	if link := mustAttach(t, m, "running"); link.Index != 2 {
		t.Fatalf("index = %d, want 2", link.Index)
	}
	m.ReleaseLink("paused")
	m.ReleaseLink("paused")
	if link := mustAttach(t, m, "next"); link.Index != 1 {
		t.Fatalf("index = %d, want the released index 1", link.Index)
	}
}

// detachHeldWithFailedDeletion holds link 1 for "paused", attaches it and
// detaches it while the tap deletion fails, so the tap device stays.
func detachHeldWithFailedDeletion(t *testing.T) (*Manager, *fakeHost) {
	t.Helper()
	m, h := newFakeManager(t)
	if err := m.HoldLink("paused", 1); err != nil {
		t.Fatal(err)
	}
	if link := mustAttach(t, m, "paused"); link.Index != 1 {
		t.Fatalf("index = %d, want the held index 1", link.Index)
	}
	h.mu.Lock()
	h.delErr = errors.New("operation not permitted")
	h.mu.Unlock()
	m.Detach("paused")
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.taps[TapName(1)] {
		t.Fatalf("tap %s is gone, want it to stay after the failed deletion", TapName(1))
	}
	h.delErr = nil
	return m, h
}

// ReleaseLink keeps the link reserved while the tap device of a failed deletion
// still exists, and it does not retry the deletion.
func TestReleaseLinkKeepsLinkOfLeftTap(t *testing.T) {
	t.Parallel()
	m, h := detachHeldWithFailedDeletion(t)
	commands := func() int {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.cmds)
	}
	before := commands()
	m.ReleaseLink("paused")
	if after := commands(); after != before {
		t.Fatalf("ReleaseLink ran %d host commands, want none", after-before)
	}
	if link := mustAttach(t, m, "other"); link.Index != 2 {
		t.Fatalf("index = %d, want 2: link 1 must stay reserved while its tap exists", link.Index)
	}
	if err := m.HoldLink("third", 1); err == nil {
		t.Fatal("a sandbox could hold the link of a tap that still exists")
	}
}

// ReleaseLink frees the link when the tap device vanished after the failed
// deletion.
func TestReleaseLinkFreesLinkOfVanishedTap(t *testing.T) {
	t.Parallel()
	m, h := detachHeldWithFailedDeletion(t)
	h.mu.Lock()
	delete(h.taps, TapName(1))
	h.mu.Unlock()
	m.ReleaseLink("paused")
	if link := mustAttach(t, m, "other"); link.Index != 1 {
		t.Fatalf("index = %d, want the released index 1", link.Index)
	}
}

// ReleaseLink during a Detach that still removes the tap device keeps the link,
// and the Detach releases it after the deletion.
func TestReleaseLinkDuringDetach(t *testing.T) {
	t.Parallel()
	m, h := newFakeManager(t)
	link := mustAttach(t, m, "paused")
	if err := m.HoldLink("paused", link.Index); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.delStarted, h.delRelease = make(chan struct{}, 1), make(chan struct{})
	started, release := h.delStarted, h.delRelease
	h.mu.Unlock()
	done := detachAsync(m, "paused")
	waitFor(t, started, "the tap deletion")
	m.ReleaseLink("paused")
	if err := m.HoldLink("third", link.Index); err == nil {
		t.Fatal("a sandbox could hold the link before its tap was deleted")
	}
	close(release)
	waitFor(t, done, "Detach")
	h.mu.Lock()
	h.delStarted, h.delRelease = nil, nil
	h.mu.Unlock()
	if other := mustAttach(t, m, "other"); other.Index != link.Index {
		t.Fatalf("index = %d, want the released index %d", other.Index, link.Index)
	}
}
