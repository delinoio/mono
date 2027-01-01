// SPDX-License-Identifier: Apache-2.0

// Package fsutil copies directory trees, removes them again and packs them
// into tar streams for snapshots.
package fsutil

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

// dirMode holds the final permission bits to apply to a directory.
type dirMode struct {
	path string
	perm fs.FileMode
}

// CopyTreeContext copies the regular files, directories and symbolic links of
// src into dst, which must not exist yet. Every copied file and directory ends
// with the permission bits of its source, whatever the umask of the process
// is. On Windows, each symbolic link keeps its source file or directory type.
//
// It stops with the context error before each entry and between the chunks of
// a file once ctx is done. The entries that it copied before the stop stay in
// dst; the caller removes them.
//
// The permission bits of a copied file are those of its source: copyFile sets
// them explicitly, so the umask does not clear any. Each newly created
// directory, including missing parents of dst, gets owner read, write, and
// search access before the copy uses it. Copied directories receive their
// source permission bits after the whole tree is copied, deepest first.
// A copy that stops during the walk or before it finalizes a directory keeps
// that temporary owner access for the directories not yet finalized, so the
// caller can remove the partial tree.
//
// On Windows a directory keeps the mode that the create call gives it: the
// read-only attribute of a directory has no effect on its entries there.
//
// A dst that is src or is below src fails with ErrDestinationInsideSource
// before the copy creates any directory: the walk would otherwise visit the
// new directory in dst and copy it into itself without end.
func CopyTreeContext(ctx context.Context, src, dst string) error {
	return CopyTreeWithFileSync(ctx, src, dst, nil)
}

// walkEntryInfo returns the current metadata of one entry of a tree walk.
// It does not use fs.DirEntry.Info from the walk: on Windows, directory
// queries can return a delayed copy of a recently changed entry's metadata,
// so two walks of one unchanged tree can observe different sizes and times.
func walkEntryInfo(path string) (fs.FileInfo, error) {
	return os.Lstat(path)
}

// CopyTreeWithFileSync is CopyTreeContext with an optional flush of each
// regular file after its mode is set and before its writer is closed.
func CopyTreeWithFileSync(ctx context.Context, src, dst string, syncFile func(*os.File) error) error {
	if err := rejectDestinationInsideSource(src, dst); err != nil {
		return err
	}
	var dirs []dirMode
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := walkEntryInfo(path)
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			if err := MkdirAllWithOwnerAccess(target, info.Mode().Perm()); err != nil {
				return err
			}
			dirs = append(dirs, dirMode{path: target, perm: info.Mode().Perm()})
			return nil
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return copySymlink(link, target, info)
		case info.Mode().IsRegular():
			return copyFile(ctx, path, target, info.Mode().Perm(), syncFile)
		}
		// Sockets, devices and pipes are not part of a snapshot.
		return nil
	})
	if err != nil {
		return err
	}
	// The walk checks ctx before each entry only, so a cancellation after the
	// last entry needs this check; it also covers Windows, which skips the
	// finalization below.
	if err := ctx.Err(); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	// The walk visits a directory before its entries, so the reverse order
	// changes the mode of a directory after the modes of its entries.
	for i := len(dirs) - 1; i >= 0; i-- {
		// Stop before each directory so a late cancellation does not run
		// the rest of the finalization; the directories that are not yet
		// final keep their temporary owner access.
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.Chmod(dirs[i].path, dirs[i].perm); err != nil {
			return err
		}
	}
	return nil
}

// ErrDestinationInsideSource is returned by CopyTreeContext when the
// destination is the source directory or is below it.
var ErrDestinationInsideSource = errors.New("fsutil: copy destination is inside the source directory")

// rejectDestinationInsideSource returns an error that wraps
// ErrDestinationInsideSource when dst resolves to src or to a path below src.
// It creates nothing.
//
// A source that is not a directory (a symbolic link, a file, or a path that
// does not exist) has no entries to descend into, so the walk handles it and
// the check passes. Otherwise the check has two steps:
//
//   - It compares the cleaned absolute paths after it resolves the symbolic
//     links of the part of dst that exists, with filepath.Rel, which also
//     compares case-insensitively on Windows.
//   - It asks the file system whether an existing ancestor of the resolved dst
//     is the same directory as src, which also catches a case-insensitive file
//     system (macOS). The ancestors are those of the resolved path because the
//     directory that holds a link is not an ancestor of the link's target.
func rejectDestinationInsideSource(src, dst string) error {
	srcInfo, err := os.Lstat(src)
	if err != nil || !srcInfo.IsDir() {
		return nil
	}
	srcAbs, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	dstAbs, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(srcAbs); err == nil {
		srcAbs = resolved
	}
	dstResolved, ancestor := resolveExistingPrefix(dstAbs)
	if isSameOrBelow(srcAbs, dstResolved) {
		return fmt.Errorf("%w: source %q, destination %q", ErrDestinationInsideSource, src, dst)
	}
	// ancestor is the longest part of the resolved dst that exists, with dst
	// itself first. Every directory between src and dst exists, so when dst is
	// below src, it or one of its parents is src.
	for path := ancestor; ; {
		if info, err := os.Stat(path); err == nil && os.SameFile(info, srcInfo) {
			return fmt.Errorf("%w: source %q, destination %q", ErrDestinationInsideSource, src, dst)
		}
		parent := filepath.Dir(path)
		if parent == path {
			return nil
		}
		path = parent
	}
}

// resolveExistingPrefix resolves the symbolic links of the longest existing
// ancestor of the absolute path. It returns that ancestor and, in resolved,
// the ancestor with the part that does not exist yet appended. When the links
// do not resolve, for example through a dangling link, both keep the
// unresolved ancestor.
func resolveExistingPrefix(abs string) (resolved, ancestor string) {
	existing := abs
	var rest []string
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return abs, existing
		}
		rest = append(rest, filepath.Base(existing))
		existing = parent
	}
	ancestor = existing
	if r, err := filepath.EvalSymlinks(existing); err == nil {
		ancestor = r
	}
	resolved = ancestor
	for i := len(rest) - 1; i >= 0; i-- {
		resolved = filepath.Join(resolved, rest[i])
	}
	return resolved, ancestor
}

// isSameOrBelow reports whether path is dir or is below dir. Both are
// absolute and clean.
func isSameOrBelow(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// MkdirAllWithOwnerAccess creates missing directories along a trusted path.
// On Unix, it restores owner read, write, and search access before using each
// new directory. The umask still controls group and other permission bits.
// Existing directories keep their mode.
func MkdirAllWithOwnerAccess(path string, perm fs.FileMode) error {
	const ownerAccess = 0o700
	if runtime.GOOS == "windows" {
		return os.MkdirAll(path, perm|ownerAccess)
	}
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			return nil
		}
		return &fs.PathError{Op: "mkdir", Path: path, Err: syscall.ENOTDIR}
	}
	if parent := filepath.Dir(path); parent != path {
		if err := MkdirAllWithOwnerAccess(parent, perm); err != nil {
			return err
		}
	}
	if err := os.Mkdir(path, perm|ownerAccess); err != nil {
		if info, statErr := os.Lstat(path); statErr == nil && info.IsDir() {
			return nil
		}
		return err
	}
	// Keep the group and other permissions that the kernel set at creation.
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	mode := info.Mode()
	if !mode.IsDir() {
		return &fs.PathError{Op: "mkdir", Path: path, Err: syscall.ENOTDIR}
	}
	if mode&ownerAccess == ownerAccess {
		return nil
	}
	return os.Chmod(path, mode|ownerAccess)
}

// copyFile copies one regular file. The copy has the permission bits perm
// whatever the umask of the process is. It stops with the context error at the
// next chunk once ctx is done.
func copyFile(ctx context.Context, src, dst string, perm fs.FileMode, syncFile func(*os.File) error) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := CopyContext(ctx, out, in); err != nil {
		out.Close()
		return err
	}
	// OpenFile applies the umask to perm, so set the mode explicitly. A file
	// that is not owner-writable has been written already, so this is the
	// first point at which it can become read-only.
	if err := out.Chmod(perm); err != nil {
		out.Close()
		return err
	}
	return syncAndCloseOutput(ctx, out, syncFile)
}

func syncAndCloseOutput(ctx context.Context, f *os.File, syncFile func(*os.File) error) error {
	if syncFile == nil {
		return f.Close()
	}
	if err := ctx.Err(); err != nil {
		_ = f.Close()
		return err
	}
	return errors.Join(syncFile(f), f.Close())
}

// RemoveAll removes path and the tree below it like os.RemoveAll. A tree that
// CopyTreeContext or ReadTarContext restored with read-only directory modes
// can contain entries that an unprivileged process cannot delete. When the
// first attempt fails with a permission error, RemoveAll grants the owner read,
// write and search access on every directory of the tree (symbolic links are
// not followed) and removes the tree again. It returns the error of that second
// attempt, so a tree that stays undeletable (for example because its parent
// directory is read-only) is still reported. A missing path is not an error.
//
// Workaround: Go 1.26 os.RemoveAll can return an error that wraps the
// unexported os.errSymlink when it cannot unlink a symbolic link inside a
// read-only directory. The Error method of that value panics ("errSymlink is
// not user-visible"), so printing the error crashes the caller. The cause is
// a permission failure, so RemoveAll treats such an error like one, and it
// never returns an error that cannot be printed. Remove this handling when
// the minimum Go version includes the fix for Go issue 78490.
func RemoveAll(path string) error {
	err := os.RemoveAll(path)
	if err == nil || !(errors.Is(err, fs.ErrPermission) || !printable(err)) {
		return err
	}
	makeDirsWritable(path)
	err = os.RemoveAll(path)
	if err != nil && !printable(err) {
		return &fs.PathError{Op: "remove", Path: path, Err: fs.ErrPermission}
	}
	return err
}

// printable reports whether err.Error() returns instead of panicking.
func printable(err error) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	_ = err.Error()
	return true
}

// makeDirsWritable adds the owner read, write and search bits to every
// directory at or below path. It ignores errors: the removal that follows
// reports whatever still blocks it.
func makeDirsWritable(path string) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return
	}
	const need = 0o700
	if info.Mode().Perm()&need != need {
		_ = os.Chmod(path, info.Mode().Perm()|need)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			makeDirsWritable(filepath.Join(path, e.Name()))
		}
	}
}

// TreeSizeContext returns the size of the regular files under dir and checks
// for cancellation before visiting each entry.
func TreeSizeContext(ctx context.Context, dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.Type().IsRegular() {
			info, err := walkEntryInfo(path)
			if err != nil {
				return err
			}
			total += info.Size()
		}
		return nil
	})
	return total, err
}

// ctxReader fails a read with the context error once ctx is done, so a copy
// through it stops at the next chunk boundary instead of at the end of the
// stream.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// ctxWriter fails a write with the context error once ctx is done, before it
// hands the bytes to w. A write error of w itself passes through unchanged.
type ctxWriter struct {
	ctx context.Context
	w   io.Writer
}

func (c ctxWriter) Write(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.w.Write(p)
}

// CopyContext copies src to dst like io.Copy but stops with the context
// error at the next chunk once ctx is done.
func CopyContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	return io.Copy(dst, ctxReader{ctx: ctx, r: src})
}

// WriteTarContext writes the tree under dir to w as a tar stream with relative
// names. The source must be a directory. The archive keeps regular files,
// directories and symbolic links within it. A symbolic link that
// ReadTarContext would reject fails the pack, so a pack that succeeds has no
// link that the importer refuses: a target that is absolute, has a volume
// name or leaves dir, and a link that the file system resolves outside dir or cannot finish
// to resolve (for example through another link, or a link to itself). A link
// that resolves to nothing stays allowed, and so does a link whose resolution
// the permissions of the source deny.
//
// It stops with the context error between entries, between the chunks of a
// file and before each write of the final padding and end-of-archive blocks
// once ctx is done. It also reports the context error when ctx ended during the
// last write. The stream that it wrote before the stop is incomplete and must
// be discarded.
func WriteTarContext(ctx context.Context, w io.Writer, dir string) error {
	tw := tar.NewWriter(ctxWriter{ctx: ctx, w: w})
	// root resolves the links of dir. It opens at the first link, so that a
	// source that is not a directory keeps the error of the walk.
	var root *os.Root
	defer func() {
		if root != nil {
			root.Close()
		}
	}()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			if !d.IsDir() {
				return fmt.Errorf("tar source %q is not a directory", dir)
			}
			return nil
		}
		info, err := walkEntryInfo(path)
		if err != nil {
			return err
		}
		var link string
		if info.Mode()&fs.ModeSymlink != 0 {
			if link, err = os.Readlink(path); err != nil {
				return err
			}
			// Fail here with the same rule as ReadTarContext, so that the
			// caller does not upload an archive that no importer can extract.
			// The error names the entry only: the target may be a host path or secret.
			if !confinedLinkTarget(rel, link) {
				return fmt.Errorf("fsutil: tar symbolic link %q leaves the target directory", filepath.ToSlash(rel))
			}
			if root == nil {
				if root, err = os.OpenRoot(dir); err != nil {
					return err
				}
			}
			// ReadTarContext resolves links while it holds owner access on every
			// directory, so a permission error here does not predict an
			// import error. A directory that the walk can list but not
			// search is empty, or the walk fails on its entries, so the
			// import finds at most the directory itself where the lookup
			// was denied. ".." needs no search permission: os.Root drops it
			// from the path, so an escape through such a directory still
			// fails here.
			if _, err := resolveTarLink(root, rel); err != nil && !errors.Is(err, fs.ErrPermission) {
				return err
			}
		} else if !info.Mode().IsRegular() && !info.IsDir() {
			return nil
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		hdr.Uname, hdr.Gname = "", ""
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			_, err = CopyContext(ctx, tw, f)
			f.Close()
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Close writes the padding of the last entry and the two zero blocks that
	// end the archive straight to w, so ctxWriter stops them. A cancellation
	// during the last of those writes is only visible afterwards.
	if err := tw.Close(); err != nil {
		return err
	}
	return ctx.Err()
}

// ReadTarContext extracts a tar stream into dir. It rejects names that are not
// local paths under the host rules and link targets that are absolute,
// start at a root (such as "/etc" on Windows), have a volume name or leave
// dir. Every file system
// operation goes through an os.Root opened on dir, so no entry can read or
// write outside dir, including through symbolic links that the same archive
// created earlier; such an entry fails with an error.
// Sparse entries are unsupported because their contents can expand beyond
// the size of the tar stream.
//
// The lexical link target check cannot see a link that resolves outside dir
// only because an earlier or later link of the same archive stands for a
// directory component, such as "a" -> "." followed by "b" -> "a/..". After
// the last entry, ReadTarContext therefore resolves every symbolic link that
// it created through the os.Root again and fails when one leaves dir. A link
// that resolves to nothing stays allowed. On Windows, a link to a
// directory in the completed tree gets the directory link type even if its
// target appeared later in the stream.
//
// On Unix, regular files and explicitly archived directories receive the
// ordinary permission bits from their headers, regardless of the umask.
// Directory modes are applied after extraction and link validation. If
// multiple headers resolve to the same directory, the last header sets its
// mode, including when the file system accepts different spellings for that
// directory. An implicit directory without its own header keeps mode 0700.
//
// It stops with the context error between entries and between the chunks of a
// file once ctx is done. The files that it extracted before the stop stay in
// dir; the caller removes them.
func ReadTarContext(ctx context.Context, r io.Reader, dir string) error {
	return ReadTarWithFileSync(ctx, r, dir, nil)
}

// ReadTarWithFileSync is ReadTarContext with an optional flush of each
// regular file after its mode is set and before its writer is closed.
func ReadTarWithFileSync(ctx context.Context, r io.Reader, dir string, syncFile func(*os.File) error) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return readTarIntoRoot(ctx, r, root, root.Symlink, syncFile)
}

func readTarIntoRoot(ctx context.Context, r io.Reader, root *os.Root, symlink func(target, name string) error, syncFile func(*os.File) error) error {
	tr := tar.NewReader(ctxReader{ctx: ctx, r: r})
	// links holds the names of the symbolic links that the archive created.
	// A later entry can turn a path component of an earlier link into
	// another link, so the links are resolved once, after the last entry.
	var links []string
	type tarDirMode struct {
		dirMode
		order int
	}
	dirs := make(map[string]tarDirMode)
	var dirHeaderOrder int
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		// archive/tar presents GNU sparse PAX entries as regular files.
		for key := range hdr.PAXRecords {
			if strings.HasPrefix(key, "GNU.sparse.") {
				return errors.New("fsutil: sparse tar entries are unsupported")
			}
		}
		name := filepath.FromSlash(hdr.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("fsutil: tar entry leaves the target directory")
		}
		mode := fs.FileMode(hdr.Mode).Perm()
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := mkdirTarDirs(root, name, mode, false); err != nil {
				return err
			}
			if runtime.GOOS != "windows" {
				dirHeaderOrder++
				dirs[tarDirectoryModeKey(name)] = tarDirMode{
					dirMode: dirMode{path: name, perm: mode},
					order:   dirHeaderOrder,
				}
			}
		case tar.TypeReg:
			parent := "."
			if sep := strings.LastIndexByte(name, filepath.Separator); sep >= 0 {
				parent = name[:sep]
			}
			if err := mkdirTarDirs(root, parent, 0, true); err != nil {
				return err
			}
			f, err := openTarFile(root, name, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				f.Close()
				return err
			}
			if runtime.GOOS != "windows" {
				if err := f.Chmod(mode); err != nil {
					f.Close()
					return err
				}
			}
			if err := syncAndCloseOutput(ctx, f, syncFile); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if !confinedLinkTarget(name, hdr.Linkname) {
				return fmt.Errorf("fsutil: tar symbolic link leaves the target directory")
			}
			// Create missing parent directories like the regular-file branch,
			// so a link may come before its directory header.
			parent := "."
			if sep := strings.LastIndexByte(name, filepath.Separator); sep >= 0 {
				parent = name[:sep]
			}
			if err := mkdirTarDirs(root, parent, 0, true); err != nil {
				return err
			}
			// Workaround: on Windows, os.Root.Symlink in Go 1.26 writes the
			// target unchanged, and Windows does not resolve `/` in link
			// contents, so a tar target such as `../real/f` does not resolve.
			// os.Symlink converts the separators, and Root.Symlink does too
			// from Go 1.27. FromSlash changes nothing on Linux and macOS.
			// Remove the conversion when go.mod requires Go 1.27 or later.
			if err := createTarLink(symlink, filepath.FromSlash(hdr.Linkname), name); err != nil {
				return err
			}
			links = append(links, name)
		default:
			return fmt.Errorf("fsutil: unsupported tar entry type %d", hdr.Typeflag)
		}
	}
	if err := finishTarLinks(ctx, root, links); err != nil {
		return err
	}
	// Resolve every deferred path before applying final modes. A symbolic
	// link can make a child path look shallower than the directory that
	// contains it, so archive-name depth is not sufficient for ordering.
	resolvedDirs := make(map[tarDirectoryIdentity]tarDirMode, len(dirs))
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		path, err := resolveTarDirectory(root, dir.path)
		if err != nil {
			return err
		}
		identity, err := identifyTarDirectory(root, path)
		if err != nil {
			return err
		}
		// Apply only the last mode to each directory. An earlier mode
		// can remove the read access needed to open it for chmod.
		if previous, ok := resolvedDirs[identity]; !ok || dir.order > previous.order {
			dir.path = path
			resolvedDirs[identity] = dir
		}
	}
	// A tar can list a directory after its children. Apply the deepest
	// modes first so that every parent stays searchable until its children
	// have their final modes.
	sortedDirs := slices.SortedFunc(maps.Values(resolvedDirs), func(a, b tarDirMode) int {
		return tarDirectoryDepth(b.path) - tarDirectoryDepth(a.path)
	})
	for _, dir := range sortedDirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := setTarDirectoryMode(root, dir.path, dir.perm); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func openTarFile(root *os.Root, name string, mode fs.FileMode) (_ *os.File, err error) {
	if runtime.GOOS == "windows" {
		defer recoverTarRootPanic(&err)
	}
	return root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
}

func createTarLink(symlink func(target, name string) error, target, name string) (err error) {
	if runtime.GOOS == "windows" {
		defer recoverTarRootPanic(&err)
	}
	return symlink(target, name)
}

// ErrTarRootPanic marks a recovered panic in an os.Root operation while
// processing a tar archive.
var ErrTarRootPanic = errors.New("os.Root panicked while processing a tar archive")

// Workaround: the Windows os.Root path walker can panic while resolving
// an archive link (see recoverStat). Root.Symlink also uses that walker to
// look up the target when it chooses the link type. Defer recovery at the
// rooted filesystem operations so extraction returns an error and the caller
// can discard the partial tree. Remove this recovery when go.mod requires a
// Go version with the corrected Windows os.Root path walk.
func recoverTarRootPanic(err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("%w: %v", ErrTarRootPanic, r)
	}
}

// mkdirTarDirs creates the missing directories of name. A directory header
// passes intermediate false, so a dangling link at the named path is an
// error like it is for Mkdir. The parent of a file or link entry passes
// intermediate true, because that parent is a path component of the entry and
// may populate the missing target of an in-root directory link, as Root.MkdirAll
// does for a component.
func mkdirTarDirs(root *os.Root, name string, mode fs.FileMode, intermediate bool) (err error) {
	if runtime.GOOS == "windows" {
		defer recoverTarRootPanic(&err)
		return root.MkdirAll(name, mode|0o700)
	}
	return mkdirTarDir(root, name, intermediate, 8)
}

func mkdirTarDir(root *os.Root, name string, intermediate bool, linksLeft int) error {
	const ownerAccess = 0o700
	// Keep the original path components so os.Root can resolve ".." after
	// any symbolic links. filepath.Dir would clean the path lexically.
	name = strings.TrimRight(name, string(filepath.Separator))
	sep := strings.LastIndexByte(name, filepath.Separator)
	err := root.Mkdir(name, ownerAccess)
	if errors.Is(err, fs.ErrNotExist) && sep >= 0 {
		if err := mkdirTarDir(root, name[:sep], true, linksLeft); err != nil {
			return err
		}
		err = root.Mkdir(name, ownerAccess)
	}
	if errors.Is(err, fs.ErrExist) {
		info, statErr := root.Stat(name)
		if statErr == nil && info.IsDir() {
			return nil
		}
		// Like Root.MkdirAll, populate through a dangling directory link
		// only when it is an intermediate path component.
		if intermediate && linksLeft > 0 && errors.Is(statErr, fs.ErrNotExist) {
			if target, linkErr := root.Readlink(name); linkErr == nil && confinedLinkTarget(name, target) {
				return mkdirTarDir(root, name[:sep+1]+target, true, linksLeft-1)
			}
		}
	}
	if err != nil {
		return err
	}
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return &fs.PathError{Op: "mkdir", Path: name, Err: syscall.ENOTDIR}
	}
	if info.Mode()&ownerAccess == ownerAccess {
		return nil
	}
	return chmodNewTarDir(root, name, ownerAccess)
}

func tarDirectoryModeKey(name string) string {
	// Keep ".." because its meaning can depend on a preceding symbolic link.
	separator := string(filepath.Separator)
	parts := slices.DeleteFunc(strings.Split(name, separator), func(part string) bool {
		return part == "" || part == "."
	})
	if len(parts) == 0 {
		return "."
	}
	return strings.Join(parts, separator)
}

func tarDirectoryDepth(name string) int {
	name = filepath.Clean(name)
	if name == "." {
		return 0
	}
	return 1 + strings.Count(name, string(filepath.Separator))
}

// resolveTarDirectory follows symbolic links within root and returns the
// resolved root-relative path. It runs before final directory modes are
// applied, while every extracted path remains searchable.
func resolveTarDirectory(root *os.Root, name string) (string, error) {
	pending := strings.Split(name, string(filepath.Separator))
	resolved := make([]string, 0, len(pending))
	linksLeft := 255
	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if len(resolved) == 0 {
				return "", fmt.Errorf("fsutil: tar directory %q resolves outside the target directory", name)
			}
			resolved = resolved[:len(resolved)-1]
			continue
		}

		candidate := filepath.Join(append(resolved, part)...)
		info, err := root.Lstat(candidate)
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			if len(pending) > 0 && !info.IsDir() {
				return "", &fs.PathError{Op: "resolve", Path: candidate, Err: syscall.ENOTDIR}
			}
			resolved = append(resolved, part)
			continue
		}
		if linksLeft == 0 {
			return "", &fs.PathError{Op: "resolve", Path: name, Err: syscall.ELOOP}
		}
		linksLeft--
		target, err := root.Readlink(candidate)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(target) || filepath.VolumeName(target) != "" {
			return "", fmt.Errorf("fsutil: tar directory %q resolves outside the target directory", name)
		}
		pending = append(strings.Split(target, string(filepath.Separator)), pending...)
	}
	if len(resolved) == 0 {
		return ".", nil
	}
	return filepath.Join(resolved...), nil
}

func setTarDirectoryMode(root *os.Root, name string, mode fs.FileMode) error {
	// Open within the extraction root and chmod the handle. A path-based
	// chmod can follow a symlink that replaces the final path component.
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("fsutil: tar directory %q is no longer a directory", name)
	}
	return f.Chmod(mode)
}

// finishTarLinks resolves each symbolic link through root with resolveTarLink
// and repairs the type of each link to a directory.
func finishTarLinks(ctx context.Context, root *os.Root, links []string) error {
	for _, name := range links {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := resolveTarLink(root, name)
		if err != nil {
			return err
		}
		if info != nil && info.IsDir() {
			if err := repairTarDirectoryLink(root, name); err != nil {
				return err
			}
		}
	}
	return nil
}

// resolveTarLink resolves the symbolic link name through root and fails when
// the resolution leaves root or does not finish. It returns a nil FileInfo
// and a nil error for a link that resolves to nothing. WriteTarContext and
// ReadTarContext both use it, so that a pack rejects the links that an import
// rejects. The error names the link and not its target.
//
// confinedLinkTarget cleans ".." elements lexically, as if every component
// of the target were a real directory. A component can be another link of
// the same tree, and the file system then resolves ".." from the
// link's destination, so a target such as "a/.." with "a" -> "." names the
// parent of root. os.Root refuses to resolve a path through such a link
// ("path escapes from parent"), and it reports ELOOP for a chain that is too
// deep. A link that resolves to nothing, or through a file that is not a
// directory, is dangling and stays allowed.
func resolveTarLink(root *os.Root, name string) (fs.FileInfo, error) {
	info, err := recoverStat(func() (fs.FileInfo, error) { return root.Stat(name) })
	switch {
	case err == nil:
		return info, nil
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return nil, nil
	case errors.Is(err, ErrTarRootPanic):
		return nil, fmt.Errorf("fsutil: tar symbolic link %q cannot be confirmed inside the target directory: %w", name, err)
	default:
		return nil, fmt.Errorf("fsutil: tar symbolic link %q resolves outside the target directory: %w", name, err)
	}
}

// recoverStat calls stat, which is os.Root.Stat on one link, and returns a
// panic of it as an error that wraps ErrTarRootPanic.
//
// Workaround: on Windows, os.Root resolves a symbolic link with
// rootCleanPath, which cleans the prefix, the link target and the rest of
// the path lexically. When that result is the path that the walk already
// opened up to the link, such as "d/x" -> "up/.." or "d/self" -> ".", the new
// path has no more elements than the walk index, and doInRoot (os/root_openat.go)
// panics with "index out of range" instead of returning an error.
// ReadTarContext and WriteTarContext must not crash on link content, so the
// panic becomes an error, and resolveTarLink then fails the link: it fails
// closed, which also rejects such a link that stays inside the root. The panic happens only on
// Windows; on other systems recoverStat returns the result of stat
// unchanged. Remove recoverStat when go.mod requires a Go version in which
// os.Root.Stat returns a result or an error for such a link on Windows. The
// doInRoot source in Go 1.26.1 through 1.26.12 and in Go 1.27.4 compares
// len(newparts) < i without the equal case.
func recoverStat(stat func() (fs.FileInfo, error)) (_ fs.FileInfo, err error) {
	defer recoverTarRootPanic(&err)
	return stat()
}

// confinedLinkTarget reports whether the symbolic link target linkname of
// the entry name, which is a local path in host form, stays inside the
// extraction root.
//
// The target must be relative under the host path rules. A joined path
// cannot be used for this check alone: filepath.Join drops the leading
// separator of a root-relative target such as "/etc" or `\etc` on
// Windows, where filepath.IsAbs reports false for it because it has no
// volume name, and Windows resolves it against the root of the current
// drive. A volume name ("C:x", `C:\x`, `\\server\share`) also makes the
// target leave the root. After these checks, the target joined with the
// directory of the entry must be local, so ".." elements cannot climb out
// of the root.
//
// The rules are the host rules: on Linux and macOS, a backslash and a colon
// are ordinary file name characters, so a target such as `\x` or "C:x"
// names a file in the directory of the link there.
func confinedLinkTarget(name, linkname string) bool {
	if linkname == "" || strings.Contains(linkname, "\x00") {
		return false
	}
	target := filepath.FromSlash(linkname)
	if filepath.IsAbs(target) || filepath.VolumeName(target) != "" || os.IsPathSeparator(target[0]) {
		return false
	}
	return filepath.IsLocal(filepath.Join(filepath.Dir(name), target))
}
