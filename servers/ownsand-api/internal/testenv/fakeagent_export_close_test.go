// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// An export answer that waits for its signed URL grant ends when the stream
// that carries its request closes, and the replacement stream gets no reply of
// that export.
func TestFakeAgentExportGrantWaitEndsWhenTheChannelCloses(t *testing.T) {
	t.Parallel()

	const commandID = "export-command"
	h := newReplaceHarness(t)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	t.Cleanup(a.Close)
	gate := newResultGate(t)
	h.open(a)
	first := a.channel()

	done := gate.runDone(func() {
		a.answerOn(first, &ownsandv1.AgentCommand{CommandId: commandID, Command: &ownsandv1.AgentCommand_ExportSnapshot{
			ExportSnapshot: &ownsandv1.ExportSnapshotCommand{SnapshotId: "test-snapshot"},
		}}, nil)
	})
	// The signed URL request at the server shows that the export answer started.
	if got := h.next(); got.stream != 1 || got.env.GetSignedUrlRequest().GetRequestId() != commandID {
		t.Fatalf("envelope %v on stream %d, want the signed URL request of %q on stream 1", got.env, got.stream, commandID)
	}

	h.open(a)
	h.endStream(1, first, nil)

	// Well below the 10 second grant timeout.
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the export answer still waits for its grant after its channel closed")
	}

	// The stream preserves the order of its envelopes, so the marker is the
	// first envelope of the replacement only when no reply preceded it.
	a.Heartbeat(99)
	if got := h.next(); got.stream != 2 || got.env.GetHeartbeat().GetSequence() != 99 {
		t.Fatalf("envelope %v on stream %d, want heartbeat 99 on stream 2", got.env, got.stream)
	}
}
