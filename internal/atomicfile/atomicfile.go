// SPDX-License-Identifier: Apache-2.0

// Package atomicfile replaces files through a temporary file in the destination
// directory. It sets the file mode before writing, can sync the file before
// replacement, and supports bounded retries for Windows sharing errors.
package atomicfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Options controls the staging and replacement of a file.
type Options struct {
	Perm fs.FileMode // Required mode for the temporary file.
	// BeforeWrite runs after the mode is set, while the file is still empty.
	BeforeWrite func(*os.File) error
	Sync        bool // Sync the file before replacement.
	// TempPath names a distinct file in the destination directory. A caller
	// that supplies this path must serialize writes and own the staging file.
	TempPath            string
	ReplaceRetryTimeout time.Duration // On Windows, zero allows one attempt.
	// Replace moves the temporary file to the destination. It overrides
	// the default replacement and its retry policy.
	Replace func(src, dst string) error
}

var syncFile = (*os.File).Sync

// WriteFile writes data to a temporary file and replaces path after closing
// the file. On failure it closes and removes its temporary file and returns
// the first error. It does not sync the destination directory.
func WriteFile(path string, data []byte, opts Options) (err error) {
	if opts.Perm == 0 {
		return errors.New("atomicfile: file mode is required")
	}
	tmp, err := openTemp(path, opts.TempPath)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()

	if err := tmp.Chmod(opts.Perm); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		return err
	}
	if opts.BeforeWrite != nil {
		if err := opts.BeforeWrite(tmp); err != nil {
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if opts.Sync {
		if err := syncFile(tmp); err != nil {
			return err
		}
	}
	err = tmp.Close()
	closed = true
	if err != nil {
		return err
	}

	if opts.Replace != nil {
		return opts.Replace(tmp.Name(), path)
	}
	return Replace(tmp.Name(), path, opts.ReplaceRetryTimeout)
}

func openTemp(path, tempPath string) (*os.File, error) {
	if tempPath == "" {
		return os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	}
	dst, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	src, err := filepath.Abs(tempPath)
	if err != nil {
		return nil, err
	}
	// A sibling is one step up from the destination name and one step down.
	rel, err := filepath.Rel(dst, src)
	if err != nil || filepath.Dir(rel) != ".." || rel == ".." {
		return nil, errors.New("atomicfile: temporary path must be a distinct file in the destination directory")
	}
	return os.OpenFile(tempPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
}
