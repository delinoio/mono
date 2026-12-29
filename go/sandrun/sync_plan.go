// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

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
		skipped = append(skipped, key(d))
		// A skipped root can be the only local entry below its parents.
		for dir := d; dir != "."; dir = path.Dir(dir) {
			occupied[key(dir)] = true
		}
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
	if len(skipped) == 0 {
		return func(string) bool { return false }
	}
	roots := make(map[string]struct{}, len(skipped))
	for _, d := range skipped {
		roots[key(d)] = struct{}{}
	}
	return func(rel string) bool {
		for p := key(rel); ; {
			if _, ok := roots[p]; ok {
				return true
			}
			i := strings.LastIndexByte(p, '/')
			if i < 0 {
				return false
			}
			p = p[:i]
		}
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

// syncPathKey applies the guest's comparison rules consistently during
// selection, planning and recovery. A skipped path from Git can contain
// invalid UTF-8. Preserve those components so they cannot alias valid names
// that contain U+FFFD.
func syncPathKey(osys sandrunv1.GuestOs) func(string) string {
	var fold func(string) string
	switch osys {
	case sandrunv1.GuestOs_GUEST_OS_MACOS:
		fold = foldNormalizedCase
	case sandrunv1.GuestOs_GUEST_OS_WINDOWS:
		fold = foldCase
	default:
		return func(p string) string { return p }
	}
	return func(p string) string {
		if utf8.ValidString(p) {
			return fold(p)
		}
		parts := strings.Split(p, "/")
		for i, part := range parts {
			if utf8.ValidString(part) {
				parts[i] = fold(part)
			}
		}
		return strings.Join(parts, "/")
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
// failed sync may have left a directory that no incoming file needs. These
// include paths with stale pending descendants and pending ancestors of
// skipped roots. The guest removes these paths only when they are not
// directories. Removals below them run after their parent, which may still
// be a file if apply did not run. Prune candidates use the stale path's
// spelling and exclude directories that lead to skipped roots.
func splitAbandonedReplacements(strict, stale, skipped []string, pending map[string]struct{}, osys sandrunv1.GuestOs) (kept, replaced, dirs []string) {
	if len(strict) == 0 || (len(stale) == 0 && (len(skipped) == 0 || len(pending) == 0)) {
		return strict, nil, nil
	}
	key := syncPathKey(osys)
	skippedParents := map[string]bool{}
	for _, root := range skipped {
		for dir := path.Dir(root); dir != "."; dir = path.Dir(dir) {
			skippedParents[key(dir)] = true
		}
	}
	removed := make(map[string]bool, len(strict))
	abandoned := map[string]bool{}
	for _, rel := range strict {
		k := key(rel)
		removed[k] = true
		if _, journaled := pending[rel]; journaled && skippedParents[k] {
			abandoned[k] = true
		}
	}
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
	dirs = slices.DeleteFunc(dirs, func(dir string) bool { return skippedParents[key(dir)] })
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
