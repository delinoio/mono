// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/service"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

func windowsLauncherDirectory() (string, error) {
	programFiles, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(programFiles, "OwnSand Agent"), nil
}

func launcherPath(dir string) string { return filepath.Join(dir, "ownsand-service.exe") }

func servicePayloads(dir string) service.Payloads {
	return service.Payloads{Dir: dir, Write: store.WriteFileAtomic}
}

// launcherOps are the launcher actions that tests replace to simulate
// preparation and process start failures. Production uses windowsLauncherOps.
type launcherOps struct {
	directory func() (string, error)
	prepare   func(dir string, warn func(message string, err error)) (service.Payload, error)
	fileInfo  func(path string) (fs.FileInfo, error)
	run       func(ctx context.Context, exe string, args []string, logFile *os.File) (int, error)
}

func windowsLauncherOps() launcherOps {
	return launcherOps{
		directory: windowsLauncherDirectory,
		prepare: func(dir string, warn func(message string, err error)) (service.Payload, error) {
			return servicePayloads(dir).Prepare(warn)
		},
		fileInfo: payloadFileInfo,
		run:      runPayloadProcess,
	}
}

func runServiceLauncher(cfg config.Config, args []string, stderr io.Writer) int {
	isService, err := svc.IsWindowsService()
	if err != nil || !isService {
		fmt.Fprintln(stderr, "ownsand-agent: only the service control manager can start the launcher")
		return exitUsage
	}
	return runServiceLauncherWith(cfg, args, svc.Run, writeStartupEvent)
}

// runServiceLauncherWith reports Running only after the launcher recovered and
// inspected the payload and created its job-bound payload process. A failure
// before that ends the service with the service-specific exit status and its
// diagnostic, without Running.
func runServiceLauncherWith(cfg config.Config, args []string, dispatch func(string, svc.Handler) error, reportStartupError func(string) error) int {
	return runServiceLauncherWithOps(cfg, args, dispatch, reportStartupError, windowsLauncherOps())
}

// launcherStartupFailure describes a fatal launcher error for the Event Log.
// It names the failed operation and keeps configured paths and unrecognized
// error text out of the event, like the service log setup diagnostic.
func launcherStartupFailure(operation string, err error) string {
	return serviceLogFailure("could not "+operation, err)
}

// runServiceLauncherWithOps is runServiceLauncherWith with replaceable launcher
// actions. A startup failure logs its structured diagnostic and, when the
// service log is unavailable, attempts one Event Log entry under the failed
// operation. Event Log failures leave the service exit status unchanged.
func runServiceLauncherWithOps(cfg config.Config, args []string, dispatch func(string, svc.Handler) error, reportStartupError func(string) error, ops launcherOps) int {
	return runUnderServiceManagerWithReadiness(cfg, nil, dispatch, reportStartupError, func(ctx context.Context, cfg config.Config, logFile *os.File) (int, bool) {
		logger := newLogger(cfg)
		payloadStarted := false
		previousReady, _ := ctx.Value(serviceReadyKey{}).(func())
		ctx = context.WithValue(ctx, serviceReadyKey{}, func() {
			payloadStarted = true
			if previousReady != nil {
				previousReady()
			}
		})
		reportFailure := func(operation string, err error) (int, bool) {
			logger.Error(operation, "error", err)
			if logFile == nil && !payloadStarted {
				// Reporting is best effort. SCM still receives the service
				// exit status and keeps the recovery actions.
				_ = reportStartupError(launcherStartupFailure(operation, err))
			}
			return exitError, false
		}
		dir, err := ops.directory()
		if err != nil {
			return reportFailure("find the service launcher directory", err)
		}
		payload, err := ops.prepare(dir, func(message string, err error) {
			logger.Warn(message, "error", err)
		})
		if err != nil {
			return reportFailure("recover the service payload", err)
		}
		started, err := ops.fileInfo(payload.Path)
		if err != nil {
			return reportFailure("inspect the service payload", err)
		}
		code, err := ops.run(ctx, payload.Path, append([]string{"run"}, args...), logFile)
		if err != nil {
			return reportFailure("run the service payload", err)
		}
		if code != exitOK || ctx.Err() != nil {
			return code, false
		}
		current, err := ops.fileInfo(payload.Path)
		if err != nil {
			return reportFailure("read the published service payload", err)
		}
		return code, !os.SameFile(started, current)
	}, true)
}

// Capture the identity through a handle. Stat on the path can defer reading
// the identity until SameFile compares it, after the updater has renamed it.
func payloadFileInfo(path string) (fs.FileInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.Stat()
}

func createLauncherDirectory(dir string) error {
	return service.CreateLauncherDirectory(dir)
}

func lockWindowsLauncher() (string, func(), error) {
	dir, err := windowsLauncherDirectory()
	if err != nil {
		return "", nil, err
	}
	if err := createLauncherDirectory(dir); err != nil {
		return "", nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "setup.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", nil, err
	}
	var overlapped windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(lock.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped); err != nil {
		lock.Close()
		return "", nil, fmt.Errorf("lock service setup: %w", err)
	}
	return dir, func() { _ = lock.Close() }, nil
}

func prepareWindowsLauncher(dir, source string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("read the trusted service executable: %w", err)
	}
	if err := servicePayloads(dir).Initialize(data); err != nil {
		return err
	}
	return store.WriteFileAtomic(launcherPath(dir), data, 0o700)
}

func prepareNewWindowsService(m *mgr.Mgr, dir, source string) error {
	s, err := m.OpenService(service.Name)
	switch {
	case err == nil:
		s.Close()
		return errors.New("the ownsand-agent service already exists")
	case !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST):
		return err
	default:
		return prepareWindowsLauncher(dir, source)
	}
}

func serviceLauncherSetup(stdout, stderr io.Writer) int {
	if err := configureWindowsLauncher(); err != nil {
		slog.New(slog.NewJSONHandler(stderr, nil)).Error("service launcher setup failed", "error", err)
		fmt.Fprintln(stderr, "ownsand-agent:", err)
		return exitError
	}
	fmt.Fprintln(stdout, "Prepared the Windows service launcher.")
	return exitOK
}

func configureWindowsLauncher() error {
	source, err := os.Executable()
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect to the service manager (run as administrator): %w", err)
	}
	defer m.Disconnect()
	dir, unlock, err := lockWindowsLauncher()
	if err != nil {
		return err
	}
	defer unlock()
	return prepareNewWindowsService(m, dir, source)
}
