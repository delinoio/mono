// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Sync limits. They protect the bandwidth of the shared control plane host.
const (
	// SyncFileLimit is the largest changed file of a sync: 100 MiB.
	SyncFileLimit int64 = 100 << 20
	// SyncTotalLimit is the largest sum of the changed files of a sync:
	// 2 GiB.
	SyncTotalLimit int64 = 2 << 30
)

// Guest file names next to the workspace path.
const (
	manifestSuffix       = ".sandrun-sync.json"
	lockSuffix           = ".sandrun-sync.lock"
	pendingUpdatesSuffix = ".sandrun-sync-pending"
)

// syncMetadataLimit bounds the encoded manifest and pending update list.
const syncMetadataLimit int64 = 256 << 20

// SyncParams describes a sync of a local working tree into the workspace
// path of a dev session.
type SyncParams struct {
	OrganizationID string
	DevSessionID   string
	// LocalDir is a directory in a Git working tree.
	LocalDir string
	// Force removes a sync lock that a stopped sync left.
	Force bool
	// Progress receives progress reports. Nil reports nothing.
	Progress func(TransferProgress)
}

// SyncResult is the result of a sync.
type SyncResult struct {
	// Uploaded counts the new, changed and retried files, and Skipped the
	// unchanged files and the submodules and nested repositories that sync does
	// not enter. Deleted counts the manifest deletions that the sync processed:
	// the tracked paths that are missing locally and the files that a recovery
	// removes. It includes a path that is already absent from the guest, for
	// example on a retry after an earlier attempt removed it but failed to
	// publish the manifest. It does not include a path that a Linux or macOS
	// guest kept because a parent of the path is a symbolic link; Warnings
	// names each such path.
	Uploaded int `json:"uploaded"`
	Deleted  int `json:"deleted"`
	Skipped  int `json:"skipped"`
	// Submodules lists the skipped submodules and nested repositories.
	Submodules []string `json:"submodules,omitempty"`
	// BytesSent counts the bytes of the uploaded archive and temporary lists.
	BytesSent int64 `json:"bytes_sent"`
	// Warnings reports incomplete apply or cleanup, for example symbolic
	// links that a Windows guest could not create or deletions that a POSIX
	// guest skipped.
	Warnings []string `json:"warnings,omitempty"`
}

// Sync copies a local working tree into the workspace path of a running
// dev session, as the "Dev session sync" section of
// docs/servers-sandrun-api-foundation.md defines it:
//
//  1. The file list is `git ls-files --cached --others --exclude-standard`
//     in LocalDir; submodules and nested repositories are skipped.
//  2. The guest manifest <workspace_path>.sandrun-sync.json lists the synced
//     paths with size, SHA-256 and mode; a missing or unreadable manifest
//     counts as empty unless it exceeds the manifest size limit. If the
//     lock command finds a missing workspace, sync replans against an
//     empty manifest. Sync ignores a manifest path that is not a relative
//     path on the guest; for a Windows guest, such paths include every
//     path that the Windows rules of step 5 reject.
//  3. New and changed files and selected pending updates are uploaded.
//     Manifest paths no longer listed are deleted. Guest files that are
//     not in the manifest stay, except regular files that an unsuccessful
//     earlier sync created and that still match the content it uploaded.
//     With an older manifest that lacks UTF-8 validation, sync leaves an
//     absent path with U+FFFD on the guest and drops its entry with a warning.
//  4. A changed file above 100 MiB or changed files above 2 GiB in total
//     fail the sync before any upload (*LimitError). A guest or candidate
//     manifest or pending update list above 256 MiB fails with failed_precondition.
//  5. Paths that are not valid UTF-8 (all guests), paths that differ only
//     in case (Windows and macOS guests), paths that collide after canonical
//     normalization and case mapping (macOS guests), and paths that are not
//     valid on Windows (Windows guests) fail before the lock and any upload
//     (*PathRuleError).
//     Windows link targets with invalid UTF-8 or a line break fail at this
//     stage, including links that match the guest manifest.
//  6. The lock directory <workspace_path>.sandrun-sync.lock is created with one
//     exec; an existing lock fails with ErrSyncLocked unless Force is set.
//     Sync checks the manifest and reads the pending update list under the lock.
//  7. The changed files go in one tar archive next to the workspace, which
//     the guest tar extracts into the workspace. Before apply, sync records
//     overwrites and strict deletions of regular files, executable files and
//     symbolic links in the pending list and the content digests of the new
//     regular files in the created-file record. After confirming the new
//     manifest, sync removes the list, the record, the archive and the lock.
//
// The deleted files are removed before the archive is extracted, so that a
// path can change between a file and a directory; the directories that
// held deleted files under the path of a new file are removed when they are
// empty. A sync that stops before the new manifest is written leaves the
// old manifest unless apply removed a stale one during workspace recovery.
// A later sync uses the pending list to resend selected files and links even
// if they match the old manifest. If the SDK loses the lock acquisition
// stream, it releases the lock only if a recovered result confirms
// acquisition. If the SDK loses the apply stream, it keeps the lock and
// inputs until it observes a terminal result. If the result is unknown
// after a bounded wait, the lock and inputs stay in the guest.
//
// The lock also stays while a write of a recovery journal (the pending
// update list or the created-file record) can still arrive, because a later
// sync could otherwise lose its own journal to it. When that write rewrites
// the record after the sync already succeeded, the sync removes its
// temporary files, keeps the lock and reports a warning.
func (c *Client) Sync(ctx context.Context, p SyncParams) (*SyncResult, error) {
	result, err := c.sync(ctx, p, syncMetadataLimit)
	var changed *syncFileChangedError
	if errors.As(err, &changed) {
		c.logger.DebugContext(ctx, "sandrun sync file changed after listing",
			"dev_session_id", p.DevSessionID, "reason", changed.reason)
	}
	return result, err
}

func (c *Client) sync(ctx context.Context, p SyncParams, metadataLimit int64) (*SyncResult, error) {
	report := func(tp TransferProgress) {
		if p.Progress != nil {
			p.Progress(tp)
		}
	}
	report(TransferProgress{Phase: TransferPreparing})
	s, err := c.runningSession(ctx, p.OrganizationID, p.DevSessionID)
	if err != nil {
		return nil, err
	}
	osys := s.GetGuestOs()
	if _, err := guestCommand(osys, opLock); err != nil {
		return nil, err
	}
	root, err := openSyncRoot(p.LocalDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	local, err := listLocalFiles(ctx, root)
	if err != nil {
		return nil, err
	}

	// Check UTF-8 before comparing names or reading the guest manifest.
	paths := make([]string, 0, len(local.files))
	var invalidUTF8 [][]string
	for _, f := range local.files {
		paths = append(paths, f.rel)
		if !utf8.ValidString(f.rel) {
			invalidUTF8 = append(invalidUTF8, []string{f.rel})
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(invalidUTF8) > 0 {
		return nil, localError(connect.CodeFailedPrecondition, &PathRuleError{Rule: PathRuleInvalidUTF8, Paths: invalidUTF8})
	}

	old, err := c.readManifest(ctx, s, metadataLimit)
	if err != nil {
		return nil, err
	}

	plan, err := planSync(local, old, nil, osys)
	if err != nil {
		return nil, err
	}
	// The remaining path rules depend on the guest OS.
	if osys == sandrunv1.GuestOs_GUEST_OS_WINDOWS || osys == sandrunv1.GuestOs_GUEST_OS_MACOS {
		if groups := pathCollisions(paths, foldCase); len(groups) > 0 {
			return nil, localError(connect.CodeFailedPrecondition, &PathRuleError{Rule: PathRuleCaseCollision, Paths: groups})
		}
	}
	if osys == sandrunv1.GuestOs_GUEST_OS_MACOS {
		if groups := pathCollisions(paths, foldNormalizedCase); len(groups) > 0 {
			return nil, localError(connect.CodeFailedPrecondition, &PathRuleError{Rule: PathRuleNormalizationCollision, Paths: groups})
		}
	}
	if osys == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		var bad [][]string
		for _, p := range paths {
			if invalidWindowsPath(p) {
				bad = append(bad, []string{p})
			}
		}
		if len(bad) > 0 {
			return nil, localError(connect.CodeFailedPrecondition, &PathRuleError{Rule: PathRuleInvalidWindowsName, Paths: bad})
		}
		// Windows reads the link list as UTF-8 with one entry per line.
		// Check every selected link, including entries the manifest already has.
		for _, f := range local.files {
			if f.entry.Mode != modeSymlink {
				continue
			}
			if strings.ContainsAny(f.target, "\r\n") {
				return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: symbolic link %q has a target with a line break, which Windows sync cannot send", f.rel))
			}
			if !utf8.ValidString(f.target) {
				return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: symbolic link %q has a target with invalid UTF-8, which Windows sync cannot send", f.rel))
			}
		}
	}
	// Check the encoded manifest before taking the lock or uploading anything.
	// Apply can only make it smaller by leaving out failed Windows links.
	next, body, err := candidateManifest(local, plan.kept, plan.keptAmbiguous, metadataLimit)
	if err != nil {
		return nil, err
	}

	// Step 6: the lock.
	lock := guestSibling(s, lockSuffix)
	force := "0"
	if p.Force {
		force = "1"
	}
	windows := osys == sandrunv1.GuestOs_GUEST_OS_WINDOWS
	cleanupEnv := map[string]string{
		guestEnvLock: lock, guestEnvPendingUpdates: "", guestEnvAliasReplace: "",
		guestEnvCreatedRecord: "", guestEnvInspectList: "", guestEnvInspectResult: "",
	}
	lr, err := c.runGuest(ctx, s, opLock, map[string]string{
		guestEnvLock: lock, guestEnvForce: force, guestEnvWorkspace: s.GetWorkspacePath(),
	})
	if err != nil {
		var streamErr *ExecStreamError
		if errors.As(err, &streamErr) && c.syncLockAcquired(ctx, s, streamErr) {
			c.cleanupFailedSync(ctx, s, cleanupEnv)
		}
		return nil, err
	}
	workspaceMissing := lr.exitCode == exitWorkspaceMissing
	switch lr.exitCode {
	case 0, exitWorkspaceMissing:
	case exitLocked:
		return nil, localError(connect.CodeFailedPrecondition, ErrSyncLocked)
	default:
		return nil, lr.failure(opLock)
	}

	cleanupOnError := true
	defer func() {
		if cleanupOnError {
			c.cleanupFailedSync(ctx, s, cleanupEnv)
		}
	}()

	// Another sync can write the manifest before this sync takes the lock.
	// Reread it under the lock when the workspace exists. When the workspace
	// is missing, plan against an empty manifest to restore all local files.
	var cur manifest
	if !workspaceMissing {
		cur, err = c.readManifest(ctx, s, metadataLimit)
		if err != nil {
			return nil, err
		}
	}
	pending, err := c.readPendingUpdates(ctx, s, metadataLimit)
	if err != nil {
		return nil, err
	}
	if workspaceMissing || len(pending) > 0 || cur.PathsValidated != old.PathsValidated || !maps.Equal(cur.Files, old.Files) {
		c.logger.DebugContext(ctx, "sandrun sync replanning under the lock", "dev_session_id", s.GetDevSessionId(), "workspace_missing", workspaceMissing)
		if plan, err = planSync(local, cur, pending, osys); err != nil {
			return nil, err
		}
		// The carried entries come from the manifest read under the lock.
		if next, body, err = candidateManifest(local, plan.kept, plan.keptAmbiguous, metadataLimit); err != nil {
			return nil, err
		}
	}
	syncID, err := uuidv7.NewString()
	if err != nil {
		return nil, err
	}
	// Recorded files that an earlier failed sync created outside the manifest
	// are reconciled under the lock, before the empty-plan return.
	storedCreated, err := c.readCreatedRecord(ctx, s, metadataLimit)
	if err != nil {
		return nil, err
	}
	created, err := c.reconcileCreated(ctx, s, syncID, local, cur, pending, plan, storedCreated, workspaceMissing, cleanupEnv, metadataLimit)
	if err != nil {
		return nil, err
	}
	plan.recovered = created.recovered
	if plan.empty() && !workspaceMissing && len(pending) == 0 {
		cleanupOnError = false
		res := plan.res
		// Evidence of a path that the guest could not verify survives the sync,
		// because the guest file may still be a file of a failed sync.
		recordCleanup := len(storedCreated) > 0 && len(created.unresolved) == 0
		lockWarning := "the guest could not release the sync lock; the next sync may need force"
		if len(created.unresolved) > 0 {
			warnings, keepLock := c.keepUnresolvedRecord(ctx, s, storedCreated, created.unresolved, metadataLimit)
			res.Warnings = append(res.Warnings, warnings...)
			if keepLock {
				lockWarning = keepSyncLock(cleanupEnv)
			}
		}
		if recordCleanup {
			// Nothing remains that the record could reconcile.
			cleanupEnv[guestEnvCreatedRecord] = guestSibling(s, createdFilesSuffix)
		}
		r, err := c.cleanupSync(ctx, s, cleanupEnv)
		res.Warnings = append(res.Warnings, syncCleanupWarnings(err, r, syncCleanupScope{
			lockWarning: lockWarning,
			record:      recordCleanup,
		})...)
		report(TransferProgress{Phase: TransferDone, BytesDone: res.BytesSent, BytesTotal: res.BytesSent})
		return res, nil
	}
	res, changed, deleted := plan.res, plan.changed, plan.deleted
	// Stale pending paths are not in the manifest, so they do not count as
	// deleted files, but the guest removes them like deleted files.
	removals := plan.removals()

	// Step 7: archive, deletions, manifest and clean-up.
	applyEnv := map[string]string{
		guestEnvWorkspace: s.GetWorkspacePath(), guestEnvStaleManifest: "",
		guestEnvArchive: "", guestEnvDeletes: "", guestEnvReplaceFiles: "", guestEnvAliasReplace: "",
		guestEnvPrunes: "", guestEnvAliasPrunes: "", guestEnvLinks: "",
	}

	if workspaceMissing {
		// Once apply recreates the workspace, a retry can no longer detect
		// its absence. Remove the stale manifest before creating it so a
		// partial restore cannot leave missing files marked as unchanged.
		applyEnv[guestEnvStaleManifest] = guestSibling(s, manifestSuffix)
	}

	var links []localFile
	var archived int
	for _, f := range changed {
		if windows && f.entry.Mode == modeSymlink {
			links = append(links, f)
		} else {
			archived++
		}
	}
	if archived > 0 {
		archive := guestSibling(s, ".sandrun-sync-"+syncID+".tar")
		applyEnv[guestEnvArchive] = archive
		cleanupEnv[guestEnvArchive] = archive
		pr, pw := io.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			pw.CloseWithError(writeSyncArchive(ctx, pw, root, changed, windows))
		}()
		n, err := c.writeGuestFile(ctx, s, archive, 0o644, pr, func(done int64) {
			report(TransferProgress{Phase: TransferUploading, BytesDone: done})
		})
		_ = pr.CloseWithError(errors.New("sandrun: upload ended"))
		<-done
		res.BytesSent += n
		if err != nil {
			return nil, err
		}
	}
	strictDeletes, replacedFiles, aliasReplacements := splitSyncDeletions(removals, changed, osys)
	prunes, aliasPrunes := pruneDirs(removals, changed, osys)
	strictDeletes, abandoned, abandonedDirs := splitAbandonedReplacements(strictDeletes, plan.stale, osys)
	replacedFiles = append(replacedFiles, abandoned...)
	prunes = deepestFirst(append(prunes, abandonedDirs...))
	for _, list := range []struct {
		suffix string
		env    string
		paths  []string
	}{
		{".delete", guestEnvDeletes, strictDeletes},
		{".replace-alias", guestEnvAliasReplace, aliasReplacements},
		{".replace", guestEnvReplaceFiles, replacedFiles},
		{".prune", guestEnvPrunes, prunes},
		{".prune-alias", guestEnvAliasPrunes, aliasPrunes},
	} {
		if len(list.paths) == 0 {
			continue
		}
		listPath := guestSibling(s, ".sandrun-sync-"+syncID+list.suffix)
		applyEnv[list.env] = listPath
		cleanupEnv[list.env] = listPath
		n, err := c.writeGuestFile(ctx, s, listPath, 0o644, bytes.NewReader(pathList(list.paths, windows)), nil)
		res.BytesSent += n
		if err != nil {
			return nil, err
		}
	}
	if len(links) > 0 {
		list := guestSibling(s, ".sandrun-sync-"+syncID+".links")
		applyEnv[guestEnvLinks] = list
		cleanupEnv[guestEnvLinks] = list
		n, err := c.writeGuestFile(ctx, s, list, 0o644, bytes.NewReader(windowsLinkList(links)), nil)
		res.BytesSent += n
		if err != nil {
			return nil, err
		}
	}

	// Record overwrites, strict deletions of files and symbolic links, and
	// file-to-directory replacements before apply can invalidate those
	// entries in the current manifest.
	previousCount := len(pending)
	for _, f := range changed {
		switch cur.Files[f.rel].Mode {
		case modeFile, modeExecutable, modeSymlink:
			pending[f.rel] = struct{}{}
		}
	}
	for _, rel := range strictDeletes {
		switch cur.Files[rel].Mode {
		case modeFile, modeExecutable, modeSymlink:
			pending[rel] = struct{}{}
		}
	}
	for _, rel := range replacementPaths(replacedFiles, aliasReplacements, changed, osys) {
		pending[rel] = struct{}{}
	}
	if len(pending) > previousCount {
		if err := c.writePendingUpdates(ctx, s, pending, metadataLimit); err != nil {
			cleanupOnError = c.cleanupAfterJournalWriteFailure(ctx, s, err, "pending update list")
			return nil, err
		}
	}
	// Record the regular files that apply can create outside the manifest, and
	// keep the evidence of earlier failed syncs, before apply changes the guest.
	if err := c.journalCreated(ctx, s, syncID, created, res, workspaceMissing, cleanupEnv, metadataLimit); err != nil {
		return nil, err
	}
	writtenCreated := false
	if created.record.extends(storedCreated) {
		if err := c.writeCreatedRecord(ctx, s, created.record, metadataLimit); err != nil {
			cleanupOnError = c.cleanupAfterJournalWriteFailure(ctx, s, err, "created-file record")
			return nil, err
		}
		writtenCreated = true
	}

	report(TransferProgress{Phase: TransferApplying, BytesDone: res.BytesSent, BytesTotal: res.BytesSent})
	var failedLinks, skipped map[string]bool
	if workspaceMissing || plan.hasFileChanges() {
		// The progress callback can cancel the caller's context. Stop before
		// the apply exec is dispatched: a canceled exec call would otherwise
		// surface as a stream error for an exec that never started, and
		// recovery would then try to attach to it and keep the lock and the
		// inputs. Nothing has changed the guest yet, so the deferred cleanup
		// releases the lock and the inputs.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ar, err := c.runGuest(ctx, s, opApply, applyEnv)
		if err != nil {
			var streamErr *ExecStreamError
			if errors.As(err, &streamErr) {
				cleanupOnError = c.waitForSyncApply(ctx, s, streamErr)
			}
			return nil, err
		}
		if ar.exitCode != 0 {
			if len(plan.stale) > 0 && len(prunes)+len(aliasPrunes) > 0 && !ar.pruneDone {
				// The guest removes the paths that an earlier failed sync
				// created and then removes their directories. Data that
				// the sync did not create keeps a directory from being
				// removed, so the original file cannot be restored. The
				// wrapped guest error names the directory that stayed.
				// The guest reports pruneDoneLine after the prune steps, so
				// a failure after them (extraction, link creation) is not
				// retained data. The line is also absent when the failure
				// came earlier or when the exec lost output; the SDK then
				// keeps this diagnostic, because the guest cannot confirm
				// that the prune passed.
				return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf(
					"sandrun: the sync cannot restore or delete a file that an earlier failed sync replaced with a directory, because the guest may hold data that the sync did not create under the directories (%s); remove that data in the guest or keep the directory locally: %w",
					strings.Join(pruneTargets(prunes, aliasPrunes), ", "), ar.failure(opApply)))
			}
			return nil, ar.failure(opApply)
		}
		var warnings []string
		failedLinks, warnings = linkOutcome(links, ar)
		res.Warnings = append(res.Warnings, warnings...)
		skipped, warnings = skippedRemovals(removals, ar, windows)
		res.Warnings = append(res.Warnings, warnings...)
		if len(skipped) > 0 {
			c.logger.DebugContext(ctx, "sandrun sync skipped deletions below symbolic links", "dev_session_id", s.GetDevSessionId(), "paths", len(skipped))
		}
		if ar.outputLost && len(links) > 0 {
			c.logger.WarnContext(ctx, "sandrun sync apply output incomplete; links left out of the manifest", "dev_session_id", s.GetDevSessionId(), "links", len(links))
		}
	}

	if len(failedLinks) > 0 {
		// Leave out failed links so the next sync tries them again.
		for rel := range failedLinks {
			delete(next.Files, rel)
		}
		body, err = json.Marshal(next)
		if err != nil {
			return nil, err
		}
	}
	if finalSent, err := c.writeGuestRecord(ctx, s, guestSibling(s, manifestSuffix), body); err != nil {
		if finalSent && finalWriteOutcomeUnknown(ctx, err) {
			// The guest may still apply the admitted write after this sync
			// returns. Releasing the lock would let a later sync publish its
			// manifest first and the late write replace it, so keep the lock
			// and the recovery records until the caller forces a new sync.
			cleanupOnError = false
			c.logger.DebugContext(ctx, "sandrun sync kept the lock and inputs after an unconfirmed manifest write",
				"dev_session_id", s.GetDevSessionId(), "code", codeText(err))
		}
		return nil, err
	}
	res.Uploaded = len(changed) - len(failedLinks)
	isSkipped := func(rel string) bool { return skipped[rel] }
	res.Deleted = len(slices.DeleteFunc(slices.Clone(deleted), isSkipped)) +
		distinctPaths(slices.DeleteFunc(slices.Clone(plan.recovered), isSkipped), syncPathKey(s.GetGuestOs()))
	for _, rel := range plan.ambiguousDeletes {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%q: skipped deletion because an older SDK may have replaced invalid UTF-8 bytes when it recorded this path", rel))
	}
	cleanupOnError = false

	// Only confirmed manifest publication allows cleanup of pending updates
	// and of the created-file record.
	if len(pending) > 0 {
		cleanupEnv[guestEnvPendingUpdates] = guestSibling(s, pendingUpdatesSuffix)
	}
	// Unresolved evidence stays for the paths that the new manifest does not
	// publish; everything else is confirmed and leaves with the record.
	remaining := created.unresolvedOutside(next.Files, syncPathKey(s.GetGuestOs()))
	recordCleanup := (len(storedCreated) > 0 || writtenCreated) && len(remaining) == 0
	lockWarning := "the guest could not remove the sync archive or release the sync lock; the next sync may need force"
	if len(remaining) > 0 {
		onDisk := storedCreated
		if writtenCreated {
			onDisk = created.record
		}
		warnings, keepLock := c.keepUnresolvedRecord(ctx, s, onDisk, remaining, metadataLimit)
		res.Warnings = append(res.Warnings, warnings...)
		if keepLock {
			lockWarning = keepSyncLock(cleanupEnv)
		}
	}
	if recordCleanup {
		cleanupEnv[guestEnvCreatedRecord] = guestSibling(s, createdFilesSuffix)
	}
	cr, err := c.cleanupSync(ctx, s, cleanupEnv)
	res.Warnings = append(res.Warnings, syncCleanupWarnings(err, cr, syncCleanupScope{
		lockWarning: lockWarning,
		pending:     len(pending) > 0,
		record:      recordCleanup,
	})...)
	report(TransferProgress{Phase: TransferDone, BytesDone: res.BytesSent, BytesTotal: res.BytesSent})
	return res, nil
}

// syncCleanupScope names what a sync asked its cleanup command to remove, so
// that the status of the command maps to the right guidance.
type syncCleanupScope struct {
	// lockWarning is the guidance for a failure of the lock or the temporary
	// files.
	lockWarning string
	// pending and record tell whether the cleanup removes the pending update
	// list and the created-file record.
	pending, record bool
}

// syncCleanupWarnings maps the outcome of the cleanup command to warnings.
// Status bit exitPendingCleanupFailed covers only the pending list and the
// created-file record; any other bit means the lock or temporary files. A
// failed command call reports neither, so it gets every warning that applies.
func syncCleanupWarnings(err error, r *guestResult, scope syncCleanupScope) []string {
	lockFailed := err != nil || r.exitCode&^exitPendingCleanupFailed != 0
	listFailed := err != nil || r.exitCode&exitPendingCleanupFailed != 0
	var warnings []string
	if lockFailed {
		warnings = append(warnings, scope.lockWarning)
	}
	if listFailed && scope.pending {
		warnings = append(warnings, "the guest could not remove the pending sync updates; the next sync may upload those files again")
	}
	if listFailed && scope.record {
		warnings = append(warnings, "the guest could not remove the sync created-file record; the next sync reconciles it again")
	}
	return warnings
}

// keepUnresolvedRecord leaves the created-file record with the unresolved
// evidence only. It skips the write when the guest record already has no
// other entry. A failed write keeps the larger record, which stays valid,
// and returns a warning, because the sync itself succeeded. keepLock reports
// that the guest may still publish the failed write. Every sync of the
// workspace shares the record, so the caller then keeps the sync lock: a
// later sync could otherwise save its own record first and the late write
// replace it.
func (c *Client) keepUnresolvedRecord(ctx context.Context, s *sandrunv1.DevSession, onDisk, unresolved createdRecord, limit int64) (warnings []string, keepLock bool) {
	if !onDisk.extends(unresolved) {
		return nil, false
	}
	// A caller that already stopped sends no write, so nothing can arrive
	// late and the lock does not have to stay.
	err := ctx.Err()
	if err == nil {
		err = c.writeCreatedRecord(ctx, s, unresolved, limit)
	}
	if err == nil {
		c.logger.DebugContext(ctx, "sandrun sync kept created-file evidence for paths that the guest could not verify",
			"dev_session_id", s.GetDevSessionId(), "paths", len(unresolved))
		return nil, false
	}
	var unconfirmed *unconfirmedWriteError
	if errors.As(err, &unconfirmed) {
		c.logger.WarnContext(ctx, "sandrun sync kept the lock for recovery after an unconfirmed created-file record rewrite",
			"dev_session_id", s.GetDevSessionId(), "code", codeText(err))
		return []string{"the guest did not confirm the rewrite of the sync created-file record, so the sync kept the sync lock for recovery; after the rewrite can no longer arrive, run the next sync with force"}, true
	}
	c.logger.WarnContext(ctx, "sandrun sync could not reduce the created-file record to unresolved evidence",
		"dev_session_id", s.GetDevSessionId(), "code", codeText(err))
	return []string{"the guest could not rewrite the sync created-file record; the next sync reconciles it again"}, false
}

// keepSyncLock makes the cleanup command of env remove the temporary files
// only, because the command skips an empty lock path. It returns the warning
// for a failure of that command.
func keepSyncLock(env map[string]string) string {
	env[guestEnvLock] = ""
	return "the guest could not remove the temporary sync files"
}

func (c *Client) cleanupSync(ctx context.Context, s *sandrunv1.DevSession, env map[string]string) (*guestResult, error) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	return c.runGuest(cleanupCtx, s, opCleanup, env)
}

func (c *Client) cleanupFailedSync(ctx context.Context, s *sandrunv1.DevSession, env map[string]string) {
	r, err := c.cleanupSync(ctx, s, env)
	c.logGuestCleanupFailure(ctx, "sandrun sync clean-up failed", s, r, err)
}

// syncLockAcquired requires an explicit exit code that proves ownership.
func (c *Client) syncLockAcquired(ctx context.Context, s *sandrunv1.DevSession, streamErr *ExecStreamError) bool {
	result, err := c.recoverGuestExec(ctx, s, streamErr)
	if err != nil {
		c.logger.DebugContext(ctx, "sandrun sync kept the lock after losing the acquisition stream",
			"dev_session_id", s.GetDevSessionId(), "exec_id", streamErr.ExecID, "code", codeText(err))
		return false
	}
	return result.Kind == ExecResultExited && result.ExitCode != nil &&
		(*result.ExitCode == 0 || *result.ExitCode == exitWorkspaceMissing)
}

// distinctPaths counts the paths that differ by the guest path key. Two
// recorded spellings of one file on a case-insensitive guest volume name one
// guest entry, which the sync deletes once.
func distinctPaths(paths []string, key func(string) string) int {
	seen := make(map[string]struct{}, len(paths))
	for _, rel := range paths {
		seen[key(rel)] = struct{}{}
	}
	return len(seen)
}

// cleanupAfterJournalWriteFailure reports whether the deferred cleanup of a
// failed sync still runs after a recovery journal write failed with err. The pending
// update list and the created-file record are shared by every sync of the
// workspace. When the guest may still publish the failed write, releasing the
// lock would let a later sync save its own journal first and the late write
// replace it, so the sync keeps the lock and the records until the caller
// forces a new sync. A local rejection, such as a size limit, a failure before
// the SDK sends the final chunk and a definitive server rejection before
// admission leave the journal as it was.
func (c *Client) cleanupAfterJournalWriteFailure(ctx context.Context, s *sandrunv1.DevSession, err error, journal string) bool {
	var unconfirmed *unconfirmedWriteError
	if !errors.As(err, &unconfirmed) {
		return true
	}
	c.logger.DebugContext(ctx, "sandrun sync kept the lock and inputs after an unconfirmed journal write",
		"dev_session_id", s.GetDevSessionId(), "journal", journal, "code", codeText(err))
	return false
}

// finalWriteOutcomeUnknown reports whether the guest may still publish the
// final chunk of a write that the SDK sent and that failed with err. It does
// not apply to a write whose final chunk the SDK never sent. A definitive
// rejection by the server (a wire error that the server returns before it
// admits the write) leaves the destination as it was, unless an earlier
// attempt of the same chunk may have been admitted: writeGuestChunk marks
// that case with unconfirmedWriteError. A canceled or expired caller, an
// exhausted retry budget, a transport failure without a server status, an
// acknowledgement that does not match the request and the server statuses
// that can follow admission leave the outcome unknown.
func finalWriteOutcomeUnknown(ctx context.Context, err error) bool {
	var unconfirmed *unconfirmedWriteError
	if errors.As(err, &unconfirmed) {
		return true
	}
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errTransferBudget) {
		return true
	}
	if !connect.IsWireError(err) {
		return true
	}
	switch connect.CodeOf(err) {
	case connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodeAlreadyExists,
		connect.CodePermissionDenied, connect.CodeResourceExhausted, connect.CodeFailedPrecondition,
		connect.CodeOutOfRange, connect.CodeUnimplemented, connect.CodeUnauthenticated:
		return false
	}
	return true
}

// waitForSyncApply observes the original exec because its command can keep
// writing after the stream ends. Cleaning up requires a terminal result.
func (c *Client) waitForSyncApply(ctx context.Context, s *sandrunv1.DevSession, streamErr *ExecStreamError) bool {
	_, err := c.recoverGuestExec(ctx, s, streamErr)
	if err != nil {
		c.logger.DebugContext(ctx, "sandrun sync kept the lock and inputs after losing the apply stream",
			"dev_session_id", s.GetDevSessionId(), "exec_id", streamErr.ExecID, "code", codeText(err))
	}
	return err == nil
}

// readManifest reads the guest manifest. A missing or unreadable manifest
// counts as empty. An oversized manifest, cancellation, and credential,
// permission or session state errors end the sync.
func (c *Client) readManifest(ctx context.Context, s *sandrunv1.DevSession, manifestLimit int64) (manifest, error) {
	var b bytes.Buffer
	_, err := c.readGuestFile(ctx, s, guestSibling(s, manifestSuffix), manifestLimit, &b, nil)
	if err != nil {
		if ctx.Err() != nil {
			return manifest{}, ctx.Err()
		}
		var limitError *readLimitError
		if errors.As(err, &limitError) {
			return manifest{}, localError(connect.CodeFailedPrecondition, fmt.Errorf("sync guest manifest exceeds the size limit of %d bytes", manifestLimit))
		}
		switch connect.CodeOf(err) {
		case connect.CodeUnauthenticated, connect.CodePermissionDenied, connect.CodeFailedPrecondition:
			return manifest{}, err
		}
		c.logger.DebugContext(ctx, "sandrun sync manifest counts as empty", "dev_session_id", s.GetDevSessionId(), "code", codeText(err))
		b.Reset()
	}
	m, dropped := parseManifest(b.Bytes(), s.GetGuestOs())
	if dropped > 0 {
		c.logger.DebugContext(ctx, "sandrun sync ignored invalid manifest paths", "dev_session_id", s.GetDevSessionId(), "paths", dropped)
	}
	return m, nil
}

// Pending updates use NUL-separated workspace-relative paths on every OS.
// The SDK consumes the list itself, so guest shell path conventions do not apply.
func (c *Client) readPendingUpdates(ctx context.Context, s *sandrunv1.DevSession, limit int64) (map[string]struct{}, error) {
	pending := make(map[string]struct{})
	var b bytes.Buffer
	n, err := c.readGuestFile(ctx, s, guestSibling(s, pendingUpdatesSuffix), limit, &b, nil)
	if err != nil {
		if n == 0 && connect.CodeOf(err) == connect.CodeNotFound {
			return pending, nil
		}
		var limitError *readLimitError
		if errors.As(err, &limitError) {
			return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sync pending updates exceed the size limit of %d bytes", limit))
		}
		return nil, fmt.Errorf("read sync pending updates: %w", err)
	}
	body := b.Bytes()
	if len(body) == 0 || body[len(body)-1] != 0 || !utf8.Valid(body) {
		return nil, localError(connect.CodeFailedPrecondition, errors.New("invalid sync pending update list"))
	}
	for name := range bytes.SplitSeq(body[:len(body)-1], []byte{0}) {
		rel := string(name)
		if !validGuestRelPath(rel, s.GetGuestOs()) {
			return nil, localError(connect.CodeFailedPrecondition, errors.New("invalid path in sync pending update list"))
		}
		pending[rel] = struct{}{}
	}
	return pending, nil
}

func (c *Client) writePendingUpdates(ctx context.Context, s *sandrunv1.DevSession, pending map[string]struct{}, limit int64) error {
	var size int64
	for rel := range pending {
		size += int64(len(rel)) + 1
	}
	if size > limit {
		return localError(connect.CodeFailedPrecondition, fmt.Errorf("sync pending updates exceed the size limit of %d bytes", limit))
	}
	body := pathList(slices.Sorted(maps.Keys(pending)), false)
	if finalSent, err := c.writeGuestRecord(ctx, s, guestSibling(s, pendingUpdatesSuffix), body); err != nil {
		if finalSent {
			err = markUnconfirmedWrite(ctx, err)
		}
		return fmt.Errorf("write sync pending updates: %w", err)
	}
	return nil
}

// linkOutcome returns the symbolic links of a Windows apply command that
// the new manifest leaves out, so that the next sync creates them again,
// and their warnings. These are the links that the guest reported with
// linkFailedPrefix lines. When the apply output is incomplete, the SDK
// cannot tell which links the guest created, so it leaves out every link.
func linkOutcome(links []localFile, r *guestResult) (map[string]bool, []string) {
	sent := map[string]bool{}
	for _, l := range links {
		sent[l.rel] = true
	}
	failed := map[string]bool{}
	var warnings []string
	for _, rel := range r.linkFailures {
		rel = strings.ReplaceAll(rel, `\`, "/")
		if sent[rel] && !failed[rel] {
			failed[rel] = true
			warnings = append(warnings, rel+": the guest could not create the symbolic link")
		}
	}
	if r.outputLost {
		for _, l := range links {
			if !failed[l.rel] {
				failed[l.rel] = true
				warnings = append(warnings, l.rel+": the sync could not confirm the symbolic link because the guest output was incomplete; the next sync creates it again")
			}
		}
	}
	return failed, warnings
}

// skippedRemovals returns the removals that the guest reported with
// deleteSkippedPrefix lines, and their warnings. The new manifest does not
// list these paths, so a later sync does not try to remove them again. Only
// the POSIX apply command skips removals.
func skippedRemovals(removals []string, r *guestResult, windows bool) (map[string]bool, []string) {
	if windows || len(removals) == 0 {
		return nil, nil
	}
	sent := make(map[string]bool, len(removals))
	for _, rel := range removals {
		sent[rel] = true
	}
	skipped := map[string]bool{}
	for _, rel := range r.skippedPaths {
		if sent[rel] {
			skipped[rel] = true
		}
	}
	var warnings []string
	for _, rel := range slices.Sorted(maps.Keys(skipped)) {
		warnings = append(warnings, fmt.Sprintf("%q: skipped deletion because a parent of this path is a symbolic link in the guest; the guest keeps the entry and sync no longer tracks it", rel))
	}
	if r.outputLost {
		warnings = append(warnings, "the guest output was incomplete, so sync cannot confirm that it did not skip a deletion below a symbolic link")
	}
	return skipped, warnings
}

// syncPlan is what a sync changes in the guest for one manifest.
type syncPlan struct {
	// res holds the skipped counts and the submodules.
	res     *SyncResult
	changed []localFile
	deleted []string
	// stale lists pending paths that are absent locally and from the
	// manifest. A failed sync created them in the guest, for example the
	// children of a directory that replaced a file. The guest removes them
	// like deleted files, but they do not count as deleted manifest entries.
	stale []string
	// recovered lists regular files that an earlier failed sync created
	// outside the manifest, that the local tree no longer selects and that the
	// guest still holds with the recorded content. The guest removes them like
	// deleted files, and they count as deleted files.
	recovered []string
	// kept holds the previous manifest entries at or below skipped
	// directories. The sync leaves their guest files alone and carries the
	// entries into the published manifest.
	kept map[string]manifestEntry
	// keptAmbiguous reports that kept holds a path that the previous
	// manifest cannot vouch for: the manifest lacks the validation marker
	// and the path contains U+FFFD. The published manifest then stays
	// unvalidated so that the path is still treated as ambiguous when its
	// directory is selected again.
	keptAmbiguous    bool
	ambiguousDeletes []string
	changedTotal     int64
}

func (p *syncPlan) hasFileChanges() bool {
	return len(p.changed) > 0 || len(p.deleted) > 0 || len(p.stale) > 0 || len(p.recovered) > 0
}

// removals returns the sorted paths that the guest removes before it
// extracts the changed files: the deleted manifest entries, the stale
// pending paths and the recovered files.
func (p *syncPlan) removals() []string {
	if len(p.stale) == 0 && len(p.recovered) == 0 {
		return p.deleted
	}
	out := slices.Concat(p.deleted, p.stale, p.recovered)
	sort.Strings(out)
	return out
}

func (p *syncPlan) empty() bool { return !p.hasFileChanges() && len(p.ambiguousDeletes) == 0 }

// ambiguousPath identifies entries from older clients that may have been
// written by encoding/json with invalid bytes replaced by U+FFFD. Keep this
// check as long as sync can read manifests from clients without validation.
func (m manifest) ambiguousPath(rel string) bool {
	return !m.PathsValidated && strings.ContainsRune(rel, utf8.RuneError)
}

// candidateManifest builds the manifest that a sync publishes and encodes it.
// kept holds the entries of the previous manifest below skipped directories.
// The sync does not manage these paths, so the new manifest carries them over
// and a later sync that selects the directory again still knows the files.
// The size check covers the carried entries.
//
// The new manifest carries the validation marker unless keptAmbiguous is set.
// A carried entry that the previous manifest could not vouch for must not
// become validated by publication: the SDK never checked its bytes, so a
// later sync that selects the directory again must still treat it as
// ambiguous and must not plan its deletion. Every other entry of the same
// manifest stays safe because an unvalidated manifest only makes the SDK
// reupload selected paths and warn instead of delete for a missing path
// that contains U+FFFD. The next publication without an ambiguous carried
// entry records the marker again.
func candidateManifest(local *localList, kept map[string]manifestEntry, keptAmbiguous bool, metadataLimit int64) (manifest, []byte, error) {
	next := manifest{Version: manifestVersion, Files: make(map[string]manifestEntry, len(local.files)+len(kept)), PathsValidated: !keptAmbiguous}
	maps.Copy(next.Files, kept)
	for _, f := range local.files {
		next.Files[f.rel] = f.entry
	}
	body, err := json.Marshal(next)
	if err != nil {
		return next, nil, err
	}
	if int64(len(body)) > metadataLimit {
		return next, nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sync candidate manifest exceeds the size limit of %d bytes (encoded size %d bytes)", metadataLimit, len(body)))
	}
	return next, body, nil
}

// planSync selects new, changed and pending files for upload, applies the
// changed-file limits and derives deletions from the guest manifest. osys
// selects how manifest and pending paths are matched against tracked and
// skipped paths.
func planSync(local *localList, old manifest, pending map[string]struct{}, osys sandrunv1.GuestOs) (*syncPlan, error) {
	plan := &syncPlan{res: &SyncResult{Submodules: local.skipped, Skipped: len(local.skipped)}}
	current := map[string]bool{}
	for _, f := range local.files {
		current[f.rel] = true
		_, retry := pending[f.rel]
		// Re-upload ambiguous paths and selected pending paths even when
		// the local entry matches the last published manifest.
		if prev, ok := old.Files[f.rel]; ok && prev == f.entry && !old.ambiguousPath(f.rel) && !retry {
			plan.res.Skipped++
			continue
		}
		plan.changed = append(plan.changed, f)
		if f.entry.Mode != modeSymlink {
			plan.changedTotal += f.entry.Size
		}
	}
	isSkipped := skippedMatcher(local.skipped, syncPathKey(osys))
	for rel, entry := range old.Files {
		if current[rel] {
			continue
		}
		// Sync does not manage a skipped directory or anything below it, so
		// the guest keeps these files and the new manifest carries them over.
		// isSkipped checks the path boundary: "sub-other" is not below "sub".
		if isSkipped(rel) {
			if plan.kept == nil {
				plan.kept = map[string]manifestEntry{}
			}
			plan.kept[rel] = entry
			if old.ambiguousPath(rel) {
				plan.keptAmbiguous = true
			}
			continue
		}
		if old.ambiguousPath(rel) {
			plan.ambiguousDeletes = append(plan.ambiguousDeletes, rel)
		} else {
			plan.deleted = append(plan.deleted, rel)
		}
	}
	sort.Strings(plan.deleted)
	sort.Strings(plan.ambiguousDeletes)
	plan.stale = stalePending(local, old, pending, osys)

	var big []PathSize
	for _, f := range plan.changed {
		if f.entry.Mode != modeSymlink && f.entry.Size > SyncFileLimit {
			big = append(big, PathSize{Path: f.rel, Size: f.entry.Size})
		}
	}
	if len(big) > 0 || plan.changedTotal > SyncTotalLimit {
		le := &LimitError{Operation: "sync", Paths: big, FileLimit: SyncFileLimit, TotalLimit: SyncTotalLimit}
		if plan.changedTotal > SyncTotalLimit {
			le.Total = plan.changedTotal
			if len(big) == 0 {
				le.Paths = largest(plan.changed, 10)
			}
		}
		return nil, localError(connect.CodeFailedPrecondition, le)
	}
	return plan, nil
}

// stalePending returns the sorted pending paths that the retry removes from
// the guest because neither the local tree nor the manifest has them. An
// earlier sync that failed before it published its manifest left these paths
// in the guest. A path that is a local directory, or lies in a skipped
// directory, is not stale. On a case-insensitive guest (macOS, Windows) a
// pending path that addresses a tracked, local or skipped path under a
// different spelling is not stale either: the guest resolves both spellings
// to the same entry, so removing the pending path would delete that entry.
func stalePending(local *localList, old manifest, pending map[string]struct{}, osys sandrunv1.GuestOs) []string {
	if len(pending) == 0 {
		return nil
	}
	key := syncPathKey(osys)
	tracked := make(map[string]bool, len(old.Files))
	for rel := range old.Files {
		tracked[key(rel)] = true
	}
	occupied := map[string]bool{}
	for _, f := range local.files {
		occupied[key(f.rel)] = true
		for dir := path.Dir(f.rel); dir != "."; dir = path.Dir(dir) {
			occupied[key(dir)] = true
		}
	}
	skipped := make([]string, 0, len(local.skipped))
	for _, d := range local.skipped {
		occupied[key(d)] = true
		skipped = append(skipped, key(d))
	}
	var stale []string
	for rel := range pending {
		k := key(rel)
		if tracked[k] || occupied[k] || underSkipped(skipped, k) {
			continue
		}
		stale = append(stale, rel)
	}
	sort.Strings(stale)
	return stale
}

// skippedMatcher returns a function that reports whether a path is a skipped
// root or lies below one. Sync manages neither, so the ordinary planner and the
// created-file reconciliation both leave such a path on the guest. Paths
// compare by the guest path key, because a case-insensitive guest (macOS,
// Windows) resolves a differently spelled path into the same skipped tree. The
// comparison checks the path boundary: "sub-other" is not at or below "sub".
func skippedMatcher(skipped []string, key func(string) string) func(rel string) bool {
	roots := make([]string, len(skipped))
	for i, d := range skipped {
		roots[i] = key(d)
	}
	return func(rel string) bool {
		k := key(rel)
		return slices.Contains(roots, k) || underSkipped(roots, k)
	}
}

func underSkipped(skipped []string, rel string) bool {
	for _, d := range skipped {
		if strings.HasPrefix(rel, d+"/") {
			return true
		}
	}
	return false
}

// replacementPaths returns the paths that a sync journals in the pending
// update list when it replaces former files with directories: each replaced
// file or symbolic link, and each changed path below it. The guest holds the
// new directory and its children until the manifest is published, so a retry
// that finds the file again in the local tree needs these paths to remove the
// children and restore the file. aliases lists pairs of the old path and the
// incoming spelling, as splitSyncDeletions returns them.
func replacementPaths(replacedFiles, aliases []string, changed []localFile, osys sandrunv1.GuestOs) []string {
	if len(replacedFiles) == 0 && len(aliases) == 0 {
		return nil
	}
	key := syncPathKey(osys)
	replaced := map[string]bool{}
	out := slices.Clone(replacedFiles)
	for _, rel := range replacedFiles {
		replaced[key(rel)] = true
	}
	for i := 0; i+1 < len(aliases); i += 2 {
		out = append(out, aliases[i])
		replaced[key(aliases[i])] = true
	}
	for _, f := range changed {
		for dir := path.Dir(f.rel); dir != "."; dir = path.Dir(dir) {
			if replaced[key(dir)] {
				out = append(out, f.rel)
				break
			}
		}
	}
	return out
}

// pruneTargets returns the directories that a prune list and an alias prune
// list ask the guest to remove.
func pruneTargets(exact, aliases []string) []string {
	out := slices.Clone(exact)
	for i := 2; i < len(aliases); i += 3 {
		out = append(out, aliases[i])
	}
	return out
}

// PowerShell's ReadAllLines consumes one UTF-8 BOM. Write it explicitly
// so it preserves a leading U+FEFF in the first path.
const windowsListPreamble = "\xef\xbb\xbf"

// pathList returns the guest list file of relative paths: NUL-separated
// for Linux and macOS guests, newline-separated with backslashes for
// Windows guests.
func pathList(paths []string, windows bool) []byte {
	var b bytes.Buffer
	if windows {
		b.WriteString(windowsListPreamble)
	}
	for _, p := range paths {
		if windows {
			b.WriteString(strings.ReplaceAll(p, "/", `\`))
			b.WriteByte('\n')
		} else {
			b.WriteString(p)
			b.WriteByte(0)
		}
	}
	return b.Bytes()
}

func windowsLinkList(links []localFile) []byte {
	var b bytes.Buffer
	b.WriteString(windowsListPreamble)
	for _, l := range links {
		b.WriteString(strings.ReplaceAll(l.rel, "/", `\`))
		b.WriteByte('\t')
		b.WriteString(strings.ReplaceAll(l.target, "/", `\`))
		b.WriteByte('\n')
	}
	return b.Bytes()
}

func syncPathKey(osys sandrunv1.GuestOs) func(string) string {
	switch osys {
	case sandrunv1.GuestOs_GUEST_OS_MACOS:
		return foldNormalizedCase
	case sandrunv1.GuestOs_GUEST_OS_WINDOWS:
		return foldCase
	default:
		return func(p string) string { return p }
	}
}

// splitSyncDeletions separates former files that incoming paths need as
// directories. Alias records carry both spellings so the guest can check
// whether it is safe to keep a directory created before a failed manifest write.
func splitSyncDeletions(deleted []string, changed []localFile, osys sandrunv1.GuestOs) (strict, replacedFiles, aliases []string) {
	if len(deleted) == 0 || len(changed) == 0 {
		return deleted, nil, nil
	}
	key := syncPathKey(osys)
	parents := map[string]string{}
	for _, f := range changed {
		for dir := path.Dir(f.rel); dir != "."; dir = path.Dir(dir) {
			k := key(dir)
			if _, ok := parents[k]; ok {
				break
			}
			parents[k] = dir
		}
	}
	for _, rel := range deleted {
		switch incoming := parents[key(rel)]; incoming {
		case "":
			strict = append(strict, rel)
		case rel:
			replacedFiles = append(replacedFiles, rel)
		default:
			aliases = append(aliases, rel, incoming)
		}
	}
	return strict, replacedFiles, aliases
}

// pruneDirs lists the directories to remove after the deletions and before
// extraction, deeper directories first. An alias candidate adds three paths
// to the alias list: the old ancestor, the incoming spelling, and the
// directory to remove. The guest checks that both spellings name the same
// directory before it prunes an alias candidate.
func pruneDirs(deleted []string, changed []localFile, osys sandrunv1.GuestOs) (exact, aliases []string) {
	if len(deleted) == 0 || len(changed) == 0 {
		return nil, nil
	}
	key := syncPathKey(osys)
	incoming := make(map[string]*localFile, len(changed))
	for i := range changed {
		f := &changed[i]
		incoming[key(f.rel)] = f
	}
	type alias struct{ old, incoming string }
	dirs := map[string]alias{}
	for _, d := range deleted {
		var chain []string
		for dir := path.Dir(d); dir != "."; dir = path.Dir(dir) {
			chain = append(chain, dir)
			if replacement, ok := incoming[key(dir)]; ok {
				var names alias
				if replacement.rel != dir {
					if osys == sandrunv1.GuestOs_GUEST_OS_WINDOWS && replacement.entry.Mode == modeSymlink {
						continue
					}
					names = alias{old: dir, incoming: replacement.rel}
				}
				for _, c := range chain {
					dirs[c] = names
				}
				break
			}
		}
	}
	for _, d := range deepestFirst(slices.Collect(maps.Keys(dirs))) {
		if names := dirs[d]; names.old != "" {
			aliases = append(aliases, names.old, names.incoming, d)
		} else {
			exact = append(exact, d)
		}
	}
	return exact, aliases
}

// splitAbandonedReplacements separates the strict removals at which an earlier
// failed sync may have left a directory that no incoming file needs: paths with
// stale pending paths below them, for example a manifest file that became a
// directory and was then removed locally. rm -f cannot remove a directory, so
// replaced holds these paths, which the guest removes only when they are not
// directories. replaced also holds the removals below them, each after its
// parent: when the failed sync stopped before apply, the parent is still a
// file, and rm -f of a path below a file fails on macOS. dirs holds the
// directories to prune after the removals. They use the spelling of the stale
// paths, which resolves in the guest that created them.
func splitAbandonedReplacements(strict, stale []string, osys sandrunv1.GuestOs) (kept, replaced, dirs []string) {
	if len(strict) == 0 || len(stale) == 0 {
		return strict, nil, nil
	}
	key := syncPathKey(osys)
	removed := make(map[string]bool, len(strict))
	for _, rel := range strict {
		removed[key(rel)] = true
	}
	abandoned := map[string]bool{}
	for _, rel := range stale {
		var chain []string
		for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
			chain = append(chain, dir)
			if k := key(dir); removed[k] {
				abandoned[k] = true
				dirs = append(dirs, chain...)
			}
		}
	}
	for _, rel := range strict {
		below := false
		for dir := path.Dir(rel); dir != "." && !below; dir = path.Dir(dir) {
			below = abandoned[key(dir)]
		}
		if below || abandoned[key(rel)] {
			replaced = append(replaced, rel)
		} else {
			kept = append(kept, rel)
		}
	}
	slices.SortStableFunc(replaced, func(a, b string) int {
		return cmp.Compare(strings.Count(a, "/"), strings.Count(b, "/"))
	})
	return kept, replaced, dirs
}

// deepestFirst sorts directories in the order in which the guest can remove
// them, deeper directories first, and drops repeated entries.
func deepestFirst(dirs []string) []string {
	sort.Slice(dirs, func(i, j int) bool {
		di, dj := strings.Count(dirs[i], "/"), strings.Count(dirs[j], "/")
		if di != dj {
			return di > dj
		}
		return dirs[i] < dirs[j]
	})
	return slices.Compact(dirs)
}

// largest returns the n largest regular files of files.
func largest(files []localFile, n int) []PathSize {
	var out []PathSize
	for _, f := range files {
		if f.entry.Mode != modeSymlink {
			out = append(out, PathSize{Path: f.rel, Size: f.entry.Size})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	if len(out) > n {
		out = out[:n]
	}
	return out
}
