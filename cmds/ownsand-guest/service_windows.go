// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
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

type serviceHandler struct {
	args               []string
	code               int
	reportStartupError func(string) error
}

func (h *serviceHandler) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- run(ctx, h.args, h.openServiceLog) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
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
	if err := flushFixedVolumes(listVolumes, flushVolume); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func listVolumes() (volumes []guestVolume, err error) {
	var name [windows.MAX_PATH]uint16
	search, err := windows.FindFirstVolume(&name[0], uint32(len(name)))
	if err != nil {
		return nil, fmt.Errorf("find first volume: %w", err)
	}
	defer func() {
		if closeErr := windows.FindVolumeClose(search); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close volume search: %w", closeErr))
		}
	}()

	for {
		// GetDriveType expects the trailing backslash on the volume GUID path.
		volumes = append(volumes, guestVolume{
			guidPath: windows.UTF16ToString(name[:]),
			fixed:    windows.GetDriveType(&name[0]) == windows.DRIVE_FIXED,
		})
		err := windows.FindNextVolume(search, &name[0], uint32(len(name)))
		if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
			return volumes, nil
		}
		if err != nil {
			return volumes, fmt.Errorf("find next volume: %w", err)
		}
	}
}

func flushVolume(devicePath string) error {
	p, err := windows.UTF16PtrFromString(devicePath)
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
