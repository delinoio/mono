// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Windows creates a file symlink when its target does not exist yet. After
// extraction and confinement checks, recreate surviving links to directories
// that were missing when the link was written. The type of each link follows
// from its final referent, so the result does not depend on the order of the
// links or on the length of the chain.
//
// The repair also creates each new link with the directory type itself
// (createDirectorySymlink). It recreates the links that another link names
// before the links that name them.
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
		if err := e.createDirectorySymlink(root, dir, target, name); err != nil {
			st.files--
			st.warnSymlink(name)
		}
	}
	return nil
}

// createDirectorySymlink creates name, a local path below dir, as a directory
// symbolic link with the text target.
//
// Workaround: os.Root.Symlink has no parameter for the link type. It makes a
// directory link only when its own lookup of the target succeeds, and that
// lookup follows at most eight links, so it creates a file link at the head of
// a longer chain that verifyLinks accepts. Only this repair bypasses os.Root.
// The path stays inside dir because the caller found name with filepath.WalkDir,
// which does not descend into links, so every parent of name is a directory.
// Remove this function when os.Root.Symlink accepts the link type or follows
// as many links as maxLinkHops.
func (e archiveExtractor) createDirectorySymlink(root *os.Root, dir, target, name string) error {
	if e.symlink != nil {
		return e.symlink(root, target, name)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	link, err := syscall.UTF16PtrFromString(extendedLengthPath(filepath.Join(abs, name)))
	if err != nil {
		return err
	}
	// Do not convert target: a relative link must keep its exact text.
	referent, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	// Ask for unprivileged creation (Developer Mode). Windows versions before
	// 1703 reject that flag, so retry without it, as os.Symlink does.
	const allowUnprivilegedCreate = 0x2 // SYMBOLIC_LINK_FLAG_ALLOW_UNPRIVILEGED_CREATE
	err = syscall.CreateSymbolicLink(link, referent, syscall.SYMBOLIC_LINK_FLAG_DIRECTORY|allowUnprivilegedCreate)
	if err != nil {
		err = syscall.CreateSymbolicLink(link, referent, syscall.SYMBOLIC_LINK_FLAG_DIRECTORY)
	}
	if err != nil {
		return &os.LinkError{Op: "symlink", Old: target, New: name, Err: err}
	}
	return nil
}

// extendedLengthPath adds the extended-length prefix to the clean absolute path
// p, so that a system call accepts it beyond MAX_PATH also where Windows does
// not enable long paths for the process.
func extendedLengthPath(p string) string {
	switch {
	case strings.HasPrefix(p, `\\?\`), strings.HasPrefix(p, `\\.\`):
		return p
	case strings.HasPrefix(p, `\\`):
		return `\\?\UNC\` + p[2:]
	default:
		return `\\?\` + p
	}
}

func isDirectorySymlink(info fs.FileInfo) bool {
	return info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0
}
