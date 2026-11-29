// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Windows creates a file symlink when its target does not exist yet. After
// extraction and confinement checks, recreate surviving links to directories
// that were missing when the link was written.
func (e archiveExtractor) repairDirectorySymlinks(ctx context.Context, root *os.Root, dir string, st *extractStats) error {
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
		info, err := d.Info()
		if err != nil {
			return err
		}
		if isDirectorySymlink(info) {
			return nil
		}
		name, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		// os.Root can follow the reparse data of a file symlink to its
		// directory target even when normal Windows path traversal cannot.
		resolved, err := root.Stat(name)
		if err != nil || !resolved.IsDir() {
			return nil
		}
		target, err := root.Readlink(name)
		if err != nil {
			return err
		}
		if err := root.Remove(name); err != nil {
			return err
		}
		if err := e.createSymlink(root, target, name); err != nil {
			st.files--
			st.warnSymlink(name)
		}
		return nil
	})
}

func isDirectorySymlink(info fs.FileInfo) bool {
	return info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0
}
