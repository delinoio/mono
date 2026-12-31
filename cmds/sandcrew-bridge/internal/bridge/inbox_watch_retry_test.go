// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/inbox"
)

// countAcceptedInputs returns how many input_accepted events name id.
func countAcceptedInputs(h *harness, id string) int {
	n := 0
	for _, e := range h.events() {
		if e.GetInputAccepted().GetInputId() == id {
			n++
		}
	}
	return n
}

// TestInboxWatchRetriesAfterTransientNotifyErrors fails the notification
// start at the beginning and again at the first retry. The bridge polls
// meanwhile and starts the notifications at a later poll, after which the
// backup interval is one hour: only a notification can deliver the last
// input.
func TestInboxWatchRetriesAfterTransientNotifyErrors(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	var logs syncBuffer
	h.cfg.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	h.cfg.PollInterval = 20 * time.Millisecond
	h.cfg.FallbackPollInterval = time.Hour
	var calls, active, attached atomic.Int32
	h.cfg.NotifyInbox = func(i *inbox.Inbox) (*inbox.Notifier, error) {
		if calls.Add(1) <= 2 {
			return nil, errors.New("transient notification failure")
		}
		n, err := i.Notify()
		if err == nil {
			active.Add(1)
			attached.Store(1)
		}
		return n, err
	}
	h.run()
	idle := h.waitIdle()
	// The bridge polls while the notifications are down.
	polled := h.write(prompt("polled"))
	accepted := h.waitAccepted(idle, polled)
	deadline := time.Now().Add(5 * time.Second)
	for attached.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the bridge did not retry the notifications; %d calls", calls.Load())
		}
		time.Sleep(2 * time.Millisecond)
	}
	// The poll interval is back to the backup interval, so only the
	// notification delivers this input.
	notified := h.write(prompt("notified"))
	h.waitAccepted(accepted, notified)
	// No further notifier starts once one is active.
	time.Sleep(100 * time.Millisecond)
	if got := active.Load(); got != 1 {
		t.Errorf("%d notifiers started, want 1", got)
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("%d notification starts, want 3", got)
	}
	for _, id := range []string{polled, notified} {
		if got := countAcceptedInputs(h, id); got != 1 {
			t.Errorf("input %s accepted %d times, want 1", id, got)
		}
	}
	if got := strings.Count(logs.String(), "inbox notifications are not available"); got != 1 {
		t.Errorf("%d warnings for the unavailable notifications, want 1:\n%s", got, logs.String())
	}
	h.checkLog()
}

// TestInboxWatchRecoversAfterTransientErrorsFollowingALoss replaces the
// inbox directory by a file, so the directory cannot be created, then fails
// the first notification start after that. Both errors are transient: the
// bridge keeps polling and attaches the notifications later.
func TestInboxWatchRecoversAfterTransientErrorsFollowingALoss(t *testing.T) {
	t.Parallel()
	// Workaround scope: Windows only. See
	// TestInboxRecoversAfterTheWatchedDirectoryIsReplaced.
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps the directory watch after a rename and reports no event")
	}
	h := newHarness(t)
	h.cfg.PollInterval = 20 * time.Millisecond
	h.cfg.FallbackPollInterval = time.Hour
	var calls, attachedAfterLoss atomic.Int32
	h.cfg.NotifyInbox = func(i *inbox.Inbox) (*inbox.Notifier, error) {
		switch calls.Add(1) {
		case 1:
			return i.Notify()
		case 2:
			return nil, errors.New("transient notification failure")
		}
		n, err := i.Notify()
		if err == nil {
			attachedAfterLoss.Store(1)
		}
		return n, err
	}
	scanned := awaitInitialInboxScan(h)
	inboxDir := filepath.Join(h.stateDir, InboxDirName)
	moved := filepath.Join(h.stateDir, "inbox-moved")
	if err := os.Rename(inboxDir, moved); err != nil {
		t.Fatal(err)
	}
	// A regular file in place of the directory makes Ensure fail. The
	// bridge reacts to the rename at once and can create the directory
	// before this write: the creation then fails and the test goes on
	// without the Ensure error, which keeps it deterministic. The
	// Ensure error path runs in the other order.
	if err := os.WriteFile(inboxDir, nil, 0o600); err == nil {
		time.Sleep(150 * time.Millisecond)
		if err := os.Remove(inboxDir); err != nil {
			t.Fatal(err)
		}
	}
	// The directory comes back at the next poll, the first notification
	// start fails, and the second one works.
	deadline := time.Now().Add(5 * time.Second)
	for attachedAfterLoss.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the bridge did not recover the notifications; %d calls", calls.Load())
		}
		time.Sleep(2 * time.Millisecond)
	}
	// The backup interval is one hour again: only a notification delivers.
	id := h.write(prompt("after the recovery"))
	h.waitAccepted(scanned, id)
	if got := countAcceptedInputs(h, id); got != 1 {
		t.Errorf("input %s accepted %d times, want 1", id, got)
	}
	h.checkLog()
}
