// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// errorRecordingTB is a recordingTB that also records Errorf, which the close
// path of a fixture reports without ending its goroutine.
type errorRecordingTB struct {
	recordingTB
}

func (b *errorRecordingTB) Errorf(format string, args ...any) {
	b.mu.Lock()
	b.messages = append(b.messages, fmt.Sprintf(format, args...))
	b.mu.Unlock()
}

// TestConnectRelayTSetupFailureFailsOnlyTheSubtest proves that a relay that a
// subtest connects with its own handle reports a failed device authentication
// on that subtest. A failure on the handle of the parent would abort the
// parent test from a subtest goroutine and skip the remaining subtests.
func TestConnectRelayTSetupFailureFailsOnlyTheSubtest(t *testing.T) {
	t.Parallel()

	// The control plane rejects every RPC, so the authentication fails.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	parent, failing, sibling := &recordingTB{}, &recordingTB{}, &recordingTB{}
	env := &Env{T: parent, Server: srv}
	agent := env.NewFakeAgentT(parent, &Device{ID: "device-1", OrgID: "org-1"})

	// The first subtest fails its relay setup and ends on that failure.
	runOwned(func() { agent.ConnectRelayT(failing, nil) })
	// The sibling subtest still runs after the failure and does its own work.
	siblingRan := false
	runOwned(func() {
		sibling.Helper()
		siblingRan = true
	})

	if got := failing.failures(); len(got) != 1 || !strings.Contains(got[0], "authenticate device") {
		t.Fatalf("failures on the subtest = %v, want the authentication failure", got)
	}
	if got := parent.failures(); len(got) != 0 {
		t.Fatalf("the subtest failure reached the parent: %v", got)
	}
	if !siblingRan || len(sibling.failures()) != 0 {
		t.Fatalf("sibling ran = %v with failures %v, want it to run clean", siblingRan, sibling.failures())
	}
}

// TestFakeRelayCloseTimeoutIsReportedOnTheOwner proves that a relay whose
// reader does not finish reports the failed close on the handle that
// connected it, and not on the handle of the agent. The close waits for the
// reader for five seconds, so the test runs in parallel with the others.
func TestFakeRelayCloseTimeoutIsReportedOnTheOwner(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stream := ownsandv1connect.NewRelayAgentServiceClient(srv.Client(), srv.URL).Connect(ctx)
	owner, parent := &errorRecordingTB{}, &errorRecordingTB{}
	r := &FakeRelay{
		agent: &FakeAgent{T: parent}, t: owner, stream: stream, cancel: cancel,
		changed: make(chan struct{}),
		// The reader never finishes: nothing closes this channel.
		closed: make(chan struct{}),
	}

	r.Close()

	if got := owner.failures(); len(got) != 1 || !strings.Contains(got[0], "the fake relay connection did not close") {
		t.Fatalf("failures on the owner = %v, want the close timeout", got)
	}
	if got := parent.failures(); len(got) != 0 {
		t.Fatalf("the close failure reached the parent handle: %v", got)
	}
}

// TestConnectRelayKeepsTheAgentHandleForParentRelays proves that a relay that
// the test of the agent connects with ConnectRelay still reports a setup
// failure on the handle of the agent.
func TestConnectRelayKeepsTheAgentHandleForParentRelays(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	parent := &recordingTB{}
	env := &Env{T: parent, Server: srv}
	agent := env.NewFakeAgentT(parent, &Device{ID: "device-1", OrgID: "org-1"})

	runOwned(func() { agent.ConnectRelay(nil) })

	if got := parent.failures(); len(got) != 1 || !strings.Contains(got[0], "authenticate device") {
		t.Fatalf("failures on the agent handle = %v, want the authentication failure", got)
	}
}
