// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
)

var registryReplacementLimits = Limits{
	StreamBuffer:       datapath.MinWindowSize,
	MaxStreamsPerConn:  2,
	MaxStreamsPerGrant: 1,
	Keepalive:          time.Hour,
	IdleTimeout:        time.Hour,
}

func TestRegistryRegisterRejectsCanceledReplacement(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	live := NewConn(t.Context(), "dev", 1, registryReplacementLimits)
	if err := r.Register(live, nil); err != nil {
		t.Fatalf("register live conn: %v", err)
	}
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	dead := NewConn(canceledCtx, "dev", 1, registryReplacementLimits)
	// The canceled replacement must be rejected even when the channel check
	// passes, and the channel check must not decide the outcome.
	err := r.Register(dead, func() bool { return true })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Register canceled replacement = %v, want context.Canceled", err)
	}
	if errors.Is(err, ErrStaleChannel) {
		t.Fatalf("canceled replacement reported as stale channel: %v", err)
	}
	if live.replaced.Load() {
		t.Fatal("live conn was marked replaced by a canceled replacement")
	}
	if live.ctx.Err() != nil {
		t.Fatalf("live conn was closed: %v", live.ctx.Err())
	}
	if got := r.Get("dev", 1); got != live {
		t.Fatalf("Get after canceled replacement = %v, want the live conn", got)
	}
}

func TestRegistryRegisterCanceledFirstConnRegistersNothing(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	dead := NewConn(canceledCtx, "dev", 1, registryReplacementLimits)
	if err := r.Register(dead, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Register = %v, want context.Canceled", err)
	}
	if got := r.Get("dev", 1); got != nil {
		t.Fatalf("Get = %v, want nil", got)
	}
}

func TestRegistryRegisterStaleGenerationKeepsLiveConn(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	live := NewConn(t.Context(), "dev", 2, registryReplacementLimits)
	if err := r.Register(live, nil); err != nil {
		t.Fatalf("register live conn: %v", err)
	}
	stale := NewConn(t.Context(), "dev", 1, registryReplacementLimits)
	if err := r.Register(stale, func() bool { return false }); !errors.Is(err, ErrStaleChannel) {
		t.Fatalf("Register stale = %v, want ErrStaleChannel", err)
	}
	if live.replaced.Load() || live.ctx.Err() != nil {
		t.Fatal("stale registration disturbed the live conn")
	}
	if got := r.Get("dev", 2); got != live {
		t.Fatalf("Get = %v, want the live conn", got)
	}
}

func TestRegistryRegisterLiveReplacementTakesOver(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	old := NewConn(t.Context(), "dev", 1, registryReplacementLimits)
	if err := r.Register(old, nil); err != nil {
		t.Fatalf("register old conn: %v", err)
	}
	repl := NewConn(t.Context(), "dev", 2, registryReplacementLimits)
	if err := r.Register(repl, func() bool { return true }); err != nil {
		t.Fatalf("register replacement: %v", err)
	}
	if !old.replaced.Load() || old.ctx.Err() == nil {
		t.Fatal("old conn was not replaced and closed")
	}
	if got := r.Get("dev", 2); got != repl {
		t.Fatalf("Get = %v, want the replacement", got)
	}
}

func TestRegistryRegisterCancelDuringGenerationCheckKeepsLiveConn(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	live := NewConn(t.Context(), "dev", 1, registryReplacementLimits)
	if err := r.Register(live, nil); err != nil {
		t.Fatalf("register live conn: %v", err)
	}
	replCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	repl := NewConn(replCtx, "dev", 2, registryReplacementLimits)
	// The replacement is canceled while the channel check runs, after the
	// first context check, and the check still reports the channel current.
	err := r.Register(repl, func() bool {
		cancel()
		return true
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Register = %v, want context.Canceled", err)
	}
	if errors.Is(err, ErrStaleChannel) {
		t.Fatalf("canceled replacement reported as stale channel: %v", err)
	}
	if live.replaced.Load() {
		t.Fatal("live conn was marked replaced by a replacement canceled during the check")
	}
	if live.ctx.Err() != nil {
		t.Fatalf("live conn was closed: %v", live.ctx.Err())
	}
	if got := r.Get("dev", 1); got != live {
		t.Fatalf("Get = %v, want the live conn", got)
	}
}
