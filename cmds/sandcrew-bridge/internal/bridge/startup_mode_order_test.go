// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/acp"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// updateSignalHandler closes handled after the bridge processed its first
// session update, so a test can order that update before the end of Start.
type updateSignalHandler struct {
	agent.Handler
	once    sync.Once
	handled chan struct{}
}

func (h *updateSignalHandler) SessionUpdate(raw json.RawMessage, sequence acp.Sequence) {
	h.Handler.SessionUpdate(raw, sequence)
	h.once.Do(func() { close(h.handled) })
}

// startAfterUpdate makes Start return only after the handler processed a
// session update. The real adapter reader dispatches a notification that
// follows the session/new reply without waiting for Start to return, so this
// pins the order that is otherwise a race.
type startAfterUpdate struct {
	agent.Agent
	handled <-chan struct{}
}

func (s startAfterUpdate) Start(ctx context.Context, cwd string) (agent.Info, error) {
	info, err := s.Agent.Start(ctx, cwd)
	if err != nil {
		return info, err
	}
	select {
	case <-s.handled:
	case <-time.After(5 * time.Second):
		return info, context.DeadlineExceeded
	case <-ctx.Done():
		return info, ctx.Err()
	}
	return info, nil
}

// A current_mode_update that follows the session/new reply is handled before
// Start returns. The bridge must keep its state, write agent_ready first, and
// publish one initial mode that reflects the newer update and carries the
// advertised modes and the initialized permission mode.
func TestCurrentModeUpdateDuringStartFollowsAgentReady(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	// The reply reports "plan"; the notification that follows reports the
	// newer mode, which is also the AUTO_APPROVE mode, so no switch is left.
	h.agent.currentMode = "plan"
	h.agent.afterSessionNew = func() {
		h.agent.mu.Lock()
		h.agent.currentMode = "bypassPermissions"
		h.agent.mu.Unlock()
		h.agent.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "bypassPermissions"})
	}
	handled := make(chan struct{})
	startAgent := h.cfg.StartAgent
	h.cfg.StartAgent = func(ctx context.Context, launch Launch) (agent.Agent, error) {
		launch.Handler = &updateSignalHandler{Handler: launch.Handler, handled: handled}
		a, err := startAgent(ctx, launch)
		return startAfterUpdate{Agent: a, handled: handled}, err
	}

	h.run()
	idle := h.waitIdle()
	events := h.events()
	want := []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "session_state"}
	if got := kinds(events[:idle+1]); !slices.Equal(got, want) {
		t.Fatalf("start events %v, want %v", got, want)
	}
	mode := events[4].GetModeChanged()
	if mode.GetCurrentModeId() != "bypassPermissions" || mode.GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE || len(mode.GetAvailableModes()) != 3 {
		t.Fatalf("initial mode_changed = %v", mode)
	}
	if _, _, setModes, _, _ := h.agent.snapshot(); len(setModes) != 0 {
		t.Fatalf("set_mode calls %v, want none: the newer update already is the target mode", setModes)
	}

	// A live update after startup still publishes.
	h.agent.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "plan"})
	live := h.waitFor(idle, "live mode_changed", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetModeChanged().GetCurrentModeId() == "plan"
	})
	if mode := h.events()[live].GetModeChanged(); mode.GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE || len(mode.GetAvailableModes()) != 3 {
		t.Fatalf("live mode_changed = %v", mode)
	}
	h.checkLog()
}
