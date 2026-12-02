// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"fmt"
	"os"
	"strings"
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
	// subcommandFlushVolumes flushes the file system caches of every fixed
	// volume to the disk (the Windows counterpart of `sync`).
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
// gone. The service accepts no control request until it is running, but it
// still ends a startup that a stop or shutdown request interrupts.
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
				case h.code = <-done:
				case <-time.After(serviceStopTimeout):
				}
				return false, 0
			}
		}
	}
}

// runFlushVolumes flushes every fixed volume with FlushFileBuffers on the
// volume handle, which writes the cached data of all open files of the
// volume. It needs administrator rights; the guest helper service runs as
// LocalSystem, and so do its execs.
func runFlushVolumes() int {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ownsand-guest: list volumes:", err)
		return 1
	}
	failed := 0
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		rootp, err := windows.UTF16PtrFromString(root)
		if err != nil || windows.GetDriveType(rootp) != windows.DRIVE_FIXED {
			continue
		}
		if err := flushVolume(strings.TrimSuffix(root, `\`)); err != nil {
			fmt.Fprintf(os.Stderr, "ownsand-guest: flush %s: %v\n", root, err)
			failed++
		}
	}
	if failed > 0 {
		return 1
	}
	return 0
}

func flushVolume(drive string) error {
	p, err := windows.UTF16PtrFromString(`\\.\` + drive)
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
