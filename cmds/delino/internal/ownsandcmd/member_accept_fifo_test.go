// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package ownsandcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime/pprof"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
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
			t.Fatalf("member accept ended before cancellation: %+v", res)
		case <-deadline.C:
			t.Fatalf("member accept did not reach the wait in %v", frames)
		case <-ticker.C:
		}
	}
}

func TestMemberAcceptFIFOEndsOnCancel(t *testing.T) {
	for _, tc := range []struct {
		name       string
		withWriter bool
		data       string
	}{
		{name: "no writer"},
		{name: "idle writer", withWriter: true},
		{name: "partial line", withWriter: true, data: "osi_from_stdin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunner(t)
			fifo := makeFIFO(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			label := fmt.Sprintf("accept-%d", fifoWaitCounter.Add(1))
			done := make(chan result, 1)
			go pprof.Do(ctx, pprof.Labels(fifoWaitLabel, label), func(ctx context.Context) {
				done <- r.runCtx(ctx, "--no-color", "member", "accept", "--secret-file", fifo)
			})

			waitFrames := fifoOpenWaitFrames
			if tc.withWriter {
				// The nonblocking open succeeds only after the command
				// has opened the read end, so the command has left the
				// open wait. It then waits to read.
				waitFrames = fifoReadWaitFrames
				writer := openTestFIFOWriter(t, fifo)
				defer writer.Close()
				if tc.data != "" {
					if _, err := writer.WriteString(tc.data); err != nil {
						t.Fatal(err)
					}
				}
			}
			ready := false
			if !tc.withWriter {
				// Without a writer the command stays blocked in open(2).
				// Release it if the wait below fails, so that no goroutine
				// outlives the test.
				defer func() {
					if !ready {
						releaseAbandonedFIFOOpen(t, fifo)
					}
				}()
			}
			waitForFIFOWait(t, done, label, waitFrames)
			ready = true

			cancel()
			var res result
			select {
			case res = <-done:
			case <-time.After(5 * time.Second):
				if !tc.withWriter {
					// Release the blocked open if the regression returns.
					releaseAbandonedFIFOOpen(t, fifo)
				}
				t.Fatal("member accept did not end after cancellation")
			}
			if !tc.withWriter {
				// Release the abandoned open if it is still blocked and let
				// it return a descriptor. An already closed reader needs no
				// release.
				releaseAbandonedFIFOOpen(t, fifo)
			}
			if want := (result{code: ExitInterrupted, stderr: "error: interrupted\n"}); res != want {
				t.Fatalf("member accept after cancellation = %+v, want %+v", res, want)
			}
			if calls := r.f.callNames(); len(calls) != 0 {
				t.Errorf("API received calls after cancellation: %v", calls)
			}

			deadline := time.Now().Add(5 * time.Second)
			for {
				probe, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
				if errors.Is(err, syscall.ENXIO) {
					break
				}
				if err != nil {
					t.Fatalf("probe FIFO for readers: %v", err)
				}
				_ = probe.Close()
				if time.Now().After(deadline) {
					t.Fatal("the canceled command kept the FIFO read end open")
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func TestMemberAcceptFIFODeadline(t *testing.T) {
	for _, tc := range []struct {
		name       string
		withWriter bool
		wantStderr string
	}{
		{name: "no writer", wantStderr: "error: open the secret file: context deadline exceeded\n"},
		{name: "idle writer", withWriter: true, wantStderr: "error: read the invitation secret: context deadline exceeded\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunner(t)
			fifo := makeFIFO(t)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			done := make(chan result, 1)
			go func() {
				done <- r.runCtx(ctx, "--no-color", "member", "accept", "--secret-file", fifo)
			}()
			if tc.withWriter {
				writer := openTestFIFOWriter(t, fifo)
				defer writer.Close()
			} else {
				// Let the abandoned blocking open return a descriptor.
				defer releaseAbandonedFIFOOpen(t, fifo)
			}
			var res result
			select {
			case res = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("member accept did not end after its deadline")
			}
			if want := (result{code: ExitError, stderr: tc.wantStderr}); res != want {
				t.Fatalf("member accept after the deadline = %+v, want %+v", res, want)
			}
			if calls := r.f.callNames(); len(calls) != 0 {
				t.Errorf("API received calls after the deadline: %v", calls)
			}
		})
	}
}

func TestMemberAcceptFIFOReadsFirstLine(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
	}{
		// A reader that waited for a second line or for EOF would block on
		// this fixture, because the writer stays open until the command
		// returns.
		{name: "single line", data: " osi_from_stdin \n"},
		{name: "ignored second line", data: " osi_from_stdin \nignored second line\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunner(t)
			fifo := makeFIFO(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			done := make(chan result, 1)
			go func() {
				done <- r.runCtx(ctx, "--no-color", "member", "accept", "--secret-file", fifo)
			}()
			// Keep the writer open, with no EOF, until the test ends: the
			// deferred Close runs after the command has returned.
			writer := openTestFIFOWriter(t, fifo)
			defer writer.Close()
			if _, err := writer.WriteString(tc.data); err != nil {
				t.Fatal(err)
			}
			select {
			case res := <-done:
				if res.code != ExitOK {
					t.Fatalf("member accept from FIFO: %+v", res)
				}
			case <-ctx.Done():
				t.Fatal("member accept did not return after receiving the first line")
			}
			// The fake relay rejects any secret other than the trimmed
			// first line, so one accepted call proves the parsed value.
			if calls := r.f.callNames(); !slices.Equal(calls, []string{"AcceptInvitation"}) {
				t.Errorf("want one AcceptInvitation request, got %v", calls)
			}
		})
	}
}
