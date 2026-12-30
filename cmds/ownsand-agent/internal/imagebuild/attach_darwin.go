// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package imagebuild

// #include <sys/disk.h>
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/sys/unix"
)

const ejectImageArgument = "--ownsand-image-eject-fd"
const ejectImageFD = 3

type macOSDiskAttachment struct {
	*os.File
	run hostRunner
	dev string
}

func openMacOSDiskAttachment(run hostRunner, whole string) (openDiskAttachment, error) {
	path := "/dev/r" + whole
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return &macOSDiskAttachment{File: os.NewFile(uintptr(fd), path), run: run, dev: "/dev/" + whole}, nil
}

func (disk *macOSDiskAttachment) detach(ctx context.Context, force bool) error {
	// IOMediaBSDClient keeps the device number reserved while the node is
	// open, even if the media terminates. Keep this descriptor open for
	// Disk Arbitration's unmount and use it directly for DKIOCEJECT. A
	// name-based eject would reopen the node, but the kernel only permits
	// the ejecting open on this disk.
	args := []string{"unmountDisk"}
	if force {
		args = append(args, "force")
	}
	if err := detachContextError(ctx); err != nil {
		return err
	}
	if _, err := disk.run(ctx, diskutilPath, append(args, disk.dev)...); err != nil {
		return err
	}

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate the disk eject helper: %w", err)
	}
	if err := detachContextError(ctx); err != nil {
		return err
	}
	// The ioctl can block in the storage driver. Run it in a subprocess
	// so the attempt uses the same deadline as the unmount.
	cmd := exec.CommandContext(ctx, exe, ejectImageArgument)
	cmd.ExtraFiles = []*os.File{disk.File}
	output, err := cmd.CombinedOutput()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			err = errors.Join(ctxErr, err)
		}
		return fmt.Errorf("eject the guest disk: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// The helper uses the descriptor inherited from the parent. It never looks up
// a BSD device name.
func init() {
	if len(os.Args) != 2 || os.Args[1] != ejectImageArgument {
		return
	}
	var stat unix.Stat_t
	if err := unix.Fstat(ejectImageFD, &stat); err != nil {
		fmt.Fprintf(os.Stderr, "inspect the inherited disk descriptor: %v\n", err)
		os.Exit(1)
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFCHR {
		fmt.Fprintln(os.Stderr, "disk eject requires an inherited raw device descriptor")
		os.Exit(1)
	}
	if err := unix.IoctlSetInt(ejectImageFD, C.DKIOCEJECT, 0); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}
