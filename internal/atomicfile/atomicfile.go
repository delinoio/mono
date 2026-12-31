// SPDX-License-Identifier: Apache-2.0

// Package atomicfile replaces a file atomically: it writes the new content to
// a temporary file in the directory of the destination and renames that file
// over the destination, so a reader sees either the old or the new content and
// never a partial file.
//
// WriteFile sets the mode of the temporary file explicitly, before it holds
// any data, so a process umask cannot change the result. It can sync the file
// before the rename and remove the temporary file on every failure. On
// Windows, ReplaceContext retries a rename that fails with access denied or a sharing
// violation for a caller-chosen time, because another program (for example an
// antivirus scanner) can hold the destination open for a short time; Linux and
// macOS rename once. The package does not sync the directory: a caller that
// needs the rename itself to survive a power loss syncs the directory.
package atomicfile

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrTempPathBusy is returned by WriteFile when another WriteFile call in the
// same process currently owns the staging file of Options.TempPath. A call
// owns it by name and directory identity, so a different spelling of the same
// file (for example through a symbolic link to the directory) is busy too.
var ErrTempPathBusy = errors.New("atomicfile: temporary path is in use by another write")

// tempOwner is the claim of one running WriteFile on a fixed staging file.
type tempOwner struct {
	// spelling is the cleaned absolute path as the caller wrote it.
	spelling string
	// base is the exact file name. It is never case-folded: whether two
	// names are one file depends on the file system, and the identity checks
	// below decide that instead of an assumption.
	base string
	// dir is the identity of the directory of the staging file, or nil when
	// the directory could not be inspected (then only spelling can match).
	dir os.FileInfo
	// file is the identity of the open staging file, set by the owner after it
	// created the file and guarded by tempOwnersMu.
	file os.FileInfo
	// dest is the cleaned absolute path that the call publishes to. After the
	// final rename the staging file lives there, so a claim keeps its file
	// through the publication (see holds).
	dest string
}

// tempOwners holds the fixed staging files that a running WriteFile owns. It
// protects only against overlapping writers in one process. A staged file left
// by an interrupted process has no owner here, so the next writer still reuses
// it.
var (
	tempOwnersMu sync.Mutex
	tempOwners   = map[*tempOwner]struct{}{}
)

// replaceSlot serializes final replacements of one destination path in this
// process. A replacement that outlives its caller's deadline keeps the slot
// until it returns, or until its staged file is removed so it cannot rename
// stale content over a newer generation.
type replaceSlot struct {
	token  chan struct{}
	refs   int
	key    string
	claims map[*replaceClaim]struct{}
}

// replaceClaim is the replacement turn acquired by one writer. The turn can
// be released by the writer or by recovery after the staged file is gone.
type replaceClaim struct {
	slot  *replaceSlot
	stage string
	once  sync.Once
}

func (c *replaceClaim) release() {
	c.once.Do(func() {
		replaceSlotsMu.Lock()
		if c.stage != "" {
			claims := replaceStages[c.stage]
			for i, claim := range claims {
				if claim == c {
					claims = append(claims[:i], claims[i+1:]...)
					break
				}
			}
			if len(claims) == 0 {
				delete(replaceStages, c.stage)
			} else {
				replaceStages[c.stage] = claims
			}
		}
		if c.slot.claims != nil {
			delete(c.slot.claims, c)
		}
		c.slot.refs--
		if c.slot.refs == 0 {
			delete(replaceSlots, c.slot.key)
		}
		replaceSlotsMu.Unlock()
		c.slot.token <- struct{}{}
	})
}

var (
	replaceSlotsMu sync.Mutex
	replaceSlots   = map[string]*replaceSlot{}
	replaceStages  = map[string][]*replaceClaim{}
)

// ReconcileReplacementStages checks the replacement claims registered for
// destination path. gone reports whether stage is confirmed absent or removed;
// a claim whose stage is gone can no longer publish stale content and is
// released, while other claims stay. It returns the first error from gone after
// checking all claims.
func ReconcileReplacementStages(dest string, gone func(stage string) (bool, error)) error {
	key := replaceDestinationKey(dest)
	replaceSlotsMu.Lock()
	slot := replaceSlots[key]
	var claims []*replaceClaim
	if slot != nil {
		for claim := range slot.claims {
			if claim.stage != "" {
				claims = append(claims, claim)
			}
		}
	}
	replaceSlotsMu.Unlock()
	var firstErr error
	for _, claim := range claims {
		ok, err := gone(claim.stage)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if ok {
			claim.release()
		}
	}
	return firstErr
}

// ReleaseReplacementStage releases the replacement turn of a writer whose
// finished staged file is stage. The caller must call it only after it
// removed the file or confirmed that it is absent, so the writer cannot rename
// stale content over a newer generation. It reports whether a turn was held
// for stage.
func ReleaseReplacementStage(stage string) bool {
	if stage == "" {
		return false
	}
	replaceSlotsMu.Lock()
	claims := append([]*replaceClaim(nil), replaceStages[stage]...)
	delete(replaceStages, stage)
	replaceSlotsMu.Unlock()
	for _, claim := range claims {
		claim.release()
	}
	return len(claims) > 0
}

func replaceDestinationKey(path string) string {
	key := filepath.Clean(path)
	if abs, err := filepath.Abs(key); err == nil {
		key = abs
	}
	return key
}

// acquireReplaceSlot claims the replacement turn of path. The caller must call
// the returned function once to release the turn.
func acquireReplaceSlot(ctx context.Context, deadline time.Time, path, stage string) (func(), error) {
	key := replaceDestinationKey(path)
	replaceSlotsMu.Lock()
	slot := replaceSlots[key]
	if slot == nil {
		slot = &replaceSlot{token: make(chan struct{}, 1), key: key}
		slot.token <- struct{}{}
		replaceSlots[key] = slot
	}
	slot.refs++
	replaceSlotsMu.Unlock()
	abandonRef := func() {
		replaceSlotsMu.Lock()
		slot.refs--
		if slot.refs == 0 {
			delete(replaceSlots, slot.key)
		}
		replaceSlotsMu.Unlock()
	}
	if err := contextDeadlineError(ctx, deadline); err != nil {
		abandonRef()
		return nil, err
	}
	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			replaceSlotsMu.Lock()
			slot.refs--
			if slot.refs == 0 {
				delete(replaceSlots, slot.key)
			}
			replaceSlotsMu.Unlock()
			slot.token <- struct{}{}
		})
	}
	var expired <-chan time.Time
	var timer *time.Timer
	if !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			abandonRef()
			return nil, context.DeadlineExceeded
		}
		timer = time.NewTimer(remaining)
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case <-slot.token:
		if err := contextDeadlineError(ctx, deadline); err != nil {
			release()
			return nil, err
		}
		claim := &replaceClaim{slot: slot, stage: stage}
		replaceSlotsMu.Lock()
		if slot.claims == nil {
			slot.claims = map[*replaceClaim]struct{}{}
		}
		slot.claims[claim] = struct{}{}
		if stage != "" {
			replaceStages[stage] = append(replaceStages[stage], claim)
		}
		replaceSlotsMu.Unlock()
		return claim.release, nil
	case <-ctx.Done():
		abandonRef()
		return nil, ctx.Err()
	case <-expired:
		abandonRef()
		return nil, context.DeadlineExceeded
	}
}

// sameStage reports whether o and other claim the same staging file. staged
// is the identity of the file at the path of other, when it exists. The claims
// match by identical spelling, by the same name in the same directory
// (os.SameFile on the directories, which sees through symbolic links and
// other aliases of a directory), or by the same open staging file (which also
// sees through a hard link or a symbolic link to the file itself). The caller
// holds tempOwnersMu.
func (o *tempOwner) sameStage(other *tempOwner, staged os.FileInfo) bool {
	if o.spelling == other.spelling {
		return true
	}
	if o.base == other.base && o.dir != nil && other.dir != nil && os.SameFile(o.dir, other.dir) {
		return true
	}
	return staged != nil && o.file != nil && os.SameFile(o.file, staged) && o.holds(staged)
}

// acquireTempPath claims tempPath for the caller and returns the claim. It
// fails at once, without opening or altering the file, when another WriteFile
// owns the same staging file. The inspection of the directory and of an
// existing file only reads metadata.
func acquireTempPath(tempPath, dest string) (*tempOwner, error) {
	spelling := filepath.Clean(tempPath)
	if abs, absErr := filepath.Abs(spelling); absErr == nil {
		spelling = abs
	}
	me := &tempOwner{spelling: spelling, base: filepath.Base(spelling), dest: filepath.Clean(dest)}
	if abs, absErr := filepath.Abs(me.dest); absErr == nil {
		me.dest = abs
	}
	if info, err := os.Stat(filepath.Dir(spelling)); err == nil && info.IsDir() {
		me.dir = info
	}
	var staged os.FileInfo
	if info, err := os.Stat(spelling); err == nil {
		staged = info
	}
	tempOwnersMu.Lock()
	defer tempOwnersMu.Unlock()
	for o := range tempOwners {
		if o.sameStage(me, staged) {
			return nil, fmt.Errorf("%w: %s", ErrTempPathBusy, tempPath)
		}
	}
	tempOwners[me] = struct{}{}
	return me, nil
}

// release gives the claim up. afterReleaseTempPath runs after the claim is no
// longer registered, so a test can start a competing writer at that point.
func (o *tempOwner) release() {
	tempOwnersMu.Lock()
	delete(tempOwners, o)
	tempOwnersMu.Unlock()
	if afterReleaseTempPath != nil {
		afterReleaseTempPath(o.spelling)
	}
}

// holds reports whether the staging entry of o still is the file with identity
// info. The identity that o recorded goes stale when the staging file is
// removed while o is still registered (a failed write removes it before it
// releases the claim, and a Replace hook can move or remove it): the file
// system can then give the same identity to an unrelated new file, and a
// contender that opened that file must not fail with ErrTempPathBusy. A claim
// whose staging name no longer reaches the recorded file protects nothing, so
// it does not count, with one exception: once the final rename has moved the
// staging file to the destination, the claim still protects it until the call
// returns (an ObserveReplace or Replace hook may still be running, and another
// name of the file, such as a hard link, would otherwise reach the published
// file). The destination counts only while it is the recorded file. The caller
// holds tempOwnersMu.
func (o *tempOwner) holds(info os.FileInfo) bool {
	if st, err := os.Stat(o.spelling); err == nil && os.SameFile(st, info) {
		return true
	}
	if o.dest == "" {
		return false
	}
	st, err := os.Stat(o.dest)
	return err == nil && os.SameFile(st, info)
}

// claimFile records the identity of the open staging file f for o, so that a
// later contender that reaches the file by another path is recognized. In one
// step under tempOwnersMu it compares that identity with the open staging file
// of every other owner and fails with ErrTempPathBusy when one has the same
// file. This closes the window between acquireTempPath and the open of the
// staging file, in which a name that only the file system resolves to the
// same entry (a hard link, or a case variant on a case-folding file system)
// cannot be told apart by name, directory or an identity not yet known. The
// caller has opened f without truncating it, so a rejected contender has not
// altered the file; it closes f and touches nothing else.
func (o *tempOwner) claimFile(f *os.File) (os.FileInfo, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("atomicfile: cannot identify the staging file: %w", err)
	}
	tempOwnersMu.Lock()
	defer tempOwnersMu.Unlock()
	for other := range tempOwners {
		if other != o && other.file != nil && os.SameFile(other.file, info) && other.holds(info) {
			return nil, fmt.Errorf("%w: %s", ErrTempPathBusy, o.spelling)
		}
	}
	o.file = info
	return info, nil
}

// Options controls WriteFile.
type Options struct {
	// Perm is the mode of the destination file. It is required (zero is an
	// error) and is applied to the open temporary file before any data is
	// written, so a restrictive umask cannot change it. A file system that
	// does not support modes (errors.ErrUnsupported) keeps its default.
	Perm fs.FileMode

	// BeforeWrite, when set, runs after the temporary file is created and its
	// mode is set, and before data is written. The file is empty then. A
	// caller restricts access to the file here, for example with an ACL.
	BeforeWrite func(*os.File) error

	// Sync flushes the file content to stable storage before the rename.
	Sync bool

	// TempPath, when set, is the exact temporary file name instead of a
	// random one in the destination directory. It must be in the directory of
	// the destination and name a different file than the destination: a name
	// that reaches the destination entry (a case variant on a case-folding
	// file system, a hard link or a symbolic link to it) fails with an invalid
	// temporary path error before the file is opened, truncated or passed to
	// BeforeWrite, and the destination stays as it was. The file is created
	// with mode 0600 and truncated if it exists. A reader that settles
	// leftovers of a crashed write by name needs a fixed name. A running
	// WriteFile owns the staging file in its process: another WriteFile that
	// names the same file, by the same name in the same directory (also
	// through a symbolic link to the directory) or by another path to the
	// open file, fails with ErrTempPathBusy before it alters the file. A
	// contender that reaches the file only by a name that the file system
	// resolves to it (a hard link, or a case variant on a case-folding file
	// system) can open it, but it never truncates or writes it: it claims the
	// open file by identity first and fails if another call holds it. Names
	// that differ only in case are different names unless the file system
	// reports them as the same open file.
	TempPath string

	// ReplaceRetryTimeout bounds the retries of the final rename on Windows
	// (see ReplaceContext). Zero means one attempt. WriteFile ignores it when
	// Replace is set.
	ReplaceRetryTimeout time.Duration

	// ObserveReplace, when set, is called synchronously after every rename
	// attempt of the final replacement with the 1-based attempt number and
	// the result of that attempt (see ReplaceObserved). It lets a test watch
	// the real retries, for example to release a blocking reader right after
	// the first transient failure instead of after a sleep. It does not
	// change the retry policy, and WriteFile ignores it when Replace is set.
	ObserveReplace func(attempt int, err error)

	// Replace, when set, moves the finished temporary file src over dst
	// instead of ReplaceContext. A caller that needs a different publication step,
	// for example one under a cross-process lock, sets it. The temporary file
	// is removed if Replace returns an error.
	Replace func(src, dst string) error
}

// syncFile flushes f. It is a variable so that a test can count the calls.
var syncFile = func(f *os.File) error { return f.Sync() }

// replaceContextFn performs the final replacement of WriteFileContext when a
// caller did not supply Options.Replace. Tests replace it to stall a
// replacement deterministically.
var replaceContextFn = ReplaceContext

// SetReplaceContextForTest replaces the final replacement used by
// WriteFileContext and returns a function that restores it. Tests use it to
// stall a rename; do not run it in parallel with another WriteFileContext call.
func SetReplaceContextForTest(replace func(context.Context, string, string, time.Duration) error) (restore func()) {
	previous := replaceContextFn
	if replace == nil {
		replace = ReplaceContext
	}
	replaceContextFn = replace
	restored := false
	restore = func() {
		if !restored {
			restored = true
			replaceContextFn = previous
		}
	}
	return restore
}

// SetSyncFileForTest replaces the flush used by WriteFile and returns a
// function that restores the previous flush. Tests use it to stall or fail a
// sync; do not run it in parallel with another WriteFile call.
func SetSyncFileForTest(sync func(*os.File) error) (restore func()) {
	previous := syncFile
	if sync == nil {
		sync = func(f *os.File) error { return f.Sync() }
	}
	syncFile = sync
	restored := false
	restore = func() {
		if !restored {
			restored = true
			syncFile = previous
		}
	}
	return restore
}

// WriteFile replaces path with data. It creates a temporary file in the
// directory of path, sets its mode, calls BeforeWrite, writes data, syncs the
// file when opts.Sync is set, closes it and replaces path with it. On any
// failure it removes the temporary file, leaves path as it was and returns the
// first error. On success no temporary file remains.
//
// When the removal after a failure itself fails, the temporary file stays
// behind (on Windows, a reader that holds it open without FILE_SHARE_DELETE
// causes this). WriteFile then returns an error that wraps both the first
// error and the cause of the failed removal, so errors.Is and errors.As find
// each of them, and its message names the failed removal. The wrapped removal
// error carries the system error only, without the path of the temporary file.
// The message omits that path too: where the text of the first error contains
// it (for example the *os.LinkError of a failed rename), the message shows a
// placeholder instead. Only the text changes: the wrapped first error keeps its
// fields, so a caller that formats what errors.As returns still sees the path.
// A removal that fails because the file is already gone (for
// example, a Replace hook moved it) is not a failure, and the first error is
// returned unchanged. WriteFile does not retry the removal.
func WriteFile(path string, data []byte, opts Options) error {
	staged, err := stageFile(path, data, opts)
	if err != nil {
		return err
	}
	if staged.owner != nil {
		defer staged.owner.release()
	}
	var stageName string
	if staged.owner == nil {
		stageName = staged.name
	}
	releaseReplace, err := acquireReplaceSlot(context.Background(), time.Time{}, path, stageName)
	if err != nil {
		return reportCleanupFailure(err, staged.name)
	}
	defer releaseReplace()
	if opts.Replace != nil {
		err = opts.Replace(staged.name, path)
	} else {
		err = ReplaceObserved(context.Background(), staged.name, path, opts.ReplaceRetryTimeout, opts.ObserveReplace)
	}
	if err != nil {
		return reportCleanupFailure(err, staged.name)
	}
	return nil
}

// stagedFile is a closed temporary file with the new content.
type stagedFile struct {
	name  string
	owner *tempOwner
}

// stageFile creates the temporary file, writes data, syncs it when requested
// and closes it. On failure it removes the temporary file and releases the
// fixed staging claim. On success the caller publishes or removes name and
// releases owner.
func stageFile(path string, data []byte, opts Options) (staged stagedFile, err error) {
	if opts.Perm == 0 {
		return staged, errors.New("atomicfile: permission mode is required")
	}
	dir := filepath.Dir(path)
	if err := checkTempPath(path, dir, opts.TempPath); err != nil {
		return staged, err
	}
	if opts.TempPath != "" {
		// Own the fixed staging file until the write has finished or failed,
		// so an overlapping writer cannot share the staging inode: after the
		// owner renames it over path, a shared descriptor would write into
		// the published file. A contender fails here and touches nothing.
		owner, err := acquireTempPath(opts.TempPath, path)
		if err != nil {
			return staged, err
		}
		staged.owner = owner
	}
	tmp, err := createTemp(path, dir, opts.TempPath, staged.owner)
	if err != nil {
		if staged.owner != nil {
			staged.owner.release()
			staged.owner = nil
		}
		return staged, err
	}
	name := tmp.Name()
	closed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if err != nil {
			// Remove the staging file before the claim is released: another
			// writer can acquire the same TempPath as soon as the claim is gone,
			// and a cleanup after that release could unlink the new writer's file.
			err = reportCleanupFailure(err, name)
			if staged.owner != nil {
				staged.owner.release()
				staged.owner = nil
			}
		}
	}()
	if err := tmp.Chmod(opts.Perm); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		return staged, err
	}
	if opts.BeforeWrite != nil {
		if err := opts.BeforeWrite(tmp); err != nil {
			return staged, err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		return staged, err
	}
	if opts.Sync {
		if err := syncFile(tmp); err != nil {
			return staged, err
		}
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return staged, err
	}
	staged.name = name
	return staged, nil
}

// publishState shares the replacement turn of one WriteFileContext call with
// the caller, so a caller that stops waiting can invalidate the staged file
// before a late replacement overwrites a newer generation.
type publishState struct {
	mu    sync.Mutex
	gate  func()
	owner bool
}

func (p *publishState) setGate(release func()) {
	p.mu.Lock()
	p.gate = release
	p.mu.Unlock()
}

// abandon removes a staged file after the caller stopped waiting. It releases
// the replacement turn only when it removed the file: a hook blocked before
// its rename then fails instead of overwriting a newer generation. Fixed
// staging paths stay claimed by their owner and serialize their own cleanup.
// If removal fails, recovery can release the turn by stage through
// ReleaseReplacementStage after it removes the file.
func (p *publishState) abandon(staged stagedFile) {
	if p.owner {
		return
	}
	go func() {
		err := os.Remove(staged.name)
		if afterAbandonAttempt != nil {
			afterAbandonAttempt(staged.name)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return
		}
		p.mu.Lock()
		release := p.gate
		p.mu.Unlock()
		if release != nil {
			release()
		}
	}()
}

// WriteFileContext stages data like WriteFile and waits for the stage,
// replacement and failure cleanup no longer than ctx or deadline. Only a
// replacement that finishes before the deadline is reported as published. If
// the caller stops waiting first, the stage still finishes and removes its
// temporary file without replacing path. A stalled replacement keeps its
// destination turn until it returns or its staged file is removed, so it
// cannot overwrite a newer generation.
func WriteFileContext(ctx context.Context, deadline time.Time, path string, data []byte, opts Options) error {
	if err := contextDeadlineError(ctx, deadline); err != nil {
		return err
	}
	type outcome struct {
		staged stagedFile
		err    error
	}
	stagedCh := make(chan outcome, 1)
	decision := make(chan bool, 1)
	result := make(chan error, 1)
	state := &publishState{owner: opts.TempPath != ""}
	go func() {
		staged, err := stageFile(path, data, opts)
		if err != nil {
			stagedCh <- outcome{err: err}
			return
		}
		stagedCh <- outcome{staged: staged}
		if !<-decision {
			cleanupStagedFile(staged)
			return
		}
		if err := contextDeadlineError(ctx, deadline); err != nil {
			result <- cleanupStagedFileError(staged, err)
			return
		}
		stageName := ""
		if staged.owner == nil {
			stageName = staged.name
		}
		releaseGate, err := acquireReplaceSlot(ctx, deadline, path, stageName)
		if err != nil {
			result <- cleanupStagedFileError(staged, err)
			return
		}
		state.setGate(releaseGate)
		var publishErr error
		if opts.Replace != nil {
			publishErr = opts.Replace(staged.name, path)
		} else {
			timeout := opts.ReplaceRetryTimeout
			if !deadline.IsZero() {
				remaining := time.Until(deadline)
				if remaining <= 0 {
					publishErr = context.DeadlineExceeded
				} else if remaining < timeout {
					timeout = remaining
				}
			}
			if publishErr == nil {
				publishErr = replaceContextFn(ctx, staged.name, path, timeout)
			}
		}
		releaseGate()
		if publishErr != nil {
			result <- cleanupStagedFileError(staged, publishErr)
			return
		}
		if staged.owner != nil {
			staged.owner.release()
		}
		result <- nil
	}()
	var expired <-chan time.Time
	if !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			decision <- false
			return context.DeadlineExceeded
		}
		timer := time.NewTimer(remaining)
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case o := <-stagedCh:
		if o.err != nil {
			return o.err
		}
		if err := contextDeadlineError(ctx, deadline); err != nil {
			decision <- false
			return err
		}
		decision <- true
		select {
		case err := <-result:
			return err
		case <-ctx.Done():
			state.abandon(o.staged)
			return ctx.Err()
		case <-expired:
			state.abandon(o.staged)
			if err := contextDeadlineError(ctx, deadline); err != nil {
				return err
			}
			return context.DeadlineExceeded
		}
	case <-ctx.Done():
		decision <- false
		return ctx.Err()
	case <-expired:
		decision <- false
		if err := contextDeadlineError(ctx, deadline); err != nil {
			return err
		}
		return context.DeadlineExceeded
	}
}

func contextDeadlineError(ctx context.Context, deadline time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

func cleanupStagedFile(staged stagedFile) {
	if staged.owner != nil {
		defer staged.owner.release()
	}
	_ = os.Remove(staged.name)
}

func cleanupStagedFileError(staged stagedFile, cause error) error {
	if staged.owner != nil {
		defer staged.owner.release()
	}
	return reportCleanupFailure(cause, staged.name)
}

// tempPathPlaceholder stands for the path of the temporary file in the message
// of a cleanupError.
const tempPathPlaceholder = "<temporary file>"

// cleanupError reports a failed write together with the failed removal of its
// temporary file. It wraps both errors, and its message omits the path of the
// temporary file.
type cleanupError struct {
	message string
	cause   error
	removal error
}

func (e *cleanupError) Error() string   { return e.message }
func (e *cleanupError) Unwrap() []error { return []error{e.cause, e.removal} }

// reportCleanupFailure removes the temporary file name after the write failed
// with cause. It returns cause unchanged when the file is removed or already
// absent. Otherwise it returns an error that wraps cause and the system error
// of the failed removal. The *fs.PathError of os.Remove is unwrapped first, and
// name is replaced in the message of cause (a failed rename or a failed file
// operation names it), so that the message does not expose the local path of
// the temporary file.
func reportCleanupFailure(cause error, name string) error {
	rmErr := os.Remove(name)
	if rmErr == nil || errors.Is(rmErr, fs.ErrNotExist) {
		return cause
	}
	var pathErr *fs.PathError
	if errors.As(rmErr, &pathErr) {
		rmErr = pathErr.Err
	}
	return &cleanupError{
		message: strings.ReplaceAll(cause.Error(), name, tempPathPlaceholder) +
			"; atomicfile: the temporary file was not removed: " + rmErr.Error(),
		cause:   cause,
		removal: rmErr,
	}
}

// afterAcquireTempPath, when set, is called by WriteFile after it claimed a
// fixed staging path by name and before it opens the staging file. It is a
// variable so that a test can hold one call inside that window and overlap a
// second call that reaches the same file under another name.
var afterAcquireTempPath func(tempPath string)

// afterReleaseTempPath, when set, is called by release after a fixed staging
// claim is removed from tempOwners. It is a variable so that a test can start a
// competing writer after the failed call released its claim.
var afterReleaseTempPath func(tempPath string)

// afterAbandonAttempt, when set, is called after WriteFileContext attempts to
// remove an abandoned staged file. It is a variable so that a test can
// deterministically wait for a failed removal before recovery runs.
var afterAbandonAttempt func(stage string)

// SetAfterAbandonAttemptForTest replaces the callback after an abandoned stage
// removal attempt and returns a function that restores the previous callback.
// Tests use it to wait for cleanup; do not run it in parallel with another
// abandoned WriteFileContext call.
func SetAfterAbandonAttemptForTest(f func(stage string)) (restore func()) {
	previous := afterAbandonAttempt
	afterAbandonAttempt = f
	restored := false
	restore = func() {
		if !restored {
			restored = true
			afterAbandonAttempt = previous
		}
	}
	return restore
}

// createTemp creates the temporary file. A fixed staging file is opened
// without O_TRUNC: the owner claims the open file by identity first (see
// claimFile) and only then truncates it through its own descriptor, so a
// contender that is rejected never alters the stage of the active call.
func createTemp(path, dir, tempPath string, owner *tempOwner) (*os.File, error) {
	if tempPath == "" {
		return createRandomStage(dir, "."+filepath.Base(path)+".tmp-*")
	}
	if afterAcquireTempPath != nil {
		afterAcquireTempPath(tempPath)
	}
	// Reject a staging name that reaches the destination before anything can
	// create or alter it: a name that only differs in spelling passes
	// checkTempPath but the file system resolves it to the destination entry.
	if aliased, err := tempAliasesDestination(path, tempPath); err != nil {
		return nil, err
	} else if aliased {
		return nil, errInvalidTempPath
	}
	f, err := openFixedStage(tempPath)
	if err != nil {
		return nil, err
	}
	// The pre-open check can lose a race with a change of the file system.
	// Compare the identity of the open file too, still before any truncation.
	// Read the destination entry itself, as tempAliasesDestination does: a
	// destination symbolic link whose target is the staging file that the open
	// just created is replaced by the rename and does not alias the staging
	// file, while Stat would follow the link to the new staging file.
	if destInfo, statErr := os.Lstat(path); statErr == nil {
		if fInfo, err := f.Stat(); err == nil && os.SameFile(fInfo, destInfo) {
			_ = f.Close()
			return nil, errInvalidTempPath
		}
	}
	info, err := owner.claimFile(f)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	// Only a regular file is truncated, as O_TRUNC did for one: a device or
	// a pipe at the fixed path keeps its content semantics.
	if info.Mode().IsRegular() {
		if err := f.Truncate(0); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	return f, nil
}

// errInvalidTempPath reports a fixed staging path that is not a different file
// in the directory of the destination.
var errInvalidTempPath = errors.New("atomicfile: temporary path must be a different file in the directory of the destination")

func checkTempPath(path, dir, tempPath string) error {
	if tempPath == "" {
		return nil
	}
	if filepath.Clean(filepath.Dir(tempPath)) != filepath.Clean(dir) || filepath.Clean(tempPath) == filepath.Clean(path) {
		return errInvalidTempPath
	}
	return nil
}

// tempAliasesDestination reports whether the fixed staging path tempPath
// reaches the same file as the destination path. checkTempPath compares only
// spellings, so it cannot see a case variant on a case-folding file system, a
// hard link or a symbolic link. The check compares file identity and only reads
// metadata (the destination entry itself, not the target of a symbolic link). A destination that does not exist yet cannot be aliased by an
// existing file. A staging path that is a dangling symbolic link would create
// its target when opened, so it counts when that target is the destination.
func tempAliasesDestination(path, tempPath string) (bool, error) {
	// The destination is read without following a symbolic link: the final
	// rename replaces that entry and never resolves its target, so a
	// destination symbolic link that cannot be resolved (a loop) must not stop
	// the write.
	destInfo, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		destInfo = nil
	} else if err != nil {
		return false, err
	}
	tempInfo, err := os.Stat(tempPath)
	if err == nil {
		return destInfo != nil && os.SameFile(tempInfo, destInfo), nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	// The staging path does not exist, or it is a dangling symbolic link.
	target, linkErr := os.Readlink(tempPath)
	if linkErr != nil {
		return false, nil
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(tempPath), target)
	}
	absTarget, targetErr := filepath.Abs(target)
	absPath, pathErr := filepath.Abs(path)
	return targetErr == nil && pathErr == nil && absTarget == absPath, nil
}

// ReplaceContext renames src over dst. On Linux and macOS it renames once. On
// Windows it retries a rename that fails with access denied or a sharing
// violation every 10 milliseconds until retryTimeout has passed, then returns
// the last error; zero means one attempt, and any other error returns at once.
// It checks ctx before every attempt and ends the wait between attempts when
// ctx ends, so a rename that has not happened yet never happens after the
// cancellation. It then returns the context error.
func ReplaceContext(ctx context.Context, src, dst string, retryTimeout time.Duration) error {
	return ReplaceObserved(ctx, src, dst, retryTimeout, nil)
}

// ReplaceObserved is ReplaceContext that calls observe, when it is not nil,
// synchronously after every rename attempt with the 1-based attempt number and
// the result of the rename. The retry policy is the one of ReplaceContext:
// observe only watches it. A test uses it to wait for the first failed attempt
// of a real rename instead of sleeping, and to count the attempts.
func ReplaceObserved(ctx context.Context, src, dst string, retryTimeout time.Duration, observe func(attempt int, err error)) error {
	rename := os.Rename
	if observe != nil {
		attempt := 0
		rename = func(oldPath, newPath string) error {
			err := os.Rename(oldPath, newPath)
			attempt++
			observe(attempt, err)
			return err
		}
	}
	return replaceWithRetry(ctx, src, dst, retryTimeout, rename, IsTransientReplaceError, replaceRetryInterval)
}

// replaceRetryInterval is the pause between two attempts of a rename.
const replaceRetryInterval = 10 * time.Millisecond

// replaceWithRetry calls rename and, while it fails with an error for which
// transient returns true, calls it again after a pause. Each pause is capped
// at the remaining budget. The first rename always starts, even with a zero
// timeout. A retry never starts at or after the deadline, also when the context
// check before it returns late, so the call returns the last transient error
// once the timeout is used up, or the context error when ctx has ended by then.
// A rename that started in time may finish after the deadline.
func replaceWithRetry(ctx context.Context, src, dst string, timeout time.Duration, rename func(string, string) error, transient func(error) bool, interval time.Duration) error {
	deadline := time.Now().Add(timeout)
	var last error
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		// The deadline check after the retry timer and this point are separated
		// by the context check, which can return late; check again so a retry
		// never starts after the budget is used up. Only a retry is bound by
		// the budget: the first attempt always runs.
		if last != nil && !time.Now().Before(deadline) {
			return errorAtExhaustion(ctx, last)
		}
		err := rename(src, dst)
		if err == nil || !transient(err) {
			return err
		}
		last = err
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return errorAtExhaustion(ctx, err)
		}
		timer := time.NewTimer(min(interval, remaining))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		if !time.Now().Before(deadline) {
			return errorAtExhaustion(ctx, err)
		}
	}
}

// errorAtExhaustion picks the error for a retry budget that is used up. When
// ctx has ended too, the context error wins: the timer and ctx.Done() can
// become ready together and select picks one at random, so the caller would
// otherwise see the transient rename error for a canceled or expired call.
func errorAtExhaustion(ctx context.Context, last error) error {
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	return last
}
