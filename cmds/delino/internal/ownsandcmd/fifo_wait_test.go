// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package ownsandcmd

import (
	"bytes"
	"runtime/pprof"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fifoWaitLabel is the goroutine profile label that marks the goroutines of
// one test command, so that a wait in a parallel test cannot satisfy the
// readiness check of another test.
const fifoWaitLabel = "ownsand_fifo_wait"

var fifoWaitCounter atomic.Int64

// Frames, in goroutine profile spelling, that prove a command is blocked in
// the wait that a test intends to cancel.
var (
	// openFileOrCancel runs os.OpenFile on its own goroutine, and a FIFO
	// open blocks there until a writer opens the other end.
	fifoOpenWaitFrames = []string{"ownsandcmd.openFileOrCancel.func1+0x", "os.OpenFile+0x"}
	// fifoInputReader.Read polls for data or writer closure.
	fifoReadWaitFrames = []string{"ownsandcmd.(*fifoInputReader).Read+0x", "unix.Poll+0x"}
)

// goroutineWaitsIn reports whether a goroutine that carries the profile label
// value is running every frame in frames. Go has no portable readiness signal
// for a blocking open of a FIFO: a nonblocking probe writer would release the
// reader's open, so the test reads the goroutine profile instead. The
// profile lists inlined frames as separate lines, and it names the frames by
// function, not by system call, so the check does not depend on which system
// call the platform uses to open a file.
func goroutineWaitsIn(label string, frames []string) (bool, error) {
	var buf bytes.Buffer
	if err := pprof.Lookup("goroutine").WriteTo(&buf, 1); err != nil {
		return false, err
	}
	wantLabel := `"` + fifoWaitLabel + `":"` + label + `"`
	for group := range strings.SplitSeq(buf.String(), "\n\n") {
		if !strings.Contains(group, "# labels: ") || !strings.Contains(group, wantLabel) {
			continue
		}
		allFrames := true
		for _, f := range frames {
			allFrames = allFrames && strings.Contains(group, f)
		}
		if allFrames {
			return true, nil
		}
	}
	return false, nil
}

// waitForFIFOWait blocks until the command goroutines that carry label wait
// in frames. It fails the test if the command ends first or if the wait does
// not start within the deadline, so a canceled command is known to have been
// blocked in the intended wait.
func waitForFIFOWait(t *testing.T, done <-chan result, label string, frames []string) {
	t.Helper()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		ok, err := goroutineWaitsIn(label, frames)
		if err != nil {
			t.Fatalf("read the goroutine profile: %v", err)
		}
		if ok {
			return
		}
		select {
		case res := <-done:
			t.Fatalf("file command ended before cancellation: %+v", res)
		case <-deadline.C:
			t.Fatalf("file command did not reach the wait in %v", frames)
		case <-ticker.C:
		}
	}
}
