// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Record is the persisted record of one sandbox.
type Record struct {
	SandboxID   string                       `json:"sandbox_id"`
	State       ownsandv1.SandboxState       `json:"state"`
	EndReason   ownsandv1.SandboxEndReason   `json:"end_reason,omitempty"`
	RestorePath ownsandv1.SandboxRestorePath `json:"restore_path,omitempty"`
	// Revision is the counter of the agent's state epoch.
	Revision uint64 `json:"revision"`
	// Acked is true when the control plane acknowledged Revision.
	Acked       bool                  `json:"acked"`
	VCPUCount   int32                 `json:"vcpu_count"`
	MemoryMiB   int64                 `json:"memory_mib"`
	DiskGiB     int64                 `json:"disk_gib"`
	NetworkMode ownsandv1.NetworkMode `json:"network_mode"`
	GuestOS     ownsandv1.GuestOs     `json:"guest_os"`
	BaseImage   ownsandv1.BaseImage   `json:"base_image,omitempty"`
	SnapshotID  string                `json:"snapshot_id,omitempty"`
	CreateTime  time.Time             `json:"create_time"`
	// MaxDeadline is the zero time for a sandbox without a maximum lifetime.
	MaxDeadline time.Time     `json:"max_deadline"`
	IdleTTL     time.Duration `json:"idle_ttl"`
	// IdleDeadline is not enforced while the sandbox is paused.
	IdleDeadline time.Time `json:"idle_deadline"`
	// InitialIdleDeadline is the control plane's reservation-based idle
	// deadline (create time plus IdleTTL). It is kept while the sandbox is
	// CREATING and is never enforced, so a slow create does not end a
	// sandbox by idle expiry; publishing RUNNING adopts it as IdleDeadline
	// while it is still in the future. It is zero in records that an older
	// agent wrote or when the command carried no valid create time.
	InitialIdleDeadline time.Time `json:"initial_idle_deadline,omitempty"`
	// MemoryStateSaved marks a PAUSED sandbox whose VM is stopped and whose
	// memory state is in Store.MemoryStateDir. MemoryStateBytes is the size of
	// that state.
	MemoryStateSaved bool  `json:"memory_state_saved,omitempty"`
	MemoryStateBytes int64 `json:"memory_state_bytes,omitempty"`
	// PausedAtEnd keeps the idle deadline suspended when retrying a lost VM end.
	PausedAtEnd bool `json:"paused_at_end,omitempty"`
	// DeleteMarker: a delete arrived before the create, which the agent
	// then rejects.
	DeleteMarker bool `json:"delete_marker,omitempty"`
}

// Live reports whether the sandbox has a VM or may get one, also from a saved
// memory state.
func (r *Record) Live() bool {
	switch r.State {
	case ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
		ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
		ownsandv1.SandboxState_SANDBOX_STATE_PAUSED,
		ownsandv1.SandboxState_SANDBOX_STATE_DELETING:
		return true
	}
	return false
}

// SavedPause reports whether the sandbox is paused with its memory state on
// disk.
func (r *Record) SavedPause() bool {
	return r.State == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED && r.MemoryStateSaved
}

// Terminal reports whether the sandbox ended.
func (r *Record) Terminal() bool {
	return r.State == ownsandv1.SandboxState_SANDBOX_STATE_DELETED || r.State == ownsandv1.SandboxState_SANDBOX_STATE_FAILED
}

// Entry returns the state entry of the record.
func (r *Record) Entry(epoch string) *ownsandv1.SandboxStateEntry {
	e := &ownsandv1.SandboxStateEntry{
		SandboxId:   r.SandboxID,
		State:       r.State,
		RestorePath: r.RestorePath,
		Revision:    &ownsandv1.SandboxRevision{Epoch: epoch, Counter: r.Revision},
	}
	if r.Terminal() {
		e.EndReason = r.EndReason
	}
	e.MemoryStateSaved = r.SavedPause()
	if !r.IdleDeadline.IsZero() {
		e.IdleDeadline = timestamppb.New(r.IdleDeadline)
	}
	return e
}

// deadlinePassed reports whether now is at or after deadline. The zero time
// means that no deadline exists, so it never passes.
func deadlinePassed(deadline, now time.Time) bool {
	return !deadline.IsZero() && !now.Before(deadline)
}

// ttlReason returns the end reason of the earlier passed deadline at now,
// or UNSPECIFIED when no deadline passed. MAX_TTL_EXPIRED wins when both
// deadlines are equal. The idle deadline is suspended while the sandbox is
// paused and when retrying the lost VM end of a paused sandbox.
//
// A sandbox in DELETING whose failed end attempt recorded a TTL reason keeps
// that reason. For caller deletes, a passed idle deadline still makes a retry
// due even when the sandbox was paused before the delete.
func (r *Record) ttlReason(now time.Time) ownsandv1.SandboxEndReason {
	idleSuspended := r.State == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
	if r.State == ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		switch r.EndReason {
		case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED,
			ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED:
			return r.EndReason
		case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE:
			idleSuspended = r.PausedAtEnd
		}
	}
	maxPassed := deadlinePassed(r.MaxDeadline, now)
	idlePassed := !idleSuspended && deadlinePassed(r.IdleDeadline, now)
	switch {
	case maxPassed && idlePassed:
		if r.IdleDeadline.Before(r.MaxDeadline) {
			return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
		}
		return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	case maxPassed:
		return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	case idlePassed:
		return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
	}
	return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED
}

// endReasonAt returns the end reason that an end attempt at now records, or
// UNSPECIFIED when no end is due. It is ttlReason with one exception for a
// record in DELETING: a failed end attempt already recorded its reason, and a
// retry keeps it. A caller delete that failed once therefore stays
// DELETED_BY_CALLER when a deadline passes before the retry, also when the
// stale idle deadline of a paused sandbox is the deadline that passed.
//
// LOST_ON_DEVICE is the other exception: a lost VM has no deadline of its own,
// so an applicable deadline that passed before the retry sets the TTL end
// reason, as it does for a live record of a lost VM. Without such a deadline,
// Tick retries the end with LOST_ON_DEVICE.
//
// The deadlines decide when a TTL retry is due. Tick can also retry a failed
// caller delete before a deadline if the retained VM has signaled its exit.
//
// A sandbox without a maximum lifetime that never ran has no deadline at all.
// A failed end of such a sandbox gets due again when its idle TTL has passed
// since its creation, so that its VM and its capacity are not kept until a
// caller deletes it.
func (r *Record) endReasonAt(now time.Time) ownsandv1.SandboxEndReason {
	reason := r.ttlReason(now)
	if r.MaxDeadline.IsZero() && r.IdleDeadline.IsZero() && r.IdleTTL > 0 && deadlinePassed(r.CreateTime.Add(r.IdleTTL), now) {
		return r.keptEndReason()
	}
	if reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
		if kept := r.keptEndReason(); kept != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
			return kept
		}
	}
	return reason
}

// keptEndReason returns the reason that a failed end attempt recorded in
// DELETING and that a later attempt keeps, or UNSPECIFIED when the record
// holds none. LOST_ON_DEVICE is not kept: a later attempt can still record a
// TTL end reason instead, as endReasonAt describes.
func (r *Record) keptEndReason() ownsandv1.SandboxEndReason {
	if r.State == ownsandv1.SandboxState_SANDBOX_STATE_DELETING &&
		r.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		return r.EndReason
	}
	return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED
}
