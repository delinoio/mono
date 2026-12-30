// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/inbox"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// TestScanSkipsAnEntryThatIsNoLongerARegularFile covers a local process that
// replaces a listed inbox file with a FIFO before the bridge opens it. Every
// scan lists a regular file and opens a FIFO, so the later input arrives only
// when the scan neither waits for the FIFO nor stops at it. The recovery of an
// accepted prompt reads its file on a separate path, so it has its own case.
func TestScanSkipsAnEntryThatIsNoLongerARegularFile(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		accepted bool
	}{
		{name: "new input"},
		{name: "accepted prompt", accepted: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			swapped := prompt("swapped")
			swapped.InputId = "01950000-0000-7000-8000-000000000001"
			data, err := protojson.Marshal(swapped)
			if err != nil {
				t.Fatal(err)
			}
			if tt.accepted {
				seedEvent(t, h.stateDir, acceptedEvent(swapped.InputId))
			}
			// The bridge polls, so that putting the file back does not start
			// the next scan at once.
			h.cfg.NotifyInbox = func(*inbox.Inbox) (*inbox.Notifier, error) {
				return nil, errors.New("no notifications")
			}
			h.cfg.ReadInput = func(item inbox.Item) (*sandcrewv1.BridgeInput, error) {
				if item.InputID != swapped.InputId {
					return inbox.Read(item, nil)
				}
				if err := os.Remove(item.Path); err != nil {
					t.Error(err)
				}
				if err := syscall.Mkfifo(item.Path, 0o600); err != nil {
					t.Error(err)
				}
				input, readErr := inbox.Read(item, nil)
				if err := os.Remove(item.Path); err != nil {
					t.Error(err)
				}
				if err := os.WriteFile(item.Path, data, 0o600); err != nil {
					t.Error(err)
				}
				return input, readErr
			}
			h.writeRaw(swapped.InputId+".json", data)
			h.run()
			idle := h.waitIdle()

			next := h.write(prompt("next"))
			h.waitAccepted(idle, next)
			h.waitReceived("received next")
			h.waitInboxFile(next, false)
			if code := h.stop(); code != ExitAgentExited {
				t.Fatalf("exit code %d", code)
			}
			// The skipped entry has no new effect and stays.
			if !slices.Contains(inboxFiles(t, h.stateDir), swapped.InputId+".json") {
				t.Fatal("the bridge removed the skipped entry")
			}
			for _, event := range h.events() {
				if event.GetInputAccepted().GetInputId() == swapped.InputId || event.GetInputRejected().GetInputId() == swapped.InputId {
					t.Fatalf("the skipped entry wrote %v", event)
				}
			}
			if got := consumedIDs(t, h.stateDir); !slices.Equal(got, []string{next}) {
				t.Fatalf("consumed prompts = %v", got)
			}
			if _, err := os.Lstat(filepath.Join(h.stateDir, InboxDirName, swapped.InputId+".json")); err != nil {
				t.Fatal(err)
			}
		})
	}
}
