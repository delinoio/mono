// SPDX-License-Identifier: Apache-2.0

//go:build windows

package sandrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"
)

const (
	// fixtureCommandTimeout bounds one fixture child process. A cold
	// PowerShell start on a loaded Windows host takes seconds, so the bound is
	// far above a normal run and far below the outer test watchdog.
	fixtureCommandTimeout = 2 * time.Minute
	// fixtureCommandWaitDelay bounds how long Wait lingers for the output
	// streams after the child is killed or exits. A grandchild that inherited a
	// stream would otherwise keep Wait blocked after the child itself is gone.
	fixtureCommandWaitDelay = 10 * time.Second
)

// fixtureResult is the outcome of runFixtureCommand.
type fixtureResult struct {
	// Stdout holds the standard output only.
	Stdout []byte
	// Output holds standard output and standard error in arrival order.
	Output []byte
	// Err is the error that Wait reported.
	Err error
	// ExitCode is the process exit code, or -1 when no process state exists.
	ExitCode int
	// TimedOut reports that the command deadline ended the child.
	TimedOut bool
}

// lockedBuffer serializes the two stream copies that write into one buffer.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.buf.Bytes())
}

// runFixtureCommand runs the command that build returns under a deadline of
// timeout. The command is killed when the deadline passes, and Wait gives up on
// output streams that a surviving descendant holds open after waitDelay. The
// caller must not set Stdout, Stderr, Cancel or WaitDelay on the command.
// Callers report a TimedOut result before they inspect the exit code.
func runFixtureCommand(parent context.Context, timeout, waitDelay time.Duration, build func(ctx context.Context) *exec.Cmd) fixtureResult {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := build(ctx)
	var stdout bytes.Buffer
	var combined lockedBuffer
	cmd.Stdout = io.MultiWriter(&stdout, &combined)
	cmd.Stderr = &combined
	cmd.WaitDelay = waitDelay
	err := cmd.Run()
	res := fixtureResult{
		Stdout:   stdout.Bytes(),
		Output:   combined.bytes(),
		Err:      err,
		ExitCode: -1,
	}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	res.TimedOut = err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)
	return res
}

// fixtureTimeoutError describes a timed-out fixture child with the operation
// that it ran and the output that it wrote before it was stopped.
func fixtureTimeoutError(operation string, timeout time.Duration, res fixtureResult) error {
	return fmt.Errorf("%s did not finish within %s and was stopped (wait error: %v); output so far: %q", operation, timeout, res.Err, res.Output)
}
