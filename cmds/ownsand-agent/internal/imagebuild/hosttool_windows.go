// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"os/exec"
)

// toolNotStartedError reports that the operating system never started the
// tool process: the context ended before the start, or the executable could
// not be launched. It wraps the cause, so errors.Is and errors.As still see
// the context error or the launch error.
type toolNotStartedError struct{ err error }

func (e *toolNotStartedError) Error() string { return e.err.Error() }
func (e *toolNotStartedError) Unwrap() error { return e.err }

// toolStarted reports whether the tool process started for a run that
// returned err. A nil error means the tool ran. An error that does not carry
// toolNotStartedError (an exit failure, a kill or an error from a test runner)
// counts as started, so a caller that waits for a started process keeps
// waiting in every case where it cannot prove the process never existed.
func toolStarted(err error) bool {
	_, notStarted := errors.AsType[*toolNotStartedError](err)
	return !notStarted
}

// runWindowsCommand preserves the context error when CommandContext kills a
// tool. Wait can report only the resulting ExitError. Track the kill so a
// context that ends after an ordinary tool failure does not relabel it.
// A failure to start the tool returns a *toolNotStartedError.
func runWindowsCommand(ctx context.Context, cmd *exec.Cmd) error {
	cancel := cmd.Cancel
	killed := false
	cmd.Cancel = func() error {
		err := cancel()
		killed = err == nil
		return err
	}

	// Start and Wait are separate, instead of Run, so a start failure stays
	// distinguishable from an exit failure of a process that did run.
	if err := cmd.Start(); err != nil {
		return &toolNotStartedError{err: err}
	}
	err := cmd.Wait()
	if err == nil {
		return nil
	}
	ctxErr := ctx.Err()
	if ctxErr == nil || (!killed && !errors.Is(err, ctxErr)) {
		return err
	}
	if !errors.Is(err, ctxErr) {
		err = errors.Join(err, ctxErr)
	}
	if cause := context.Cause(ctx); !errors.Is(err, cause) {
		err = errors.Join(err, cause)
	}
	return err
}
