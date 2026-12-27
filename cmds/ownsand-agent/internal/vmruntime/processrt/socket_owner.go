// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
)

// socketOwnerFile is the file in an external socket directory that names the
// sandbox that allocated the directory. recordSocketDir writes it before it
// writes the socket-dir record, so a record never names a directory without
// it, and removeUntracked removes a recorded directory recursively only when
// the file names the sandbox that is cleaned up. The name of a directory is
// no proof of ownership: a damaged or inconsistent socket-dir record can name
// any directory with the socketDirPrefix.
const socketOwnerFile = ".ownsand-sandbox"

// guestSocketName is the name of the helper socket in an external socket
// directory.
const guestSocketName = "g.sock"

// writeSocketDirOwner marks socketDir as allocated by the sandbox whose
// directory is dir. The sandbox directory is named after the sandbox ID.
func writeSocketDirOwner(dir, socketDir string) error {
	path := filepath.Join(socketDir, socketOwnerFile)
	if err := os.WriteFile(path, []byte(filepath.Base(dir)), 0o600); err != nil {
		return fmt.Errorf("processrt: mark guest helper socket directory owner: %w", err)
	}
	return nil
}

// socketDirOwnership is the result of checking who owns a recorded socket
// directory.
type socketDirOwnership int

const (
	// socketDirAbsent: nothing exists at the recorded path.
	socketDirAbsent socketDirOwnership = iota
	// socketDirOwned: the owner marker names the sandbox.
	socketDirOwned
	// socketDirLegacy: a real directory without an owner marker, as an
	// earlier agent version created it.
	socketDirLegacy
	// socketDirForeign: not a real directory, or the owner marker names
	// another sandbox or is not a marker.
	socketDirForeign
)

// checkSocketDirOwnership reports whether socketDir was allocated by the
// sandbox sandboxID. It never follows a symbolic link at socketDir or at the
// marker. It returns an error when it cannot tell, so that the caller keeps
// the sandbox directory and its record for a retry.
func checkSocketDirOwnership(socketDir, sandboxID string) (socketDirOwnership, error) {
	info, err := os.Lstat(socketDir)
	if errors.Is(err, os.ErrNotExist) {
		return socketDirAbsent, nil
	}
	if err != nil {
		return socketDirForeign, fmt.Errorf("processrt: inspect guest helper socket directory: %w", err)
	}
	if !info.IsDir() {
		return socketDirForeign, nil
	}
	marker := filepath.Join(socketDir, socketOwnerFile)
	info, err = os.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) {
		return socketDirLegacy, nil
	}
	if err != nil {
		return socketDirForeign, fmt.Errorf("processrt: inspect guest helper socket directory owner marker: %w", err)
	}
	if !info.Mode().IsRegular() {
		return socketDirForeign, nil
	}
	f, err := os.Open(marker)
	if err != nil {
		return socketDirForeign, fmt.Errorf("processrt: read guest helper socket directory owner marker: %w", err)
	}
	defer f.Close()
	// Read one byte more than the ID: a longer marker names no sandbox.
	data, err := io.ReadAll(io.LimitReader(f, int64(len(sandboxID))+1))
	if err != nil {
		return socketDirForeign, fmt.Errorf("processrt: read guest helper socket directory owner marker: %w", err)
	}
	if string(data) != sandboxID {
		return socketDirForeign, nil
	}
	return socketDirOwned, nil
}

// removeRecordedSocketDir removes the socket directory that the sandbox
// directory of sandboxID records, but only when the sandbox owns it:
//
//   - a directory with the owner marker of the sandbox is removed recursively,
//     and its marker last (see removeOwnedSocketDir);
//   - a directory without a marker (an earlier agent version created it, and
//     the layout of its contents is known: only the helper socket) loses the
//     helper socket and is then removed when it is empty, and is left alone
//     when it holds anything else;
//   - a path that is not a real directory, or that holds the marker of
//     another sandbox, is left alone and logged.
//
// Leaving a directory alone is not an error: the sandbox directory is removed
// and the sandbox is cleaned up. An error means that the removal failed or
// that ownership could not be checked, and the caller keeps the sandbox
// directory with its record for a retry.
func removeRecordedSocketDir(logger *slog.Logger, sandboxID, socketDir string) error {
	ownership, err := checkSocketDirOwnership(socketDir, sandboxID)
	if err != nil {
		return err
	}
	switch ownership {
	case socketDirAbsent:
		return nil
	case socketDirOwned:
		return removeOwnedSocketDir(logger, sandboxID, socketDir)
	case socketDirLegacy:
		entries, err := os.ReadDir(socketDir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.Name() != guestSocketName {
				logger.Warn("process sandbox socket directory kept: it has no owner marker and holds other entries", "sandbox_id", sandboxID, "socket_dir", socketDir)
				return nil
			}
		}
		if err := os.Remove(filepath.Join(socketDir, guestSocketName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Remove(socketDir); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	default:
		logger.Warn("process sandbox socket directory kept: the sandbox does not own it", "sandbox_id", sandboxID, "socket_dir", socketDir)
		return nil
	}
}

// removeOwnedSocketDir removes the content of an owned socket directory, then
// the owner marker and then the directory. The marker is the only proof of
// ownership that a retry has, and a recursive removal that fails partway may
// already have deleted it, so the content goes first and the marker stays
// until nothing else is left. A failure keeps the marker, so the retry
// checks ownership again and removes the rest.
func removeOwnedSocketDir(logger *slog.Logger, sandboxID, socketDir string) error {
	entries, err := os.ReadDir(socketDir)
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if entry.Name() == socketOwnerFile {
			continue
		}
		if err := os.RemoveAll(filepath.Join(socketDir, entry.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		logger.Warn("process sandbox socket directory kept for a retry: some content could not be removed", "sandbox_id", sandboxID, "socket_dir", socketDir, "failed_entries", len(errs), "error", errors.Join(errs...))
		return errors.Join(errs...)
	}
	if err := os.Remove(filepath.Join(socketDir, socketOwnerFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(socketDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
