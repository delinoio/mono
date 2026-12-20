// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// TestCancelDuringInitialCapabilityProbeOpensNoChannel models a runtime whose
// capability probe is pending after authentication, as a Hyper-V enumeration
// is, and that returns when its context ends. Canceling the agent must end the
// channel loop at once, and the discarded sample must open no stream and
// publish neither the capability report nor the state report.
func TestCancelDuringInitialCapabilityProbeOpensNoChannel(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	entered := make(chan struct{}, 1)
	a := newAgent(t, cp, st, id, func(opts *Options) {
		opts.Runtime = capabilityRuntime{Runtime: opts.Runtime, probe: func(ctx context.Context) vmruntime.Capabilities {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return vmruntime.Capabilities{}
		}}
	})
	t.Cleanup(a.shutdown)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the initial capability probe did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the agent did not join the channel loop while the probe was pending")
	}
	if got := cp.Channels(); got != 0 {
		t.Errorf("channels opened = %d, want 0", got)
	}
	if got := cp.Received(); got != 0 {
		t.Errorf("envelopes received = %d, want no capability or state report", got)
	}
}
