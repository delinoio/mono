// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// allocation is the part of the device limits that one VM uses. A failed
// create stores it in its cleanup marker, so that it outlives the sandbox
// record and an agent restart.
type allocation struct {
	VCPUCount int32             `json:"vcpu_count"`
	MemoryMiB int64             `json:"memory_mib"`
	DiskGiB   int64             `json:"disk_gib"`
	GuestOS   ownsandv1.GuestOs `json:"guest_os"`
}

func allocationOf(r *Record) allocation {
	return allocation{VCPUCount: r.VCPUCount, MemoryMiB: r.MemoryMiB, DiskGiB: r.DiskGiB, GuestOS: r.GuestOS}
}

// memoryStateGiB is the disk that the saved memory state of a sandbox takes: its
// effective memory rounded up to whole GiB. Keep it in step with
// memoryStateGiBSQL of the control plane.
func memoryStateGiB(kind config.RuntimeKind, memoryMiB int64) int64 {
	mem := vmruntime.EffectiveMemoryMiB(kind, memoryMiB)
	return int64(mem/1024 + min(mem%1024, 1))
}

// allocationLocked returns what the live sandbox uses now. A sandbox with a
// saved memory state has no VM: it uses no vCPU and no memory unless a restore
// is in progress, and its disk includes the memory state. The caller holds
// m.mu.
func (m *Manager) allocationLocked(sb *sandbox) allocation {
	a := allocationOf(&sb.rec)
	if !sb.rec.SavedPause() {
		return a
	}
	a.DiskGiB += memoryStateGiB(m.rt.Kind(), a.MemoryMiB)
	if sb.vm == nil && !sb.restoring {
		a.VCPUCount, a.MemoryMiB = 0, 0
	}
	return a
}

// allocationsLocked returns the allocations that count against the device
// limits: those of the live sandboxes, and those of the failed creates whose
// runtime cleanup is not confirmed. The caller holds m.mu.
func (m *Manager) allocationsLocked() []allocation {
	out := make([]allocation, 0, len(m.sandboxes)+len(m.retained))
	for _, sb := range m.sandboxes {
		if sb.rec.Live() {
			out = append(out, m.allocationLocked(sb))
		}
	}
	for id, a := range m.retained {
		// A live record already counts this VM.
		if sb := m.sandboxes[id]; sb == nil || !sb.rec.Live() {
			out = append(out, a)
		}
	}
	return out
}

// restoreAllocation loads the allocation of a pending failed create at
// startup, after the records are loaded.
func (m *Manager) restoreAllocation(id string) error {
	var a allocation
	if err := m.st.LoadSandboxCleanup(id, &a); err != nil {
		return err
	}
	if a == (allocation{}) {
		// Workaround: earlier agents wrote empty markers. Scope: only a
		// cleanup that was pending during the agent update. Remove this
		// branch when no supported update path starts from such an agent.
		sb := m.sandboxes[id]
		if sb == nil {
			m.logger.Warn("pending sandbox cleanup has no recorded allocation; the device limits do not include it", "sandbox_id", id)
			return nil
		}
		a = allocationOf(&sb.rec)
		// Keep the allocation after the record is dropped. On failure the
		// record still provides it in this process.
		if err := m.st.SaveSandboxCleanup(id, a); err != nil {
			m.logger.Warn("save the allocation of a pending sandbox cleanup failed", "sandbox_id", id, "error", err)
		}
	}
	m.retained[id] = a
	return nil
}
