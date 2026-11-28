// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

const setupCompletePath = `Setup\Scripts\SetupComplete.cmd`

var setupAnswerPaths = [...]string{`Panther\unattend.xml`, `Panther\Unattend\unattend.xml`}

type windowsGuestCommand func(context.Context, []string) (int64, error)

func finishWindowsBuild(ctx context.Context, logger *slog.Logger, run windowsGuestCommand, waitExit func(context.Context, time.Duration) error, publish func() error) error {
	logger.Info("checking Windows setup cleanup")
	if err := cleanWindowsSetup(ctx, run); err != nil {
		return err
	}
	logger.Info("Windows setup cleanup confirmed")
	logger.Info("shutting the guest down")
	if _, err := run(ctx, shutdownCommand); err != nil {
		// The guest can end before the exec reports its exit.
		logger.Debug("shutdown exec ended without a result", "error", err)
	}
	if err := waitExit(ctx, shutdownTimeout); err != nil {
		return err
	}
	logger.Info("Windows image build VM exit confirmed")
	return publish()
}

func cleanWindowsSetup(ctx context.Context, run windowsGuestCommand) error {
	ctx, cancel := context.WithTimeout(ctx, provisionTimeout)
	defer cancel()

	for {
		absent, err := checkWindowsSetupPath(ctx, run, setupCompletePath, false)
		if err != nil {
			return fmt.Errorf("imagebuild: Windows setup cleanup: wait for %%WINDIR%%\\%s: %w", setupCompletePath, err)
		}
		if absent {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("imagebuild: Windows setup cleanup: wait for %%WINDIR%%\\%s: %w", setupCompletePath, ctx.Err())
		case <-time.After(time.Second):
		}
	}
	for _, path := range setupAnswerPaths {
		if _, err := checkWindowsSetupPath(ctx, run, path, true); err != nil {
			return fmt.Errorf("imagebuild: Windows setup cleanup: remove and verify %%WINDIR%%\\%s: %w", path, err)
		}
	}
	return nil
}

// These exit codes are part of the guest cleanup command below.
const (
	setupPathAbsent             = 0
	setupPathPresent            = 2
	setupPathLookupFailed       = 3
	setupPathRemovalFailed      = 4
	setupPathVerificationFailed = 5
)

// File.GetAttributes reports lookup errors that existence predicates can hide.
// The command checks the file again even if deletion reports an error, since
// a path that disappeared in the meantime satisfies cleanup.
const setupCleanupScript = `
$ErrorActionPreference = 'Stop'
try {
    if (-not [IO.Path]::IsPathRooted($env:WINDIR)) { exit 3 }
    $path = [IO.Path]::Combine($env:WINDIR, '%s')
} catch { exit 3 }
function Get-SetupAttributes {
    try {
        [IO.File]::GetAttributes($path)
    } catch {
        $cause = $_.Exception.GetBaseException()
        if ($cause -isnot [IO.FileNotFoundException] -and $cause -isnot [IO.DirectoryNotFoundException]) { throw }
    }
}
try { $attributes = Get-SetupAttributes } catch { exit 3 }
if ($null -eq $attributes) { exit 0 }
if (-not $%t) { exit 2 }
if ($attributes -band [IO.FileAttributes]::Directory) { exit 4 }
try { Remove-Item -LiteralPath $path -Force -ErrorAction Stop } catch {}
try { $attributes = Get-SetupAttributes } catch { exit 5 }
if ($null -eq $attributes) { exit 0 }
exit 4
`

func checkWindowsSetupPath(ctx context.Context, run windowsGuestCommand, path string, remove bool) (absent bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	command := []string{
		`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-NonInteractive", "-Command",
		fmt.Sprintf(setupCleanupScript, path, remove),
	}
	code, err := run(ctx, command)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err != nil {
		// Guest command errors can contain guest-supplied text. Report the
		// phase and path without forwarding the command result.
		return false, errors.New("guest command did not return a result")
	}
	switch code {
	case setupPathAbsent:
		return true, nil
	case setupPathPresent:
		if !remove {
			return false, nil
		}
		fallthrough
	case setupPathRemovalFailed:
		return false, errors.New("path remains after removal attempt")
	case setupPathLookupFailed:
		return false, errors.New("path lookup failed")
	case setupPathVerificationFailed:
		return false, errors.New("path lookup after removal failed")
	default:
		return false, fmt.Errorf("guest cleanup command exited with %d", code)
	}
}
