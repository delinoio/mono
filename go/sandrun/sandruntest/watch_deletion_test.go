// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"context"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func deleteTestOrganization(t *testing.T, ctx context.Context, s *Server, org string) {
	t.Helper()
	client := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, s.URL)
	if _, err := client.DeleteOrganization(ctx, listTestRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: org})); err != nil {
		t.Fatal(err)
	}
}

func requireQueueOrganizationNotFound(t *testing.T, stream *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]) {
	t.Helper()
	if stream.Receive() {
		t.Fatalf("got %v, want not_found", stream.Msg())
	}
	if err := stream.Err(); connect.CodeOf(err) != connect.CodeNotFound || err.Error() != "not_found: organization not found" {
		t.Fatalf("got error %v, want not_found: organization not found", err)
	}
}

func TestWatchQueueEndsWhenItsOrganizationIsDeleted(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	deleted := s.AddOrganization("deleted").GetOrganizationId()
	kept := s.AddOrganization("kept").GetOrganizationId()
	client := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	firstWatch := openQueueWatch(t, ctx, client, deleted)
	secondWatch := openQueueWatch(t, ctx, client, deleted)
	keptWatch := openQueueWatch(t, ctx, client, kept)

	deleteTestOrganization(t, ctx, s, deleted)

	// The waiting watches end without any later event.
	requireQueueOrganizationNotFound(t, firstWatch)
	requireQueueOrganizationNotFound(t, secondWatch)

	s.SendQueueEvent(queueRequest(deleted, "late-request"))
	s.SendQueueEvent(queueRunner(deleted, "late-runner"))
	runner := queueRunner(kept, "runner")
	s.SendQueueEvent(runner)
	requireQueueUpdate(t, keptWatch, runner)
	keepalive := queueKeepalive(0)
	s.SendQueueEvent(keepalive)
	requireQueueUpdate(t, keptWatch, keepalive)

	reopened, err := client.WatchQueue(ctx, listTestRequest(&sandrunv1.WatchQueueRequest{OrganizationId: deleted}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	requireQueueOrganizationNotFound(t, reopened)
}

// A watch can find an event ready before it sees the deletion. These calls
// cover that order, which a stream cannot force.
func TestWatchQueueTakesNoEventAfterOrganizationDeletion(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	deleted := s.AddOrganization("deleted").GetOrganizationId()
	kept := s.AddOrganization("kept").GetOrganizationId()
	s.SendQueueEvent(queueRequest(deleted, "queued"))
	keepalive := queueKeepalive(0)
	s.SendQueueEvent(keepalive)

	deleteTestOrganization(t, ctx, s, deleted)

	for _, queueOrg := range []string{deleted, ""} {
		event, ok, err := s.dequeueWatchEvent(ctx, deleted, queueOrg)
		if ok || connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("queue %q: got %v (taken: %t, error: %v), want not_found", queueOrg, event, ok, err)
		}
	}
	if _, _, err := s.watchQueuesReady(deleted); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("got error %v, want not_found", err)
	}
	if _, exists := s.queueByOrg[deleted]; exists {
		t.Fatal("the deleted organization still has a queue")
	}

	client := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	keptWatch := openQueueWatch(t, ctx, client, kept)
	requireQueueUpdate(t, keptWatch, keepalive)
}
