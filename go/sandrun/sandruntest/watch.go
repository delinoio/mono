// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"context"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// watchQueue is protected by Server.mu. A closed ready channel signals that
// events are available for watches to compete for under that lock.
type watchQueue struct {
	events []*sandrunv1.WatchQueueResponse
	ready  chan struct{}
}

// SendQueueEvent queues a request or runner update for one WatchQueue stream
// of the event's organization. Updates with no organization ID are ignored.
// Other event types are queued for any one WatchQueue stream.
func (s *Server) SendQueueEvent(ev *sandrunv1.WatchQueueResponse) {
	var orgID string
	switch event := ev.GetEvent().(type) {
	case *sandrunv1.WatchQueueResponse_Request:
		if event != nil {
			orgID = event.Request.GetOrganizationId()
		}
	case *sandrunv1.WatchQueueResponse_Runner:
		if event != nil {
			orgID = event.Runner.GetOrganizationId()
		}
	default:
		s.enqueueWatchEvent("", ev)
		return
	}
	if orgID != "" {
		s.enqueueWatchEvent(orgID, ev)
	}
}

func (s *Server) enqueueWatchEvent(orgID string, ev *sandrunv1.WatchQueueResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.queueByOrg == nil {
		return // The server has shut down.
	}
	queue := s.watchQueueLocked(orgID)
	queue.events = append(queue.events, proto.CloneOf(ev))
	if len(queue.events) == 1 {
		close(queue.ready)
	}
}

func (s *Server) watchQueueLocked(orgID string) *watchQueue {
	if orgID == "" {
		return &s.unscopedQueue
	}
	queue := s.queueByOrg[orgID]
	if queue == nil {
		queue = &watchQueue{ready: make(chan struct{})}
		s.queueByOrg[orgID] = queue
	}
	return queue
}

// deleteWatchQueueLocked discards the queued events of a deleted organization
// and wakes its waiting watches. The caller holds s.mu.
func (s *Server) deleteWatchQueueLocked(orgID string) {
	queue := s.queueByOrg[orgID]
	if queue == nil {
		return
	}
	// The ready channel of a queue with events is already closed.
	if len(queue.events) == 0 {
		close(queue.ready)
	}
	delete(s.queueByOrg, orgID)
}

// watchQueuesReady returns nil channels after the server shut down, and
// not_found after the deletion of the watched organization.
func (s *Server) watchQueuesReady(orgID string) (scoped, unscoped <-chan struct{}, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.queueByOrg == nil {
		return nil, nil, nil
	}
	if _, err := s.requireOrg(orgID); err != nil {
		return nil, nil, err
	}
	return s.watchQueueLocked(orgID).ready, s.unscopedQueue.ready, nil
}

// dequeueWatchEvent takes the next event of the queue queueOrgID for a watch
// of orgID. The organization check and the removal share one lock, so a watch
// of a deleted organization takes no event, also not a shared one.
func (s *Server) dequeueWatchEvent(ctx context.Context, orgID, queueOrgID string) (*sandrunv1.WatchQueueResponse, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || s.queueByOrg == nil {
		return nil, false, nil
	}
	if _, err := s.requireOrg(orgID); err != nil {
		return nil, false, err
	}
	queue := s.watchQueueLocked(queueOrgID)
	if len(queue.events) == 0 {
		return nil, false, nil
	}
	event := queue.events[0]
	queue.events[0] = nil
	queue.events = queue.events[1:]
	if len(queue.events) == 0 {
		queue.events = nil
		queue.ready = make(chan struct{})
	}
	return event, true, nil
}

func (w *workService) WatchQueue(ctx context.Context, req *connect.Request[sandrunv1.WatchQueueRequest], stream *connect.ServerStream[sandrunv1.WatchQueueResponse]) error {
	orgID := req.Msg.GetOrganizationId()
	w.s.mu.Lock()
	if _, err := w.s.requireOrg(orgID); err != nil {
		w.s.mu.Unlock()
		return err
	}
	var snap []*sandrunv1.WatchQueueResponse
	for _, r := range w.s.organizationRequestsLocked(orgID) {
		if !terminalRequest(r.GetState()) {
			snap = append(snap, &sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_Request{Request: proto.CloneOf(r)}})
		}
	}
	for _, r := range w.s.runners {
		if r.GetOrganizationId() == orgID && !terminalRunner(r.GetState()) {
			snap = append(snap, &sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_Runner{Runner: proto.CloneOf(r)}})
		}
	}
	limit := w.s.WatchEventLimit
	w.s.mu.Unlock()
	snap = append(snap, &sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_SnapshotComplete{SnapshotComplete: &sandrunv1.WatchQueueSnapshotComplete{}}})
	sent := 0
	send := func(m *sandrunv1.WatchQueueResponse) (bool, error) {
		if err := stream.Send(m); err != nil {
			return false, err
		}
		sent++
		return limit > 0 && sent >= limit, nil
	}
	for _, m := range snap {
		if done, err := send(m); done || err != nil {
			return err
		}
	}
	for {
		scopedReady, unscopedReady, err := w.s.watchQueuesReady(orgID)
		if err != nil {
			return err
		}
		if scopedReady == nil {
			return nil
		}
		var queueOrgID string
		select {
		case <-ctx.Done():
			return nil
		case <-w.s.watchDone:
			return nil
		case <-scopedReady:
			queueOrgID = orgID
		case <-unscopedReady:
		}
		m, ok, err := w.s.dequeueWatchEvent(ctx, orgID, queueOrgID)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if done, err := send(m); done || err != nil {
			return err
		}
	}
}
