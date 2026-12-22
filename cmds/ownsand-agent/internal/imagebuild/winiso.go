// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
)

// This file holds the attach and detach logic of the Windows installation ISO
// without a build tag, so that unit tests exercise it on every host. Only the
// Windows build (winiso_windows.go) wires it to PowerShell.

// isoMountTimeout bounds the Mount-DiskImage step. The step runs on a context
// that the build cancellation does not reach: a canceled Mount-DiskImage may
// still attach the image after the process was killed, and the build would
// not know to detach it.
const isoMountTimeout = 2 * time.Minute

// isoSettleTimeout bounds the watch of the attach state after a mount command
// that ended without reporting a result, for example because it timed out. The
// killed command does not stop the attach, so one read of a detached image
// does not show that the image stays detached. The watch is not a guarantee:
// an attach that completes after it is not detected.
const isoSettleTimeout = 2 * time.Minute

// isoSettleInterval is the pause between the reads of that watch.
const isoSettleInterval = 2 * time.Second

// isoMountFailedExitCode is the exit code of isoMountScript when
// Mount-DiskImage reported an error itself, so the outcome of the mount is
// known. PowerShell ends a killed or interrupted command with another code.
const isoMountFailedExitCode = 3

// isoProbeTimeout bounds each re-read of the attach state while the build
// reconciles an ambiguous mount or detaches after a failure. These reads run
// on a fresh context, because the build context is often canceled already.
const isoProbeTimeout = 30 * time.Second

// isoDismountTimeout bounds each detach attempt.
const isoDismountTimeout = time.Minute

// Scripts of the three mount steps. Each reads the ISO path from the
// environment variable OWNSAND_ISO.
const (
	// isoQueryScript reads whether the ISO file is attached.
	isoQueryScript = `[pscustomobject]@{ attached = [bool](Get-DiskImage -ImagePath $env:OWNSAND_ISO).Attached } | ConvertTo-Json -Compress`
	// isoMountScript attaches the ISO read-only. It exits with
	// isoMountFailedExitCode when Mount-DiskImage reports an error.
	isoMountScript = `try { Mount-DiskImage -ImagePath $env:OWNSAND_ISO -StorageType ISO -Access ReadOnly | Out-Null } catch { [Console]::Error.WriteLine(($_ | Out-String)); exit 3 }`
	// isoVolumeScript reads the drive letter of the attached ISO.
	isoVolumeScript = `$v = @(Get-DiskImage -ImagePath $env:OWNSAND_ISO | Get-Volume | Where-Object { $_.DriveLetter } | Select-Object -First 1)
[pscustomobject]@{ letter = if ($v.Count -gt 0) { [string]$v[0].DriveLetter } else { '' } } | ConvertTo-Json -Compress`
	// isoDismountScript detaches the ISO.
	isoDismountScript = `Dismount-DiskImage -ImagePath $env:OWNSAND_ISO | Out-Null`
)

// isoRunner runs a PowerShell script with env added to the environment and
// returns its standard output. Production uses powershell; tests replace it.
type isoRunner func(ctx context.Context, script string, env ...string) ([]byte, error)

type isoLocker func(ctx context.Context, path string) (func(), error)

// isoSettle is how a build watches the attach state after a mount command that
// ended without reporting a result. Production uses isoSettleTimeout and
// isoSettleInterval; tests use shorter values.
type isoSettle struct {
	timeout, interval time.Duration
	logger            *slog.Logger
}

// reportedMountFailure tells whether err is the exit of isoMountScript after
// Mount-DiskImage reported an error.
func reportedMountFailure(err error) bool {
	var exit interface{ ExitCode() int }
	return errors.As(err, &exit) && exit.ExitCode() == isoMountFailedExitCode
}

// tail returns the last n bytes of s without surrounding space.
func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		s = "..." + s[len(s)-n:]
	}
	return s
}

// mountedISO is an ISO file attached as a CD-ROM volume. The build holds the
// lock of the ISO path from the attach until the attachment is released, so
// that two builds of the same ISO never share one attachment.
type mountedISO struct {
	path string
	// Root is the volume root, for example `E:\`.
	Root string
	// ours is set when the build attached the ISO, or may have attached it,
	// and must detach it. A successful dismount clears it; a failed one keeps
	// it, so a later dismount retries.
	ours bool
	// run runs the PowerShell steps: powershell in production, a fake in
	// tests, so they need no Windows image mount.
	run isoRunner
	// unlock releases the lock of the ISO path; it is nil once released.
	unlock func()
}

// releaseLock releases the lock of the ISO path, once.
func (m *mountedISO) releaseLock() {
	if m.unlock != nil {
		m.unlock()
		m.unlock = nil
	}
}

// queryAttached reads whether the ISO file is attached.
func (m *mountedISO) queryAttached(ctx context.Context) (bool, error) {
	out, err := m.run(ctx, isoQueryScript, "OWNSAND_ISO="+m.path)
	if err != nil {
		return false, err
	}
	var r struct {
		Attached *bool `json:"attached"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &r); err != nil || r.Attached == nil {
		return false, fmt.Errorf("unexpected attach state %q", tail(string(out), 256))
	}
	return *r.Attached, nil
}

// driveLetter reads the drive letter of the attached ISO.
func (m *mountedISO) driveLetter(ctx context.Context) (string, error) {
	out, err := m.run(ctx, isoVolumeScript, "OWNSAND_ISO="+m.path)
	if err != nil {
		return "", err
	}
	var r struct {
		Letter string `json:"letter"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &r); err != nil {
		return "", fmt.Errorf("unexpected output %q", tail(string(out), 256))
	}
	if len(r.Letter) != 1 || !(r.Letter[0] >= 'A' && r.Letter[0] <= 'Z' || r.Letter[0] >= 'a' && r.Letter[0] <= 'z') {
		return "", errors.New("the mounted ISO has no drive letter (is automount disabled?)")
	}
	return r.Letter, nil
}

// mountISOWith attaches the ISO read-only, or uses it where it is attached
// already, through run.
//
// The build owns the attachment (ours) from before the mount command is
// issued. When the mount command fails, the attach state is read again. When
// the command ended without reporting a result, the build watches the attach
// state as settle says, because the attach can still complete; see
// reconcileMount. When drive letter discovery fails, is canceled or reads a
// bad letter, or the ISO is attached after a failed mount command, the build
// detaches the ISO on a fresh bounded context. The error of such a failure
// joins the primary error with the error of the detach, if any. The caller
// receives the attachment, and the duty to release it, only after the drive
// letter is known.
func mountISOWith(ctx context.Context, path string, run isoRunner, lock isoLocker, settle isoSettle) (*mountedISO, error) {
	unlock, err := lock(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("imagebuild: wait for another build of the ISO: %w", err)
	}
	if err := ctx.Err(); err != nil {
		unlock()
		return nil, err
	}
	m := &mountedISO{path: path, run: run, unlock: unlock}

	attached, err := m.queryAttached(ctx)
	if err != nil {
		m.releaseLock()
		return nil, fmt.Errorf("imagebuild: read the attach state of the ISO: %w", err)
	}
	if !attached {
		// A build canceled during the attach-state query must not start the
		// mount: the mount command runs detached from cancellation, so it
		// would attach an ISO for a build that no longer exists.
		if err := ctx.Err(); err != nil {
			m.releaseLock()
			return nil, err
		}
		// Mark the attachment as ours before the command can attach it.
		m.ours = true
		mountCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), isoMountTimeout)
		_, err := run(mountCtx, isoMountScript, "OWNSAND_ISO="+path)
		// A command that ran into the timeout did not report a result,
		// whatever its exit code is.
		reported := mountCtx.Err() == nil && reportedMountFailure(err)
		cancel()
		if err != nil {
			err = fmt.Errorf("imagebuild: mount the ISO: %w", err)
			// The command may have attached the image before it failed, or
			// the attach may still be running when its outcome is unknown.
			var watch time.Duration
			if !reported {
				watch = settle.timeout
				settle.logger.Warn("the ISO mount ended without a result; watching the attach state", "iso", path, "watch", watch, "error", err)
			}
			m.reconcileMount(ctx, watch, settle.interval)
			switch {
			case reported:
			case m.ours:
				settle.logger.Warn("detaching the ISO after the mount ended without a result", "iso", path)
			default:
				settle.logger.Warn("the ISO stayed detached after the mount ended without a result", "iso", path, "watch", watch)
				err = errors.Join(err, fmt.Errorf("imagebuild: the ISO stayed detached for %s after the mount ended without a result; if it attaches later, run Dismount-DiskImage for %q before the next build", watch, path))
			}
			return nil, m.abort(err)
		}
	}

	letter, err := m.driveLetter(ctx)
	if err != nil {
		return nil, m.abort(fmt.Errorf("imagebuild: mount the ISO: %w", err))
	}
	m.Root = letter + `:\`
	return m, nil
}

// reconcileMount reads the attach state after a failed mount command until it
// shows an attached image or watch ends. A zero watch reads once. It clears
// m.ours only when the last read shows a detached image, so an attached image
// and an unknown state both lead to a detach. It runs on a context that the
// build cancellation does not reach.
//
// The reads cannot tell the attach of this build from an attach that another
// process made during the watch without the path lock.
func (m *mountedISO) reconcileMount(ctx context.Context, watch, interval time.Duration) {
	deadline := time.Now().Add(watch)
	for {
		probeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), isoProbeTimeout)
		attached, err := m.queryAttached(probeCtx)
		cancel()
		if err == nil && attached {
			return
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if err == nil {
				m.ours = false
			}
			return
		}
		time.Sleep(min(interval, remaining))
	}
}

// abort detaches an ISO that the build owns after a failed mount, on a fresh
// bounded context, releases the path lock and returns primary joined with the
// detach error. The caller has no mountedISO to retry the detach, so a failed
// detach is part of the returned error.
func (m *mountedISO) abort(primary error) error {
	ctx, cancel := context.WithTimeout(context.Background(), isoDismountTimeout)
	defer cancel()
	cleanupErr := m.dismount(ctx)
	m.releaseLock()
	if cleanupErr != nil {
		return errors.Join(primary, fmt.Errorf("imagebuild: detach the ISO after the failure: %w", cleanupErr))
	}
	return primary
}

// dismount detaches an ISO that the build attached. It clears m.ours only
// when the detach succeeded, so a dismount that failed, for example with a
// canceled context, can run again. The path lock is released once the build
// owns no attachment any more.
func (m *mountedISO) dismount(ctx context.Context) error {
	if !m.ours {
		m.releaseLock()
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, isoDismountTimeout)
	defer cancel()
	if _, err := m.run(ctx, isoDismountScript, "OWNSAND_ISO="+m.path); err != nil {
		return err
	}
	m.ours = false
	m.releaseLock()
	return nil
}

// release dismounts the ISO and logs a failure without failing the build: an
// attached ISO leaks a volume only, and the caller may call release again.
func (m *mountedISO) release(ctx context.Context, logger *slog.Logger) {
	if err := m.dismount(ctx); err != nil {
		logger.Warn("dismount the ISO failed", "error", err)
	}
}

// finish makes the final detach attempt and releases the lock even if it fails.
func (m *mountedISO) finish(logger *slog.Logger) {
	defer m.releaseLock()
	m.release(context.Background(), logger)
}

// isoLockKey normalizes path: Windows file names are case-insensitive.
func isoLockKey(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return strings.ToLower(filepath.Clean(path))
}

// checkWindowsISOFile requires that the --iso path names a regular file, and
// follows symbolic links like the mount does. A path that cannot be read keeps
// its filesystem error; a directory or another nonregular file gets its own
// message, so that the operator can tell the two apart. The build runs it
// before it clears staging or attaches the ISO.
func checkWindowsISOFile(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("imagebuild: cannot read the --iso file %q: %w", path, err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("imagebuild: --iso %q must be a regular file", path)
	}
	return nil
}

// protectWindowsStagingInputs refuses a build whose --iso or --guest-binary
// path uses the staging directory build, because the build clears staging
// before it reads either input. Publication also replaces the installed image
// directory dir and removes its backup, and install and recovery remove the
// recovery directory that holds an invalid image, so an --iso or a
// --guest-binary helper inside any of them would be deleted by a successful
// build and is refused too. iso is the absolute ISO path.
func protectWindowsStagingInputs(dir, build, iso, guestBinary string) error {
	replaced := []string{dir, images.OldDir(dir), images.InvalidDir(dir)}
	return protectStagingInputs(build, stagingInput{flag: "--iso", path: iso, replaced: replaced}, stagingInput{flag: "--guest-binary", path: guestBinary, replaced: replaced})
}
