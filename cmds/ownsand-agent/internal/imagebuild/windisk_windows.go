// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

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

	// defaultDiskpartShutdownInterval is how long the drive-letter lock stays
	// held after the DiskPart process returns.
	defaultDiskpartShutdownInterval = 15 * time.Second
)

// diskpartShutdownInterval is a variable only so tests can shorten it.
var diskpartShutdownInterval = defaultDiskpartShutdownInterval

// diskpartShutdownWait blocks for the shutdown interval while the drive-letter
// lock stays held. It is a variable only as a test seam: a fixture replaces it
// with a gate it controls, so it can observe a competing attempt while the first
// operation is provably still inside the interval instead of racing real
// sleeps. Production code never reassigns it; remove the seam if the shutdown
// wait moves behind an injectable clock.
var diskpartShutdownWait = time.Sleep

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
func (d *attachedDisk) partition(ctx context.Context, scratch string, logger *slog.Logger) error {
	lock := func(ctx context.Context) (func() error, error) {
		dir, err := imageBuildLockDirectory()
		if err != nil {
			return nil, err
		}
		return lockDriveLetters(ctx, dir, logger)
	}
	return d.partitionWith(ctx, scratch, lock, windows.GetLogicalDrives, runToolStarted)
}

// startedToolRunner runs a Windows tool and also reports whether the tool
// process started. A start failure and a context that ends before the start
// return started == false; a tool that started and then exited with a nonzero
// code or was canceled returns started == true.
type startedToolRunner func(ctx context.Context, name string, args ...string) (out string, started bool, err error)

func (d *attachedDisk) partitionWith(ctx context.Context, scratch string, lock func(context.Context) (func() error, error), readMask func() (uint32, error), run startedToolRunner) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	release, err := lock(ctx)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("imagebuild: acquire the drive-letter lock: %w", err)
	}
	defer func() {
		if releaseErr := release(); releaseErr != nil {
			err = errors.Join(err, fmt.Errorf("imagebuild: release the drive-letter lock: %w", releaseErr))
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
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
	// lock held for the full interval, also after a nonzero exit or
	// cancellation of a started process. When the process never started
	// (a start failure or a context that ended first), the virtual disk
	// service has not run on behalf of this build, so the lock is released
	// without the wait.
	if started {
		diskpartShutdownWait(diskpartShutdownInterval)
	}
	if err != nil {
		return fmt.Errorf("imagebuild: partition the image disk: %w: %s", err, out)
	}
	return nil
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
