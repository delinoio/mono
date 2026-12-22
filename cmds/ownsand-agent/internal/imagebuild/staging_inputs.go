// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type stagingInput struct {
	flag string
	path string
	// replaced lists directories that publication removes after it installs
	// the staged image, such as the installed image and its backup. An input
	// inside one of them would not survive a successful build.
	replaced []string
}

// The caller holds the build lock until it finishes using the staging directory.
func protectStagingInputs(build string, inputs ...stagingInput) error {
	staging, err := os.Lstat(build)
	if errors.Is(err, fs.ErrNotExist) {
		staging = nil
	} else if err != nil {
		return fmt.Errorf("imagebuild: inspect the staging path %q: %w", build, err)
	}
	for _, input := range inputs {
		if input.path == "" {
			continue
		}
		if staging != nil {
			usesStaging, err := pathUsesStaging(input.path, staging)
			if err != nil {
				return fmt.Errorf("imagebuild: check if %s path %q uses staging %q: %w", input.flag, input.path, build, err)
			}
			if usesStaging {
				return fmt.Errorf("imagebuild: %s path %q uses staging %q; move the input outside staging, update the path, and retry", input.flag, input.path, build)
			}
		}
		for _, replaced := range input.replaced {
			info, err := os.Lstat(replaced)
			if errors.Is(err, fs.ErrNotExist) {
				// A first install has no image to replace.
				continue
			}
			if err != nil {
				return fmt.Errorf("imagebuild: inspect the replaced path %q: %w", replaced, err)
			}
			usesReplaced, err := pathUsesStaging(input.path, info)
			if err != nil {
				return fmt.Errorf("imagebuild: check if %s path %q uses %q: %w", input.flag, input.path, replaced, err)
			}
			if usesReplaced {
				return fmt.Errorf("imagebuild: %s path %q uses %q, which publication removes; move the input outside it, update the path, and retry", input.flag, input.path, replaced)
			}
		}
	}
	return nil
}

// Inspect each link hop as well as the final location. Resolving the whole
// path first can hide a link inside staging that points back outside it.
func pathUsesStaging(path string, staging fs.FileInfo) (bool, error) {
	if runtime.GOOS == "windows" {
		// Resolve drive-relative and root-relative selections with Windows
		// path rules. Keep fully qualified device paths in their original form.
		if !filepath.IsAbs(path) || !strings.HasPrefix(filepath.ToSlash(path), "//?/") {
			var err error
			path, err = filepath.Abs(path)
			if err != nil {
				return false, err
			}
		}
	} else if !filepath.IsAbs(path) {
		cwd, err := os.Getwd()
		if err != nil {
			return false, err
		}
		// A symlink can change the meaning of a later ".." component.
		path = cwd + "/" + path
	}

	var dir string
	for links := 0; path != ""; {
		path = filepath.ToSlash(path)
		volume := filepath.VolumeName(path)
		if volume != "" {
			dir = volume + "/"
			path = path[len(volume):]
		} else if strings.HasPrefix(path, "/") {
			dir = filepath.ToSlash(filepath.VolumeName(dir)) + "/"
		}

		name, rest, _ := strings.Cut(strings.TrimLeft(path, "/"), "/")
		path = strings.TrimLeft(rest, "/")
		switch name {
		case "", ".":
			continue
		case "..":
			dir = filepath.ToSlash(filepath.Dir(dir))
			continue
		}
		entry := strings.TrimSuffix(dir, "/") + "/" + name
		info, err := os.Lstat(filepath.FromSlash(entry))
		if errors.Is(err, fs.ErrNotExist) {
			// The builder handles missing inputs through its normal loader.
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if os.SameFile(info, staging) {
			return true, nil
		}
		// Go reports a Windows directory junction (a mount-point reparse point)
		// as ModeIrregular, not ModeSymlink or ModeDir. Follow it like a symlink
		// so a junction into staging is not mistaken for a plain file.
		junction := windowsJunctionCandidate(info)
		if info.Mode()&os.ModeSymlink == 0 && !junction {
			if !info.IsDir() {
				return false, nil
			}
			dir = entry
			continue
		}

		links++
		if links > 255 {
			return false, errors.New("too many symbolic links")
		}
		target, err := os.Readlink(filepath.FromSlash(entry))
		if err != nil {
			if !junction {
				return false, err
			}
			surrogate, tagErr := nameSurrogate(filepath.FromSlash(entry))
			if tagErr != nil {
				return false, fmt.Errorf("inspect the reparse point %q: %w", filepath.FromSlash(entry), tagErr)
			}
			if surrogate {
				// The entry leads elsewhere and the destination is unknown.
				// %v keeps the "not found" result of os.Readlink for such a
				// tag from looking like a missing input.
				return false, fmt.Errorf("cannot resolve the link %q: %v; select a path without this link", filepath.FromSlash(entry), err)
			}
			// Other reparse points (for example cloud placeholders) are
			// not links. A directory can still hold one, so keep walking.
			if !info.IsDir() {
				return false, nil
			}
			dir = entry
			continue
		}
		// A junction can hold an NT path such as \Device\... that Windows
		// follows. The walk would read it as a path on the current drive.
		if junction && !filepath.IsAbs(target) {
			return false, fmt.Errorf("cannot resolve the junction %q with target %q; select a path without this junction", filepath.FromSlash(entry), target)
		}
		path = target + "/" + path
	}
	return false, nil
}

// windowsJunctionCandidate reports whether info may be a Windows junction.
// Callers then try os.Readlink, which follows junctions and rejects any other
// irregular entry.
func windowsJunctionCandidate(info fs.FileInfo) bool {
	return runtime.GOOS == "windows" && info.Mode()&fs.ModeIrregular != 0
}
