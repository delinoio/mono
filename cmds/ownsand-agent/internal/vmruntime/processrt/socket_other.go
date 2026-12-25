// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !linux

package processrt

import (
	"fmt"
	"os"
	"path/filepath"
)

// maxSocketPath is the longest unix socket path that bind and connect accept
// on macOS: sun_path has 104 bytes, including the terminating NUL.
const maxSocketPath = 103

// newSocket returns the socket path of the guest helper of a sandbox and the
// private directory (mode 0700) that holds it. macOS has no abstract unix
// sockets, and a socket in the sandbox directory can exceed the macOS limit
// of unix socket paths: the sandbox directory is below the agent state
// directory, which can be deep, and below a long per-user TMPDIR in tests.
// The directory is a new directory in the system temporary directory (TMPDIR
// on macOS, which is short and private to the user by default), so the path
// stays short whatever the state directory is. The caller removes the
// directory with the sandbox.
func newSocket(string) (address, dir string, err error) {
	dir, err = os.MkdirTemp("", "osb-")
	if err != nil {
		return "", "", fmt.Errorf("processrt: create guest helper socket directory: %w", err)
	}
	// MkdirTemp applies the process umask to its 0700 mode: a mask such as
	// 0277 or 0177 would remove the owner's search or write access, and the
	// helper could neither create nor reach its socket. Set the mode
	// explicitly.
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.Remove(dir)
		return "", "", fmt.Errorf("processrt: set guest helper socket directory mode: %w", err)
	}
	// Name the directory that MkdirTemp created through the filesystem. A
	// lexical conversion such as filepath.Abs alone cleans a ".." element
	// after a symlink in TMPDIR (for example "link/../x") textually, while
	// the kernel resolves the symlink first; the result then names another
	// directory than the one that exists. So resolve the symlinks first.
	// A relative TMPDIR would make the address resolve against the working
	// directory of the caller, while the helper starts in the sandbox root:
	// make the path absolute. Abs prepends the working directory as the
	// process knows it ($PWD), which can itself contain symlinks (/tmp is a
	// symlink to /private/tmp on macOS), so resolve once more. The length
	// limit then applies to the fully resolved path, which is the one that
	// bind and connect see (on macOS /var resolves to /private/var and adds
	// bytes).
	resolved, err := filepath.EvalSymlinks(dir)
	if err == nil {
		resolved, err = filepath.Abs(resolved)
	}
	if err == nil {
		resolved, err = filepath.EvalSymlinks(resolved)
	}
	if err != nil {
		// Remove the directory that MkdirTemp created, by its original name:
		// the resolved name is not known.
		_ = os.Remove(dir)
		return "", "", fmt.Errorf("processrt: resolve guest helper socket directory: %w", err)
	}
	dir = resolved
	address = filepath.Join(dir, guestSocketName)
	if len(address) > maxSocketPath {
		_ = os.Remove(dir)
		return "", "", fmt.Errorf("processrt: guest helper socket path has %d bytes, more than the %d-byte unix socket path limit; set TMPDIR to a shorter directory", len(address), maxSocketPath)
	}
	return address, dir, nil
}
