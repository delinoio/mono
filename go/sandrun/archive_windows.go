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
// that were missing when the link was written. The type of each link follows
// from its final referent, so the result does not depend on the order of the
// links or on the length of the chain.
//
// Resolving the referent is not enough: os.Root.Symlink chooses the type of
// the new link itself, by resolving the target through the links that exist at
// that moment. A link whose target names another link that is still a file
// symbolic link (for example "a -> b/" with "b -> logs") is therefore created
// as a file link again. The repair thus recreates the links that another link
// names before the links that name them.
func (e archiveExtractor) repairDirectorySymlinks(ctx context.Context, root *os.Root, dir string, st *extractStats) error {
	var links []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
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
		links = append(links, name)
		return nil
	})
	if err != nil {
		return err
	}
	// Decide the type from the referent that the SDK resolves itself.
	// os.Root.Stat gives up after eight links and cannot follow a link
	// that is still a file symbolic link, so it misses forward chains
	// that verifyLinks accepts. A link that does not resolve to an
	// existing directory stays a file link; verifyLinks has already
	// rejected links that leave the destination or exceed maxLinkHops.
	links, err = directoryLinkRepairOrder(dir, links)
	if err != nil {
		return err
	}
	for _, name := range links {
		if err := ctx.Err(); err != nil {
			return err
		}
		// An earlier recreation that failed removed its link, which can
		// leave this link without a referent. Leave it a file link then.
		if ok, err := resolvesToDirectory(dir, name); err != nil {
			return err
		} else if !ok {
			continue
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
	}
	return nil
}

func isDirectorySymlink(info fs.FileInfo) bool {
	return info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0
}
