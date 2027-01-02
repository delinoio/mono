// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Files of a memory state directory. The record is the completion marker: it
// is written with an atomic rename after the HCS saved the state and the VM
// stopped, so a directory without it holds a partial state, whatever else is
// in it. A restore removes it before the guest runs, because the guest then
// changes the disk and the saved memory no longer matches it.
const (
	savedStateRecordFile = "state.json"
	// savedStateReserveFile holds the space of the record until the VM stopped.
	savedStateReserveFile = "state.json.reserve"
	savedStateFileExt     = ".vmrs"
)

// savedStateVersion is the format version of savedState.
const savedStateVersion = 2

// The manager serializes pause, resume and capture per sandbox. Pending
// includes a request whose reply was lost. Held requires a successful reply
// and a confirmed HCS pause before the guest can release the freeze.
type diskFreeze struct {
	Generation uint64 `json:"generation"`
	Pending    bool   `json:"pending"`
	Held       bool   `json:"held"`
}

// savedState is the record of a complete memory state. The state restores only
// into a VM with the same identity, size and network mode.
type savedState struct {
	Version     int                   `json:"version"`
	SandboxID   string                `json:"sandbox_id"`
	GuestOS     ownsandv1.GuestOs     `json:"guest_os"`
	NetworkMode ownsandv1.NetworkMode `json:"network_mode"`
	VCPUs       int32                 `json:"vcpus"`
	// MemoryMiB is the effective memory of the VM.
	MemoryMiB uint64 `json:"memory_mib"`
	// GatewayMAC is the gateway address that an OUTBOUND guest knows.
	GatewayMAC string `json:"gateway_mac,omitempty"`
	// StateFile is the name of the HCS runtime state file in the directory.
	StateFile string `json:"state_file"`
	SizeBytes int64  `json:"size_bytes"`
	// Loaded from the receipt before a restore or a disk snapshot.
	freeze diskFreeze
}

// readSavedState returns the record of the complete memory state in dir and
// the size of its state file. It classifies errors like vmruntime.ReadSavedState.
func readSavedState(dir string) (savedState, int64, error) {
	incomplete := func(err error) (savedState, int64, error) {
		return savedState{}, 0, fmt.Errorf("%w: %w", vmruntime.ErrIncompleteSavedState, err)
	}
	b, err := vmruntime.ReadSavedStateFile(filepath.Join(dir, savedStateRecordFile))
	if err != nil {
		return savedState{}, 0, err
	}
	var s savedState
	if err := json.Unmarshal(b, &s); err != nil {
		return incomplete(fmt.Errorf("decode %s: %w", savedStateRecordFile, err))
	}
	if s.Version != 1 && s.Version != savedStateVersion {
		return incomplete(fmt.Errorf("format version %d is not supported", s.Version))
	}
	// The record names a file of its own directory only.
	if s.StateFile != filepath.Base(s.StateFile) || filepath.Ext(s.StateFile) != savedStateFileExt || s.SizeBytes <= 0 {
		return incomplete(errors.New("the record is damaged"))
	}
	size, err := vmruntime.SavedStateFileSize(filepath.Join(dir, s.StateFile))
	if err != nil {
		return savedState{}, 0, err
	}
	if size < s.SizeBytes {
		return incomplete(fmt.Errorf("the state file has %d of %d bytes", size, s.SizeBytes))
	}
	data, err := vmruntime.ReadSavedStateFile(filepath.Join(dir, s.StateFile+".freeze"))
	if s.Version == 1 && errors.Is(err, fs.ErrNotExist) {
		// Legacy pauses can resume but cannot authorize a cold snapshot.
		return s, size, nil
	}
	if err != nil {
		return savedState{}, 0, err
	}
	// Missing fields must not silently disable thaw.
	var receipt struct {
		Generation *uint64 `json:"generation"`
		Pending    *bool   `json:"pending"`
		Held       *bool   `json:"held"`
	}
	if err := json.Unmarshal(data, &receipt); err != nil {
		return incomplete(fmt.Errorf("decode disk freeze receipt: %w", err))
	}
	if receipt.Generation == nil || receipt.Pending == nil || receipt.Held == nil ||
		*receipt.Held && !*receipt.Pending || *receipt.Pending && *receipt.Generation == 0 {
		return incomplete(errors.New("invalid disk freeze receipt"))
	}
	s.freeze = diskFreeze{Generation: *receipt.Generation, Pending: *receipt.Pending, Held: *receipt.Held}
	return s, size, nil
}

// checkSpec rejects a spec that differs from the VM that was saved.
func (s savedState) checkSpec(spec vmruntime.Spec) error {
	mem := vmruntime.EffectiveMemoryMiB(config.RuntimeKindHyperV, spec.Resources.GetMemoryMib())
	switch {
	case s.SandboxID != spec.SandboxID:
		return fmt.Errorf("hcsrt: the saved state belongs to sandbox %s, not %s", s.SandboxID, spec.SandboxID)
	case s.GuestOS != spec.GuestOS:
		return fmt.Errorf("hcsrt: the saved state has guest OS %v, not %v", s.GuestOS, spec.GuestOS)
	case s.NetworkMode != spec.NetworkMode:
		return fmt.Errorf("hcsrt: the saved state has network mode %v, not %v", s.NetworkMode, spec.NetworkMode)
	case s.VCPUs != spec.Resources.GetVcpuCount() || s.MemoryMiB != mem:
		return fmt.Errorf("hcsrt: the saved state has %d vCPUs and %d MiB, not %d and %d",
			s.VCPUs, s.MemoryMiB, spec.Resources.GetVcpuCount(), mem)
	}
	return nil
}

// gatewayMAC returns the recorded gateway address, or nil for a sandbox
// without network.
func (s savedState) gatewayMAC() (net.HardwareAddr, error) {
	if s.GatewayMAC == "" {
		return nil, nil
	}
	mac, err := net.ParseMAC(s.GatewayMAC)
	if err != nil {
		return nil, fmt.Errorf("hcsrt: the gateway address of the saved state: %w", err)
	}
	return mac, nil
}

// vmSpec returns the VM of the state in stateDir: the VM that was saved, with
// the disk of its VM directory and the state to restore.
func (s savedState) vmSpec(spec vmruntime.Spec, stateDir, kernel string, link *netpolicy.Link) vmSpec {
	vs := vmSpec{SavedState: filepath.Join(stateDir, s.StateFile),
		VCPUs: spec.Resources.GetVcpuCount(), MemoryMiB: spec.Resources.GetMemoryMib()}
	if s.GuestOS == ownsandv1.GuestOs_GUEST_OS_WINDOWS {
		vs.Windows, vs.AllowReset, vs.Disk = true, true, filepath.Join(spec.Dir, windowsDiskFile)
		return vs
	}
	vs.Kernel, vs.Disk = kernel, filepath.Join(spec.Dir, diskFile)
	if s.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		vs.Tunnel = link
	}
	return vs
}

// reserveSavedState writes s next to the record before the VM stops. A full
// disk then fails the pause while the VM can still resume.
func reserveSavedState(dir string, s savedState) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(filepath.Join(dir, savedStateReserveFile), b, 0o600)
}

// commitSavedState writes the record of s, which makes the state in dir
// complete, and returns the size of the state file. A repeated call writes the
// record again. A failure wraps vmruntime.ErrSaveUnfinished unless a file of the
// state is gone.
func commitSavedState(dir string, s savedState) (int64, error) {
	size, err := writeSavedStateRecord(dir, s)
	if err == nil {
		return size, nil
	}
	err = fmt.Errorf("hcsrt: complete the saved memory state: %w", err)
	if !errors.Is(err, fs.ErrNotExist) {
		err = fmt.Errorf("%w: %w", vmruntime.ErrSaveUnfinished, err)
	}
	return 0, err
}

func writeSavedStateRecord(dir string, s savedState) (int64, error) {
	st, err := os.Stat(filepath.Join(dir, s.StateFile))
	if err != nil {
		return 0, err
	}
	s.SizeBytes = st.Size()
	b, err := json.Marshal(s)
	if err != nil {
		return 0, err
	}
	// The record takes the space that the reserve releases.
	if err := os.Remove(filepath.Join(dir, savedStateReserveFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	if err := store.WriteFileAtomic(filepath.Join(dir, savedStateRecordFile), b, 0o600); err != nil {
		return 0, err
	}
	return s.SizeBytes, nil
}

// invalidateSavedState removes the record of dir, so that whatever is left is
// a partial state.
func invalidateSavedState(dir string) error {
	if err := os.Remove(filepath.Join(dir, savedStateRecordFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("hcsrt: invalidate the saved state: %w", err)
	}
	return nil
}
