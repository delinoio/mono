// SPDX-License-Identifier: Apache-2.0

package keys

import "time"

type DeliveryStatus string

const (
	Scheduled  DeliveryStatus = "scheduled"
	Delivering DeliveryStatus = "unconfirmed"
	Delivered  DeliveryStatus = "delivered"
	Failed     DeliveryStatus = "failed"
	Cancelled  DeliveryStatus = "cancelled"
)

type Schedule struct {
	ID, Destination string
	At              time.Time
	OverlapSeconds  int64
	Status          DeliveryStatus
	UpdatedAt       time.Time
	// Holder is the person who chose the destination of the new token.
	Holder string `json:",omitempty"`
}

type Delivery struct {
	ID, Workspace, KeyID, Destination, Token string
}

func validOverlap(seconds int64) bool {
	return seconds >= 0 && seconds <= int64((1<<63-1)/time.Second)
}

// BeginDelivery claims a scheduled replacement. Commit the transaction before
// delivering Token to the designated store. A crash leaves an unconfirmed
// schedule that requires operator intervention, never a second disclosure.
func (s *State) BeginDelivery(now time.Time) (Delivery, bool) {
	for _, k := range s.Keys {
		plan := k.Rotation
		if plan == nil || plan.Status != Scheduled || now.Before(plan.At) {
			continue
		}
		plan.UpdatedAt = now
		if !k.active(now) {
			plan.Status = Cancelled
			continue
		}
		issued := newVersion(k, now)
		plan.Status = Delivering
		if s.Pending == nil {
			s.Pending = make(map[string]pendingVersion)
		}
		s.Pending[plan.ID] = pendingVersion{k.ID, issued.VersionID, digest(issued.Token)}
		return Delivery{plan.ID, k.Workspace, k.ID, plan.Destination, issued.Token}, true
	}
	return Delivery{}, false
}

type pendingVersion struct {
	KeyID, VersionID, Digest string
}

// FinishDelivery activates the digest only after confirmed delivery. Failed
// and unconfirmed schedules are operator alerts visible in key.list.
func (s *State) FinishDelivery(id string, delivered bool, now time.Time) error {
	pending, ok := s.Pending[id]
	k := s.Keys[pending.KeyID]
	if !ok || k == nil || k.Rotation == nil || k.Rotation.ID != id || k.Rotation.Status != Delivering {
		return ErrConflict
	}
	plan := k.Rotation
	delete(s.Pending, id)
	plan.UpdatedAt = now
	if !k.active(now) {
		plan.Status = Cancelled
		return nil
	}
	if !delivered {
		plan.Status = Failed
		return nil
	}
	s.activate(k, pending.VersionID, pending.Digest, time.Duration(plan.OverlapSeconds)*time.Second, now)
	s.Disclosed(k.ID, pending.VersionID, plan.Holder)
	plan.Status = Delivered
	return nil
}

func (s *State) cancelRotation(k *Key, now time.Time) {
	if plan := k.Rotation; plan != nil && (plan.Status == Delivering || plan.Status == Scheduled) {
		delete(s.Pending, plan.ID)
		plan.Status = Cancelled
		plan.UpdatedAt = now
	}
}
