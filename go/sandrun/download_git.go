// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// normalizedDownloadGuestPath is for metadata checks only. The probe still
// receives the original guest path, including any non-lexical navigation.
func normalizedDownloadGuestPath(guestOS sandrunv1.GuestOs, name string) string {
	if guestOS == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		name = strings.ReplaceAll(name, "\\", "/")
	}
	return path.Clean(name)
}

func isDownloadGitControl(name string) bool {
	return strings.EqualFold(name, "config") ||
		strings.EqualFold(name, "config.worktree") ||
		strings.EqualFold(name, "hooks")
}

// rejectDownloadGitControl checks both the selected entry and its ancestors
// so that a request for one item cannot bypass directory sanitization.
func rejectDownloadGitControl(name string) error {
	parts := strings.Split(filepath.ToSlash(name), "/")
	for i, component := range parts {
		if !strings.EqualFold(component, ".git") || i+1 >= len(parts) {
			continue
		}
		next := parts[i+1]
		control := isDownloadGitControl(next)
		if i+3 < len(parts) && (strings.EqualFold(next, "modules") || strings.EqualFold(next, "worktrees")) {
			// At least one component after modules or worktrees names a
			// repository directory. It can itself be named "config" or "hooks".
			control = slices.ContainsFunc(parts[i+3:], isDownloadGitControl)
		}
		if control {
			return localError(connect.CodeFailedPrecondition,
				fmt.Errorf("sandrun: download path %q selects Git configuration or hooks", name))
		}
	}
	return nil
}

type downloadedGitLink struct {
	name    string
	existed bool
	hops    int
}

type downloadedGitDirectory struct {
	git, head, objects, refs bool
	controls                 []string
	commonDirFiles           []string
}

// scrubDownloadGitMetadata works on a private, fully extracted tree. Its
// walk does not descend into links. All reads and changes are rooted there,
// and discovery finishes before removing anything so linked worktrees can
// still identify the directory that owns their common Git metadata.
func scrubDownloadGitMetadata(ctx context.Context, root *os.Root, gitRoot bool, st *extractStats) error {
	dirs := make(map[string]*downloadedGitDirectory)
	directory := func(name string) *downloadedGitDirectory {
		if dirs[name] == nil {
			dirs[name] = &downloadedGitDirectory{}
		}
		return dirs[name]
	}
	if gitRoot {
		directory(".").git = true
	}
	var links []downloadedGitLink
	var gitLinks []string
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		base := path.Base(name)
		parent := path.Dir(name)
		link := entry.Type()&fs.ModeSymlink != 0
		if link {
			links = append(links, downloadedGitLink{name: name})
		}
		switch {
		case strings.EqualFold(base, ".git"):
			if entry.IsDir() {
				directory(name).git = true
			} else if link {
				gitLinks = append(gitLinks, name)
			}
		case isDownloadGitControl(base):
			dir := directory(parent)
			dir.controls = append(dir.controls, name)
		case strings.EqualFold(base, "head"):
			if !entry.IsDir() {
				directory(parent).head = true
			}
		case strings.EqualFold(base, "objects"):
			if entry.IsDir() || link {
				directory(parent).objects = true
			}
		case strings.EqualFold(base, "refs"):
			if entry.IsDir() || link {
				directory(parent).refs = true
			}
		case strings.EqualFold(base, "commondir"):
			if !entry.IsDir() {
				dir := directory(parent)
				dir.commonDirFiles = append(dir.commonDirFiles, name)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// A commondir spelling can differ in case from the spelling returned
	// by WalkDir. A folded match is only a candidate on a case-sensitive volume.
	controlDirs := make(map[string][]string)
	for name, dir := range dirs {
		if len(dir.controls) > 0 {
			key := archiveIndexKey(name)
			controlDirs[key] = append(controlDirs[key], name)
		}
	}
	for name, dir := range dirs {
		if !dir.head {
			continue
		}
		dir.git = dir.git || (dir.objects && dir.refs) || len(dir.commonDirFiles) > 0
		for _, commonDirFile := range dir.commonDirFiles {
			if err := ctx.Err(); err != nil {
				return err
			}
			commonDir, err := findDownloadedGitCommonDir(root, name, commonDirFile)
			if err != nil {
				return err
			}
			if commonDir == "" {
				continue
			}
			info, err := root.Lstat(commonDir)
			if err != nil {
				return err
			}
			for _, candidate := range controlDirs[archiveIndexKey(commonDir)] {
				matched, err := root.Lstat(candidate)
				if err != nil {
					return err
				}
				if os.SameFile(info, matched) {
					dirs[candidate].git = true
					break
				}
			}
		}
	}

	var changedDirs []string
	for name, dir := range dirs {
		if dir.git && len(dir.controls) > 0 {
			changedDirs = append(changedDirs, name)
		}
	}
	if len(changedDirs) == 0 && len(gitLinks) == 0 {
		return nil
	}
	// Remember which links were already dangling. Check their referents
	// again after removing the controls and installing any generated config.
	for i := range links {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, err := resolveArchivePath(filepath.FromSlash(links[i].name), root.Lstat, root.Readlink)
		if err != nil {
			return err
		}
		links[i].existed = res.inside && !res.missing
		links[i].hops = res.hops
	}
	slices.Sort(changedDirs)
	for _, name := range changedDirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := root.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			// An ancestor control directory was removed in full.
			continue
		} else if err != nil {
			return err
		}
		if err := scrubDownloadedGitDirectory(root, dirs[name].controls, name); err != nil {
			return fmt.Errorf("sandrun: clean downloaded Git directory %q: %w", name, err)
		}
		st.warnings = append(st.warnings, fmt.Sprintf("%s: removed guest Git configuration or hooks", name))
	}
	for _, name := range gitLinks {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := root.Remove(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		st.warnings = append(st.warnings, fmt.Sprintf("%s: removed a Git symbolic link", name))
	}
	// Check each link after the links it uses. Removing a link can
	// invalidate other links that traverse it.
	slices.SortStableFunc(links, func(a, b downloadedGitLink) int { return cmp.Compare(a.hops, b.hops) })
	for _, link := range links {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, err := resolveArchivePath(filepath.FromSlash(link.name), root.Lstat, root.Readlink)
		if err != nil {
			return err
		}
		if !res.inside || (link.existed && res.missing) {
			if err := root.Remove(link.name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func findDownloadedGitCommonDir(root *os.Root, gitDir, name string) (string, error) {
	ref, err := resolveArchivePath(filepath.FromSlash(name), root.Lstat, root.Readlink)
	if err != nil || !ref.inside || ref.missing {
		return "", err
	}
	text, err := readDownloadedGitMetadata(root, filepath.Join(append([]string{"."}, ref.cur...)...), maxGitCommonDirBytes)
	if err != nil {
		return "", err
	}
	target := strings.TrimRight(text, "\r\n")
	if !confinedLinkTarget(name, target) {
		return "", nil
	}
	// Keep navigation in filesystem order when a component is a link.
	relative := filepath.FromSlash(gitDir) + string(filepath.Separator) + filepath.FromSlash(target)
	res, err := resolveArchivePath(relative, root.Lstat, root.Readlink)
	if err != nil || !res.inside || res.missing {
		return "", err
	}
	return filepath.Join(append([]string{"."}, res.cur...)...), nil
}

func scrubDownloadedGitDirectory(root *os.Root, controls []string, dir string) error {
	// Prefer the spelling Git uses on a case-sensitive filesystem when
	// the download contains several case variants.
	config := path.Join(dir, "config")
	if !slices.Contains(controls, config) {
		config = ""
		for _, name := range controls {
			if strings.EqualFold(path.Base(name), "config") {
				config = name
				break
			}
		}
	}
	var safeConfig string
	if config != "" {
		text, err := readDownloadedGitMetadata(root, config, maxGitConfigBytes)
		if err != nil {
			return err
		}
		safeConfig = downloadedGitFormatConfig(text)
	}
	for _, name := range controls {
		if err := root.RemoveAll(name); err != nil {
			return err
		}
	}
	if safeConfig != "" {
		return root.WriteFile(path.Join(dir, "config"), []byte(safeConfig), 0o644)
	}
	return nil
}

// The format declarations and directory pointer are small. The bounds keep
// metadata inspection independent of the download's payload size.
const (
	maxGitConfigBytes    = 1 << 20
	maxGitCommonDirBytes = 32 << 10
)

func readDownloadedGitMetadata(root *os.Root, name string, limit int64) (string, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return "", nil
	}
	file, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(body)) > limit {
		return "", err
	}
	return string(body), nil
}

// downloadedGitFormatConfig reads only the format declarations directly in
// the config. It never processes include directives or writes guest text.
func downloadedGitFormatConfig(text string) string {
	var extensions, sha256, reftable, quoted bool
	var pending strings.Builder
	for line := range strings.Lines(strings.TrimPrefix(text, "\uFEFF")) {
		line = strings.TrimRight(line, "\r\n")
		var continued bool
		line, quoted, continued = gitConfigLine(line, quoted)
		if continued {
			pending.WriteString(line)
			continue
		}
		if pending.Len() > 0 {
			pending.WriteString(line)
			line = pending.String()
			pending.Reset()
		}
		quoted = false
		line = strings.TrimSpace(line)
		if section, ok := strings.CutPrefix(line, "["); ok {
			var rest string
			section, rest, ok = strings.Cut(section, "]")
			extensions = ok && strings.EqualFold(strings.TrimSpace(section), "extensions")
			line = strings.TrimSpace(rest)
		}
		if !extensions {
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		value = strings.TrimSpace(value)
		// Neither recognized value contains whitespace or escape sequences.
		// Git permits quotes around all or part of an otherwise literal value.
		if strings.Count(value, `"`)%2 == 0 {
			value = strings.ReplaceAll(value, `"`, "")
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "objectformat":
			sha256 = value == "sha256"
		case "refstorage":
			reftable = value == "reftable"
		}
	}
	if !sha256 && !reftable {
		return ""
	}
	config := "[core]\n\trepositoryformatversion = 1\n[extensions]\n"
	if sha256 {
		config += "\tobjectformat = sha256\n"
	}
	if reftable {
		config += "\trefstorage = reftable\n"
	}
	return config
}

// gitConfigLine strips an unquoted comment and recognizes an unescaped
// terminal backslash. Quoting can continue across a joined line.
func gitConfigLine(line string, quoted bool) (text string, inQuote bool, continued bool) {
	var escaped bool
	for i, char := range line {
		if escaped {
			escaped = false
			continue
		}
		switch char {
		case '\\':
			escaped = true
		case '"':
			quoted = !quoted
		case '#', ';':
			if !quoted {
				return line[:i], false, false
			}
		}
	}
	if escaped {
		line = line[:len(line)-1]
	}
	return line, quoted, escaped
}
