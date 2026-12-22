// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package guest

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/internal/procgroup"
)

// forceAfterTerminate: Linux and macOS guests send SIGTERM first and SIGKILL
// after KillGrace.
const forceAfterTerminate = true

// envKeyFold: environment variable names are case-sensitive on Unix.
func envKeyFold(key string) string { return key }

// hasPathSeparator reports whether a program name is a path and not a bare
// name for the PATH search.
func hasPathSeparator(name string) bool { return strings.ContainsRune(name, '/') }

// lookPathIn finds the program that a bare name selects in the PATH of env,
// like exec.LookPath does for the PATH of the process. It selects the first
// non-directory candidate that the helper can execute. A missing program
// returns an error that wraps exec.ErrNotFound. When the search finds a
// non-directory candidate but none that the helper can execute, it returns an
// error that wraps fs.ErrPermission, so the caller reports a permission
// failure and not a missing program. A match in a relative
// directory (an empty entry of a longer list means the current directory)
// returns exec.ErrDot, which os/exec returns for the same match of the
// process PATH.
func lookPathIn(name string, env []string) (string, error) {
	pathValue, _ := envValue(env, pathEnvKey, envKeyFold)
	// denied records that an earlier candidate exists but cannot be executed.
	// A later executable candidate still wins over it.
	denied := false
	for _, dir := range filepath.SplitList(pathValue) {
		if dir == "" {
			dir = "."
		}
		path := filepath.Join(dir, name)
		st, err := os.Stat(path)
		if err != nil || st.IsDir() {
			continue
		}
		err = unix.Faccessat(unix.AT_FDCWD, path, unix.X_OK, unix.AT_EACCESS)
		// Keep the mode-bit check only as a fallback on systems without faccessat.
		if err != nil && (err != unix.ENOSYS || st.Mode()&0o111 == 0) {
			denied = true
			continue
		}
		if !filepath.IsAbs(path) {
			return path, &exec.Error{Name: name, Err: exec.ErrDot}
		}
		return path, nil
	}
	if denied {
		return "", &exec.Error{Name: name, Err: fs.ErrPermission}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// commandTree is a started command. Its tree is the process group that
// procgroup.Set creates, so it needs no setup of its own.
type commandTree struct{ process *os.Process }

func startCommandTree(cmd *exec.Cmd, _ bool) (*commandTree, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &commandTree{process: cmd.Process}, nil
}

func (t *commandTree) containment() error { return nil }

func (t *commandTree) release() {}

// terminate and kill signal the process group, so a timeout stops the command
// together with its children. The pending SIGKILL follows up, so terminate
// reports nothing.
func (t *commandTree) terminate() cleanupReport {
	_ = procgroup.Signal(t.process, syscall.SIGTERM)
	return cleanupReport{}
}

func kill(p *os.Process) {
	_ = procgroup.Signal(p, syscall.SIGKILL)
}

// processGroupAlive reports whether the process group of p still has a
// member. The group id equals the process id of the command, which stays
// reserved while a member lives.
func processGroupAlive(p *os.Process) bool {
	return !errors.Is(syscall.Kill(-p.Pid, 0), syscall.ESRCH)
}

// processExited reports whether the direct child was already reaped by
// cmd.Wait, which happens before the output pipes are drained.
func processExited(p *os.Process) bool {
	return errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone)
}

func exitStatus(state *os.ProcessState) (code int64, signal int32, signaled bool) {
	if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 0, int32(ws.Signal()), true
	}
	return int64(state.ExitCode()), 0, false
}
