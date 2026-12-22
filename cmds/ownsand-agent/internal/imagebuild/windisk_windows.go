// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio/vhd"
	"golang.org/x/sys/windows"
)

// Partition layout of the Windows image disk (GPT): the EFI system
// partition, the Microsoft reserved partition and the Windows partition,
// last and without a recovery partition behind it, so a guest extends C:
// into a grown disk.
const (
	efiPartitionMiB = 260
	msrPartitionMiB = 16

	driveLetterMutexName   = `Global\Delino.OwnSand.ImageBuild.DriveLetters`
	driveLetterMutexWaitMS = 50

	// defaultDiskpartShutdownInterval is how long the drive-letter mutex stays
	// held after the DiskPart process returns.
	defaultDiskpartShutdownInterval = 15 * time.Second
)

// diskpartShutdownInterval is a variable only so tests can shorten it.
var diskpartShutdownInterval = defaultDiskpartShutdownInterval

// diskpartShutdownWait blocks for the shutdown interval while the drive-letter
// mutex stays held. It is a variable only as a test seam: a fixture replaces it
// with a gate it controls, so it can observe a competing attempt while the first
// operation is provably still inside the interval instead of racing real
// sleeps. Production code never reassigns it; remove the seam if the shutdown
// wait moves behind an injectable clock.
var diskpartShutdownWait = time.Sleep

// waitForDriveLetterMutex makes one bounded wait for the drive-letter mutex. It
// is a variable only as a test seam: a fixture wraps it to observe that a waiter
// found the mutex held, instead of inferring contention from elapsed time.
// Production code never reassigns it; remove the seam if the mutex gets its own
// contention hook.
var waitForDriveLetterMutex = windows.WaitForSingleObject

// attachedDisk is the new image VHDX attached to the host with two drive
// letters: System (the EFI system partition) and Windows.
type attachedDisk struct {
	handle  syscall.Handle
	number  int
	System  string // for example "S:"
	Windows string // for example "W:"
}

// createVHDX creates a dynamic VHDX of size bytes.
func createVHDX(path string, size int64) error {
	h, err := vhd.CreateVirtualDisk(path, vhd.VirtualDiskAccessNone, vhd.CreateVirtualDiskFlagNone,
		&vhd.CreateVirtualDiskParameters{Version: 2, Version2: vhd.CreateVersion2{MaximumSize: uint64(size)}})
	if err != nil {
		return fmt.Errorf("imagebuild: create %s: %w", path, err)
	}
	return syscall.CloseHandle(h)
}

// attachVHDX attaches the VHDX to the host without drive letters. The
// attachment ends when the handle closes, so a crashed build leaves no
// attached disk.
func attachVHDX(path string) (*attachedDisk, error) {
	h, err := vhd.OpenVirtualDiskWithParameters(path, vhd.VirtualDiskAccessNone, vhd.OpenVirtualDiskFlagNone,
		&vhd.OpenVirtualDiskParameters{Version: 2})
	if err != nil {
		return nil, fmt.Errorf("imagebuild: open %s: %w", path, err)
	}
	if err := vhd.AttachVirtualDisk(h, vhd.AttachVirtualDiskFlagNoDriveLetter, &vhd.AttachVirtualDiskParameters{Version: 2}); err != nil {
		syscall.CloseHandle(h)
		return nil, fmt.Errorf("imagebuild: attach %s: %w", path, err)
	}
	phys, err := vhd.GetVirtualDiskPhysicalPath(h)
	if err == nil {
		d := &attachedDisk{handle: h}
		num, ok := strings.CutPrefix(phys, `\\.\PhysicalDrive`)
		if d.number, err = strconv.Atoi(num); ok && err == nil {
			return d, nil
		}
		err = fmt.Errorf("unexpected physical path %q", phys)
	}
	_ = vhd.DetachVirtualDisk(h)
	syscall.CloseHandle(h)
	return nil, fmt.Errorf("imagebuild: find the attached disk: %w", err)
}

// detach detaches the disk and closes its handle.
func (d *attachedDisk) detach() error {
	if d.handle == 0 {
		return nil
	}
	err := vhd.DetachVirtualDisk(d.handle)
	syscall.CloseHandle(d.handle)
	d.handle = 0
	return err
}

// withDriveLetterMutex serializes drive-letter selection and assignment
// across builder processes, including those in different Windows sessions.
func withDriveLetterMutex(ctx context.Context, name string, partition func() error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	mutexName, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	// Grant SYNCHRONIZE and MUTEX_MODIFY_STATE to SYSTEM, administrators,
	// and the object owner so elevated builders can share the mutex.
	descriptor, err := windows.SecurityDescriptorFromString("D:(A;;0x00100001;;;SY)(A;;0x00100001;;;BA)(A;;0x00100001;;;OW)")
	if err != nil {
		return fmt.Errorf("imagebuild: create the drive-letter mutex security descriptor: %w", err)
	}
	attrs := windows.SecurityAttributes{SecurityDescriptor: descriptor}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	mutex, err := windows.CreateMutexEx(&attrs, mutexName, 0, windows.SYNCHRONIZE|windows.MUTEX_MODIFY_STATE)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return fmt.Errorf("imagebuild: open the drive-letter mutex: %w", err)
	}
	defer windows.CloseHandle(mutex)

	// Windows assigns mutex ownership to the thread that waited on it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for ctx.Err() == nil {
		result, waitErr := waitForDriveLetterMutex(mutex, driveLetterMutexWaitMS)
		if waitErr != nil {
			return fmt.Errorf("imagebuild: wait for the drive-letter mutex: %w", waitErr)
		}
		switch result {
		case windows.WAIT_OBJECT_0, windows.WAIT_ABANDONED:
			// Partitioning reads a fresh mask even if the previous owner exited.
			defer func() {
				if releaseErr := windows.ReleaseMutex(mutex); releaseErr != nil {
					err = errors.Join(err, fmt.Errorf("imagebuild: release the drive-letter mutex: %w", releaseErr))
				}
			}()
			if err := ctx.Err(); err != nil {
				return err
			}
			return partition()
		case uint32(windows.WAIT_TIMEOUT):
			continue
		default:
			return fmt.Errorf("imagebuild: unexpected drive-letter mutex wait result %#x", result)
		}
	}
	return ctx.Err()
}

// freeDriveLetters returns n unused drive letters, from Z downwards.
func freeDriveLetters(mask uint32, n int) ([]string, error) {
	var out []string
	for c := 'Z'; c >= 'D' && len(out) < n; c-- {
		if mask&(1<<(c-'A')) == 0 {
			out = append(out, string(c)+":")
		}
	}
	if len(out) < n {
		return nil, errors.New("imagebuild: no free drive letters for the image partitions")
	}
	return out, nil
}

// diskpartScript returns the script that partitions disk number as GPT
// and assigns the drive letters (each like "S", without the colon).
func diskpartScript(number int, system, win string) string {
	return strings.Join([]string{
		fmt.Sprintf("select disk %d", number),
		"clean",
		"convert gpt",
		fmt.Sprintf("create partition efi size=%d", efiPartitionMiB),
		`format quick fs=fat32 label="System"`,
		"assign letter=" + system,
		fmt.Sprintf("create partition msr size=%d", msrPartitionMiB),
		"create partition primary",
		`format quick fs=ntfs label="Windows"`,
		"assign letter=" + win,
		"exit",
	}, "\r\n") + "\r\n"
}

// partition partitions the attached disk and mounts its two volumes.
func (d *attachedDisk) partition(ctx context.Context, scratch string) error {
	return d.partitionWith(ctx, scratch, driveLetterMutexName, windows.GetLogicalDrives, runToolStarted)
}

// startedToolRunner runs a Windows tool and also reports whether the tool
// process started. A start failure and a context that ends before the start
// return started == false; a tool that started and then exited with a nonzero
// code or was canceled returns started == true.
type startedToolRunner func(ctx context.Context, name string, args ...string) (out string, started bool, err error)

func (d *attachedDisk) partitionWith(ctx context.Context, scratch, mutexName string, readMask func() (uint32, error), run startedToolRunner) error {
	return withDriveLetterMutex(ctx, mutexName, func() error {
		mask, err := readMask()
		if err != nil {
			return err
		}
		letters, err := freeDriveLetters(mask, 2)
		if err != nil {
			return err
		}
		d.System, d.Windows = letters[0], letters[1]
		script := filepath.Join(scratch, "diskpart.txt")
		if err := os.WriteFile(script, []byte(diskpartScript(d.number, d.System[:1], d.Windows[:1])), 0o600); err != nil {
			return err
		}
		defer os.Remove(script)
		out, started, err := run(ctx, "diskpart.exe", "/s", script)
		// DiskPart's virtual disk service can keep running after the process
		// returns, so the next build must not start DiskPart or read the mask
		// until it has shut down. The wait ignores ctx on purpose: it keeps the
		// mutex held for the full interval, also after a nonzero exit or
		// cancellation of a started process. When the process never started
		// (a start failure or a context that ended first), the virtual disk
		// service has not run on behalf of this build, so the mutex is released
		// without the wait.
		if started {
			diskpartShutdownWait(diskpartShutdownInterval)
		}
		if err != nil {
			return fmt.Errorf("imagebuild: partition the image disk: %w: %s", err, out)
		}
		return nil
	})
}

// runTool runs a Windows tool and returns the end of its output.
func runTool(ctx context.Context, name string, args ...string) (string, error) {
	out, _, err := runToolStarted(ctx, name, args...)
	return out, err
}

// runToolStarted runs a Windows tool and returns the end of its output and
// whether the process started. exec.Cmd sets Process only after a successful
// start, so it stays nil when the start fails or the context ended first.
func runToolStarted(ctx context.Context, name string, args ...string) (string, bool, error) {
	cmd := exec.CommandContext(ctx, filepath.Join(os.Getenv("SystemRoot"), "System32", name), args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := runWindowsCommand(ctx, cmd)
	return tail(out.String(), 4096), cmd.Process != nil, err
}
