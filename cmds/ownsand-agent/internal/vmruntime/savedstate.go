// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Files of a memory state directory that this package writes. The record is
// the completion marker: StageSavedState writes it under the pending name
// while the VM is only paused, and CompleteSavedState renames it after the VM
// stopped. A directory without the record holds a partial state, whatever else
// is in it.
const (
	savedStateRecordFile  = "state.json"
	savedStatePendingFile = "state.json.pending"
	savedStateVersion     = 1
)

// ErrIncompleteSavedState reports a directory without a complete saved memory
// state.
var ErrIncompleteSavedState = errors.New("vmruntime: no complete saved memory state")

// ErrUnreadableSavedState reports a file access error that prevents the runtime
// from checking the saved memory state. The error also wraps the file error.
var ErrUnreadableSavedState = errors.New("vmruntime: cannot read the saved memory state")

// SavedStateFile is one file of a saved memory state.
type SavedStateFile struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes"`
}

// SavedState is the record of a memory state. The state restores only into a
// VM of the same sandbox, size and network mode.
type SavedState struct {
	Version     int                   `json:"version"`
	SandboxID   string                `json:"sandbox_id"`
	GuestOS     ownsandv1.GuestOs     `json:"guest_os"`
	NetworkMode ownsandv1.NetworkMode `json:"network_mode"`
	VCPUCount   int32                 `json:"vcpu_count"`
	MemoryMiB   int64                 `json:"memory_mib"`
	// GuestMAC and GatewayMAC are the link addresses that the guest memory
	// holds. They are empty when the runtime derives them in another way.
	GuestMAC   string `json:"guest_mac,omitempty"`
	GatewayMAC string `json:"gateway_mac,omitempty"`
	// Files are the content of the state in its directory.
	Files []SavedStateFile `json:"files"`
}

// NewSavedState returns the record of the VM that spec describes, without
// files.
func NewSavedState(spec Spec) SavedState {
	return SavedState{
		SandboxID: spec.SandboxID, GuestOS: spec.GuestOS, NetworkMode: spec.NetworkMode,
		VCPUCount: spec.Resources.GetVcpuCount(), MemoryMiB: spec.Resources.GetMemoryMib(),
	}
}

// StageSavedState flushes the named files of dir and writes the record of s for
// them, which is not complete yet. The caller runs it before it stops the VM,
// so that a full disk or a failed flush fails the pause while the VM can still
// resume. It returns the total size of the files.
func StageSavedState(dir string, s SavedState, names ...string) (int64, error) {
	s.Version, s.Files = savedStateVersion, nil
	var total int64
	for _, name := range names {
		size, err := flushSavedStateFile(filepath.Join(dir, name))
		if err != nil {
			return 0, fmt.Errorf("vmruntime: flush the saved state file %s: %w", name, err)
		}
		s.Files = append(s.Files, SavedStateFile{Name: name, SizeBytes: size})
		total += size
	}
	b, err := json.Marshal(s)
	if err != nil {
		return 0, err
	}
	if err := store.WriteFileAtomic(filepath.Join(dir, savedStatePendingFile), b, 0o600); err != nil {
		return 0, fmt.Errorf("vmruntime: write the saved state record: %w", err)
	}
	return total, nil
}

func flushSavedStateFile(path string) (int64, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if !st.Mode().IsRegular() {
		return 0, errors.New("not a regular file")
	}
	return st.Size(), f.Sync()
}

// CompleteSavedState makes the staged state of dir complete. The caller runs it
// after the exit of the VM is confirmed. The rename needs no disk space. A state
// that an earlier call completed stays complete.
func CompleteSavedState(dir string) error {
	record := filepath.Join(dir, savedStateRecordFile)
	err := os.Rename(filepath.Join(dir, savedStatePendingFile), record)
	if errors.Is(err, fs.ErrNotExist) {
		if _, serr := os.Lstat(record); serr == nil {
			return nil
		} else if !errors.Is(serr, fs.ErrNotExist) {
			err = serr
		}
	}
	if err != nil {
		return fmt.Errorf("vmruntime: complete the saved state: %w", err)
	}
	return nil
}

// FinishSavedState completes the staged state of dir after the exit of the VM and
// returns the size of its files. A failed file operation wraps ErrSaveUnfinished,
// because the state is still staged and a repeated call can finish it. A missing
// or damaged state is lost, and its error does not wrap ErrSaveUnfinished.
func FinishSavedState(dir string) (int64, error) {
	err := CompleteSavedState(dir)
	if err == nil {
		var size int64
		if _, size, err = ReadSavedState(dir); err == nil {
			return size, nil
		}
	}
	var pathErr *fs.PathError
	var linkErr *os.LinkError
	if (errors.As(err, &pathErr) || errors.As(err, &linkErr)) && !errors.Is(err, fs.ErrNotExist) {
		err = fmt.Errorf("%w: %w", ErrSaveUnfinished, err)
	}
	return 0, err
}

// ReadSavedState returns the record of the complete state in dir and the total
// size of its files. A missing or damaged record and a missing, irregular or
// resized file wrap ErrIncompleteSavedState. Other errors accessing a state
// file wrap ErrUnreadableSavedState. If a listed file fails its check, the
// valid record accompanies the error.
func ReadSavedState(dir string) (SavedState, int64, error) {
	incomplete := func(err error) (SavedState, int64, error) {
		return SavedState{}, 0, fmt.Errorf("%w: %w", ErrIncompleteSavedState, err)
	}
	b, err := ReadSavedStateFile(filepath.Join(dir, savedStateRecordFile))
	if err != nil {
		return SavedState{}, 0, err
	}
	var s SavedState
	if err := json.Unmarshal(b, &s); err != nil {
		return incomplete(fmt.Errorf("decode %s: %w", savedStateRecordFile, err))
	}
	if s.Version != savedStateVersion {
		return incomplete(fmt.Errorf("format version %d is not supported", s.Version))
	}
	if len(s.Files) == 0 {
		return incomplete(errors.New("the record names no file"))
	}
	for _, f := range s.Files {
		if !ValidSavedStateFileName(f.Name) {
			return incomplete(errors.New("the record is damaged"))
		}
	}
	var total int64
	var unreadable error
	for _, f := range s.Files {
		path := filepath.Join(dir, f.Name)
		st, err := StatSavedStateFile(path)
		if err == nil {
			if st.Size() != f.SizeBytes {
				return s, 0, fmt.Errorf("%w: the state file %s has %d of %d bytes", ErrIncompleteSavedState, f.Name, st.Size(), f.SizeBytes)
			}
			err = CheckSavedStateFileReadable(path)
		}
		if errors.Is(err, ErrUnreadableSavedState) {
			// A later file may prove the state is incomplete despite this
			// access error.
			if unreadable == nil {
				unreadable = err
			}
			continue
		}
		if err != nil {
			return s, 0, err
		}
		total += f.SizeBytes
	}
	if unreadable != nil {
		return s, 0, unreadable
	}
	return s, total, nil
}

// ValidSavedStateFileName reports whether name is a file name in the saved
// state directory. Saved state records cannot name a path in another directory.
func ValidSavedStateFileName(name string) bool {
	return name != "." && filepath.IsLocal(name) && filepath.Base(name) == name && !strings.ContainsRune(name, 0)
}

// CheckSavedStateFileReadable checks that a regular saved state file can be
// opened for reading without reading the memory payload.
func CheckSavedStateFileReadable(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return savedStateAccessError(err)
	}
	if err := f.Close(); err != nil {
		return savedStateAccessError(err)
	}
	return nil
}

// StatSavedStateFile checks that path is a regular saved state file.
func StatSavedStateFile(path string) (fs.FileInfo, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, savedStateAccessError(err)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrIncompleteSavedState, path)
	}
	return st, nil
}

// ReadSavedStateFile reads a regular file when checking a saved state.
func ReadSavedStateFile(path string) ([]byte, error) {
	if _, err := StatSavedStateFile(path); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, savedStateAccessError(err)
	}
	return b, nil
}

func savedStateAccessError(err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return fmt.Errorf("%w: %w", ErrIncompleteSavedState, err)
	}
	return fmt.Errorf("%w: %w", ErrUnreadableSavedState, err)
}

// InvalidateSavedState removes the record of dir, so that whatever is left is a
// partial state. A runtime calls it directly before the restored guest can run:
// the guest then changes the disk, and the saved memory no longer matches it.
// The removal is flushed before it returns, so a host crash cannot bring the
// record back. A directory that does not exist has nothing to flush.
func InvalidateSavedState(dir string) error {
	for _, name := range []string{savedStateRecordFile, savedStatePendingFile} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("vmruntime: invalidate the saved state: %w", err)
		}
	}
	// The flush also runs when no record was left to remove: an earlier call can
	// have removed it and then failed to flush.
	if err := store.SyncDirectory(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("vmruntime: flush the invalidated saved state: %w", err)
	}
	return nil
}

// ResetSavedStateDir leaves dir as an empty directory for a new state.
func ResetSavedStateDir(dir string) error {
	if err := InvalidateSavedState(dir); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.MkdirAll(dir, 0o700)
}

// CheckSpec rejects a spec that differs from the VM that was saved.
func (s SavedState) CheckSpec(spec Spec) error {
	switch {
	case s.SandboxID != spec.SandboxID:
		return fmt.Errorf("vmruntime: the saved state belongs to sandbox %s, not %s", s.SandboxID, spec.SandboxID)
	case s.GuestOS != spec.GuestOS:
		return fmt.Errorf("vmruntime: the saved state has guest OS %v, not %v", s.GuestOS, spec.GuestOS)
	case s.NetworkMode != spec.NetworkMode:
		return fmt.Errorf("vmruntime: the saved state has network mode %v, not %v", s.NetworkMode, spec.NetworkMode)
	case s.VCPUCount != spec.Resources.GetVcpuCount() || s.MemoryMiB != spec.Resources.GetMemoryMib():
		return fmt.Errorf("vmruntime: the saved state has %d vCPUs and %d MiB, not %d and %d",
			s.VCPUCount, s.MemoryMiB, spec.Resources.GetVcpuCount(), spec.Resources.GetMemoryMib())
	}
	return nil
}

// ParseSavedMAC parses a link address of a saved state. An empty address
// returns nil.
func ParseSavedMAC(mac string) (net.HardwareAddr, error) {
	if mac == "" {
		return nil, nil
	}
	parsed, err := net.ParseMAC(mac)
	if err != nil {
		return nil, fmt.Errorf("vmruntime: a link address of the saved state: %w", err)
	}
	return parsed, nil
}
