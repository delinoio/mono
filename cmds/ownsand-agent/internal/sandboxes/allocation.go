// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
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

// allocationsLocked returns the allocations that count against the device
// limits: those of the live sandboxes, and those of the failed creates whose
// runtime cleanup is not confirmed. The caller holds m.mu.
func (m *Manager) allocationsLocked() []allocation {
	out := make([]allocation, 0, len(m.sandboxes)+len(m.retained))
	for _, sb := range m.sandboxes {
		if sb.rec.Live() {
			out = append(out, allocationOf(&sb.rec))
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
