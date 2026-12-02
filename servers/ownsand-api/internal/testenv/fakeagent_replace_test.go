// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"testing"

	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

func TestChannelReadinessIgnoresReplacingChannel(t *testing.T) {
	t.Parallel()
	const device = "dev-1"
	h := hub.New()
	after := h.LastGeneration()
	if ownChannel(h, device, after) != nil {
		t.Fatal("a device without a channel reported an own channel")
	}

	// Ordinary initial connect: pending until reconciled, then ready.
	first := h.Register(context.Background(), device, "org-1")
	if got := ownChannel(h, device, after); got != first {
		t.Fatalf("own channel = %v, want the first registered channel", got)
	}
	if got := channelReadiness(h, device, first); got != channelPending {
		t.Fatalf("unreconciled channel = %v, want pending", got)
	}
	first.SetReconciled()
	if got := channelReadiness(h, device, first); got != channelReady {
		t.Fatalf("reconciled channel = %v, want ready", got)
	}

	// First replacement: the displaced channel is never ready, even while the
	// replacement is not reconciled yet.
	second := h.Register(context.Background(), device, "org-1")
	if got := channelReadiness(h, device, first); got != channelReplaced {
		t.Fatalf("displaced channel before replacement reconciled = %v, want replaced", got)
	}
	if got := channelReadiness(h, device, second); got != channelPending {
		t.Fatalf("single replacement before reconcile = %v, want pending", got)
	}
	second.SetReconciled()
	if got := channelReadiness(h, device, second); got != channelReady {
		t.Fatalf("single replacement = %v, want ready", got)
	}
	// The live replacement must not make the displaced channel ready.
	if got := channelReadiness(h, device, first); got != channelReplaced {
		t.Fatalf("displaced channel while replacement is live = %v, want replaced", got)
	}

	// Two consecutive replacements: the first pin stays replaced until, and
	// after, the second is live.
	third := h.Register(context.Background(), device, "org-1")
	if got := channelReadiness(h, device, first); got != channelReplaced {
		t.Fatalf("first channel before second replacement is live = %v, want replaced", got)
	}
	third.SetReconciled()
	if got := channelReadiness(h, device, first); got != channelReplaced {
		t.Fatalf("first channel after second replacement is live = %v, want replaced", got)
	}
	if got := channelReadiness(h, device, third); got != channelReady {
		t.Fatalf("second replacement = %v, want ready", got)
	}
}

func TestChannelReadinessClosedChannelIsReplaced(t *testing.T) {
	t.Parallel()
	h := hub.New()
	c := h.Register(context.Background(), "dev-1", "org-1")
	c.SetReconciled()
	c.Close(context.Canceled)
	if got := channelReadiness(h, "dev-1", c); got != channelReplaced {
		t.Fatalf("closed channel = %v, want replaced", got)
	}
}
