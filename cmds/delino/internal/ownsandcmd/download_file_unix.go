// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package ownsandcmd

import (
	"context"
	"io"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// stagingCreateMode is the mode that the exclusive create of a download's
// staging file requests. The default for a new destination is 0666 before the
// umask, the mode that os.Create gives. For a replacement, request only the
// destination's owner read and write bits until the CLI sets the group and ACL.
// On Linux this mode also masks access from inherited ACL entries. On macOS
// inherited ACEs apply independently of the mode until the CLI sets the ACL.
func stagingCreateMode(destination os.FileInfo) os.FileMode {
	if destination == nil {
		return 0o666
	}
	return destination.Mode().Perm() & 0o600
}

// preserveDownloadGroup gives the staging file f the numeric group ID of the
// destination that the download replaces. The rename publishes the staging
// file's metadata, and the filesystem gives a new file the group of the
// process or of the parent directory, not the group of the replaced file, so
// without this call a successful download can take away the access of the
// original group. The call does nothing when the groups already match. A
// failure, such as EPERM for a group that the user is not a member of, is
// returned, so that the download fails and keeps the original file.
func preserveDownloadGroup(f *os.File, destination os.FileInfo) error {
	dst, ok := destination.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	stage, err := f.Stat()
	if err != nil {
		return err
	}
	if src, ok := stage.Sys().(*syscall.Stat_t); ok && src.Gid == dst.Gid {
		return nil
	}
	return f.Chown(-1, int(dst.Gid))
}

func downloadFileWriter(ctx context.Context, f *os.File) (io.Writer, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeNamedPipe == 0 {
		return f, nil
	}

	// The FIFO is open, so switching to nonblocking mode preserves the
	// initial wait for a reader. Use direct writes because Go does not
	// support FIFO deadlines on macOS.
	fd := int(f.Fd())
	if err := unix.SetNonblock(fd, true); err != nil {
		return nil, &os.PathError{Op: "set nonblocking", Path: f.Name(), Err: err}
	}
	return &fifoDownloadWriter{ctx: ctx, fd: fd, path: f.Name()}, nil
}

type fifoDownloadWriter struct {
	ctx  context.Context
	fd   int
	path string
}

func (w *fifoDownloadWriter) Write(p []byte) (int, error) {
	written := 0
	for written < len(p) {
		if err := w.ctx.Err(); err != nil {
			return written, err
		}
		n, err := unix.Write(w.fd, p[written:])
		if n > 0 {
			written += n
		}
		switch err {
		case nil:
			if n == 0 {
				return written, io.ErrShortWrite
			}
		case unix.EINTR:
			continue
		case unix.EAGAIN:
			// Bound the wait so cancellation works even if the reader stays idle.
			const cancelPollMilliseconds = 50
			fds := [1]unix.PollFd{{Fd: int32(w.fd), Events: unix.POLLOUT}}
			if _, err := unix.Poll(fds[:], cancelPollMilliseconds); err != nil && err != unix.EINTR {
				return written, &os.PathError{Op: "poll", Path: w.path, Err: err}
			}
		default:
			return written, &os.PathError{Op: "write", Path: w.path, Err: err}
		}
	}
	return written, nil
}
