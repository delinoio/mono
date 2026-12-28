// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// finishDownloadArchive prepares an extracted directory for publication and
// counts the entries that will actually be installed. The extraction stats
// still count the work it took to expand the archive for the transfer limits.
func finishDownloadArchive(ctx context.Context, dir string, gitRoot bool, st *extractStats) (files int, bytes int64, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, 0, err
	}
	defer root.Close()
	warningsBefore := len(st.warnings)
	if err := scrubDownloadGitMetadata(ctx, root, gitRoot, st); err != nil {
		return 0, 0, err
	}
	if len(st.warnings) == warningsBefore {
		return st.files, st.bytes, nil
	}

	counted := make(map[*archiveSharedFile]bool)
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			files++
		} else if entry.Type().IsRegular() {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			files++
			for _, shared := range st.sharedFiles[archiveIndexKey(name)] {
				if os.SameFile(info, shared.info) {
					if counted[shared] {
						return nil
					}
					counted[shared] = true
					break
				}
			}
			bytes += info.Size()
		}
		return nil
	})
	return files, bytes, err
}

type archiveSharedFile struct {
	info fs.FileInfo
}

func (st *extractStats) rememberSharedFile(root *os.Root, target, name string) error {
	// A link can be created through a symlinked parent. Store the real
	// paths that the final walk uses and disambiguate folded names by identity.
	sourceKey, err := archiveSharedFileKey(root, target)
	if err != nil {
		return err
	}
	newKey, err := archiveSharedFileKey(root, name)
	if err != nil {
		return err
	}
	info, err := root.Lstat(target)
	if err != nil {
		return err
	}
	if st.sharedFiles == nil {
		st.sharedFiles = make(map[string][]*archiveSharedFile)
	}
	for _, shared := range st.sharedFiles[sourceKey] {
		if os.SameFile(info, shared.info) {
			st.sharedFiles[newKey] = append(st.sharedFiles[newKey], shared)
			return nil
		}
	}
	shared := &archiveSharedFile{info: info}
	st.sharedFiles[sourceKey] = append(st.sharedFiles[sourceKey], shared)
	st.sharedFiles[newKey] = append(st.sharedFiles[newKey], shared)
	return nil
}

func archiveSharedFileKey(root *os.Root, name string) (string, error) {
	resolved, err := resolveArchivePath(name, root.Lstat, root.Readlink)
	if err != nil {
		return "", err
	}
	if !resolved.inside || resolved.missing {
		return "", fmt.Errorf("sandrun: could not locate the staged hard link %q", filepath.ToSlash(name))
	}
	return archiveIndexKey(filepath.Join(resolved.cur...)), nil
}
