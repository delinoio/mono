// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"

	"connectrpc.com/connect"
	"golang.org/x/text/unicode/norm"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Manifest modes. They use the Git file modes, so a manifest entry tells a
// regular file, an executable file and a symbolic link apart.
const (
	modeFile       uint32 = 0o100644
	modeExecutable uint32 = 0o100755
	modeSymlink    uint32 = 0o120000
	modeGitlink           = "160000"
	indexSymlink          = "120000"
)

// Bound reads of placeholder files while allowing targets as long as the
// extended Windows path limit, even when encoded as UTF-8.
const maxSymlinkPlaceholderBytes = 128 << 10

// manifestVersion is the version of the guest manifest format.
const manifestVersion = 1

// manifest is the guest sync manifest <workspace_path>.sandrun-sync.json.
type manifest struct {
	Version int                      `json:"version"`
	Files   map[string]manifestEntry `json:"files"`
	// PathsValidated records that the SDK validated the UTF-8 of each path.
	PathsValidated bool `json:"paths_validated,omitempty"`
}

// manifestEntry is one synced path. SHA256 is the hash of the file content,
// or of the link target of a symbolic link.
type manifestEntry struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Mode   uint32 `json:"mode"`
}

// parseManifest returns the manifest in b, or an empty manifest when b is
// not a valid manifest: an unreadable manifest counts as empty. A manifest
// that is not valid UTF-8 is unreadable, because json.Unmarshal would
// silently replace each invalid byte with U+FFFD and so alias distinct paths.
// It drops each entry whose path is not valid on a guest with osys and returns
// the number of dropped entries.
func parseManifest(b []byte, osys sandrunv1.GuestOs) (manifest, int) {
	var m manifest
	if !utf8.Valid(b) {
		return manifest{Version: manifestVersion, Files: map[string]manifestEntry{}}, 0
	}
	if err := json.Unmarshal(b, &m); err != nil || m.Version != manifestVersion || m.Files == nil {
		return manifest{Version: manifestVersion, Files: map[string]manifestEntry{}}, 0
	}
	dropped := 0
	for p := range m.Files {
		if !validGuestRelPath(p, osys) {
			delete(m.Files, p)
			dropped++
		}
	}
	return m, dropped
}

// localFile is one file of the local file list.
type localFile struct {
	rel      string // slash-separated path relative to the sync root
	entry    manifestEntry
	target   string      // link target of a symbolic link, slash-separated
	identity os.FileInfo // identity of the regular file hashed for this entry
}

// localList is the result of the local file selection.
type localList struct {
	files []localFile
	// skipped lists submodules and nested repositories, which sync does
	// not enter.
	skipped []string
}

type gitIndexEntry struct {
	mode      string
	stageZero bool
}

func (e gitIndexEntry) isSymlink() bool {
	return e.stageZero && e.mode == indexSymlink
}

func openSyncRoot(dir string) (*os.Root, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, localError(connect.CodeFailedPrecondition, errors.New("sandrun: sync needs git on the local machine"))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, localError(connect.CodeInvalidArgument, fmt.Errorf("sandrun: local directory: %w", err))
	}
	return root, nil
}

// listLocalFiles selects tracked and unignored files with Git and excludes
// skipped trees using the guest path comparison before hashing. Git and the
// file reads use the directory that root holds open. The scan returns an error
// when the path of root names another directory afterwards.
func listLocalFiles(ctx context.Context, root *os.Root, osys sandrunv1.GuestOs) (*localList, error) {
	// A root that cannot open its directory gets no Git binding. The scan still
	// runs to report the file or caller error, and it cannot succeed.
	dir, openErr := root.Open(".")
	if openErr == nil {
		defer dir.Close()
	}
	list, err := selectLocalFiles(ctx, root, dir, osys)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	rootErr := checkSyncRoot(root)
	var changed *syncFileChangedError
	switch {
	case errors.As(rootErr, &changed):
		return nil, rootErr
	case err != nil:
		return nil, err
	case openErr != nil:
		return nil, openErr
	case rootErr != nil:
		return nil, rootErr
	}
	return list, nil
}

// errSyncRootChanged reports that the path of the local directory no longer
// names the directory that the sync opened.
func errSyncRootChanged() error {
	return &syncFileChangedError{rel: "the local directory", reason: syncRootChanged}
}

// checkSyncRoot reports a change when the path of root names no directory or
// another directory than the one that root holds open.
func checkSyncRoot(root *os.Root) error {
	opened, err := root.Stat(".")
	if err != nil {
		return err
	}
	named, err := os.Stat(root.Name())
	if err != nil || !os.SameFile(opened, named) {
		return errSyncRootChanged()
	}
	return nil
}

// selectLocalFiles is listLocalFiles without the check of the root path. dir is
// the open directory of root, or nil when it could not be opened.
func selectLocalFiles(ctx context.Context, root *os.Root, dir *os.File, osys sandrunv1.GuestOs) (*localList, error) {
	git := func(args ...string) ([]byte, error) {
		return runGit(ctx, dir, root.Name(), args...)
	}
	inside, err := git("rev-parse", "--is-inside-work-tree")
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	var changed *syncFileChangedError
	if errors.As(err, &changed) {
		return nil, err
	}
	if err != nil || strings.TrimSpace(string(inside)) != "true" {
		return nil, localError(connect.CodeFailedPrecondition, ErrNotGitWorkTree)
	}
	listed, err := git("ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	staged, err := git("ls-files", "-z", "--stage")
	if err != nil {
		return nil, err
	}
	// Read Git's file types and the executable bit, which Windows does not
	// keep. Only a stage-zero link entry can identify a text placeholder.
	index := map[string]gitIndexEntry{}
	hasIndexedSymlink := false
	for _, rec := range splitNUL(staged) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		meta, p, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		if fields := strings.Fields(meta); len(fields) == 3 {
			entry := gitIndexEntry{mode: fields[0], stageZero: fields[2] == "0"}
			index[p] = entry
			hasIndexedSymlink = hasIndexedSymlink || entry.isSymlink()
		}
	}
	symlinkPlaceholders := false
	if hasIndexedSymlink {
		value, err := git("config", "--type=bool", "--default", "true", "--get", "core.symlinks")
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err != nil {
			return nil, err
		}
		symlinkPlaceholders = strings.TrimSpace(string(value)) == "false"
	}
	out := &localList{}
	seen := map[string]bool{}
	nested := newNestedWorktrees(root)
	paths := splitNUL(listed)
	candidates := paths[:0]
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if seen[p] {
			continue // a conflicted path is listed once per stage
		}
		seen[p] = true
		if strings.HasSuffix(p, "/") {
			// An untracked directory that git does not enter: a nested
			// repository.
			out.skipped = append(out.skipped, strings.TrimSuffix(p, "/"))
			continue
		}
		entry := index[p]
		if entry.mode == modeGitlink {
			out.skipped = append(out.skipped, p)
			continue
		}
		if !validRelPath(p) {
			return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: git listed a path that is not a local relative path: %q", p))
		}
		// The outer index can still track a path below a nested repository or
		// linked worktree, and then git lists that path without a directory
		// marker. Sync does not enter a nested worktree, so skip such a path.
		if top := nested.topRoot(path.Dir(p)); top != "" {
			if !nested.reported[top] {
				nested.reported[top] = true
				out.skipped = append(out.skipped, top)
			}
			continue
		}
		candidates = append(candidates, p)
	}

	// Git can list a file before the skipped root that aliases its parent.
	// Collect all the roots before opening any selected file.
	isSkipped := skippedMatcher(out.skipped, localSkippedPathKey(osys))
	for _, p := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if isSkipped(p) {
			continue
		}
		entry := index[p]
		f, ok, err := readLocalFile(ctx, root, p, entry.mode, symlinkPlaceholders && entry.isSymlink())
		if err != nil {
			// A caller cancellation or deadline that ended before the lookup,
			// open or readlink failed takes precedence over the file error.
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, err
		}
		if ok {
			out.files = append(out.files, f)
		}
	}
	sort.Slice(out.files, func(i, j int) bool { return out.files[i].rel < out.files[j].rel })
	sort.Strings(out.skipped)
	return out, nil
}

// nestedWorktrees finds directories below the sync root that are the root of
// another Git working tree. A directory is such a root when it holds a ".git"
// directory (a nested repository) or a ".git" file that starts with "gitdir:"
// (a linked worktree or a submodule checkout).
type nestedWorktrees struct {
	root *os.Root
	// tops memoizes the outermost nested worktree root of a directory, or ""
	// when the directory is not inside one.
	tops map[string]string
	// reported records the roots already added to the skipped list.
	reported map[string]bool
}

func newNestedWorktrees(root *os.Root) *nestedWorktrees {
	return &nestedWorktrees{root: root, tops: map[string]string{}, reported: map[string]bool{}}
}

// topRoot returns the outermost nested worktree root that is dir or one of its
// parents, or "" when there is none. The sync root itself never counts. dir is
// a slash-separated path relative to the sync root; "." is the sync root.
func (n *nestedWorktrees) topRoot(dir string) string {
	if dir == "." || dir == "" {
		return ""
	}
	if top, ok := n.tops[dir]; ok {
		return top
	}
	top := n.topRoot(path.Dir(dir))
	if top == "" && n.isRoot(dir) {
		top = dir
	}
	n.tops[dir] = top
	return top
}

// isRoot reports whether dir is a directory that holds a Git directory or
// gitfile. A symbolic link at dir or at one of its parents is never a root, even
// when it resolves to a nested worktree: sync syncs the link itself and treats
// the paths below it as missing. isRoot treats a lookup failure as "not a
// nested worktree": the file read that follows reports real errors.
func (n *nestedWorktrees) isRoot(dir string) bool {
	if info, err := lookupLocalFile(n.root, dir); err != nil || info == nil || !info.IsDir() {
		return false
	}
	name := filepath.FromSlash(dir + "/.git")
	info, err := n.root.Lstat(name)
	if err != nil {
		return false
	}
	if info.IsDir() {
		return true
	}
	if !info.Mode().IsRegular() {
		return false
	}
	f, err := n.root.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	var head [len("gitdir:")]byte
	if _, err := io.ReadFull(f, head[:]); err != nil {
		return false
	}
	return string(head[:]) == "gitdir:"
}

// lookupLocalFile returns the entry at rel, or nil for an absent path or a
// path below a nondirectory. It reports a symbolic link at the final component
// without following it.
func lookupLocalFile(root *os.Root, rel string) (os.FileInfo, error) {
	name := filepath.FromSlash(rel)
	if !filepath.IsLocal(name) {
		return nil, &syncFileChangedError{rel: rel, reason: syncFileOutsideRoot}
	}
	// Lstat follows symbolic links in parent components, so check each
	// parent from the root outwards before looking up the final component.
	for i := range rel {
		if rel[i] != '/' {
			continue
		}
		info, err := root.Lstat(filepath.FromSlash(rel[:i]))
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, nil
		}
	}

	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	return info, err
}

type syncFileChange string

const (
	syncFileIdentityChanged syncFileChange = "syncFileIdentityChanged"
	syncFileNotRegular      syncFileChange = "syncFileNotRegular"
	syncFileOutsideRoot     syncFileChange = "syncFileOutsideRoot"
	syncRootChanged         syncFileChange = "syncRootChanged"
)

type syncFileChangedError struct {
	rel    string
	reason syncFileChange
}

func (e *syncFileChangedError) Error() string {
	return fmt.Sprintf("sandrun: %s changed during the sync; sync again", e.rel)
}

func checkSyncFile(root *os.Root, rel string, expected os.FileInfo) error {
	info, err := lookupLocalFile(root, rel)
	if err != nil {
		if _, changed := err.(*syncFileChangedError); changed {
			return err
		}
		return &syncFileChangedError{rel: rel, reason: syncFileIdentityChanged}
	}
	return checkSyncFileInfo(rel, expected, info)
}

func checkSyncFileInfo(rel string, expected, info os.FileInfo) error {
	switch {
	case info == nil || info.Mode()&os.ModeSymlink != 0:
		return &syncFileChangedError{rel: rel, reason: syncFileIdentityChanged}
	case !info.Mode().IsRegular():
		return &syncFileChangedError{rel: rel, reason: syncFileNotRegular}
	case !os.SameFile(expected, info):
		return &syncFileChangedError{rel: rel, reason: syncFileIdentityChanged}
	}
	return nil
}

// openSyncFile checks the file handle before the caller can read it. Recheck
// the path after opening because Root allows links that stay inside the root.
func openSyncFile(root *os.Root, rel string, expected os.FileInfo) (*os.File, error) {
	file, err := root.OpenFile(filepath.FromSlash(rel), syncFileOpenFlags, 0)
	if err != nil {
		// A file that was removed, replaced or changed in type reports a
		// change. A file that is still the listed regular file but cannot be
		// opened (for example, because of its permissions) keeps the open error,
		// so the caller sees the real cause and the path.
		if checkSyncFile(root, rel, expected) == nil {
			return nil, fmt.Errorf("sandrun: open %s for the sync: %w", rel, err)
		}
		return nil, &syncFileChangedError{rel: rel, reason: syncFileIdentityChanged}
	}
	info, err := file.Stat()
	if err == nil {
		err = checkSyncFileInfo(rel, expected, info)
	}
	if err == nil {
		err = checkSyncFile(root, rel, info)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// readLocalFile hashes one listed path. Missing paths, directories, and paths
// below a file or symbolic link are absent from the local file list.
func readLocalFile(ctx context.Context, root *os.Root, rel, indexMode string, symlinkPlaceholder bool) (localFile, bool, error) {
	info, err := lookupLocalFile(root, rel)
	if err != nil || info == nil {
		return localFile{}, false, err
	}
	f := localFile{rel: rel}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err := root.Readlink(filepath.FromSlash(rel))
		if err != nil {
			return localFile{}, false, err
		}
		return localSymlink(rel, filepath.ToSlash(target)), true, nil
	case info.Mode().IsRegular():
		file, err := openSyncFile(root, rel, info)
		if err != nil {
			return localFile{}, false, err
		}
		defer file.Close()
		if symlinkPlaceholder {
			target, err := io.ReadAll(io.LimitReader(localContextReader{ctx: ctx, src: file}, maxSymlinkPlaceholderBytes+1))
			if err := ctx.Err(); err != nil {
				return localFile{}, false, err
			}
			if err != nil {
				return localFile{}, false, err
			}
			if len(target) == 0 || len(target) > maxSymlinkPlaceholderBytes || bytes.IndexByte(target, 0) >= 0 {
				return localFile{}, false, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: invalid Git symlink placeholder target for %q (must be 1 to %d bytes without NUL)", rel, maxSymlinkPlaceholderBytes))
			}
			// Git wrote the target bytes. Keep literal backslashes and whitespace.
			return localSymlink(rel, string(target)), true, nil
		}
		size, digest, err := hashLocalFile(ctx, file)
		if err != nil {
			return localFile{}, false, err
		}
		mode := modeFile
		executable := info.Mode().Perm()&0o111 != 0
		if runtime.GOOS == "windows" {
			// Windows keeps no executable bit; the index mode has it.
			executable = indexMode == "100755"
		}
		if executable {
			mode = modeExecutable
		}
		f.entry = manifestEntry{Size: size, SHA256: digest, Mode: mode}
		f.identity = info
	default:
		return localFile{}, false, nil
	}
	return f, true, nil
}

func localSymlink(rel, target string) localFile {
	sum := sha256.Sum256([]byte(target))
	return localFile{
		rel:    rel,
		target: target,
		entry:  manifestEntry{Size: int64(len(target)), SHA256: hex.EncodeToString(sum[:]), Mode: modeSymlink},
	}
}

// localContextReader checks the context before each read. It exposes only Read
// so io.Copy cannot call the underlying file's WriterTo method.
type localContextReader struct {
	ctx context.Context
	src io.Reader
}

func (r localContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

type localContextWriter struct {
	ctx context.Context
	dst io.Writer
}

func (w localContextWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.dst.Write(p)
}

func hashLocalFile(ctx context.Context, src io.Reader) (int64, string, error) {
	h := sha256.New()
	size, err := io.Copy(h, localContextReader{ctx: ctx, src: src})
	if ctxErr := ctx.Err(); ctxErr != nil {
		return 0, "", ctxErr
	}
	if err != nil {
		return 0, "", err
	}
	return size, hex.EncodeToString(h.Sum(nil)), nil
}

// gitOutputFunc checks the output of a Git command from gitDirCommand.
type gitOutputFunc func([]byte) ([]byte, error)

func plainGitOutput(out []byte) ([]byte, error) { return out, nil }

// runGit runs Git in the directory that dir holds open, which was opened from
// dirPath. A nil dir runs Git in dirPath.
func runGit(ctx context.Context, dir *os.File, dirPath string, args ...string) ([]byte, error) {
	// An empty core.fsmonitor disables monitoring on both old and new Git.
	// Keep the separate override while supporting Git for Windows versions
	// that select the built-in monitor through core.useBuiltinFSMonitor.
	gitArgs := append([]string{
		"-c", "core.quotepath=off",
		"-c", "core.fsmonitor=",
		"-c", "core.useBuiltinFSMonitor=false",
	}, args...)
	cmd, output := exec.CommandContext(ctx, "git", append([]string{"-C", dirPath}, gitArgs...)...), gitOutputFunc(plainGitOutput)
	if dir != nil {
		var err error
		if cmd, output, err = gitDirCommand(ctx, dir, dirPath, gitArgs); err != nil {
			return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: git %s: %w", args[0], err))
		}
	}
	cmd.Env = gitEnvironment(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	// A failed command without output never entered a directory, so its own
	// error is the more useful one.
	out, outputErr := output(raw)
	if outputErr != nil && (err == nil || len(raw) > 0) {
		return nil, outputErr
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: git %s: %v: %s", args[0], err, msg))
	}
	return out, nil
}

// gitRepositorySelectors lists the environment variables that make Git use a
// specific repository, index or object store instead of the one that "-C dir"
// selects. A Git hook that calls Sync inherits them for the repository that
// runs the hook, so they must not reach the SDK's Git subprocesses. The list is
// a subset of "git rev-parse --local-env-vars". It leaves out global
// configuration (GIT_CONFIG_*) and discovery policy (GIT_CEILING_DIRECTORIES,
// GIT_DISCOVERY_ACROSS_FILESYSTEM), which the caller may set on purpose.
var gitRepositorySelectors = map[string]struct{}{
	"GIT_DIR":                          {},
	"GIT_WORK_TREE":                    {},
	"GIT_IMPLICIT_WORK_TREE":           {},
	"GIT_COMMON_DIR":                   {},
	"GIT_INDEX_FILE":                   {},
	"GIT_OBJECT_DIRECTORY":             {},
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": {},
	"GIT_NAMESPACE":                    {},
	"GIT_PREFIX":                       {},
	"GIT_QUARANTINE_PATH":              {},
	"GIT_GRAFT_FILE":                   {},
	"GIT_SHALLOW_FILE":                 {},
	"GIT_NO_REPLACE_OBJECTS":           {},
	"GIT_REPLACE_REF_BASE":             {},
}

// gitEnvironment returns env without the repository selectors. Windows
// environment names are case-insensitive, so the match folds case there.
func gitEnvironment(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if runtime.GOOS == "windows" {
			name = strings.ToUpper(name)
		}
		if _, drop := gitRepositorySelectors[name]; drop {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func splitNUL(b []byte) []string {
	var out []string
	for _, p := range bytes.Split(b, []byte{0}) {
		if len(p) > 0 {
			out = append(out, string(p))
		}
	}
	return out
}

// validRelPath applies the slash-component rules of fs.ValidPath and rejects
// "." and NUL. It replaces invalid UTF-8 only for this check so Sync can report
// PathRuleInvalidUTF8 with the original path.
func validRelPath(p string) bool {
	return p != "." && !strings.ContainsRune(p, 0) && fs.ValidPath(strings.ToValidUTF8(p, "\uFFFD"))
}

// validGuestRelPath reports whether p, a path from guest sync metadata, names
// an entry below the workspace of a guest with osys. A Windows guest also
// treats a backslash as a separator and ignores trailing dots and spaces, so
// validRelPath alone does not keep a path inside its workspace. The Windows
// name rules of the local file list apply to these paths too.
func validGuestRelPath(p string, osys sandrunv1.GuestOs) bool {
	return validRelPath(p) && (osys != sandrunv1.GuestOs_GUEST_OS_WINDOWS || !invalidWindowsPath(p))
}

// Path rules.

// pathCollisions groups distinct file and parent directory paths by their
// comparison key. Each group contains the original paths.
func pathCollisions(paths []string, key func(string) string) [][]string {
	all := map[string]bool{}
	for _, p := range paths {
		all[p] = true
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			all[d] = true
		}
	}
	groups := map[string][]string{}
	for p := range all {
		k := key(p)
		groups[k] = append(groups[k], p)
	}
	var out [][]string
	for _, g := range groups {
		if len(g) > 1 {
			sort.Strings(g)
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

// windowsReserved are the reserved device names of Windows. A name is
// reserved with or without an extension.
var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"COM¹": true, "COM²": true, "COM³": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	"LPT¹": true, "LPT²": true, "LPT³": true,
}

// invalidWindowsPath reports whether a slash-separated relative path is not
// valid on a Windows guest: an element is a reserved device name (also with
// an extension), contains a character in <>:"\|?* or a control character,
// or ends with a space or a dot.
func invalidWindowsPath(p string) bool {
	for _, el := range strings.Split(p, "/") {
		if el == "" {
			return true
		}
		if strings.HasSuffix(el, " ") || strings.HasSuffix(el, ".") {
			return true
		}
		for _, r := range el {
			if r < 0x20 || strings.ContainsRune(`<>:"\|?*`, r) {
				return true
			}
		}
		base := el
		if i := strings.IndexByte(base, '.'); i >= 0 {
			base = base[:i]
		}
		if windowsReserved[strings.ToUpper(strings.TrimRight(base, " "))] {
			return true
		}
	}
	return false
}

// foldCase folds p for the case collision check of Windows and macOS
// guests, whose default file systems ignore case. Upper-then-lower mapping
// folds the simple Unicode case pairs that those file systems treat as
// equal.
func foldCase(p string) string { return strings.ToLower(strings.ToUpper(p)) }

// localSkippedPathKey preserves invalid UTF-8 components from the Git index.
// Unicode folding can otherwise confuse an invalid byte with a valid U+FFFD.
func localSkippedPathKey(osys sandrunv1.GuestOs) func(string) string {
	key := syncPathKey(osys)
	return func(p string) string {
		if utf8.ValidString(p) {
			return key(p)
		}
		parts := strings.Split(p, "/")
		for i, part := range parts {
			if utf8.ValidString(part) {
				parts[i] = key(part)
			}
		}
		return strings.Join(parts, "/")
	}
}

// foldNormalizedCase makes canonically equivalent paths equal before applying
// the case mapping. Decompose again to compare the results of the case mapping.
func foldNormalizedCase(p string) string {
	return canonicalDecomposition(foldCase(canonicalDecomposition(p)))
}

func canonicalDecomposition(p string) string {
	decomposed := norm.NFD.String(p)
	if !strings.Contains(decomposed, norm.GraphemeJoiner) {
		return decomposed
	}

	// The stream-safe form inserts a combining grapheme joiner at the 31st
	// non-starter, which can prevent reordering across that boundary. Decompose
	// each rune and order the marks without inserting any joiners of our own.
	type mark struct {
		value rune
		class uint8
	}
	var result strings.Builder
	var marks []mark
	flush := func() {
		sort.SliceStable(marks, func(i, j int) bool { return marks[i].class < marks[j].class })
		for _, m := range marks {
			result.WriteRune(m.value)
		}
		marks = marks[:0]
	}
	for _, r := range p {
		part := norm.NFD.String(string(r))
		for i, value := range part {
			class := norm.NFD.PropertiesString(part[i:]).CCC()
			if class == 0 {
				flush()
				result.WriteRune(value)
			} else {
				marks = append(marks, mark{value, class})
			}
		}
	}
	flush()
	return result.String()
}
