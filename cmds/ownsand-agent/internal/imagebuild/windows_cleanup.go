// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// ErrSetupCleanup marks a Windows build that could not confirm that the
// guest removed its setup files. The build returns it before it writes the
// image metadata or installs the image.
var ErrSetupCleanup = errors.New("imagebuild: Windows setup cleanup unconfirmed")

// Exit codes of the cmd.exe probe. A guest command that ends with any other
// code, or without a result, is a lookup failure: cmd.exe could not answer.
const (
	setupProbeAbsent  int64 = 0
	setupProbePresent int64 = 10
)

// setupCleanupPoll is the delay between two probes of one setup file.
const setupCleanupPoll = 2 * time.Second

// errSetupCleanupTimer is the cause of the cleanup deadline. It tells the
// cleanup's own expiry apart from an earlier build deadline or cancellation.
var errSetupCleanupTimer = errors.New("setup cleanup timer expired")

// setupCleanupTargets names the guest files that Windows setup leaves behind
// unless its cleanup ran to the end. The paths are literal: a %WINDIR% that
// the guest helper's environment lacks would expand to a path that never
// exists and report a false absence.
type setupCleanupTargets struct {
	// Script deletes itself as its last command; the build only waits for it.
	Script string
	// Answers hold the administrator password; the build removes them.
	Answers []string
}

var windowsSetupCleanupTargets = setupCleanupTargets{
	Script: `C:\Windows\Setup\Scripts\SetupComplete.cmd`,
	Answers: []string{
		`C:\Windows\Panther\unattend.xml`,
		`C:\Windows\Panther\Unattend\unattend.xml`,
	},
}

// guestExec runs one command in the guest and returns its exit code.
type guestExec func(ctx context.Context, command []string) (int64, error)

// setupProbeCommand exits with setupProbePresent when path exists and with
// setupProbeAbsent when it does not. The command reads only the file's name,
// never its contents.
func setupProbeCommand(path string) []string {
	return []string{`C:\Windows\System32\cmd.exe`, "/c",
		fmt.Sprintf("if exist %s (exit /b %d) else (exit /b %d)", path, setupProbePresent, setupProbeAbsent)}
}

// setupRemoveCommand deletes path. Its exit code is not evidence: a held or
// protected file fails the delete, and the probe that follows decides.
func setupRemoveCommand(path string) []string {
	return []string{`C:\Windows\System32\cmd.exe`, "/c", fmt.Sprintf("del /f /q %s 2>nul", path)}
}

// cleanupSetupFiles runs after the provisioning commands and before the
// shutdown. It waits for SetupComplete.cmd to delete itself, removes the
// answer files that remain and verifies that all of them are absent. A file
// that is already absent passes. One deadline of timeout, bounded by ctx,
// covers the whole step. Failures wrap ErrSetupCleanup, name the phase and
// the path and never include file contents.
func cleanupSetupFiles(ctx context.Context, logger *slog.Logger, run guestExec, targets setupCleanupTargets, timeout, poll time.Duration) error {
	cctx, cancel := context.WithTimeoutCause(ctx, timeout, errSetupCleanupTimer)
	defer cancel()
	// deadline is the earlier of the cleanup timeout and the deadline of ctx.
	deadline, _ := cctx.Deadline()
	parentDeadline, hasParentDeadline := ctx.Deadline()
	// A context timer can lag behind the clock, so a check of Err alone lets a
	// command start, or an answer count, at the instant of the deadline. The
	// boundary itself is expired.
	reached := func(limit time.Time) bool { return !time.Now().Before(limit) }
	// expired returns why no command may start or confirm now, or nil.
	expired := func() error {
		if err := cctx.Err(); err != nil {
			return err
		}
		if reached(deadline) {
			return context.DeadlineExceeded
		}
		return nil
	}
	fail := func(phase, path string, err error) error {
		// Read the cause once, and before the state of ctx. The cleanup timer
		// can fire while this function runs: with a second read of cctx, a
		// timer that fired in between matched no case, and the error lost its
		// timeout message. A cause that ctx gave to cctx implies that ctx.Err
		// reports the end below.
		cause := context.Cause(cctx)
		parentEnded := ctx.Err() != nil || (hasParentDeadline && reached(parentDeadline))
		switch {
		case errors.Is(cause, errSetupCleanupTimer):
			err = fmt.Errorf("no confirmation within %v: %w", timeout, errors.Join(cctx.Err(), err))
		case parentEnded:
			ctxErr := ctx.Err()
			if ctxErr == nil {
				// The parent deadline came before its timer fired.
				ctxErr = context.DeadlineExceeded
			}
			err = fmt.Errorf("the build ended: %w", errors.Join(ctxErr, err))
		case cause == nil && reached(deadline):
			// The cleanup deadline came before its timer fired.
			err = fmt.Errorf("no confirmation within %v: %w", timeout, errors.Join(context.DeadlineExceeded, err))
		}
		return fmt.Errorf("%w: %s %s: %w", ErrSetupCleanup, phase, path, err)
	}
	// guarded runs one guest command unless the deadline has come or the
	// context has ended: a command that starts at the boundary could delete a
	// file or answer after the cleanup is over. started is false when the
	// guard stopped the command.
	guarded := func(phase, path string, command []string) (code int64, started bool, err error) {
		if err := expired(); err != nil {
			return 0, false, fail(phase, path, fmt.Errorf("the guest command did not start after the deadline: %w", err))
		}
		code, err = run(cctx, command)
		return code, true, err
	}
	// probe returns whether path exists; a guest failure is a lookup failure.
	probe := func(phase, path string) (bool, error) {
		code, started, err := guarded(phase, path, setupProbeCommand(path))
		switch {
		case !started:
			return false, err
		case err != nil:
			return false, fail(phase, path, fmt.Errorf("look up the file: %w", err))
		case code == setupProbePresent:
			// A late "present" needs no check: the caller's sleep fails at once.
			return true, nil
		case code == setupProbeAbsent && expired() != nil:
			// An absence that arrives at or after the cleanup deadline, an
			// earlier build deadline or a cancellation is not confirmation.
			return false, fail(phase, path, fmt.Errorf("the lookup answered after the deadline (exit code %d)", code))
		case code == setupProbeAbsent:
			return false, nil
		}
		return false, fail(phase, path, fmt.Errorf("the lookup exited with %d", code))
	}
	sleep := func(phase, path string, stillPresent error) error {
		timer := time.NewTimer(poll)
		defer timer.Stop()
		select {
		case <-cctx.Done():
			return fail(phase, path, errors.Join(context.Cause(cctx), stillPresent))
		case <-timer.C:
			// The poll timer and the deadline can come at the same instant.
			if err := expired(); err != nil {
				return fail(phase, path, errors.Join(err, stillPresent))
			}
			return nil
		}
	}

	const waitPhase = "wait for the setup script to delete itself"
	still := errors.New("the file is still present")
	for {
		present, err := probe(waitPhase, targets.Script)
		if err != nil {
			return err
		}
		if !present {
			break
		}
		logger.Debug("the setup script is still present", "path", targets.Script)
		if err := sleep(waitPhase, targets.Script, still); err != nil {
			return err
		}
	}
	const removePhase = "remove the answer file"
	for _, path := range targets.Answers {
		for {
			present, err := probe(removePhase, path)
			if err != nil {
				return err
			}
			if !present {
				break
			}
			code, started, err := guarded(removePhase, path, setupRemoveCommand(path))
			if !started {
				return err
			}
			if err != nil {
				return fail(removePhase, path, fmt.Errorf("delete the file: %w", err))
			}
			logger.Debug("removed an answer file", "path", path, "exit_code", code)
			// Verify at once: a delete that worked needs no wait.
			present, err = probe(removePhase, path)
			if err != nil {
				return err
			}
			if !present {
				break
			}
			if err := sleep(removePhase, path, errors.New("the file cannot be removed")); err != nil {
				return err
			}
		}
	}
	logger.Info("Windows setup files are gone", "script", targets.Script, "answer_files", len(targets.Answers))
	return nil
}
