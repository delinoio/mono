// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// copyDisk copies a disk image, with a reflink where the file system
// supports it. A copy that is not a reflink copies the data extents of the
// source in chunks, keeps its holes sparse and ends at the next chunk
// boundary once ctx ends. A failed or canceled copy removes its partial
// destination file.
func copyDisk(ctx context.Context, src, dst string) error {
	return copyDiskWith(ctx, src, dst, cloneDisk, nil, nil)
}

func copySnapshotDisk(ctx context.Context, src, dst string) error {
	return copyDiskWith(ctx, src, dst, cloneDisk, nil, (*os.File).Sync)
}

// cloneDisk reflinks in into out. It fails where the file system has no
// reflink support.
func cloneDisk(out, in *os.File) error {
	return unix.IoctlFileClone(int(out.Fd()), int(in.Fd()))
}

// copyDiskWith is copyDisk with the reflink step and a per-chunk hook
// injected, so that tests force the chunked path and observe its progress.
// afterChunk runs after each chunk is written. syncFile flushes the original
// destination descriptor for snapshot copies before it closes.
func copyDiskWith(ctx context.Context, src, dst string, clone func(out, in *os.File) error, afterChunk func(), syncFile func(*os.File) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(dst)
		}
	}()
	if clone(out, in) != nil {
		if err := copyExtents(ctx, out, in, afterChunk); err != nil {
			_ = out.Close()
			return err
		}
	}
	if syncFile != nil {
		if err := ctx.Err(); err != nil {
			_ = out.Close()
			return err
		}
		return errors.Join(syncFile(out), out.Close())
	}
	return out.Close()
}

// copyExtents copies the data extents of in to the same offsets of out and
// sets out to the logical size of in, so that holes of in stay holes in out
// where the file system supports sparse files. A source file system without
// SEEK_DATA support is copied densely. A source that shrinks below the size
// recorded at the start of the copy, while it is copied, fails the copy with
// errDiskShrank instead of returning a zero-filled image of the old size.
func copyExtents(ctx context.Context, out, in *os.File, afterChunk func()) error {
	info, err := in.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	buf := make([]byte, diskCopyChunk)
	var off int64
	for off < size {
		data, err := in.Seek(off, unix.SEEK_DATA)
		if errors.Is(err, unix.ENXIO) {
			break // only a hole remains
		}
		if err != nil {
			if off != 0 {
				return err
			}
			// No SEEK_DATA support: copy the whole file densely.
			data = 0
		}
		end := size
		if err == nil {
			if end, err = in.Seek(data, unix.SEEK_HOLE); err != nil {
				end = size
			}
		}
		for pos := data; pos < end; {
			if err := ctx.Err(); err != nil {
				return err
			}
			chunk := buf
			if rest := end - pos; rest < int64(len(chunk)) {
				chunk = chunk[:rest]
			}
			n, rerr := in.ReadAt(chunk, pos)
			if n > 0 {
				if _, werr := out.WriteAt(chunk[:n], pos); werr != nil {
					return werr
				}
				pos += int64(n)
				if afterChunk != nil {
					afterChunk()
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					// The source ended inside an extent that was data when
					// the copy started: it shrank while copying.
					return fmt.Errorf("%w: end of file at byte %d of %d", errDiskShrank, pos, size)
				}
				return rerr
			}
		}
		off = end
	}
	// An extent scan that ends in a hole (ENXIO) cannot tell a source that
	// shrank from a trailing hole, so compare the size again before the
	// destination is extended to the recorded size.
	if info, err := in.Stat(); err != nil {
		return err
	} else if info.Size() < size {
		return fmt.Errorf("%w: size is %d, was %d", errDiskShrank, info.Size(), size)
	}
	// The loop above checks ctx only before a chunk, so a context that ends
	// after the last chunk or during a trailing hole would otherwise report
	// success for a canceled copy.
	if err := ctx.Err(); err != nil {
		return err
	}
	return out.Truncate(size)
}

// errDiskShrank reports a source disk that became smaller while it was copied.
var errDiskShrank = errors.New("fcrt: source disk shrank while copying")

// diskCopyChunk bounds the work between two cancellation checks of copyDisk.
const diskCopyChunk = 4 << 20

// growDisk grows the disk image file to size bytes and leaves a larger or
// equal image unchanged. It only extends the sparse file: it never parses or
// runs a file system tool on the image, because the image holds
// guest-controlled ext4 metadata that the host must not interpret as root.
// The guest helper grows the mounted root file system online to the block
// device size at every boot (cmds/ownsand-guest, EXT4_IOC_RESIZE_FS).
func growDisk(ctx context.Context, path string, size int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return vmruntime.GrowDiskImage(path, size)
}
