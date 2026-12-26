// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sandrun

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// procSelfFd is the Linux directory whose entries resolve to the open files of
// the current process. Tests replace it to run the command of the other Unix
// systems.
var procSelfFd = "/proc/self/fd"

// gitDirCommand returns a Git command that works in the directory that dir
// holds open, also when that directory is renamed or another directory takes
// its path. dirPath is the path that dir was opened from. The returned function
// checks the command output and removes what the command added to it.
func gitDirCommand(ctx context.Context, dir *os.File, dirPath string, args []string) (*exec.Cmd, gitOutputFunc, error) {
	if runtime.GOOS == "linux" {
		if _, err := os.Stat(procSelfFd); err == nil {
			// The child receives the first extra file as descriptor 3, and
			// Git changes to the directory that the descriptor holds.
			cmd := exec.CommandContext(ctx, "git", append([]string{"-C", procSelfFd + "/3"}, args...)...)
			cmd.ExtraFiles = []*os.File{dir}
			return cmd, plainGitOutput, nil
		}
	}
	return checkedDirGitCommand(ctx, dir, dirPath, args)
}

// checkedDirScript enters the directory $1, prints the inode number of the
// directory that it entered and then replaces itself with the command in the
// other arguments, which keeps that directory as its working directory.
const checkedDirScript = `cd -P -- "$1" && command -p ls -di . && shift && exec "$@"`

// checkedDirGitCommand starts Git through a shell that reports the directory
// that Git works in.
//
// Workaround: without /proc/self/fd (macOS and other Unix systems, or Linux
// without /proc), a child process cannot enter a directory by its open
// descriptor, and Go has no fchdir for a child. The path can name another
// directory by the time Git enters it, so the output is accepted only when the
// entered directory is the opened one. Remove this when the Go standard library
// can start a process in an open directory.
func checkedDirGitCommand(ctx context.Context, dir *os.File, dirPath string, args []string) (*exec.Cmd, gitOutputFunc, error) {
	info, err := dir.Stat()
	if err != nil {
		return nil, nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, nil, errSyncRootChanged()
	}
	// Resolve Git here: the shell would also search relative PATH entries,
	// which can name a program in the synced directory.
	git, err := exec.LookPath("git")
	if err != nil {
		return nil, nil, err
	}
	// The prefix keeps cd from reading a relative path as an option, as "-" or
	// as a CDPATH entry.
	if !filepath.IsAbs(dirPath) {
		dirPath = "." + string(filepath.Separator) + dirPath
	}
	cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", checkedDirScript, "sh", dirPath, git, "-C", "."}, args...)...)
	want := strconv.FormatUint(uint64(stat.Ino), 10)
	return cmd, func(out []byte) ([]byte, error) {
		head, rest, _ := bytes.Cut(out, []byte{'\n'})
		if fields := strings.Fields(string(head)); len(fields) == 0 || fields[0] != want {
			return nil, errSyncRootChanged()
		}
		return rest, nil
	}, nil
}
