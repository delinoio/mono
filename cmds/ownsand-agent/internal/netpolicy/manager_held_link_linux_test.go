// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import "testing"

// A held link survives the detach of its sandbox: no other sandbox gets it, and
// the sandbox attaches to it again.
func TestHeldLinkStaysReserved(t *testing.T) {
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
