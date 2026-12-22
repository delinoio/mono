// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"errors"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

// TestGuestRecorderExitProgram covers the immediate results of exitProgram: it
// never blocks, reports an unregistered sandbox and a full exit channel as
// distinct errors, and keeps the first queued exit code after a failed send.
// It needs no database.
func TestGuestRecorderExitProgram(t *testing.T) {
	t.Parallel()

	g := newGuestRecorder(ownsandfake.New())

	err := g.exitProgram("sbx-unknown", 1)
	if !errors.Is(err, errProgramNotRegistered) || errors.Is(err, errProgramExitQueued) {
		t.Fatalf("exit of an unregistered sandbox = %v, want errProgramNotRegistered", err)
	}

	// The fake guest registers the channel when it records a program start.
	ch := make(chan int64, 1)
	g.mu.Lock()
	g.programs["sbx-1"] = ch
	g.mu.Unlock()

	if err := g.exitProgram("sbx-1", 7); err != nil {
		t.Fatalf("exit of an empty registered channel before any attach: %v", err)
	}
	err = g.exitProgram("sbx-1", 9)
	if !errors.Is(err, errProgramExitQueued) || errors.Is(err, errProgramNotRegistered) {
		t.Fatalf("second exit = %v, want errProgramExitQueued", err)
	}
	if code := <-ch; code != 7 {
		t.Fatalf("queued exit code = %d, want 7: the failed second send must keep the first code", code)
	}
}
