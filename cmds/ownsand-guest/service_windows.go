// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// The Windows guest image runs the guest helper as the auto-start
// LocalSystem service serviceName (see
// cmds/ownsand-agent/internal/imagebuild/windows_windows.go).
const serviceName = "ownsand-guest"

// serviceStopTimeout bounds the wait for the server after a stop request.
const serviceStopTimeout = 20 * time.Second

// Subcommands of the guest helper on Windows guests. The device agent runs
// them through the guest helper's own exec.
const (
	// subcommandFlushVolumes flushes the file system caches of every mounted
	// fixed volume, mounted at a drive letter or a folder, to the disk (the
	// Windows counterpart of `sync`).
	subcommandFlushVolumes = "flush-volumes"
)

func init() { platformMain = windowsMain }

func windowsMain(args []string) (int, bool) {
	if len(args) > 0 && args[0] == subcommandFlushVolumes {
		return runFlushVolumes(), true
	}
	isService, err := svc.IsWindowsService()
	if err != nil || !isService {
		return 0, false
	}
	return runService(args), true
}

// runService serves the GuestService as a Windows service until the
// Service Control Manager stops it. A server that ends by itself returns a
// service-specific exit code, so the restart-on-failure actions of the
// service apply.
func runService(args []string) int {
	stopDisk := serveWindowsDisk()
	defer stopDisk()
	h := &serviceHandler{args: args, reportStartupError: writeStartupEvent}
	if err := svc.Run(serviceName, h); err != nil {
		return 1
	}
	return h.code
}

// serviceStartWaitHint is the time that the Service Control Manager waits
// for a progress report while the helper starts. Execute renews it every
// serviceStartCheckpointInterval for as long as the startup lasts.
const (
	serviceStartWaitHint           = 30 * time.Second
	serviceStartCheckpointInterval = 10 * time.Second
)

type serviceHandler struct {
	args               []string
	code               int
	reportStartupError func(string) error
	// serve replaces runWithHooks in tests.
	serve func(ctx context.Context, args []string, openLog func(string) (logOutput, error), hooks runHooks) int
}

// Execute reports StartPending until the helper owns its listener and its
// state directory and is about to serve, and only then Running. A helper
// that fails to start ends the service with its exit status and never
// reports Running, so a client that waits for the running state (sc start,
// Start-Service) sees the failure instead of a service that is already
// gone. Every StartPending report accepts no control request, so the
// Service Control Manager can reject a stop request while the service
// starts, and the operator retries it once the service is Running, which
// accepts stop and shutdown. A stop or shutdown request that the handler
// already holds during the startup (for example one that a test injects)
// still ends the startup. A stop or shutdown request that is already
// pending when the helper ends wins
// over the helper's exit status: the service reports a normal stop and the
// process exits with status 0, so the restart-on-failure actions do not
// restart a service that the operator or the system stopped.
func (h *serviceHandler) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	checkpoint := uint32(1)
	pending := func() svc.Status {
		s := svc.Status{State: svc.StartPending, CheckPoint: checkpoint, WaitHint: uint32(serviceStartWaitHint.Milliseconds())}
		checkpoint++
		return s
	}
	status <- pending()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	var readyOnce sync.Once
	hooks := runHooks{
		ready: func() { readyOnce.Do(func() { close(ready) }) },
		// An Event Log failure never changes the exit status.
		invalidLogLevel: func(message string) { _ = h.reportStartupError(message) },
		// A flag parse failure reaches the Event Log the same way.
		invalidArguments: func(message string) { _ = h.reportStartupError(message) },
	}
	serve := h.serve
	if serve == nil {
		serve = func(ctx context.Context, args []string, openLog func(string) (logOutput, error), hooks runHooks) int {
			return runWithHooks(ctx, args, openLog, hooks)
		}
	}
	done := make(chan int, 1)
	go func() { done <- serve(ctx, h.args, h.openServiceLog, hooks) }()
	// The nil channel of a running service never fires.
	readyCh := (<-chan struct{})(ready)
	renew := time.NewTicker(serviceStartCheckpointInterval)
	defer renew.Stop()
	renewCh := renew.C
	for {
		select {
		case <-readyCh:
			readyCh, renewCh = nil, nil
			status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
		case <-renewCh:
			status <- pending()
		case code := <-done:
			h.code = code
			// Go picks a ready case at random, so a stop request that
			// arrived together with the helper's exit may not have been
			// received yet. Take it, or the failure code below would turn
			// an accepted stop into a failure that the service recovery
			// actions restart.
			if takePendingStop(requests, status) {
				// The accepted stop also decides the process exit status:
				// runService returns h.code after svc.Run succeeds.
				h.code = 0
				status <- svc.Status{State: svc.StopPending}
				return false, 0
			}
			if code != 0 {
				return true, uint32(code)
			}
			return false, 0
		case req := <-requests:
			switch req.Cmd {
			case svc.Interrogate:
				status <- req.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				cancel()
				select {
				case <-done:
				case <-time.After(serviceStopTimeout):
				}
				// An accepted stop ends the process with exit status 0,
				// whatever status the helper returned while it stopped:
				// a nonzero status would make the restart-on-failure
				// actions restart a service that the operator or the
				// system stopped.
				h.code = 0
				return false, 0
			}
		}
	}
}

// takePendingStop receives the control requests that are already queued,
// without blocking, and reports whether one of them is a stop or shutdown
// request. It echoes the status for an interrogate request, as the Execute
// loop does, and ignores other requests.
func takePendingStop(requests <-chan svc.ChangeRequest, status chan<- svc.Status) bool {
	for {
		select {
		case req := <-requests:
			switch req.Cmd {
			case svc.Interrogate:
				status <- req.CurrentStatus
			case svc.Stop, svc.Shutdown:
				return true
			}
		default:
			return false
		}
	}
}

// runFlushVolumes flushes every mounted fixed volume with FlushFileBuffers on
// the volume handle, which writes the cached data of all open files of the
// volume. It enumerates volumes by GUID, so a volume that has only a folder
// mount path (no drive letter) is flushed too, and a volume with several
// mount paths is flushed once. It needs administrator rights; the guest
// helper service runs as LocalSystem, and so do its execs.
func runFlushVolumes() int {
	return flushVolumes(windowsVolumeAPI{}, os.Stderr)
}

// windowsVolumeAPI is the volumeAPI of the Windows volume functions.
type windowsVolumeAPI struct{}

func (windowsVolumeAPI) enumerate() volumeEnumerator { return &windowsVolumeEnumerator{} }

func (windowsVolumeAPI) mountPaths(volumeGUIDPath string) ([]string, error) {
	name, err := windows.UTF16PtrFromString(volumeGUIDPath)
	if err != nil {
		return nil, err
	}
	return queryMountPaths(func(buf []uint16, n *uint32) error {
		err := windows.GetVolumePathNamesForVolumeName(name, &buf[0], uint32(len(buf)), n)
		if errors.Is(err, windows.ERROR_MORE_DATA) {
			return fmt.Errorf("%w: %w", errMoreData, err)
		}
		return err
	})
}

func (windowsVolumeAPI) driveType(root string) uint32 {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return windows.DRIVE_UNKNOWN
	}
	return windows.GetDriveType(p)
}

func (windowsVolumeAPI) flush(volumeDevicePath string) error {
	p, err := windows.UTF16PtrFromString(volumeDevicePath)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.FlushFileBuffers(h)
}

// windowsVolumeEnumerator is the FindFirstVolume and FindNextVolume
// enumeration. It starts at the first next call.
type windowsVolumeEnumerator struct {
	handle  windows.Handle
	started bool
	buf     [windowsMaxPath + 1]uint16
}

func (e *windowsVolumeEnumerator) next() (string, error) {
	var err error
	if !e.started {
		e.started = true
		e.handle, err = windows.FindFirstVolume(&e.buf[0], uint32(len(e.buf)))
		if err != nil {
			e.handle = 0
		}
	} else {
		err = windows.FindNextVolume(e.handle, &e.buf[0], uint32(len(e.buf)))
	}
	if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return "", io.EOF
	}
	if err != nil {
		return "", err
	}
	return windows.UTF16ToString(e.buf[:]), nil
}

func (e *windowsVolumeEnumerator) close() {
	if e.handle != 0 {
		windows.FindVolumeClose(e.handle)
		e.handle = 0
	}
}
