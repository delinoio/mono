// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Download limits.
const (
	// DownloadFileLimit is the largest file of a download: 500 MiB.
	DownloadFileLimit int64 = 500 << 20
	// DownloadTotalLimit is the largest download in total: 2 GiB.
	DownloadTotalLimit int64 = 2 << 30
)

// DownloadParams describes a download of a guest file or directory.
type DownloadParams struct {
	OrganizationID string
	DevSessionID   string
	// GuestPath is an absolute guest path, or a path relative to the
	// workspace path.
	GuestPath string
	// LocalPath is the local destination. An existing file or directory
	// there is replaced after the download succeeds. Missing parent
	// directories are created. On Unix, parent components resolve in
	// filesystem order, including ".." after a symbolic link.
	LocalPath string
	// Progress receives progress reports. Nil reports nothing.
	Progress func(TransferProgress)
}

// DownloadResult is the result of a download.
type DownloadResult struct {
	LocalPath string `json:"local_path"`
	// Directory is true when the guest path is a directory.
	Directory bool `json:"directory"`
	// Files counts the regular files, symbolic links and hard links written.
	// A download that removes Git metadata counts only the entries installed.
	Files int `json:"files"`
	// Bytes counts regular-file bytes written, including hard-link fallback copies.
	// A download that removes Git metadata counts only the bytes installed.
	Bytes int64 `json:"bytes"`
	// Warnings reports issues that did not prevent installation, including
	// removed Git metadata, skipped archive entries, failures to remove the previous destination
	// and failures to remove a temporary directory that the SDK left beside
	// the destination.
	Warnings []string `json:"warnings,omitempty"`
}

// Download copies a guest file or directory to a local path, as the "Dev
// session download" section of docs/servers-sandrun-api-foundation.md defines
// it. A directory is packed with the guest tar into a temporary archive
// next to the workspace, read with ReadDevSessionFile and extracted
// locally. The SDK removes the guest archive as soon as it has read the
// archive completely, before the local extraction, or when the download fails
// earlier. A file above 500 MiB or
// a transfer above 2 GiB fails (*LimitError). The SDK checks the file or archive
// size before and during the read. It checks every archive entry during
// extraction. Extraction rejects absolute entries, entries outside the
// destination and symbolic links that point outside it. The result is
// written to a temporary location next to LocalPath and moved into place
// only after the download succeeded. When the SDK cannot remove that
// temporary location afterwards, a successful download reports the stage path
// and the removal error in DownloadResult.Warnings. A failed download keeps
// its own error, joined with the removal error and the stage path. The same
// holds for the temporary .sandrun-probe-* directory that the SDK creates in
// the parent directory to learn how the volume treats names: when the SDK
// cannot remove it, the warning or the joined error names the retained
// directory and the removal error.
func (c *Client) Download(ctx context.Context, p DownloadParams) (*DownloadResult, error) {
	return c.download(ctx, p, downloadLimits{file: DownloadFileLimit, total: DownloadTotalLimit},
		archiveExtractor{fileLimit: DownloadFileLimit, totalLimit: DownloadTotalLimit, link: (*os.Root).Link})
}

type downloadLimits struct {
	file  int64
	total int64
	// removeStage removes the local staging directory. Nil uses os.RemoveAll;
	// tests set it to simulate a removal failure.
	removeStage func(string) error
}

// removeStageDir removes the local staging directory of a download.
func (l downloadLimits) removeStageDir(stage string) error {
	if l.removeStage != nil {
		return l.removeStage(stage)
	}
	return os.RemoveAll(stage)
}

func (l downloadLimits) exceeded(dir bool, guestPath string, size int64) error {
	err := &LimitError{Operation: "download", FileLimit: l.file, TotalLimit: l.total}
	if dir {
		err.Total = size
	} else {
		err.Paths = []PathSize{{Path: guestPath, Size: size}}
	}
	return localError(connect.CodeFailedPrecondition, err)
}

func (l downloadLimits) readError(err error, dir bool, guestPath string) error {
	var limitErr *readLimitError
	if errors.As(err, &limitErr) {
		return l.exceeded(dir, guestPath, limitErr.observed)
	}
	return err
}

func (c *Client) download(ctx context.Context, p DownloadParams, limits downloadLimits, extractor archiveExtractor) (res *DownloadResult, err error) {
	report := func(tp TransferProgress) {
		if p.Progress != nil {
			p.Progress(tp)
		}
	}
	if p.GuestPath == "" || p.LocalPath == "" {
		return nil, localError(connect.CodeInvalidArgument, errors.New("sandrun: download needs a guest path and a local path"))
	}
	report(TransferProgress{Phase: TransferPreparing})
	s, err := c.runningSession(ctx, p.OrganizationID, p.DevSessionID)
	if err != nil {
		return nil, err
	}
	guestPath := guestResolve(s, p.GuestPath)
	normalizedGuestPath := normalizedDownloadGuestPath(s.GetGuestOs(), guestPath)
	if err := rejectDownloadGitControl(normalizedGuestPath); err != nil {
		return nil, err
	}
	if err := rejectDownloadGitControl(filepath.Clean(p.LocalPath)); err != nil {
		return nil, err
	}
	preflight, err := newDownloadPublication(p.LocalPath)
	if err != nil {
		return nil, err
	}
	if err := rejectDownloadGitControl(preflight.path); err != nil {
		return nil, err
	}
	id, err := uuidv7.NewString()
	if err != nil {
		return nil, err
	}
	archive := guestSibling(s, ".sandrun-download-"+id+".tar")
	env := map[string]string{guestEnvPath: guestPath, guestEnvDLArchive: archive}
	pr, err := c.runGuest(ctx, s, opProbe, env)
	// The guest archive is removed once: right after a directory archive is
	// read completely, or when download returns, whichever comes first. The
	// early removal keeps the archive out of the workspace parent while the
	// local extraction runs, so a concurrent download of that parent does not
	// pack it.
	probeErr := err
	retireArchive := sync.OnceFunc(func() { c.cleanupDownloadArchive(ctx, s, archive, probeErr) })
	defer retireArchive()
	if err != nil {
		return nil, err
	}
	switch pr.exitCode {
	case 0:
	case exitNotFound:
		return nil, localError(connect.CodeNotFound, fmt.Errorf("sandrun: the guest path %s does not exist", guestPath))
	case exitUnsupportedType:
		return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: the guest path %s is not a regular file or a directory (unsupported file type)", guestPath))
	default:
		return nil, pr.failure(opProbe)
	}
	kind, sizeText, _ := strings.Cut(strings.TrimSpace(lastLine(string(pr.stdout))), " ")
	probeSize, perr := strconv.ParseInt(strings.TrimSpace(sizeText), 10, 64)
	if perr != nil || probeSize < 0 || (kind != "file" && kind != "dir") {
		return nil, localError(connect.CodeInternal, errors.New("sandrun: the guest probe returned an unexpected result"))
	}
	dir := kind == "dir"
	if (!dir && probeSize > limits.file) || (dir && probeSize > limits.total) {
		return nil, limits.exceeded(dir, guestPath, probeSize)
	}

	// Reserve the destination before anything is created beside it, and keep
	// the reservation through publication, rollback and staging cleanup. A
	// download to a nested destination then neither creates directories nor
	// stages inside a tree that another download is about to replace, and no
	// download removes a staging directory that another one still uses.
	reserveStart := time.Now()
	reservation, err := reserveDownloadDestination(ctx, p.LocalPath)
	if err != nil {
		return nil, err
	}
	// Deferred first, so it runs after the staging directory is removed.
	defer reservation.release()
	// Waiting for another download can change where a local alias leads.
	if err := rejectDownloadGitControl(reservation.path); err != nil {
		return nil, err
	}
	// Registered after the release, so it runs after the staging directory is
	// removed and before the reservation ends. A probe that finishes later,
	// because another download triggered it, is not reported.
	defer func() {
		failure := reservation.takeProbeCleanup()
		if failure == nil {
			return
		}
		c.logger.WarnContext(ctx, "sandrun download could not remove the local filename probe directory",
			slog.String("probe_path", failure.path), slog.Any("error", failure.err))
		if err != nil {
			err = errors.Join(err, fmt.Errorf("sandrun: the download left the local filename probe directory %s: %w", failure.path, failure.err))
			return
		}
		if res != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("sandrun: could not remove the local filename probe directory %s: %v", failure.path, failure.err))
		}
	}()
	c.logger.DebugContext(ctx, "sandrun download reserved the local destination",
		slog.String("reservation_path", reservation.path), slog.Duration("wait", time.Since(reserveStart)))
	dest, err := prepareDownloadDestination(p.LocalPath)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".sandrun-download-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		rerr := limits.removeStageDir(tmp)
		if rerr == nil {
			return
		}
		c.logger.WarnContext(ctx, "sandrun download could not remove the local staging directory",
			slog.String("stage_path", tmp), slog.Any("error", rerr))
		if err != nil {
			err = errors.Join(err, fmt.Errorf("sandrun: the download left the local staging directory %s: %w", tmp, rerr))
			return
		}
		res.Warnings = append(res.Warnings, fmt.Sprintf("sandrun: could not remove the local staging directory %s: %v", tmp, rerr))
	}()

	res = &DownloadResult{LocalPath: dest, Directory: dir}
	progress := func(done int64) {
		report(TransferProgress{Phase: TransferDownloading, BytesDone: done})
	}
	var staged string
	var wireBytes int64
	if dir {
		af, err := os.CreateTemp(tmp, "archive-*.tar")
		if err != nil {
			return nil, err
		}
		wireBytes, err = c.readGuestFile(ctx, s, archive, limits.total, af, progress)
		if err == nil {
			_, err = af.Seek(0, 0)
		}
		if err != nil {
			af.Close()
			return nil, limits.readError(err, true, guestPath)
		}
		// The probe always packs a non-empty tar, even for an empty
		// directory (the tar end blocks alone are 1 KiB). A zero-byte read
		// means that the archive is missing, and an empty stream would
		// otherwise extract as an empty directory and replace the
		// destination. Reject it before extraction and publication. The
		// check is deliberately not an exact match with the probe size,
		// because the read size can differ from the probe size.
		if wireBytes == 0 {
			af.Close()
			c.logger.WarnContext(ctx, "sandrun download read an empty directory archive",
				slog.Int64("probe_size", probeSize))
			return nil, localError(connect.CodeDataLoss, fmt.Errorf("sandrun: the guest returned an empty archive for the directory %s although the probe reported %d bytes", guestPath, probeSize))
		}
		retireArchive()
		report(TransferProgress{Phase: TransferApplying, BytesDone: wireBytes, BytesTotal: wireBytes})
		staged = filepath.Join(tmp, "result")
		if err := os.Mkdir(staged, 0o755); err != nil {
			af.Close()
			return nil, err
		}
		st, err := extractor.extractArchive(ctx, af, staged)
		af.Close()
		if err != nil {
			var collision *archiveNameCollision
			if errors.As(err, &collision) {
				return nil, localError(connect.CodeFailedPrecondition, err)
			}
			return nil, wrapLimit(err)
		}
		gitRoot := strings.EqualFold(filepath.Base(normalizedGuestPath), ".git") ||
			strings.EqualFold(filepath.Base(reservation.path), ".git") ||
			strings.EqualFold(filepath.Base(filepath.Clean(p.LocalPath)), ".git")
		res.Files, res.Bytes, err = finishDownloadArchive(ctx, staged, gitRoot, st)
		if err != nil {
			return nil, err
		}
		res.Warnings = st.warnings
	} else {
		staged = filepath.Join(tmp, "result")
		f, err := os.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return nil, err
		}
		wireBytes, err = c.readGuestFile(ctx, s, guestPath, limits.file, f, progress)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return nil, limits.readError(err, false, guestPath)
		}
		res.Files, res.Bytes = 1, wireBytes
	}
	warning, err := replacePathReserved(ctx, staged, dest, os.Rename)
	if err != nil {
		return nil, err
	}
	if warning != "" {
		res.Warnings = append(res.Warnings, warning)
	}
	report(TransferProgress{Phase: TransferDone, BytesDone: wireBytes, BytesTotal: wireBytes})
	return res, nil
}

// prepareDownloadDestination creates and resolves the publication parent. It
// leaves the final directory entry intact so replacement can move a symlink
// at the destination without touching its target.
func prepareDownloadDestination(local string) (string, error) {
	if runtime.GOOS == "windows" {
		dest, err := filepath.Abs(local)
		if err != nil {
			return "", err
		}
		return dest, os.MkdirAll(filepath.Dir(dest), 0o755)
	}
	if !filepath.IsAbs(local) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		local = wd + "/" + local
	}

	// Keep the original parent components until the filesystem has followed
	// the symlinks, including those before a ".." component.
	parent, name := filepath.Split(strings.TrimRight(local, "/"))
	if parent == "" {
		return "/", nil
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	// Keep the supplied absolute spelling if cleaning it cannot change
	// which entry the filesystem reaches.
	if !strings.Contains(parent, "/../") && name != "." && name != ".." {
		return filepath.Join(parent, name), nil
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, name), nil
}

func (c *Client) cleanupDownloadArchive(ctx context.Context, s *sandrunv1.DevSession, archive string, probeErr error) {
	// The probe can still create the archive after its stream ends. Wait
	// for that exec before removing the archive, even if the caller canceled.
	var streamErr *ExecStreamError
	if errors.As(probeErr, &streamErr) {
		if _, err := c.recoverGuestExec(ctx, s, streamErr); err != nil {
			c.logger.DebugContext(ctx, "sandrun download skipped archive clean-up because the probe may still be running",
				"dev_session_id", s.GetDevSessionId(), "exec_id", streamErr.ExecID, "code", codeText(err))
			return
		}
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	r, err := c.runGuest(cleanupCtx, s, opRemoveArchive, map[string]string{guestEnvDLArchive: archive})
	c.logGuestCleanupFailure(ctx, "sandrun download clean-up failed", s, r, err)
}

// wrapLimit gives a *LimitError the failed_precondition Connect code.
func wrapLimit(err error) error {
	var le *LimitError
	var ce *connect.Error
	if errors.As(err, &le) && !errors.As(err, &ce) {
		return localError(connect.CodeFailedPrecondition, err)
	}
	return err
}

// downloadPublication is the reservation of one download destination.
type downloadPublication struct {
	// parent is the identity of the destination's parent directory. It is nil
	// when the directory did not exist yet at reservation time, because a
	// download creates it only after the reservation.
	parent os.FileInfo
	// parentDir is the resolved parent directory; it is empty when parent is nil.
	parentDir string
	name      string
	// path is the destination with the deepest existing ancestor of its parent
	// directory fully resolved and the missing components appended. It detects
	// publications whose destinations contain one another.
	path string

	// distinct reports, once probed, that the parent directory's volume
	// provably keeps names that differ in case or Unicode normalization as
	// separate entries. Only then can a different basename address a different
	// entry. The probe runs lazily, because it creates a temporary directory in
	// the parent, which a download that waits for another one must not do
	// unless the wait depends on it.
	probeOnce sync.Once
	distinct  bool

	// probeMu guards probeCleanup, which the probe can set from the goroutine
	// of another download that compares names against this reservation.
	probeMu sync.Mutex
	// probeCleanup is the probe directory that the probe could not remove. The
	// download that owns the reservation takes and reports it.
	probeCleanup *probeCleanupFailure

	releaseOnce sync.Once
	done        chan struct{}
}

// distinctNames reports whether the volume of the parent directory provably
// keeps names that differ in case or normalization apart. A parent that does
// not exist yet is never provable.
func (p *downloadPublication) distinctNames() bool {
	if p.parent == nil {
		return false
	}
	p.probeOnce.Do(func() {
		distinct, failure := probeDistinctNames(p.parentDir)
		p.distinct = distinct
		if failure != nil {
			p.probeMu.Lock()
			p.probeCleanup = failure
			p.probeMu.Unlock()
		}
	})
	return p.distinct
}

// takeProbeCleanup returns the probe directory that the probe of this
// reservation could not remove, or nil. It reports each failure once.
func (p *downloadPublication) takeProbeCleanup() *probeCleanupFailure {
	p.probeMu.Lock()
	defer p.probeMu.Unlock()
	failure := p.probeCleanup
	p.probeCleanup = nil
	return failure
}

// release ends the reservation and wakes the downloads that wait for it.
func (p *downloadPublication) release() {
	p.releaseOnce.Do(func() {
		downloadPublications.Lock()
		delete(downloadPublications.active, p)
		downloadPublications.version++
		downloadPublications.Unlock()
		close(p.done)
	})
}

// probeDistinctNames is a variable only so that tests can simulate a volume
// that aliases names.
var probeDistinctNames = namesProvablyDistinct

// removeProbeDir removes the probe directory. It is a variable only so that
// tests can simulate a removal failure.
var removeProbeDir = os.RemoveAll

// probeCleanupFailure is a probe directory that the SDK could not remove.
type probeCleanupFailure struct {
	path string
	err  error
}

// namesProvablyDistinct creates a probe file inside dir and reports whether
// its case-changed and Unicode-renormalized spellings address no entry. Any
// probe failure, such as a read-only directory, returns false, which keeps
// the lock conservative: names then match after case folding and
// canonical decomposition. A failure to remove the probe directory does not
// change the result; the second return value names the retained directory so
// that the owner of the reservation can report it.
func namesProvablyDistinct(dir string) (distinct bool, retained *probeCleanupFailure) {
	probe, err := os.MkdirTemp(dir, ".sandrun-probe-*")
	if err != nil {
		return false, nil
	}
	defer func() {
		if rerr := removeProbeDir(probe); rerr != nil {
			retained = &probeCleanupFailure{path: probe, err: rerr}
		}
	}()
	const nfc = "Caf\u00e9"
	if err := os.WriteFile(filepath.Join(probe, nfc), nil, 0o600); err != nil {
		return false, nil
	}
	for _, alias := range []string{"cAf\u00e9", "Cafe\u0301"} {
		if _, err := os.Lstat(filepath.Join(probe, alias)); !errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
	}
	return true, nil
}

var downloadPublications = struct {
	sync.Mutex
	active map[*downloadPublication]struct{}
	// version changes whenever a reservation starts or ends.
	version uint64
}{active: make(map[*downloadPublication]struct{})}

// reserveDownloadDestination reserves the destination local against every
// other download whose destination is the same entry, an alias of it, or
// contains or lies below it, and waits until no such reservation is active.
// It creates nothing, not even missing parent directories, so a download that
// waits leaves no trace in a tree that another download is about to replace.
// After each wait it resolves the destination again, because the other
// download can have replaced the directories that the path went through.
func reserveDownloadDestination(ctx context.Context, local string) (*downloadPublication, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		publication, err := newDownloadPublication(local)
		if err != nil {
			return nil, err
		}
		var wait <-chan struct{}
		for wait == nil {
			downloadPublications.Lock()
			version := downloadPublications.version
			active := make([]*downloadPublication, 0, len(downloadPublications.active))
			for a := range downloadPublications.active {
				active = append(active, a)
			}
			downloadPublications.Unlock()

			// Compare outside the lock, because a comparison can probe a
			// volume. Register only if no reservation changed meanwhile.
			for _, a := range active {
				if downloadDestinationsConflict(a, publication) {
					wait = a.done
					break
				}
			}
			if wait != nil {
				break
			}
			downloadPublications.Lock()
			if downloadPublications.version == version {
				downloadPublications.active[publication] = struct{}{}
				downloadPublications.version++
				downloadPublications.Unlock()
				return publication, nil
			}
			downloadPublications.Unlock()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait:
		}
	}
}

// newDownloadPublication resolves local without creating anything. It
// resolves the deepest existing ancestor of the parent directory in
// filesystem order, so a ".." after a symbolic link behaves as it does when
// the download creates the parents, and keeps the missing components as
// written.
func newDownloadPublication(local string) (*downloadPublication, error) {
	var parent, name string
	if runtime.GOOS == "windows" {
		dest, err := filepath.Abs(local)
		if err != nil {
			return nil, err
		}
		parent, name = filepath.Dir(dest), filepath.Base(dest)
	} else {
		if !filepath.IsAbs(local) {
			wd, err := os.Getwd()
			if err != nil {
				return nil, err
			}
			local = wd + "/" + local
		}
		parent, name = filepath.Split(strings.TrimRight(local, "/"))
		if parent == "" {
			parent, name = "/", "."
		}
	}
	resolved, err := resolveExistingPrefix(parent)
	if err != nil {
		return nil, err
	}
	// Joining cleans a final "." or ".." against the resolved directories,
	// as prepareDownloadDestination does.
	path := filepath.Join(resolved, name)
	publication := &downloadPublication{name: filepath.Base(path), path: path, done: make(chan struct{})}
	parentDir := filepath.Dir(path)
	info, err := os.Stat(parentDir)
	switch {
	case err == nil:
		publication.parent, publication.parentDir = info, parentDir
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, err
	}
	return publication, nil
}

// resolveExistingPrefix resolves symbolic links in the deepest existing
// ancestor of path and appends the remaining components once each.
func resolveExistingPrefix(path string) (string, error) {
	if runtime.GOOS != "windows" {
		return resolveExistingPrefixPOSIX(path)
	}
	// Windows resolves ".." lexically, and its parent has no trailing
	// separator, so cleaning the path with filepath.Dir loses nothing.
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			return filepath.Join(append([]string{resolved}, missing...)...), nil
		}
		next := filepath.Dir(path)
		if !errors.Is(err, os.ErrNotExist) || next == path {
			return "", err
		}
		missing = append([]string{filepath.Base(path)}, missing...)
		path = next
	}
}

// resolveExistingPrefixPOSIX resolves the absolute path path in filesystem
// order, as os.MkdirAll followed by filepath.EvalSymlinks does in
// prepareDownloadDestination, but without creating anything. It walks the
// components as written, so a ".." after a symbolic link reaches the parent
// of the link target, and a trailing separator adds no component. Once a
// component does not exist, it appends the remaining components once each;
// a ".." then removes the last of them, because the download creates that
// directory and leaves it again. It returns an error when an existing
// component cannot be examined, such as a regular file used as a directory.
func resolveExistingPrefixPOSIX(path string) (string, error) {
	resolved := "/"
	var missing []string
	for _, component := range strings.Split(path, "/") {
		switch {
		case component == "" || component == ".":
		case component == "..":
			if len(missing) > 0 {
				missing = missing[:len(missing)-1]
			} else {
				resolved = filepath.Dir(resolved)
			}
		case len(missing) > 0:
			missing = append(missing, component)
		default:
			candidate := filepath.Join(resolved, component)
			if _, err := os.Lstat(candidate); err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					return "", err
				}
				missing = append(missing, component)
				continue
			}
			target, err := filepath.EvalSymlinks(candidate)
			switch {
			case err == nil:
				resolved = target
			case errors.Is(err, os.ErrNotExist):
				// A dangling symbolic link: creating the parents fails
				// later, so any reservation is enough. Keep its name.
				missing = append(missing, component)
			default:
				return "", err
			}
		}
	}
	return filepath.Join(append([]string{resolved}, missing...)...), nil
}

// downloadDestinationsConflict reports whether two reservations cannot be
// active together.
func downloadDestinationsConflict(active, publication *downloadPublication) bool {
	if pathsNest(active.path, publication.path) {
		return true
	}
	if active.parent == nil || publication.parent == nil {
		// A parent that does not exist yet has no identity to compare, so
		// compare the resolved paths. A false match only serializes.
		return foldNormalizedCase(active.path) == foldNormalizedCase(publication.path)
	}
	// Compare the parent directories by identity. The final entry can be
	// absent during replacement, or itself be a symlink, so entries are
	// matched by name. A case-insensitive or normalizing volume can address
	// one entry by different spellings. Unless both probes proved that names
	// stay distinct, names that match after case folding and canonical
	// decomposition share one entry.
	if !os.SameFile(active.parent, publication.parent) {
		return false
	}
	return active.name == publication.name ||
		foldNormalizedCase(active.name) == foldNormalizedCase(publication.name) &&
			!(active.distinctNames() && publication.distinctNames())
}

// pathsNest reports whether one path strictly contains the other. Equal
// destinations are matched by name above, which honors the volume probe. Replacing
// an ancestor renames it aside and removes it, which would delete a backup
// that a publication below it keeps in its own parent directory. The check
// folds case and normalization regardless of the volume, because the probe
// covers only one directory; a false match only serializes publications.
func pathsNest(a, b string) bool {
	a, b = foldNormalizedCase(a), foldNormalizedCase(b)
	return isPathBelow(a, b) || isPathBelow(b, a)
}

func isPathBelow(outer, inner string) bool {
	return strings.HasPrefix(inner, strings.TrimRight(outer, string(filepath.Separator))+string(filepath.Separator))
}

// replacePath reserves dest, moves staged to it and releases the
// reservation. A caller that already holds the reservation of the destination
// uses replacePathReserved.
func replacePath(ctx context.Context, staged, dest string, rename func(string, string) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	reservation, err := reserveDownloadDestination(ctx, dest)
	if err != nil {
		return "", err
	}
	defer reservation.release()
	return replacePathReserved(ctx, staged, dest, rename)
}

// replacePathReserved moves staged to dest while the caller holds the
// reservation of dest. It keeps the previous destination in a
// short, separate backup path so that staging cleanup cannot delete it.
// After installation succeeds, a failure to remove the backup is a warning.
func replacePathReserved(ctx context.Context, staged, dest string, rename func(string, string) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	_, err := os.Lstat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return "", rename(staged, dest)
	}
	if err != nil {
		return "", err
	}

	backupDir, err := os.MkdirTemp(filepath.Dir(dest), ".sandrun-old-*")
	if err != nil {
		return "", fmt.Errorf("sandrun: create the destination backup directory: %w", err)
	}
	backup := filepath.Join(backupDir, "previous")
	if err := rename(dest, backup); err != nil {
		return "", errors.Join(fmt.Errorf("sandrun: move the existing destination aside: %w", err), os.Remove(backupDir))
	}
	if err := rename(staged, dest); err != nil {
		if restoreErr := rename(backup, dest); restoreErr != nil {
			return "", fmt.Errorf("sandrun: publish download: %w (restore failed, backup at %q: %w)", err, backup, restoreErr)
		}
		return "", errors.Join(err, os.Remove(backupDir))
	}
	if err := os.RemoveAll(backupDir); err != nil {
		return fmt.Sprintf("sandrun: could not finish removing the download backup at %q: %v", backup, err), nil
	}
	return "", nil
}

func lastLine(s string) string {
	s = strings.TrimRight(s, "\r\n")
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}
