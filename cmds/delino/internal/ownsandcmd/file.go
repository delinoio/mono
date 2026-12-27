// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	ownsand "github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/go/ownsand/validate"
)

// rejectEmptyFlag returns a usage error when the flag was set explicitly with
// an empty value. The flag's default is also "", so only presence tells an
// explicit empty value from an omitted flag.
func rejectEmptyFlag(fs *flag.FlagSet, name, value string) error {
	if value != "" {
		return nil
	}
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	if set {
		return usageErr("--%s must not be empty", name)
	}
	return nil
}

func (a *app) fileRead(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	to := fs.String("to", "", "write the contents to this local path (default: standard output)")
	rest, err := a.positional(fs, args, "sandbox-id", "guest-path")
	if err != nil {
		return err
	}
	if err := idArg("sandbox-id", rest[0]); err != nil {
		return err
	}
	// Validate the guest path before loading credentials or touching local files.
	if err := validate.GuestPath(rest[1]); err != nil {
		return usageErr("%v", err)
	}
	// An explicitly empty --to must not fall back to the standard stream
	// that an omitted flag selects, so check presence, not only the value.
	if err := rejectEmptyFlag(fs, "to", *to); err != nil {
		return err
	}
	org, err := a.orgSetup()
	if err != nil {
		return err
	}
	s, err := a.client.Sandbox(org, rest[0])
	if err != nil {
		return err
	}
	defer s.Close()
	var w io.Writer = a.env.Stdout
	var dst *downloadTarget
	if *to != "" {
		if dst, err = openDownloadTarget(ctx, *to); err != nil {
			return err
		}
		w = dst.writer
	}
	n, err := s.ReadFile(ctx, rest[1], w)
	if dst != nil {
		err = dst.finish(err)
	}
	if err != nil {
		if validate.IsValidationError(err) {
			return usageErr("%v", err)
		}
		return err
	}
	a.logger.Debug("ownsand file read", "sandbox_id", s.ID(), "size_bytes", n, "transport", s.Transport().String())
	return nil
}

// downloadTarget is the local destination of file read --to. A regular file,
// new or existing, receives the contents through a temporary file in the
// same directory that replaces it only after the read succeeds, so a failed
// download keeps the previous contents. An existing file that is not a
// regular file (a device or a FIFO) cannot be replaced by a rename and is
// written in place.
type downloadTarget struct {
	f      *os.File
	writer io.Writer
	// path is the destination with symbolic links resolved, so that the
	// rename replaces the target of a link (or creates a missing target) and
	// keeps the link.
	path string
	// tmp is the temporary file name, empty when f is the destination.
	tmp string
}

func openDownloadTarget(ctx context.Context, to string) (*downloadTarget, error) {
	return openDownloadTargetWith(ctx, to, os.OpenFile)
}

// openStagingFunc creates the staging file. It has the signature of
// os.OpenFile, so that a test can record the mode that the exclusive create
// requests, which no later stat can show.
type openStagingFunc func(name string, flag int, perm os.FileMode) (*os.File, error)

func openDownloadTargetWith(ctx context.Context, to string, openStaging openStagingFunc) (*downloadTarget, error) {
	path := to
	info, err := os.Stat(to)
	switch {
	case err == nil && !info.Mode().IsRegular():
		f, err := openFileOrCancel(ctx, to, os.O_WRONLY)
		if err != nil {
			return nil, err
		}
		w, err := downloadFileWriter(ctx, f)
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		return &downloadTarget{f: f, writer: w, path: to}, nil
	case err == nil:
		if path, err = filepath.EvalSymlinks(to); err != nil {
			return nil, err
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	default:
		// os.Stat also fails for a symbolic link whose target is missing.
		// Follow such a link by hand, so that the rename creates the target
		// and keeps the link.
		if path, err = resolveMissingTarget(to); err != nil {
			return nil, err
		}
	}
	dir, _ := filepath.Split(path)
	for range 100 {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, err
		}
		// The staging name does not contain the destination base name, so a
		// destination name at the filesystem limit still has room for it.
		// Keep the directory prefix from Split so the OS checks each path
		// component, including a missing directory before "..".
		tmp := dir + ".ownsand-" + hex.EncodeToString(b[:]) + ".tmp"
		// A new destination gets 0666 before the umask, the mode that
		// os.Create would give it. A staging file for an existing file
		// requests no bit that the file lacks, so that no reader can open
		// the staging file with more access than the destination grants. On
		// Windows, where mode bits do not limit access, createStagingFile gives
		// that staging file the DACL of the destination when it creates it.
		f, err := createStagingFile(openStaging, tmp, path, info)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info != nil {
			// Keep the group and the exact permissions of the file that the
			// download replaces. The creation mode is only an upper bound,
			// because the umask can mask more bits.
			if err := preserveDownloadGroup(f, info); err != nil {
				_ = f.Close()
				removeStagingFile(tmp)
				return nil, err
			}
			// Keep the access restrictions that the mode bits do not carry,
			// such as the Linux access ACL, the macOS extended ACL and the
			// Windows DACL. Like the group, this runs before the CLI writes any
			// content.
			if err := preserveDownloadAccess(f, path); err != nil {
				_ = f.Close()
				removeStagingFile(tmp)
				return nil, err
			}
			if err := f.Chmod(info.Mode().Perm()); err != nil {
				_ = f.Close()
				removeStagingFile(tmp)
				return nil, err
			}
		}
		return &downloadTarget{f: f, writer: f, path: path, tmp: tmp}, nil
	}
	return nil, fmt.Errorf("create a temporary file beside %s: too many name collisions", to)
}

// openFileOrCancel opens an existing path for reading or writing. A FIFO open
// blocks until the other end opens. Cancellation ends the caller's wait, but
// open(2) stays blocked until the other end opens or the process exits. If
// the open returns after cancellation, the helper closes the descriptor.
func openFileOrCancel(ctx context.Context, path string, flag int) (*os.File, error) {
	type opened struct {
		f   *os.File
		err error
	}
	// An unbuffered send transfers ownership only when the caller receives it.
	ch := make(chan opened)
	go func() {
		f, err := os.OpenFile(path, flag, 0)
		select {
		case ch <- opened{f, err}:
		case <-ctx.Done():
			if f != nil {
				_ = f.Close()
			}
		}
	}()
	select {
	case o := <-ch:
		if err := ctx.Err(); err != nil {
			if o.f != nil {
				_ = o.f.Close()
			}
			return nil, err
		}
		return o.f, o.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// maxSymlinkHops bounds the links that resolveMissingTarget follows. It is
// the same limit that Linux uses for a path lookup (40) rounded up, so that
// a link loop fails with an error and not with an endless loop.
const maxSymlinkHops = 255

// resolveMissingTarget returns the path that a download to to must create,
// when os.Stat reported that to does not exist. For a plain missing path that
// is to itself. When to is a symbolic link whose target is missing (a dangling
// link, possibly through a chain of links), it is the path of the missing
// target, so that the download creates the target and keeps every link.
//
// The links are resolved as Linux and macOS resolve them, on every target
// including Windows: a link is resolved before a ".." that follows it, and a
// directory of a link target must exist. When a directory of a link target
// does not exist, the error wraps os.ErrNotExist, so the download fails
// before it creates a file or touches a link. A to whose own directory does
// not exist is returned as is: the user typed that path, so it keeps the
// path rules of the platform, and the caller reports the failure when it
// creates the temporary file.
func resolveMissingTarget(to string) (string, error) {
	path := to
	for hop := range maxSymlinkHops {
		// Resolve the symbolic links in the directory part first. A relative
		// link target that contains ".." is relative to the real directory of
		// the link. Joining it with the lexical directory would collapse ".."
		// before a symlinked directory (alias -> real/sub) is resolved and pick
		// the wrong destination. filepath.Split keeps the directory part
		// uncleaned, so that EvalSymlinks sees any ".." that an absolute link
		// target contains and resolves it as the kernel does.
		if dir, base := filepath.Split(path); dir != "" {
			realDir, err := filepath.EvalSymlinks(dir)
			if errors.Is(err, os.ErrNotExist) {
				if hop == 0 {
					// The directory of to is missing: the caller reports the
					// failure when it creates the temporary file.
					return path, nil
				}
				// A directory of a link target is missing. Fail here and do
				// not leave the failure to the file system calls of the
				// caller: Windows path handling collapses "missing\.."
				// lexically, so there the temporary file and the rename
				// would succeed and create a file beside the link.
				return "", fmt.Errorf("resolve %s: a directory of the link target %s does not exist: %w", to, path, err)
			}
			if err != nil {
				return "", err
			}
			path = filepath.Join(realDir, base)
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			// A missing path, or a path that is not a link, ends the chain.
			// The caller reports a later failure when it creates the file.
			return path, nil
		}
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		switch {
		case filepath.IsAbs(target) || filepath.VolumeName(target) != "":
			// The target already specifies its root or volume.
		case len(target) > 0 && os.IsPathSeparator(target[0]):
			// A Windows target with a leading separator and no volume starts
			// at the root of the link's volume. Keep its components uncleaned
			// so the next iteration can resolve them in order.
			target = filepath.VolumeName(path) + target
		default:
			// path already has real directory components (see above). Prefix
			// the target with that directory without cleaning it: filepath.Join
			// would collapse "x/.." lexically, before the next iteration
			// resolves x (a symbolic link, or a directory that is missing) the
			// way the kernel does.
			dir, _ := filepath.Split(path)
			target = dir + target
		}
		path = target
	}
	return "", fmt.Errorf("resolve %s: too many levels of symbolic links", to)
}

// finish closes the target and, when readErr is nil, puts the contents in
// place. On an error it removes the temporary file and leaves the
// destination as it was.
func (d *downloadTarget) finish(readErr error) error {
	err := readErr
	if cerr := d.f.Close(); err == nil {
		err = cerr
	}
	if d.tmp == "" {
		return err
	}
	if err == nil {
		err = os.Rename(d.tmp, d.path)
	}
	if err != nil {
		removeStagingFile(d.tmp)
	}
	return err
}

func (a *app) fileWrite(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	from := fs.String("from", "", "read the contents from this local path (default: standard input)")
	mode := fs.String("mode", "0644", "file mode in octal")
	rest, err := a.positional(fs, args, "sandbox-id", "guest-path")
	if err != nil {
		return err
	}
	if err := idArg("sandbox-id", rest[0]); err != nil {
		return err
	}
	// Validate the guest path before loading credentials or touching local files.
	if err := validate.GuestPath(rest[1]); err != nil {
		return usageErr("%v", err)
	}
	// An explicitly empty --from must not fall back to the standard stream
	// that an omitted flag selects, so check presence, not only the value.
	if err := rejectEmptyFlag(fs, "from", *from); err != nil {
		return err
	}
	m, err := strconv.ParseUint(*mode, 8, 32)
	// The SDK treats a zero mode as "use 0644", so --mode 0 would silently
	// write a 0644 file; reject it instead of ignoring the requested mode.
	if err != nil || m == 0 || m > 0o7777 {
		return usageErr("--mode must be a nonzero octal file mode up to 07777, such as 0644")
	}
	org, err := a.orgSetup()
	if err != nil {
		return err
	}
	s, err := a.client.Sandbox(org, rest[0])
	if err != nil {
		return err
	}
	defer s.Close()
	// Standard input can block without data, for example on a terminal, and a
	// blocked read cannot observe ctx: read it through a reader that returns
	// when an interrupt cancels ctx.
	var r io.Reader = newCtxReader(ctx, a.env.Stdin)
	if *from != "" {
		f, err := openFileOrCancel(ctx, *from, os.O_RDONLY)
		if err != nil {
			return err
		}
		defer f.Close()
		r, err = inputFileReader(ctx, f)
		if err != nil {
			return err
		}
	}
	// Once the source reader returned io.EOF, the SDK may already have sent
	// the final chunk, which the guest publishes before it acknowledges. An
	// interrupt after that point cannot rule out a completed write.
	eof := &eofReader{r: r}
	n, err := s.WriteFile(ctx, rest[1], eof, ownsand.WriteOptions{Mode: uint32(m)})
	if err != nil {
		if validate.IsValidationError(err) {
			return usageErr("%v", err)
		}
		// Only a cancellation is an interrupt. An expired deadline of the
		// caller's context keeps the ordinary error status and its own
		// diagnostic, returned below.
		if ctx.Err() == context.Canceled {
			if eof.sawEOF() {
				return &exitError{code: ExitInterrupted, msg: "interrupted; the write may have been completed in the sandbox: check the file before retrying"}
			}
			return &exitError{code: ExitInterrupted, msg: "interrupted; the write was not finished"}
		}
		return err
	}
	if a.fmt == FormatJSON {
		return writeJSON(a.env.Stdout, map[string]any{"sandbox_id": s.ID(), "size_bytes": n})
	}
	line := fmt.Sprintf("Wrote %d bytes.\n", n)
	written, err := io.WriteString(a.env.Stderr, line)
	if err == nil && written < len(line) {
		// A writer that accepts fewer bytes without an error still lost the
		// confirmation; the upload stays committed.
		err = io.ErrShortWrite
	}
	return err
}
