// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// createdFilesSuffix names the guest file next to the workspace that records
// the regular files that a sync created outside the published manifest.
const createdFilesSuffix = ".sandrun-sync-created"

// Inspect result states. A path in a list the inspect command reads gets one
// of these lines. See opInspect in guest_scripts.go.
const (
	inspectAbsent     = "absent"
	inspectFile       = "file"
	inspectUnverified = "unverified"
	inspectOther      = "other"
)

// Mode characters of the entries of an inspect list.
const (
	inspectModeHash   = 'h'
	inspectModeExists = 'e'
)

// createdRecord is the ownership evidence of regular files that a sync created
// in the guest before it published its manifest. It maps a workspace-relative
// path to the SHA-256 digests of the content that the sync uploaded to that
// path. A guest file at the path belongs to a failed sync only while it is a
// regular file with one of these digests.
//
// The SDK writes the record under the sync lock before apply, for each
// incoming regular file whose path is absent from the published manifest and
// from the guest. It removes the record only after it confirms the new
// manifest, so a sync that fails before publication leaves it for the retry.
// The record is not a delete list: a retry deletes a recorded file only when
// the local tree no longer selects the path and the guest file still matches.
type createdRecord map[string]map[string]struct{}

func (r createdRecord) add(rel, digest string) {
	if r[rel] == nil {
		r[rel] = map[string]struct{}{}
	}
	r[rel][digest] = struct{}{}
}

func (r createdRecord) owns(rel, digest string) bool {
	_, ok := r[rel][digest]
	return ok
}

func (r createdRecord) clone() createdRecord {
	out := make(createdRecord, len(r))
	for rel, digests := range r {
		out[rel] = maps.Clone(digests)
	}
	return out
}

// extends reports whether r holds an entry that other lacks. A record that
// only lost entries needs no write: the stored evidence stays valid, and the
// next retry drops what no longer matches.
func (r createdRecord) extends(other createdRecord) bool {
	for rel, digests := range r {
		for digest := range digests {
			if !other.owns(rel, digest) {
				return true
			}
		}
	}
	return false
}

// size returns the encoded size of the record in bytes.
func (r createdRecord) size() int64 {
	var n int64
	for rel, digests := range r {
		n += int64(len(digests)) * (int64(len(rel)) + 1 + sha256HexLength + 1)
	}
	return n
}

// sha256HexLength is the length of a hexadecimal SHA-256 digest.
const sha256HexLength = 64

// encode returns NUL-terminated path and digest fields in sorted order. Like
// the pending update list, the SDK consumes the record itself, so it uses one
// format on every guest OS.
func (r createdRecord) encode() []byte {
	var b bytes.Buffer
	for _, rel := range slices.Sorted(maps.Keys(r)) {
		for _, digest := range slices.Sorted(maps.Keys(r[rel])) {
			b.WriteString(rel)
			b.WriteByte(0)
			b.WriteString(digest)
			b.WriteByte(0)
		}
	}
	return b.Bytes()
}

func parseCreatedRecord(body []byte, osys sandrunv1.GuestOs) (createdRecord, error) {
	record := createdRecord{}
	if len(body) == 0 {
		return record, nil
	}
	if body[len(body)-1] != 0 {
		return nil, errInvalidCreatedRecord
	}
	fields := body[:len(body)-1]
	if bytes.Count(fields, []byte{0})%2 == 0 {
		return nil, errInvalidCreatedRecord
	}
	var path []byte
	havePath := false
	for field := range bytes.SplitSeq(fields, []byte{0}) {
		if !havePath {
			// validGuestRelPath only checks the path shape and tolerates invalid
			// UTF-8, so reject a path that is not valid UTF-8 here. The SDK
			// writes only valid UTF-8 paths, so such a record is corrupt.
			if !utf8.Valid(field) || !validGuestRelPath(string(field), osys) {
				return nil, errInvalidCreatedRecord
			}
			path, havePath = field, true
			continue
		}
		rel, digest := string(path), string(field)
		if !validSHA256Hex(digest) {
			return nil, errInvalidCreatedRecord
		}
		record.add(rel, digest)
		path, havePath = nil, false
	}
	if havePath {
		return nil, errInvalidCreatedRecord
	}
	return record, nil
}

var errInvalidCreatedRecord = errors.New("invalid sync created-file record")

func validSHA256Hex(s string) bool {
	if len(s) != sha256HexLength {
		return false
	}
	for i := range len(s) {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// readCreatedRecord reads the created-file record. An absent record, as of a
// workspace that no failed sync has touched, counts as empty. An invalid or
// oversized record ends the sync before it changes the guest.
func (c *Client) readCreatedRecord(ctx context.Context, s *sandrunv1.DevSession, limit int64) (createdRecord, error) {
	var b bytes.Buffer
	n, err := c.readGuestFile(ctx, s, guestSibling(s, createdFilesSuffix), limit, &b, nil)
	if err != nil {
		if n == 0 && connect.CodeOf(err) == connect.CodeNotFound {
			return createdRecord{}, nil
		}
		var limitError *readLimitError
		if errors.As(err, &limitError) {
			return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sync created-file record exceeds the size limit of %d bytes", limit))
		}
		return nil, fmt.Errorf("read sync created-file record: %w", err)
	}
	record, err := parseCreatedRecord(b.Bytes(), s.GetGuestOs())
	if err != nil {
		return nil, localError(connect.CodeFailedPrecondition, err)
	}
	return record, nil
}

func (c *Client) writeCreatedRecord(ctx context.Context, s *sandrunv1.DevSession, record createdRecord, limit int64) error {
	if record.size() > limit {
		return localError(connect.CodeFailedPrecondition, fmt.Errorf("sync created-file record exceeds the size limit of %d bytes", limit))
	}
	if finalSent, err := c.writeGuestRecord(ctx, s, guestSibling(s, createdFilesSuffix), record.encode()); err != nil {
		if finalSent {
			err = markUnconfirmedWrite(ctx, err)
		}
		return fmt.Errorf("write sync created-file record: %w", err)
	}
	return nil
}

// inspectedPath is the inspect command's result for one path.
type inspectedPath struct {
	state  string
	digest string
}

func inspectResultLineCount(result string) int {
	lineCount := strings.Count(result, "\n")
	if len(result) > 0 && !strings.HasSuffix(result, "\n") {
		lineCount++
	}
	return lineCount
}

// inspectGuest asks the guest what it holds at paths, which are workspace-relative.
// hash lists the paths for which it also needs the SHA-256 of a regular file;
// the others get an existence check. The command never follows a symbolic
// link, so a symbolic link or a path below one reports inspectOther.
//
// It also returns the number of bytes that the guest acknowledged for the
// uploaded list, even when the call fails after the upload, so the caller can
// count them in SyncResult.BytesSent like the other temporary lists.
func (c *Client) inspectGuest(ctx context.Context, s *sandrunv1.DevSession, syncID string, hash, exists []string, cleanupEnv map[string]string, limit int64) (map[string]inspectedPath, int64, error) {
	windows := s.GetGuestOs() == sandrunv1.GuestOs_GUEST_OS_WINDOWS
	entries := make([]string, 0, len(hash)+len(exists))
	paths := make([]string, 0, len(hash)+len(exists))
	for _, rel := range hash {
		entries = append(entries, string(inspectModeHash)+rel)
		paths = append(paths, rel)
	}
	for _, rel := range exists {
		entries = append(entries, string(inspectModeExists)+rel)
		paths = append(paths, rel)
	}
	list := guestSibling(s, ".sandrun-sync-"+syncID+".inspect")
	result := guestSibling(s, ".sandrun-sync-"+syncID+".inspected")
	cleanupEnv[guestEnvInspectList], cleanupEnv[guestEnvInspectResult] = list, result
	sent, err := c.writeGuestFile(ctx, s, list, 0o644, bytes.NewReader(pathList(entries, windows)), nil)
	if err != nil {
		return nil, sent, err
	}
	r, err := c.runGuest(ctx, s, opInspect, map[string]string{
		guestEnvInspectWorkspace: s.GetWorkspacePath(), guestEnvInspectList: list, guestEnvInspectResult: result,
	}, guestScanPaths{})
	if err != nil {
		return nil, sent, err
	}
	if r.exitCode != 0 {
		return nil, sent, r.failure(opInspect)
	}
	var b bytes.Buffer
	if _, err := c.readGuestFile(ctx, s, result, limit, &b, nil); err != nil {
		return nil, sent, fmt.Errorf("read sync inspect result: %w", err)
	}
	resultText := b.String()
	lineCount := inspectResultLineCount(resultText)
	if lineCount != len(paths) {
		return nil, sent, localError(connect.CodeInternal, fmt.Errorf("sandrun: the guest inspect command reported %d results for %d paths", lineCount, len(paths)))
	}
	lines := strings.Split(strings.TrimSuffix(resultText, "\n"), "\n")
	if len(resultText) == 0 {
		lines = nil
	}
	out := make(map[string]inspectedPath, len(paths))
	for i, line := range lines {
		state, digest, _ := strings.Cut(strings.TrimRight(line, "\r"), " ")
		switch state {
		case inspectAbsent, inspectOther, inspectUnverified:
		case inspectFile:
			if digest != "" && !validSHA256Hex(digest) {
				return nil, sent, localError(connect.CodeInternal, errors.New("sandrun: the guest inspect command reported an invalid digest"))
			}
		default:
			return nil, sent, localError(connect.CodeInternal, errors.New("sandrun: the guest inspect command reported an unknown state"))
		}
		out[paths[i]] = inspectedPath{state: state, digest: digest}
	}
	return out, sent, nil
}

// createdPlan is the outcome of reconciling the created-file record with the
// local selection.
type createdPlan struct {
	// record is the evidence to hold in the guest before apply changes it.
	record createdRecord
	// unresolved is the evidence of the paths that the guest could not inspect
	// or hash.
	// The guest file may still be a file of a failed sync, so the evidence
	// outlives a sync that publishes a manifest without these paths.
	unresolved createdRecord
	// recovered lists the sorted paths that the retry deletes: regular files
	// that a failed sync created, that the local tree no longer selects, and
	// whose guest content still matches the recorded digest.
	recovered []string
	// candidates lists the incoming regular files that the sync journals once
	// the guest confirms that their paths are absent.
	candidates []localFile
}

// reconcileCreated decides which recorded files a retry removes and which new
// files the sync journals before apply. It runs under the sync lock after the
// manifest and the pending list were read, and before the empty-plan return.
//
// A recorded path is dropped when the manifest tracks it (publication
// happened) or when the guest no longer holds the recorded content. It is
// recovered when the local tree does not select it. A recorded path that the
// pending list also names as stale leaves the stale list unless the guest
// content has a recorded digest, because the pending list alone is no proof
// of ownership. The incoming regular
// files that the manifest lacks become candidates; journalCreated adds those
// that the guest also lacks to the record.
//
// When workspaceMissing is true, apply creates the workspace, so every path
// is absent and the guest has nothing to inspect.
func (c *Client) reconcileCreated(ctx context.Context, s *sandrunv1.DevSession, syncID string, local *localList, cur manifest, pending map[string]struct{}, plan *syncPlan, stored createdRecord, workspaceMissing bool, cleanupEnv map[string]string, limit int64) (*createdPlan, error) {
	key := syncPathKey(s.GetGuestOs())
	trackedKeys := make(map[string]bool, len(cur.Files))
	for rel := range cur.Files {
		trackedKeys[key(rel)] = true
	}
	stale := make(map[string]bool, len(plan.stale))
	for _, rel := range plan.stale {
		stale[rel] = true
	}
	selected := make(map[string]localFile, len(local.files))
	// selectedByKey groups the selected files by guest path key, so that the
	// unverified case below also finds a file that spells a retained path
	// differently on a case-insensitive or normalizing guest volume.
	selectedByKey := make(map[string][]localFile, len(local.files))
	for _, f := range local.files {
		selected[f.rel] = f
		selectedByKey[key(f.rel)] = append(selectedByKey[key(f.rel)], f)
	}

	// Only evidence for paths outside the published manifest can matter.
	retained := stored.clone()
	if workspaceMissing {
		retained = createdRecord{}
	}
	isSkipped := skippedMatcher(local.skipped, key)
	for rel := range retained {
		// Compare by the guest path key: on a case-insensitive guest volume a
		// differently spelled record names the tracked file itself, and the
		// manifest already owns it. Sync does not manage a skipped root or a path
		// below it, so a record there is not recovered either.
		if trackedKeys[key(rel)] || isSkipped(rel) {
			delete(retained, rel)
		}
	}

	out := &createdPlan{record: createdRecord{}, unresolved: createdRecord{}}
	for _, f := range plan.changed {
		if f.entry.Mode != modeFile && f.entry.Mode != modeExecutable {
			continue
		}
		if _, tracked := cur.Files[f.rel]; tracked {
			continue
		}
		if _, journaled := pending[f.rel]; journaled {
			continue
		}
		if _, recorded := retained[f.rel]; recorded {
			continue
		}
		if belowTracked(f.rel, trackedKeys, key) {
			// A manifest file that becomes a directory is journaled in the
			// pending list together with the new paths below it.
			continue
		}
		out.candidates = append(out.candidates, f)
	}
	if len(retained) == 0 {
		return out, nil
	}

	hash := slices.Sorted(maps.Keys(retained))
	// A candidate that spells a retained path differently can name the same
	// guest entry on a case-insensitive or normalizing volume. Hash it too, so
	// that the sync can compare it with the retained file below.
	retainedKeys := make(map[string]bool, len(retained))
	// retainedDigestsByKey collects the digests of every recorded spelling
	// that maps to a guest path key. On a case-insensitive or normalizing
	// guest volume, the record can hold two spellings of one guest entry with
	// different digests, and the unverified guard below accepts a digest that
	// any recorded spelling for that key holds.
	retainedDigestsByKey := make(map[string]map[string]struct{}, len(retained))
	for rel, digests := range retained {
		k := key(rel)
		retainedKeys[k] = true
		set := retainedDigestsByKey[k]
		if set == nil {
			set = make(map[string]struct{}, len(digests))
			retainedDigestsByKey[k] = set
		}
		for digest := range digests {
			set[digest] = struct{}{}
		}
	}
	for _, f := range out.candidates {
		if retainedKeys[key(f.rel)] {
			hash = append(hash, f.rel)
		}
	}
	results, sent, err := c.inspectGuest(ctx, s, syncID, hash, nil, cleanupEnv, limit)
	plan.res.BytesSent += sent
	if err != nil {
		return nil, err
	}
	// kept holds the retained paths that the sync must not remove although the
	// pending list names them as stale: the guest holds content that the
	// record does not own, or the sync cannot verify it.
	kept := map[string]bool{}
	var overwritten []localFile
	for _, rel := range slices.Sorted(maps.Keys(retained)) {
		got := results[rel]
		f, isSelected := selected[rel]
		regular := isSelected && (f.entry.Mode == modeFile || f.entry.Mode == modeExecutable)
		switch {
		case got.state == inspectUnverified:
			// The guest cannot inspect or hash the file, so the sync cannot
			// tell whether it still holds a file of the failed sync. Keep the evidence and
			// the file.
			//
			// Apply overwrites the guest file with the incoming regular file.
			// If no recorded spelling for the same guest path key owns that
			// digest, the sync could not record it either: the incoming file
			// is not a candidate because the path already has evidence, so a
			// later failure would leave content that no record covers. Fail
			// before apply changes the guest; the retry works once the guest
			// can hash again.
			//
			// Apply also replaces the entry through another spelling of the
			// path, because on a case-insensitive or normalizing guest volume
			// the incoming file names the same entry. Such an alias is a
			// candidate that journalCreated cannot record, since the existence
			// check sees the unverified entry and the incoming digest would
			// stay uncovered, so the same guard applies to it.
			for _, in := range selectedByKey[key(rel)] {
				if in.entry.Mode != modeFile && in.entry.Mode != modeExecutable {
					continue
				}
				if _, owned := retainedDigestsByKey[key(rel)][in.entry.SHA256]; !owned {
					return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: cannot verify the content that an earlier failed sync created at %q because the guest cannot inspect or hash it, and the file %q would overwrite it with unrecorded content; retry after the guest can read and hash the file", rel, in.rel))
				}
				overwritten = append(overwritten, in)
			}
			out.record[rel] = retained[rel]
			out.unresolved[rel] = retained[rel]
			kept[rel] = true
		case got.state == inspectAbsent:
			// The failed sync never created the file, or the guest removed it.
			// If the local tree still selects it, apply creates it now.
			if regular {
				out.record.add(rel, f.entry.SHA256)
			}
		case got.state != inspectFile || !retained.owns(rel, got.digest):
			// The guest holds content that the failed sync did not upload.
			// The sync has no claim on it. The pending list is path-only
			// evidence, so a stale pending path with a record must not
			// override the digest mismatch: for example, a guest edit of a
			// child below a directory that a failed sync created. A stale
			// directory stays in the list: the guest removes it only when it
			// is empty and reports the retained data otherwise.
			if got.state == inspectFile {
				kept[rel] = true
			}
		case isSelected:
			// Apply overwrites the owned file with the current content.
			out.record[rel] = retained[rel]
			if regular {
				out.record.add(rel, f.entry.SHA256)
			}
		case stale[rel]:
			// The pending list already removes this path.
			out.record[rel] = retained[rel]
		default:
			// The failed sync created this file, the guest still holds it, and
			// the local tree no longer selects the path. A local directory at
			// the path also lands here, because the file blocks the directory.
			out.record[rel] = retained[rel]
			out.recovered = append(out.recovered, rel)
		}
	}
	// Persist the incoming digests under the spellings apply writes, after
	// every retained path got its entry. On a case-sensitive macOS volume the
	// guest path key still folds case, so a digest recorded under another
	// spelling does not prove that both spellings name one entry; a later
	// failed publication must still own the content that apply wrote.
	for _, in := range overwritten {
		out.record.add(in.rel, in.entry.SHA256)
	}
	sort.Strings(out.recovered)
	if len(kept) > 0 && len(plan.stale) > 0 {
		// A stale directory above a kept path is not empty, so the guest could
		// neither remove nor prune it. Leave it with the kept data.
		keep := make(map[string]bool, len(kept))
		for rel := range kept {
			keep[key(rel)] = true
			for dir := pathDir(rel); dir != ""; dir = pathDir(dir) {
				keep[key(dir)] = true
			}
		}
		plan.stale = slices.DeleteFunc(plan.stale, func(rel string) bool { return keep[key(rel)] })
	}
	out.recordReplacedAliases(key, results)
	return out, nil
}

// recordReplacedAliases records the incoming digest of each candidate that
// replaces a recovered file through another spelling of the same path.
//
// The candidate's existence check cannot journal it, because on a
// case-insensitive or normalizing guest volume the path resolves to the file
// that this sync deletes before apply creates the incoming file; skipping it
// would leave a second failed publication with evidence for the old content
// only. The sync records the digest when the guest holds, at the candidate
// path, a regular file with the digest of the recovered file that the record
// owns. Content that the record does not own, such as a replacement or a
// distinct entry on a case-sensitive volume, never matches, so the existing
// existence check applies to it. The earlier evidence stays in the record.
func (p *createdPlan) recordReplacedAliases(key func(string) string, results map[string]inspectedPath) {
	if len(p.candidates) == 0 || len(p.recovered) == 0 {
		return
	}
	recovered := make(map[string]string, len(p.recovered))
	for _, rel := range p.recovered {
		recovered[key(rel)] = rel
	}
	kept := p.candidates[:0]
	for _, f := range p.candidates {
		if rel, ok := recovered[key(f.rel)]; ok {
			deleted, incoming := results[rel], results[f.rel]
			if incoming.state == inspectFile && incoming.digest != "" && incoming.digest == deleted.digest {
				p.record.add(f.rel, f.entry.SHA256)
				continue
			}
		}
		kept = append(kept, f)
	}
	p.candidates = kept
}

// unresolvedOutside returns the unresolved evidence for paths that the
// published manifest does not track, compared with the guest's path key. The
// guest file at such a path stays outside the manifest, so a later sync needs
// the evidence to recognize it once the guest can hash it.
func (p *createdPlan) unresolvedOutside(published map[string]manifestEntry, key func(string) string) createdRecord {
	out := createdRecord{}
	if len(p.unresolved) == 0 {
		return out
	}
	tracked := make(map[string]bool, len(published))
	for rel := range published {
		tracked[key(rel)] = true
	}
	for rel, digests := range p.unresolved {
		if !tracked[key(rel)] {
			out[rel] = maps.Clone(digests)
		}
	}
	return out
}

// journalCreated adds each candidate whose path the guest does not hold to
// the record. It runs after the uploads and before the SDK saves the record,
// and so before apply creates the files.
func (c *Client) journalCreated(ctx context.Context, s *sandrunv1.DevSession, syncID string, plan *createdPlan, res *SyncResult, workspaceMissing bool, cleanupEnv map[string]string, limit int64) error {
	if len(plan.candidates) == 0 {
		return nil
	}
	var results map[string]inspectedPath
	if !workspaceMissing {
		exists := make([]string, 0, len(plan.candidates))
		for _, f := range plan.candidates {
			exists = append(exists, f.rel)
		}
		var (
			sent int64
			err  error
		)
		results, sent, err = c.inspectGuest(ctx, s, syncID, nil, exists, cleanupEnv, limit)
		res.BytesSent += sent
		if err != nil {
			return err
		}
	}
	for _, f := range plan.candidates {
		if workspaceMissing || results[f.rel].state == inspectAbsent {
			plan.record.add(f.rel, f.entry.SHA256)
		}
	}
	return nil
}

// pathDir returns the parent of a slash-separated relative path, or "" for a
// path at the workspace root.
func pathDir(rel string) string {
	i := strings.LastIndexByte(rel, '/')
	if i < 0 {
		return ""
	}
	return rel[:i]
}

// belowTracked reports whether an ancestor directory of rel has the path of a
// manifest entry, compared with the guest's path key.
func belowTracked(rel string, trackedKeys map[string]bool, key func(string) string) bool {
	for dir := pathDir(rel); dir != ""; dir = pathDir(dir) {
		if trackedKeys[key(dir)] {
			return true
		}
	}
	return false
}
