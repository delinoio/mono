// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"log/slog"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

func TestReceiveSignalingAnswerMatchesChannelGeneration(t *testing.T) {
	t.Parallel()
	channels := hub.New()
	// An answer without a registered session also adds a revocation.
	p := &DataPlane{S: &Service{Hub: channels, Now: time.Now, Logger: slog.New(slog.DiscardHandler)},
		signals: hub.NewWaiters[signalingKey, signalingResult](), revocations: map[string]revocation{}}
	original := channels.Register(t.Context(), "device", "org")
	answer := &ownsandv1.SignalingAnswer{SessionId: "session", Sdp: "v=0"}
	oldKey := signalingKey{sessionID: answer.GetSessionId(), generation: original.Generation}
	oldWait := p.signals.Register(oldKey)
	replacement := channels.Register(t.Context(), original.DeviceID, original.OrganizationID)

	p.ReceiveSignalingAnswer(replacement, answer)
	p.ReceiveSignalingAnswer(original, answer)
	select {
	case <-oldWait:
		t.Fatal("an answer reached the waiter of a closed generation")
	default:
	}

	newKey := signalingKey{sessionID: answer.GetSessionId(), generation: replacement.Generation}
	newWait := p.signals.Register(newKey)
	p.ReceiveSignalingAnswer(replacement, answer)
	select {
	case got := <-newWait:
		if got.answer != answer || got.receivedAt.IsZero() {
			t.Fatal("the current generation did not receive the answer with its receipt time")
		}
	default:
		t.Fatal("no answer reached the waiter of the current generation")
	}
}
