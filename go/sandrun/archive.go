// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"archive/tar"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// writeSyncArchive writes the files to w as one tar archive (PAX format,
// slash-separated relative names, owner 0). Regular files carry their mode
// (0644 or 0755); symbolic links are link entries unless skipLinks is set.
// Each regular file must have the same identity before its header is written.
// Its content must still have the hashed size and SHA-256 so the manifest
// describes what the guest receives. A change fails the archive, and
// so the upload, before the guest can extract it.
func writeSyncArchive(ctx context.Context, w io.Writer, root *os.Root, files []localFile, skipLinks bool) error {
	tw := tar.NewWriter(w)
	dirs := map[string]bool{}
	now := time.Now()
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.entry.Mode == modeSymlink && skipLinks {
			continue
		}
		// Parent directories first, so that the guest tar creates them with
		// a usable mode.
		var parents []string
		for d := path.Dir(f.rel); d != "." && !dirs[d]; d = path.Dir(d) {
			parents = append(parents, d)
		}
		for i := len(parents) - 1; i >= 0; i-- {
			dirs[parents[i]] = true
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: parents[i] + "/", Mode: 0o755, ModTime: now, Format: tar.FormatPAX}); err != nil {
				return err
			}
		}
		if f.entry.Mode == modeSymlink {
			header := &tar.Header{Typeflag: tar.TypeSymlink, Name: f.rel, Linkname: f.target, Mode: 0o777, ModTime: now, Format: tar.FormatPAX}
			if !utf8.ValidString(f.target) {
				// PAX defaults to UTF-8. Mark raw link targets so bsdtar
				// copies their bytes without converting them to its locale.
				header.PAXRecords = map[string]string{"hdrcharset": "BINARY"}
			}
			if err := tw.WriteHeader(header); err != nil {
				return err
			}
			continue
		}
		mode := int64(0o644)
		if f.entry.Mode == modeExecutable {
			mode = 0o755
		}
		if err := checkSyncFile(root, f.rel, f.identity); err != nil {
			return err
		}
		file, err := openSyncFile(root, f.rel, f.identity)
		if err != nil {
			return err
		}
		err = func() error {
			defer file.Close()
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: f.rel, Size: f.entry.Size, Mode: mode, ModTime: now, Format: tar.FormatPAX}); err != nil {
				return err
			}
			h := sha256.New()
			n, err := io.Copy(io.MultiWriter(tw, h), io.LimitReader(localContextReader{ctx: ctx, src: file}, f.entry.Size))
			if err != nil {
				return err
			}
			changed := n != f.entry.Size || hex.EncodeToString(h.Sum(nil)) != f.entry.SHA256
			if !changed {
				// A file that grew has more bytes after the hashed size.
				var extra [1]byte
				m, err := file.Read(extra[:])
				if err != nil && !errors.Is(err, io.EOF) {
					return err
				}
				changed = m > 0
			}
			if changed {
				return fmt.Errorf("sandrun: %s changed during the sync; sync again", f.rel)
			}
			return nil
		}()
		if err != nil {
			return err
		}
	}
	return tw.Close()
}

// extractStats counts what an extraction wrote.
type extractStats struct {
	files    int
	bytes    int64
	warnings []string
	// sharedFiles records actual hard links for the installed byte count.
	sharedFiles map[string][]*archiveSharedFile
}

type archiveExtractor struct {
	fileLimit  int64
	totalLimit int64
	link       func(*os.Root, string, string) error
	symlink    func(*os.Root, string, string) error
}

// extractArchive extracts the tar archive r into the directory dir, which
// must exist and be empty. It rejects entries with absolute paths, entries
// that resolve outside dir, symbolic links whose targets point outside dir
// and hard links to paths outside the archive. A hard link to a staged
// symbolic link links the symbolic link itself and the new name is checked
// like a symbolic link; extraction fails when the filesystem cannot link it.
// Malformed and absolute link
// targets fail at their entry. On Windows, a target that leaves dir as text
// also fails at its entry; on other systems verifyLinks decides containment
// in filesystem order, so a link whose ".." follows another link is accepted
// when it resolves inside dir. Distinct guest directory
// names must resolve to distinct directory entries. After the last entry, it
// checks every symbolic link again with the other links of the tree
// resolved (verifyLinks). Each regular file may hold at
// most fileLimit bytes and all files together at most totalLimit bytes.
// Entry types other than directories, regular files, symbolic links and
// hard links are skipped with a warning.
func (e archiveExtractor) extractArchive(ctx context.Context, r io.Reader, dir string) (*extractStats, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	st := &extractStats{}
	regular := map[string]bool{}
	// symlinks holds the staged names that currently are symbolic links, so
	// that a hard-link entry can name one of them.
	symlinks := map[string]bool{}
	fileNames := map[string][]archiveFileName{}
	directoryNames := archiveDirectoryNames{}
	var hasSymlinks bool
	tr := tar.NewReader(localContextReader{ctx: ctx, src: r})
	for {
		if err := ctx.Err(); err != nil {
			return st, err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			if err := verifyLinks(ctx, dir); err != nil {
				return st, err
			}
			if runtime.GOOS == "windows" && hasSymlinks {
				if err := e.repairDirectorySymlinks(ctx, root, dir, st); err != nil {
					return st, err
				}
				return st, verifyLinks(ctx, dir)
			}
			return st, nil
		}
		if err != nil {
			return st, err
		}
		name, ok, err := entryName(hdr.Name)
		if err != nil {
			return st, err
		}
		if !ok {
			continue // the root entry "./"
		}
		archiveName := normalizedArchiveName(hdr.Name)
		var archiveParent string
		if slash := strings.LastIndexByte(archiveName, '/'); slash >= 0 {
			archiveParent = archiveName[:slash]
		}
		mode := fs.FileMode(hdr.Mode).Perm()
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := directoryNames.mkdirAll(root, fileNames, name, archiveName, mode|0o700); err != nil {
				return st, err
			}
		case tar.TypeReg:
			entry := archiveFileName{local: name, archive: hdr.Name}
			key := archiveIndexKey(name)
			names := fileNames[key]
			var previous int
			if err := e.writeFile(st, name, hdr.Size, func() error {
				var err error
				previous, err = checkArchiveNameCollision(root, entry, names)
				if err != nil {
					return err
				}
				if err := directoryNames.mkdirAll(root, fileNames, filepath.Dir(name), archiveParent, 0o755); err != nil {
					return err
				}
				if err := directoryNames.checkEntry(root, entry); err != nil {
					return err
				}
				return writeEntry(ctx, root, name, mode, tr, hdr.Size)
			}); err != nil {
				return st, err
			}
			fileNames[key] = rememberArchiveFileName(names, previous, entry)
			regular[name] = true
			delete(symlinks, name)
			st.files++
		case tar.TypeSymlink:
			if !confinedLinkTarget(name, hdr.Linkname) {
				return st, fmt.Errorf("sandrun: the archive entry %s is a symbolic link that points outside the destination", filepath.ToSlash(name))
			}
			entry := archiveFileName{local: name, archive: hdr.Name, modeType: fs.ModeSymlink}
			key := archiveIndexKey(name)
			names := fileNames[key]
			previous, err := checkArchiveNameCollision(root, entry, names)
			if err != nil {
				return st, err
			}
			if err := directoryNames.mkdirAll(root, fileNames, filepath.Dir(name), archiveParent, 0o755); err != nil {
				return st, err
			}
			if err := directoryNames.checkEntry(root, entry); err != nil {
				return st, err
			}
			if err := root.Remove(name); err == nil && previous >= 0 {
				names = slices.Delete(names, previous, previous+1)
				fileNames[key] = names
				previous = -1
			}
			if err := e.createSymlink(root, filepath.FromSlash(hdr.Linkname), name); err != nil {
				st.warnSymlink(name)
				continue
			}
			hasSymlinks = true
			delete(regular, name)
			symlinks[name] = true
			fileNames[key] = rememberArchiveFileName(names, previous, entry)
			st.files++
		case tar.TypeLink:
			target, ok, err := entryName(hdr.Linkname)
			if err != nil || !ok || (!regular[target] && !symlinks[target]) {
				return st, fmt.Errorf("sandrun: the archive entry %s is a hard link to a path outside the archive", filepath.ToSlash(name))
			}
			targetIsSymlink := symlinks[target]
			entry := archiveFileName{local: name, archive: hdr.Name}
			if targetIsSymlink {
				// The collision check skips a record whose type differs from the
				// staged entry, so record what the link creates.
				entry.modeType = fs.ModeSymlink
			}
			key := archiveIndexKey(name)
			names := fileNames[key]
			previous, err := checkArchiveNameCollision(root, entry, names)
			if err != nil {
				return st, err
			}
			if err := directoryNames.mkdirAll(root, fileNames, filepath.Dir(name), archiveParent, 0o755); err != nil {
				return st, err
			}
			if err := directoryNames.checkEntry(root, entry); err != nil {
				return st, err
			}
			if targetIsSymlink {
				// The new name is another name for the symbolic link itself,
				// in a directory that can differ from the one of the staged
				// name, so the same target text can resolve elsewhere. Apply
				// the text check of a symbolic link to the new name; verifyLinks
				// resolves both names after the last entry.
				linkname, err := root.Readlink(target)
				if err != nil {
					return st, err
				}
				if !confinedLinkTarget(name, filepath.ToSlash(linkname)) {
					return st, fmt.Errorf("sandrun: the archive entry %s is a hard link to a symbolic link that points outside the destination", filepath.ToSlash(name))
				}
			}
			// A hard link whose source is the staged entry of its own name
			// (file, then ./file linked to file) already has the content that
			// the entry names. Removing the destination first would remove the
			// source, so keep the staged entry and update only the bookkeeping.
			sameEntry := target == name || (previous >= 0 && names[previous].local == target)
			if !sameEntry {
				_ = root.Remove(name)
				if err := e.link(root, target, name); err != nil {
					if targetIsSymlink {
						// Copying would follow the symbolic link and store its
						// referent, not the link, so the copy fallback stays limited
						// to regular files.
						return st, fmt.Errorf("sandrun: the archive entry %s is a hard link to the symbolic link %s, which the destination filesystem cannot link: %w", filepath.ToSlash(name), filepath.ToSlash(target), err)
					}
					if err := e.copyFile(ctx, root, st, target, name); err != nil {
						return st, err
					}
				} else if !targetIsSymlink {
					if err := st.rememberSharedFile(root, target, name); err != nil {
						return st, err
					}
				}
			}
			fileNames[key] = rememberArchiveFileName(names, previous, entry)
			if targetIsSymlink {
				hasSymlinks = true
				delete(regular, name)
				symlinks[name] = true
			} else {
				regular[name] = true
				delete(symlinks, name)
			}
			st.files++
		default:
			st.warnings = append(st.warnings, fmt.Sprintf("%s: skipped an archive entry of an unsupported type", filepath.ToSlash(name)))
		}
	}
}

func (e archiveExtractor) createSymlink(root *os.Root, target, name string) error {
	if e.symlink != nil {
		return e.symlink(root, target, name)
	}
	return root.Symlink(target, name)
}

func (st *extractStats) warnSymlink(name string) {
	st.warnings = append(st.warnings, fmt.Sprintf("%s: the symbolic link could not be created", filepath.ToSlash(name)))
}

type archiveDirectoryNames map[string]archiveDirectoryName

type archiveDirectoryName struct {
	info     fs.FileInfo
	spelling string
}

func (entry archiveDirectoryName) displayName(local string) string {
	if entry.spelling != "" {
		return entry.spelling
	}
	return filepath.ToSlash(local)
}

// windowsArchiveDirectories indexes original directory spellings by their
// local paths. A backslash can introduce a local directory without a
// corresponding archive directory, so only index prefixes at slash boundaries.
func windowsArchiveDirectories(archiveDir string) map[string]string {
	if archiveDir == "" {
		return nil
	}
	spellings := make(map[string]string)
	local := filepath.FromSlash(archiveDir)
	// Work toward the root so that when a navigation component cleans to
	// the same path as an ancestor, the ancestor supplies the spelling.
	for archiveDir != "" {
		spellings[filepath.Clean(local)] = archiveDir
		slash := strings.LastIndexByte(archiveDir, '/')
		if slash < 0 {
			break
		}
		archiveDir = archiveDir[:slash]
		local = local[:slash]
	}
	return spellings
}

// mkdirAll checks each directory spelling against the staging filesystem.
// Directory identity catches aliases even when their spellings do not fold
// to the same case. A newly created directory cannot alias an existing one.
// A staged file, symbolic link or hard link under a different spelling of a
// directory name is reported as a collision too: files is the index of the
// staged non-directory entries.
func (names archiveDirectoryNames) mkdirAll(root *os.Root, files map[string][]archiveFileName, dir, archiveDir string, mode fs.FileMode) error {
	var spellings map[string]string
	if runtime.GOOS == "windows" {
		// os.Root cleans Windows paths before looking up their components.
		dir = filepath.Clean(dir)
		spellings = windowsArchiveDirectories(archiveDir)
	}
	var prefix string
	for _, component := range splitPath(dir) {
		if component == "." {
			continue
		}
		if prefix == "" {
			prefix = component
		} else {
			// Keep ".." after a symbolic link for os.Root to resolve.
			prefix += string(filepath.Separator) + component
		}
		if component == ".." {
			continue
		}

		spelling := prefix
		if runtime.GOOS == "windows" {
			spelling = spellings[prefix]
		}
		info, err := root.Lstat(prefix)
		if errors.Is(err, fs.ErrNotExist) {
			if err := root.MkdirAll(prefix, mode); err != nil {
				return err
			}
			info, err = root.Lstat(prefix)
			if err != nil {
				return err
			}
			names[prefix] = archiveDirectoryName{info: info, spelling: spelling}
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			if spelling == "" {
				spelling = filepath.ToSlash(prefix)
			}
			if err := checkArchiveDirectoryAlias(root, files, prefix, spelling, info); err != nil {
				return err
			}
			continue
		}
		entry := archiveDirectoryName{info: info, spelling: spelling}
		if previous := names[prefix]; os.SameFile(previous.info, info) {
			if previous.spelling != "" && spelling != "" && previous.spelling != spelling {
				return &archiveNameCollision{earlier: previous.spelling, later: spelling}
			}
			if previous.spelling == "" && spelling != "" {
				names[prefix] = entry
			}
			continue
		}
		if err := names.claim(root, prefix, component, entry); err != nil {
			return err
		}
	}
	// Let os.Root validate a final symbolic link or navigation component.
	return root.MkdirAll(dir, mode)
}

func (names archiveDirectoryNames) claim(root *os.Root, name, component string, entry archiveDirectoryName) error {
	for previous, claimed := range names {
		if !os.SameFile(claimed.info, entry.info) {
			continue
		}
		current, err := root.Lstat(previous)
		if err != nil || !os.SameFile(current, entry.info) {
			continue // A later entry can replace an empty directory or a symbolic link to its parent.
		}
		// A symbolic link can lead to the same directory with the same
		// final component. Keep both lookups for later spelling checks.
		if filepath.Base(previous) != component ||
			(claimed.spelling != "" && entry.spelling != "" && path.Base(claimed.spelling) != path.Base(entry.spelling)) {
			return &archiveNameCollision{earlier: claimed.displayName(previous), later: entry.displayName(name)}
		}
	}
	names[name] = entry
	return nil
}

// checkEntry rejects a regular file, symbolic link or hard link whose local
// path is a staged directory that the archive spelled differently, such as
// the empty directory Logs followed by the file logs on a case-insensitive
// volume. Writing the entry would otherwise remove that directory. The same
// archive name replaces the directory as before. A symbolic link that leads
// to the directory under another path with the same final component is not an
// alias either, which matches claim.
func (names archiveDirectoryNames) checkEntry(root *os.Root, entry archiveFileName) error {
	if len(names) == 0 {
		return nil
	}
	info, err := root.Lstat(entry.local)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return nil
	}
	spelling := normalizedArchiveName(entry.archive)
	for previous, claimed := range names {
		if !os.SameFile(claimed.info, info) {
			continue
		}
		current, err := root.Lstat(previous)
		if err != nil || !os.SameFile(current, info) {
			continue // A later entry replaced the directory this record described.
		}
		earlier := claimed.displayName(previous)
		if filepath.Base(previous) != filepath.Base(entry.local) || path.Base(earlier) != path.Base(spelling) {
			return &archiveNameCollision{earlier: earlier, later: entry.archive}
		}
	}
	return nil
}

// checkArchiveDirectoryAlias is the reverse of checkEntry: a directory entry
// or a parent directory (local, spelled as spelling) resolves to the staged
// non-directory entry info. The same spelling keeps the existing outcome of
// os.Root; a different spelling is a collision. A name that only shares the
// file identity of a hard link is not the entry itself.
func checkArchiveDirectoryAlias(root *os.Root, files map[string][]archiveFileName, local, spelling string, info fs.FileInfo) error {
	for _, previous := range files[archiveIndexKey(local)] {
		if previous.local != local {
			other, err := root.Lstat(previous.local)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if !os.SameFile(info, other) {
				continue
			}
			alias, err := sameArchiveDirectoryEntry(root, local, previous.local)
			if err != nil {
				return err
			}
			if !alias {
				continue
			}
		}
		earlier := normalizedArchiveName(previous.archive)
		// Another local path with the same final component and spelling is a
		// symbolic link to the parent, which is not an alias (see claim).
		same := earlier == spelling
		if previous.local != local {
			same = filepath.Base(previous.local) == filepath.Base(local) && path.Base(earlier) == path.Base(spelling)
		}
		if !same {
			return &archiveNameCollision{earlier: previous.archive, later: spelling}
		}
	}
	return nil
}

type archiveFileName struct {
	local    string
	archive  string
	modeType fs.FileMode
}

func rememberArchiveFileName(names []archiveFileName, previous int, entry archiveFileName) []archiveFileName {
	if previous >= 0 {
		names = slices.Delete(names, previous, previous+1)
	}
	for i, name := range names {
		if name.local == entry.local {
			names[i] = entry
			return names
		}
	}
	return append(names, entry)
}

// archiveIndexKey is the key of the regular-file index for a local path: the
// Unicode- and case-folded spelling that the staging filesystem resolves.
func archiveIndexKey(local string) string {
	return foldNormalizedCase(archiveIndexName(local, runtime.GOOS == "windows"))
}

// archiveIndexName returns the spelling of a local path under which the host
// reaches its directory entry. entryName keeps the archive spelling, so
// "a//b" and "a/./b" stay distinct local names although every host resolves
// them to a/b. Empty and "." components never name an entry. On Windows,
// os.Root also cleans the whole path before it looks up its components, so a
// backslash separates components and a ".." component removes its parent as
// text. Other hosts resolve ".." in filesystem order, so it stays in the name
// (see mkdirAll). windows is a parameter so that tests can check the Windows
// rules on any host.
//
// The result is only an index key. Names for diagnostics and for filesystem
// calls stay as the archive spelled them, and checkArchiveNameCollision
// confirms each candidate against the staged entries.
func archiveIndexName(local string, windows bool) string {
	var components []string
	for _, component := range strings.FieldsFunc(local, func(r rune) bool { return r == '/' || (windows && r == '\\') }) {
		switch {
		case component == ".":
		case windows && component == ".." && len(components) > 0 && components[len(components)-1] != "..":
			components = components[:len(components)-1]
		default:
			components = append(components, component)
		}
	}
	return strings.Join(components, "/")
}

// A normalized, case-folded match is only a candidate. Use Lstat to identify
// the staged entry itself, including a symbolic link. Return its record index
// so an allowed replacement can update the archive name and type.
// Check entry names before parent aliases so an entry collision reports the
// full archive names.
func checkArchiveNameCollision(root *os.Root, entry archiveFileName, names []archiveFileName) (int, error) {
	if len(names) == 0 {
		return -1, nil
	}
	info, err := root.Lstat(entry.local)
	if errors.Is(err, fs.ErrNotExist) {
		return -1, nil
	}
	if err != nil {
		return -1, err
	}
	for i, previous := range names {
		if previous.modeType != info.Mode().Type() {
			continue
		}
		if previous.local != entry.local {
			other, err := root.Lstat(previous.local)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return -1, err
			}
			if !os.SameFile(info, other) {
				continue
			}
			alias, err := sameArchiveDirectoryEntry(root, entry.local, previous.local)
			if err != nil {
				return -1, err
			}
			if !alias {
				continue
			}
		}

		regularPair := entry.modeType == 0 && previous.modeType == 0
		symlinkPair := entry.modeType == fs.ModeSymlink && previous.modeType == fs.ModeSymlink
		// A regular file and a symbolic link share one local path when the host
		// maps different archive spellings (for example x\y and x/y on Windows)
		// to it. Only the archive spelling decides whether this is a replacement.
		mixedPair := entry.modeType != previous.modeType
		if (regularPair || symlinkPair || mixedPair) && normalizedArchiveName(entry.archive) != normalizedArchiveName(previous.archive) {
			return -1, &archiveNameCollision{earlier: previous.archive, later: entry.archive}
		}
		return i, nil
	}
	return -1, nil
}

// A hard link can share the file identity of a different directory entry.
func sameArchiveDirectoryEntry(root *os.Root, a, b string) (bool, error) {
	dir := filepath.Dir(a)
	if otherDir := filepath.Dir(b); dir != otherDir {
		parent, err := root.Stat(dir)
		if err != nil {
			return false, err
		}
		otherParent, err := root.Stat(otherDir)
		if err != nil {
			return false, err
		}
		if !os.SameFile(parent, otherParent) {
			return false, nil
		}
	}

	first, second := filepath.Base(a), filepath.Base(b)
	if first == second {
		return true, nil
	}
	directory, err := root.Open(dir)
	if err != nil {
		return false, err
	}
	defer directory.Close()
	entries, err := directory.ReadDir(-1)
	if err != nil {
		return false, err
	}
	var firstExists, secondExists bool
	for _, entry := range entries {
		firstExists = firstExists || entry.Name() == first
		secondExists = secondExists || entry.Name() == second
	}
	return !firstExists || !secondExists, nil
}

type archiveNameCollision struct {
	earlier string
	later   string
}

func (e *archiveNameCollision) Error() string {
	return fmt.Sprintf("sandrun: the archive entries %+q and %+q conflict on the destination filesystem", e.earlier, e.later)
}

// entryName returns the local form of a tar entry name. ok is false for the
// root entry. An absolute name or one that leaves the root is an error.
func entryName(n string) (string, bool, error) {
	// Reject absolute names first: normalization turns "/" into the empty
	// name, which would otherwise be accepted as the root entry.
	if strings.HasPrefix(n, "/") || strings.HasPrefix(n, `\`) || (len(n) >= 2 && n[1] == ':') {
		return "", false, fmt.Errorf("sandrun: the archive entry %q has an absolute path", n)
	}
	clean := normalizedArchiveName(n)
	if clean == "" || clean == "." {
		return "", false, nil
	}
	local := filepath.FromSlash(clean)
	if !filepath.IsLocal(local) {
		return "", false, fmt.Errorf("sandrun: the archive entry %q leaves the destination", n)
	}
	return local, true, nil
}

// normalizedArchiveName keeps the tar spelling before host separator conversion.
func normalizedArchiveName(name string) string {
	return strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/")
}

// writeEntry writes one regular file in an existing directory inside root,
// replacing an existing entry of the same name.
func writeEntry(ctx context.Context, root *os.Root, name string, mode fs.FileMode, r io.Reader, size int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_ = root.Remove(name)
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode|0o600)
	if err != nil {
		return err
	}
	// Expose only Read and Write so io.Copy checks the context on both
	// sides of each bounded chunk, including when a read returns data
	// after cancellation.
	n, err := io.Copy(localContextWriter{ctx: ctx, dst: f}, io.LimitReader(localContextReader{ctx: ctx, src: r}, size))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err == nil && n != size {
		err = io.ErrUnexpectedEOF
	}
	return err
}

func (e archiveExtractor) writeFile(st *extractStats, name string, size int64, write func() error) error {
	if size > e.fileLimit {
		return &LimitError{Operation: "download", FileLimit: e.fileLimit, TotalLimit: e.totalLimit, Paths: []PathSize{{Path: filepath.ToSlash(name), Size: size}}}
	}
	if st.bytes+size > e.totalLimit {
		return &LimitError{Operation: "download", FileLimit: e.fileLimit, TotalLimit: e.totalLimit, Total: st.bytes + size}
	}
	if err := write(); err != nil {
		return err
	}
	st.bytes += size
	return nil
}

func (e archiveExtractor) copyFile(ctx context.Context, root *os.Root, st *extractStats, from, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	src, err := root.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	return e.writeFile(st, to, info.Size(), func() error {
		return writeEntry(ctx, root, to, info.Mode().Perm(), src, info.Size())
	})
}

// confinedLinkTarget reports whether the symbolic link target linkname of
// the entry name (a local path) can stay inside the extraction root. The
// target must be a nonempty relative path under the local path rules,
// without a NUL byte, a volume name or a leading separator.
//
// On Windows the system resolves ".." lexically, so the target joined with
// the directory of the entry must also be local as text. On other systems the
// filesystem resolves a ".." element after a link from the target of that
// link, not from the link itself, so the text alone does not decide whether a
// target leaves the root (with shortcut -> projects/current, the target
// shortcut/../../notes.txt of a link in the root reaches notes.txt). The
// check then leaves containment to verifyLinks, which resolves the staged
// tree in filesystem order after the last entry and rejects the extraction
// when a target leaves the root or cannot be resolved.
func confinedLinkTarget(name, linkname string) bool {
	if linkname == "" || strings.Contains(linkname, "\x00") {
		return false
	}
	target := filepath.FromSlash(linkname)
	if filepath.IsAbs(target) || filepath.VolumeName(target) != "" || os.IsPathSeparator(target[0]) {
		return false
	}
	if runtime.GOOS != "windows" {
		return true
	}
	return filepath.IsLocal(filepath.Join(filepath.Dir(name), target))
}

// maxLinkHops bounds the symbolic links that verifyLinks follows for one
// path. A longer chain is rejected; operating systems stop much earlier
// (Linux after 40 links).
const maxLinkHops = 255

// verifyLinks checks every symbolic link in the extracted tree dir: its
// target, resolved from the directory where the link really is and through
// the other links of the tree, must stay inside dir. confinedLinkTarget
// checks a target only as text, and an entry name or a target that passes
// through another link can point elsewhere: with a/b -> .., the link
// a/b/l -> ../x is the link l in dir, whose target leaves dir.
func verifyLinks(ctx context.Context, dir string) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		ok, err := resolvesInside(dir, rel)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("sandrun: the archive entry %s is a symbolic link that resolves outside the destination", filepath.ToSlash(rel))
		}
		return nil
	})
}

// resolvesInside resolves the local path rel inside dir like the operating
// system does: element by element, following each symbolic link. It reports
// whether every step stays inside dir. After an element that does not
// exist, the rest of the path is checked as text.
func resolvesInside(dir, rel string) (bool, error) {
	res, err := resolveLocalPath(dir, rel)
	return res.inside, err
}

// resolvesToDirectory reports whether the local path rel resolves inside dir,
// through the symbolic links of the tree, to an existing directory. It uses
// the same resolution as resolvesInside, so the same maxLinkHops bound applies
// and the answer does not depend on the type of the links on the way: the
// operating system cannot follow every link that this resolution follows
// (os.Root.Stat stops after eight links, and a Windows file symbolic link
// cannot be traversed as a directory).
func resolvesToDirectory(dir, rel string) (bool, error) {
	_, ok, err := directoryReferentHops(dir, rel)
	return ok, err
}

// directoryReferentHops is resolvesToDirectory that also returns how many
// symbolic links the resolution of rel followed, rel itself included.
func directoryReferentHops(dir, rel string) (hops int, ok bool, err error) {
	res, err := resolveLocalPath(dir, rel)
	if err != nil || !res.inside || res.missing {
		return 0, false, err
	}
	info, err := os.Lstat(filepath.Join(append([]string{dir}, res.cur...)...))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return res.hops, info.IsDir(), nil
}

// directoryLinkRepairOrder returns the links among rels, local paths below
// dir, that resolve to an existing directory, ordered so that every link comes
// after the links on its own resolution path: fewer followed links first, then
// the order of rels. When the recreation of a link fails, the links that name it
// are then still to come, so they lose their referent and stay file links.
func directoryLinkRepairOrder(dir string, rels []string) ([]string, error) {
	type candidate struct {
		rel  string
		hops int
	}
	var candidates []candidate
	for _, rel := range rels {
		hops, ok, err := directoryReferentHops(dir, rel)
		if err != nil {
			return nil, err
		}
		if ok {
			candidates = append(candidates, candidate{rel, hops})
		}
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int { return cmp.Compare(a.hops, b.hops) })
	ordered := make([]string, len(candidates))
	for i, c := range candidates {
		ordered[i] = c.rel
	}
	return ordered, nil
}

// localResolution is the result of resolveLocalPath. cur holds the elements
// of the resolved path below dir, missing reports whether an element of that
// path does not exist, and hops counts the symbolic links that the resolution
// followed. cur, missing and hops are meaningful only when inside is true.
type localResolution struct {
	cur     []string
	missing bool
	inside  bool
	hops    int
}

// resolveLocalPath resolves rel as resolvesInside describes.
func resolveLocalPath(dir, rel string) (localResolution, error) {
	return resolveArchivePath(rel, func(name string) (fs.FileInfo, error) {
		return os.Lstat(filepath.Join(dir, name))
	}, func(name string) (string, error) {
		return os.Readlink(filepath.Join(dir, name))
	})
}

func resolveArchivePath(rel string, lstat func(string) (fs.FileInfo, error), readlink func(string) (string, error)) (localResolution, error) {
	pending := splitPath(rel)
	var cur []string
	missing := false
	hops := 0
	for len(pending) > 0 {
		el := pending[0]
		pending = pending[1:]
		switch el {
		case "", ".":
			continue
		case "..":
			if len(cur) == 0 {
				return localResolution{}, nil
			}
			cur = cur[:len(cur)-1]
			continue
		}
		cur = append(cur, el)
		if missing {
			continue
		}
		name := filepath.Join(cur...)
		info, err := lstat(name)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			missing = true
			continue
		}
		if err != nil {
			return localResolution{}, err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		if hops++; hops > maxLinkHops {
			return localResolution{}, nil
		}
		target, err := readlink(name)
		if err != nil {
			return localResolution{}, err
		}
		if target == "" || filepath.IsAbs(target) || filepath.VolumeName(target) != "" || os.IsPathSeparator(target[0]) {
			return localResolution{}, nil
		}
		// The target replaces the link, relative to the link's directory.
		// It is not cleaned: a ".." after a link leaves the link's target,
		// not the link.
		cur = cur[:len(cur)-1]
		pending = append(splitPath(target), pending...)
	}
	return localResolution{cur: cur, missing: missing, inside: true, hops: hops}, nil
}

// splitPath splits a local path at every separator of the local system.
func splitPath(p string) []string {
	return strings.FieldsFunc(p, func(r rune) bool { return r < 0x80 && os.IsPathSeparator(uint8(r)) })
}
