// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux

package guest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// isMissingInterpreter reports whether a start error that wraps
// fs.ErrNotExist names a program that exists. On Linux execve returns ENOENT
// both for a missing program and for an existing script or ELF file whose
// interpreter or dynamic loader is missing; the error carries the program
// path in both cases. dir is the working directory of the command: the child
// resolves a relative program path after it enters dir. The probe path keeps
// the spelling of both parts, because a lexical cleanup such as filepath.Join
// removes "link/.." and can name a different file than the kernel does when
// link is a symlink.
func isMissingInterpreter(err error, dir string) bool {
	var pathErr *fs.PathError
	if !errors.As(err, &pathErr) || pathErr.Op != "fork/exec" || pathErr.Path == "" {
		return false
	}
	program := pathErr.Path
	if dir != "" && !filepath.IsAbs(program) {
		program = dir + "/" + program
	}
	st, statErr := os.Stat(program)
	return statErr == nil && !st.IsDir()
}
