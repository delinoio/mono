// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"log/slog"
	"strings"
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

// An agent may echo the offered session ID in uppercase. The answer reaches
// the waiter of the lowercase ID on the same channel generation only, and it
// revokes only a session that has no record.
func TestReceiveSignalingAnswerComparesSessionIDByValue(t *testing.T) {
	t.Parallel()
	channels := hub.New()
	p := &DataPlane{S: &Service{Hub: channels, Now: time.Now, Logger: slog.New(slog.DiscardHandler)},
		signals:  hub.NewWaiters[signalingKey, signalingResult](),
		sessions: map[string]*session{}, revocations: map[string]revocation{}}
	original := channels.Register(t.Context(), "device", "org")
	current := channels.Register(t.Context(), original.DeviceID, original.OrganizationID)
	sessionID := newID()
	p.sessions[sessionID] = &session{id: sessionID, deviceID: current.DeviceID, gen: current.Generation}
	answer := &ownsandv1.SignalingAnswer{SessionId: strings.ToUpper(sessionID), Sdp: "v=0"}
	wait := p.signals.Register(signalingKey{sessionID: sessionID, generation: current.Generation})

	p.ReceiveSignalingAnswer(original, answer)
	select {
	case <-wait:
		t.Fatal("an answer of a closed generation reached the waiter")
	default:
	}

	p.ReceiveSignalingAnswer(current, answer)
	select {
	case got := <-wait:
		if got.answer != answer {
			t.Fatal("the waiter received another answer")
		}
	default:
		t.Fatal("the uppercase answer did not reach the waiter")
	}
	if n := p.PendingRevocations(); n != 0 {
		t.Fatalf("revocations of the live session = %d, want 0", n)
	}

	ended := newID()
	p.ReceiveSignalingAnswer(current, &ownsandv1.SignalingAnswer{SessionId: strings.ToUpper(ended), Sdp: "v=0"})
	if n := p.PendingRevocations(); n != 1 {
		t.Fatalf("revocations of the ended session = %d, want 1", n)
	}
	for _, r := range p.revocations {
		if got := r.envelope.GetSessionRevocation().GetSessionId(); got != ended {
			t.Fatalf("revoked session ID = %q, want the offered lowercase %q", got, ended)
		}
	}
}
