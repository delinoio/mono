// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"

	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// GateDeleteLookupForTest makes the delete target lookup of the control event
// worker call gate before it reads the sandbox, so a test can hold the lookup
// open while the lease clock advances.
func (s *Service) GateDeleteLookupForTest(gate func(ctx context.Context)) {
	c := s.control
	c.mu.Lock()
	defer c.mu.Unlock()
	load := c.loadDeleteTarget
	c.loadDeleteTarget = func(ctx context.Context, orgID, sandboxID string) (*sandboxRow, error) {
		gate(ctx)
		return load(ctx, orgID, sandboxID)
	}
}

// DeliverDeleteForTest runs the delete delivery of the control event worker
// for a sandbox delete, or for a snapshot delete when snapshot is set, as if
// period had admitted the event.
func (s *Service) DeliverDeleteForTest(ctx context.Context, conn *hub.Conn, period *lease.Period, orgID, id string, snapshot bool) error {
	e := events.Event{Kind: events.KindSandboxDeleteRequested, OrganizationID: orgID, DeviceID: conn.DeviceID, SandboxID: id}
	if snapshot {
		e = events.Event{Kind: events.KindSnapshotDeleted, OrganizationID: orgID, DeviceID: conn.DeviceID, SnapshotID: id}
	}
	return s.control.deliverDelete(ctx, conn, period, e)
}

// IsDeleteLeaseEndedForTest reports whether err is the rejection of a delete
// whose lease period ended before its publication.
func IsDeleteLeaseEndedForTest(err error) bool { return errors.Is(err, errDeleteLeaseEnded) }
