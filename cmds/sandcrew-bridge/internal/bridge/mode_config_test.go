// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/acp"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func modeInput(id string) *sandcrewv1.BridgeInput {
	return &sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetMode{SetMode: &sandcrewv1.SetModeInput{
		Target: &sandcrewv1.SetModeInput_ModeId{ModeId: id},
	}}}
}

func configInput(id, value string) *sandcrewv1.BridgeInput {
	return &sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetConfigOption{SetConfigOption: &sandcrewv1.SetConfigOptionInput{
		ConfigOptionId: id, ValueId: value,
	}}}
}

func configSnapshot(options ...map[string]any) map[string]any {
	return map[string]any{"configOptions": options}
}

func (h *harness) requireProjectedMode(from int, current string, available int, permission sandcrewv1.PermissionMode) int {
	h.t.Helper()
	index := h.waitKind(from, "mode_changed")
	mode := h.events()[index].GetModeChanged()
	if mode.GetCurrentModeId() != current || len(mode.GetAvailableModes()) != available || mode.GetPermissionMode() != permission {
		h.t.Fatalf("mode event = %v, want mode %q, %d dedicated modes and %s", mode, current, available, permission)
	}
	return index
}

func TestModeOptionProjection(t *testing.T) {
	t.Parallel()

	h := newHarness(t, func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
		start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
	})
	h.agent.withoutModes = true
	h.agent.modeOption = "quiet"
	h.agent.configReply = func(id json.RawMessage, _ map[string]any) {
		h.agent.reply(id, configSnapshot(modeOption("quick")))
	}
	h.run()
	idle := h.waitIdle()
	permission := sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
	initial := h.requireProjectedMode(0, "quiet", 0, permission)
	if initial >= idle {
		t.Fatalf("initial mode event at %d, want before IDLE %d", initial, idle)
	}

	accepted := h.waitAccepted(idle+1, h.write(modeInput("quiet")))
	config := h.waitKind(accepted+1, "config_options")
	if got := h.events()[config].GetConfigOptions().GetOptions()[0].GetCurrentValueId(); got != "quick" {
		t.Fatalf("mode option after set = %q, want quick", got)
	}
	changed := h.requireProjectedMode(config+1, "quick", 0, permission)

	model := map[string]any{
		"id": "model", "name": "Model", "category": "model", "currentValue": "fixture-model",
		"options": []any{map[string]any{"value": "fixture-model", "name": "Fixture"}},
	}
	h.agent.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{modeOption("quiet"), model}})
	updated := h.requireProjectedMode(changed+1, "quiet", 0, permission)
	h.agent.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{modeOption("quiet")}})
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "barrier"}})
	barrier := h.waitKind(updated+1, "agent_message_chunk")
	if got := kinds(h.events()[updated+1 : barrier]); !slices.Equal(got, []string{"config_options"}) {
		t.Fatalf("events for an unrelated change = %v, want only config_options", got)
	}
	h.checkLog()
}

func TestConfigRepliesRequireConfirmedOptions(t *testing.T) {
	t.Parallel()

	for _, route := range []string{"direct option", "mode by option"} {
		t.Run(route, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.agent.withoutModes = true
			h.agent.modeOption = "quiet"
			h.agent.configReply = func(id json.RawMessage, params map[string]any) {
				switch params["value"] {
				case "null":
					h.agent.reply(id, nil)
				case "missing":
					h.agent.reply(id, map[string]any{})
				case "null-list":
					h.agent.reply(id, map[string]any{"configOptions": nil})
				case "wrong-result":
					h.agent.reply(id, "synthetic-adapter-payload")
				case "wrong-list":
					h.agent.reply(id, map[string]any{"configOptions": "synthetic-adapter-payload"})
				case "boolean-missing-value":
					h.agent.reply(id, configSnapshot(map[string]any{"id": "fast", "name": "Fast", "type": "boolean"}))
				case "boolean-null-value":
					h.agent.reply(id, configSnapshot(map[string]any{"id": "fast", "name": "Fast", "type": "boolean", "currentValue": nil}))
				case "boolean-wrong-value":
					h.agent.reply(id, configSnapshot(map[string]any{"id": "fast", "name": "Fast", "type": "boolean", "currentValue": "false"}))
				case "select-missing-value":
					h.agent.reply(id, configSnapshot(map[string]any{"id": "mode", "name": "Mode", "type": "select", "options": []any{}}))
				case "select-null-value":
					h.agent.reply(id, configSnapshot(map[string]any{"id": "mode", "name": "Mode", "type": "select", "currentValue": nil, "options": []any{}}))
				case "select-wrong-value":
					h.agent.reply(id, configSnapshot(map[string]any{"id": "mode", "name": "Mode", "type": "select", "currentValue": false, "options": []any{}}))
				case "select-missing-options":
					h.agent.reply(id, configSnapshot(selectWithoutChoices("select", "quick", false)))
				case "select-null-options":
					h.agent.reply(id, configSnapshot(selectWithoutChoices("select", "quick", true)))
				case "typeless-missing-options":
					h.agent.reply(id, configSnapshot(selectWithoutChoices("", "quick", false)))
				case "select-null-choice":
					h.agent.reply(id, configSnapshot(selectWithNullChoice("quick", false)))
				case "select-null-grouped-choice":
					h.agent.reply(id, configSnapshot(selectWithNullChoice("quick", true)))
				case "wrong-entry":
					h.agent.reply(id, configSnapshot(map[string]any{"id": "synthetic-adapter-payload", "name": "Payload", "currentValue": 3, "options": []any{}}))
				case "rejected":
					h.agent.replyError(id, acp.CodeInvalidParams, "synthetic-adapter-payload")
				case "populated":
					h.agent.reply(id, configSnapshot(modeOption("quick")))
				case "empty":
					h.agent.reply(id, map[string]any{"configOptions": []any{}})
				default:
					value, _ := params["value"].(string)
					if name, ok := strings.CutPrefix(value, "labels:"); ok {
						h.agent.reply(id, configSnapshot(optionsMissingLabels()[name]))
					}
				}
			}
			h.run()
			last := h.waitIdle()
			write := func(value string) string {
				if route == "direct option" {
					return h.write(configInput("mode", value))
				}
				return h.write(modeInput(value))
			}
			values := []string{"null", "missing", "null-list", "wrong-result", "wrong-list", "wrong-entry",
				"boolean-missing-value", "boolean-null-value", "boolean-wrong-value",
				"select-missing-value", "select-null-value", "select-wrong-value",
				"select-missing-options", "select-null-options", "typeless-missing-options",
				"select-null-choice", "select-null-grouped-choice"}
			for _, name := range slices.Sorted(maps.Keys(optionsMissingLabels())) {
				values = append(values, "labels:"+name)
			}
			for _, value := range append(values, "rejected") {
				accepted := h.waitAccepted(last+1, write(value))
				if accepted != last+1 {
					t.Fatalf("events after previous error = %v", kinds(h.events()[last+1:accepted]))
				}
				failed := h.waitKind(accepted+1, "bridge_error")
				if failed != accepted+1 {
					t.Fatalf("events before error for %s = %v", value, kinds(h.events()[accepted+1:failed]))
				}
				message := h.events()[failed].GetBridgeError()
				if value == "rejected" {
					if message.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED ||
						!strings.Contains(message.GetMessage(), "JSON-RPC error -32602") ||
						strings.Contains(message.GetMessage(), "synthetic-adapter-payload") {
						t.Fatalf("adapter rejection diagnostic = %v", message)
					}
				} else if message.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR ||
					message.GetMessage() != "agent: session/set_config_option requires a valid configOptions array" {
					t.Fatalf("malformed reply for %s: %v", value, message)
				}
				last = failed
			}

			accepted := h.waitAccepted(last+1, write("populated"))
			if accepted != last+1 {
				t.Fatalf("events after rejection = %v", kinds(h.events()[last+1:accepted]))
			}
			permission := sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
			changed := h.requireProjectedMode(accepted+1, "quick", 0, permission)
			if got := h.events()[changed-1].GetConfigOptions().GetOptions()[0].GetCurrentValueId(); got != "quick" {
				t.Fatalf("populated reply current option = %q, want quick", got)
			}

			accepted = h.waitAccepted(changed+1, write("empty"))
			cleared := h.waitKind(accepted+1, "config_options")
			if options := h.events()[cleared].GetConfigOptions().GetOptions(); len(options) != 0 {
				t.Fatalf("empty reply kept options: %v", options)
			}
			h.requireProjectedMode(cleared+1, "", 0, permission)
			h.checkLog()
		})
	}
}

// selectWithoutChoices returns a MODE option that would switch the mode to
// current but carries no options array: absent, or JSON null when nullOptions
// is set. An empty kind is the typeless default-select representation.
func selectWithoutChoices(kind, current string, nullOptions bool) map[string]any {
	option := map[string]any{"id": "mode", "name": "Mode", "category": "mode", "currentValue": current}
	if kind != "" {
		option["type"] = kind
	}
	if nullOptions {
		option["options"] = nil
	}
	return option
}

// optionsMissingLabels returns select options that each lack or null one
// required label field, directly or inside a group: the option name, and the
// value or name of a choice.
func optionsMissingLabels() map[string]map[string]any {
	option := func(mutate func(option map[string]any), choice map[string]any) map[string]any {
		out := map[string]any{
			"id": "mode", "name": "Mode", "category": "mode", "type": "select", "currentValue": "quick",
			"options": []any{map[string]any{"value": "quiet", "name": "Quiet"}, choice},
		}
		mutate(out)
		return out
	}
	none := func(map[string]any) {}
	grouped := func(choice map[string]any) map[string]any {
		return map[string]any{"group": "main", "name": "Main", "options": []any{choice}}
	}
	return map[string]map[string]any{
		"option without name":       option(func(o map[string]any) { delete(o, "name") }, map[string]any{"value": "quick", "name": "Quick"}),
		"option with null name":     option(func(o map[string]any) { o["name"] = nil }, map[string]any{"value": "quick", "name": "Quick"}),
		"option with numeric name":  option(func(o map[string]any) { o["name"] = 3 }, map[string]any{"value": "quick", "name": "Quick"}),
		"choice without name":       option(none, map[string]any{"value": "quick"}),
		"choice with null name":     option(none, map[string]any{"value": "quick", "name": nil}),
		"choice without value":      option(none, map[string]any{"name": "Quick"}),
		"choice with null value":    option(none, map[string]any{"value": nil, "name": "Quick"}),
		"grouped choice no name":    option(none, grouped(map[string]any{"value": "quick"})),
		"grouped choice null value": option(none, grouped(map[string]any{"value": nil, "name": "Quick"})),
	}
}

// optionsMissingLabelErrors returns, for each option of optionsMissingLabels,
// the diagnostic of the branch that rejects it. The choices are quiet at index
// 0 and the fixture choice at index 1, directly or in a group.
func optionsMissingLabelErrors() map[string]string {
	return map[string]string{
		"option without name":       "config option mode without name",
		"option with null name":     "config option mode without name",
		"option with numeric name":  "config option: json: cannot unmarshal number",
		"choice without name":       "config option mode values: choice 1 without name",
		"choice with null name":     "config option mode values: choice 1 without name",
		"choice without value":      "config option mode values: choice 1 without value",
		"choice with null value":    "config option mode values: choice 1 without value",
		"grouped choice no name":    "config option mode values: group 1: choice 0 without name",
		"grouped choice null value": "config option mode values: group 1: choice 0 without value",
	}
}

// selectWithNullChoice returns a MODE option with a valid choice and a JSON
// null choice, either directly or inside a group.
func selectWithNullChoice(current string, grouped bool) map[string]any {
	choices := []any{map[string]any{"value": "quiet", "name": "Quiet"}, nil}
	if grouped {
		choices = []any{map[string]any{"group": "main", "name": "Main", "options": choices}}
	}
	return map[string]any{
		"id": "mode", "name": "Mode", "category": "mode", "type": "select", "currentValue": current,
		"options": choices,
	}
}

func TestMalformedSelectUpdatesPreserveConfigAndMode(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.agent.withoutModes = true
	h.agent.modeOption = "quiet"
	h.run()
	idle := h.waitIdle()
	permission := sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	h.requireProjectedMode(0, "quiet", 0, permission)

	last := idle
	malformed := map[string]map[string]any{
		"select without options":          selectWithoutChoices("select", "quick", false),
		"select with null options":        selectWithoutChoices("select", "quick", true),
		"typeless select without options": selectWithoutChoices("", "quick", false),
		"null choice":                     selectWithNullChoice("quick", false),
		"null choice in a group":          selectWithNullChoice("quick", true),
	}
	// The diagnostic of the branch that rejects each option: the options are
	// valid in every other way, so the name check is not the one that fires.
	wantErrors := map[string]string{
		"select without options":          "config option mode values: select options array is required",
		"select with null options":        "config option mode values: select options array is required",
		"typeless select without options": "config option mode values: select options array is required",
		"null choice":                     "config option mode values: choice 1 must be an object",
		"null choice in a group":          "config option mode values: group 0: choice 1 must be an object",
	}
	maps.Copy(malformed, optionsMissingLabels())
	maps.Copy(wantErrors, optionsMissingLabelErrors())
	for name, option := range malformed {
		h.agent.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{option}})
		failed := h.waitKind(last+1, "bridge_error")
		if got := kinds(h.events()[last+1 : failed+1]); !slices.Equal(got, []string{"bridge_error"}) {
			t.Fatalf("%s: events after the update = %v, want only bridge_error", name, got)
		}
		if got := h.events()[failed].GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("%s: error kind = %s, want ACP_PROTOCOL_ERROR", name, got)
		}
		want, ok := wantErrors[name]
		if !ok {
			t.Fatalf("%s: no expected diagnostic", name)
		}
		if got := h.events()[failed].GetBridgeError().GetMessage(); !strings.Contains(got, want) {
			t.Fatalf("%s: error message = %q, want it to contain %q", name, got, want)
		}
		last = failed
	}

	// A later valid update with a grouped choice list applies and projects its mode.
	grouped := modeOption("quick")
	grouped["options"] = []any{map[string]any{"group": "main", "name": "Main", "options": grouped["options"]}}
	h.agent.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{grouped}})
	config := h.waitKind(last+1, "config_options")
	if got := h.events()[config].GetConfigOptions().GetOptions()[0]; got.GetCurrentValueId() != "quick" || len(got.GetValues()) != 2 {
		t.Fatalf("grouped option after valid update = %v", got)
	}
	h.requireProjectedMode(config+1, "quick", 0, permission)
	h.checkLog()
}

func TestSessionNewMissingLabelsKeepModeProjection(t *testing.T) {
	t.Parallel()

	for name, option := range optionsMissingLabels() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.agent.sessionConfigOptions = []map[string]any{option}
			h.run()
			h.waitIdle()
			failed := h.waitKind(0, "bridge_error")
			if got := h.events()[failed].GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
				t.Fatalf("error kind = %s, want ACP_PROTOCOL_ERROR", got)
			}
			want, ok := optionsMissingLabelErrors()[name]
			if !ok {
				t.Fatalf("no expected diagnostic for %s", name)
			}
			if got := h.events()[failed].GetBridgeError().GetMessage(); !strings.Contains(got, want) {
				t.Fatalf("error message = %q, want it to contain %q", got, want)
			}
			for i, event := range h.events() {
				if event.GetConfigOptions() != nil {
					t.Fatalf("event %d is config_options after a malformed session/new snapshot", i)
				}
			}
			// The session modes still project, and the session reaches IDLE.
			h.requireProjectedMode(0, "default", 3, sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE)
			h.checkLog()
		})
	}
}

func TestDedicatedModeFallbackPreservesEffectiveMode(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.agent.modeOption = "quiet"
	h.agent.fallbackModes = map[string]string{"plan": "bypassPermissions"}
	h.run()
	idle := h.waitIdle()
	permission := sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	// The bridge publishes the advertised dedicated mode before the start
	// permission mode switches the agent to the auto-approve mode.
	advertised := h.requireProjectedMode(0, "default", 3, permission)
	h.requireProjectedMode(advertised+1, "bypassPermissions", 3, permission)

	accepted := h.waitAccepted(idle+1, h.write(modeInput("plan")))
	fallback := h.requireProjectedMode(accepted+1, "bypassPermissions", 3, permission)
	accepted = h.waitAccepted(fallback+1, h.write(modeInput("default")))
	if accepted != fallback+1 {
		t.Fatalf("events after confirmed fallback = %v", kinds(h.events()[fallback+1:accepted]))
	}
	ordinary := h.requireProjectedMode(accepted+1, "default", 3, permission)

	h.agent.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{modeOption("quick")}})
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "barrier"}})
	barrier := h.waitKind(ordinary+1, "agent_message_chunk")
	if got := kinds(h.events()[ordinary+1 : barrier]); !slices.Equal(got, []string{"config_options"}) {
		t.Fatalf("events for a config update with dedicated modes = %v, want only config_options", got)
	}
	h.checkLog()
}

type gatedConfigReply struct {
	agent.Agent
	received chan<- struct{}
	release  <-chan struct{}
}

func (g gatedConfigReply) SetConfigOption(ctx context.Context, id string, value any) ([]json.RawMessage, acp.Sequence, error) {
	options, sequence, err := g.Agent.SetConfigOption(ctx, id, value)
	close(g.received)
	select {
	case <-g.release:
		return options, sequence, err
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
}

func TestConfigSnapshotsFollowACPArrivalOrder(t *testing.T) {
	t.Parallel()

	for _, order := range []string{"reply then update", "update then reply", "reply only"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.agent.withoutModes = true
			h.agent.modeOption = "initial"
			update := func() {
				h.agent.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{modeOption("update")}})
			}
			h.agent.configReply = func(id json.RawMessage, _ map[string]any) {
				if order == "update then reply" {
					update()
				}
				h.agent.reply(id, configSnapshot(modeOption("reply")))
			}
			received := make(chan struct{})
			release := make(chan struct{})
			startAgent := h.cfg.StartAgent
			h.cfg.StartAgent = func(ctx context.Context, launch Launch) (agent.Agent, error) {
				a, err := startAgent(ctx, launch)
				return gatedConfigReply{Agent: a, received: received, release: release}, err
			}

			h.run()
			idle := h.waitIdle()
			accepted := h.waitAccepted(idle+1, h.write(modeInput("requested")))
			select {
			case <-received:
			case <-time.After(5 * time.Second):
				t.Fatal("the ACP caller did not receive the reply")
			}
			if order == "reply then update" {
				update()
			}
			if order != "reply only" {
				h.requireProjectedMode(accepted+1, "update", 0, sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE)
			}
			close(release)

			barrier := h.waitAccepted(accepted+1, h.write(prompt("barrier")))
			var options, modes []string
			for _, event := range h.events()[accepted+1 : barrier] {
				if config := event.GetConfigOptions(); config != nil {
					options = append(options, config.GetOptions()[0].GetCurrentValueId())
				}
				if mode := event.GetModeChanged(); mode != nil {
					modes = append(modes, mode.GetCurrentModeId())
				}
			}
			want := []string{"reply"}
			switch order {
			case "reply then update":
				want = []string{"update"}
			case "update then reply":
				want = []string{"update", "reply"}
			}
			if !slices.Equal(options, want) || !slices.Equal(modes, want) {
				t.Fatalf("snapshots = %v, projected modes = %v, want %v", options, modes, want)
			}
			h.checkLog()
		})
	}
}

// exchangeConfigOption sends one session/set_config_option request to the fake
// and returns the reply line. When no reply arrives within bound, it ends the
// fake, which closes both pipes and unblocks the exchange, and returns after
// the exchange goroutine ends.
func exchangeConfigOption(f *fakeAgent, lines *bufio.Scanner, id int, params map[string]any, bound time.Duration) ([]byte, error) {
	request, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": "session/set_config_option", "params": params,
	})
	if err != nil {
		return nil, err
	}
	var line []byte
	done := make(chan error, 1)
	go func() {
		if _, err := f.Stdin().Write(append(request, '\n')); err != nil {
			done <- fmt.Errorf("write request %d: %w", id, err)
			return
		}
		if !lines.Scan() {
			done <- fmt.Errorf("no reply to request %d: %v", id, lines.Err())
			return
		}
		line = slices.Clone(lines.Bytes())
		done <- nil
	}()
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case err := <-done:
		return line, err
	case <-timer.C:
		f.exit(-1, "terminated")
		<-done
		return nil, fmt.Errorf("no reply to request %d within %s", id, bound)
	}
}

// TestFakeAgentFastOptionBoundsMissingReply covers the exchange bound: a live
// fake that withholds a reply fails that request and exits.
func TestFakeAgentFastOptionBoundsMissingReply(t *testing.T) {
	t.Parallel()

	f := newFakeAgent(t)
	f.holdMethod = "session/set_config_option"
	f.methodHeld = make(chan struct{})
	lines := bufio.NewScanner(f.Stdout())
	_, err := exchangeConfigOption(f, lines, 7, map[string]any{"configId": "fast", "value": true, "type": "boolean"}, time.Second)
	if want := "no reply to request 7 within 1s"; err == nil || err.Error() != want {
		t.Fatalf("exchange error = %v, want %q", err, want)
	}
	select {
	case <-f.methodHeld:
	default:
		t.Fatal("the fake did not receive the request")
	}
	select {
	case <-f.exited:
	default:
		t.Fatal("the fake is still running")
	}
}

// TestFakeAgentFastOptionStoresOnlyValidValues covers the fixture itself: a
// rejected fast setter must leave the speed that the next snapshot shows.
func TestFakeAgentFastOptionStoresOnlyValidValues(t *testing.T) {
	t.Parallel()

	f := newFakeAgent(t)
	lines := bufio.NewScanner(f.Stdout())
	call := func(id int, params map[string]any) (errMessage string, fast any) {
		t.Helper()
		line, err := exchangeConfigOption(f, lines, id, params, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Error  *struct{ Message string } `json:"error"`
			Result struct {
				ConfigOptions []map[string]any `json:"configOptions"`
			} `json:"result"`
		}
		if err := json.Unmarshal(line, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.Error != nil {
			errMessage = reply.Error.Message
		}
		for _, option := range reply.Result.ConfigOptions {
			if option["id"] == "fast" {
				fast = option["currentValue"]
			}
		}
		return errMessage, fast
	}
	set := func(id int, value any, typ string) (string, any) {
		return call(id, map[string]any{"configId": "fast", "value": value, "type": typ})
	}

	if msg, fast := set(1, true, "boolean"); msg != "" || fast != true {
		t.Fatalf("valid setter: error %q, fast %v, want no error and true", msg, fast)
	}
	if msg, _ := set(2, "false", "boolean"); msg != "invalid value" {
		t.Fatalf("non-boolean value: error %q, want invalid value", msg)
	}
	if msg, _ := set(3, false, "select"); msg != "invalid value" {
		t.Fatalf("wrong type: error %q, want invalid value", msg)
	}
	// An unrelated valid setter returns a snapshot that shows the speed.
	if msg, fast := call(4, map[string]any{"configId": "model", "value": "opus"}); msg != "" || fast != true {
		t.Fatalf("speed after rejected setters: error %q, fast %v, want true", msg, fast)
	}
	if msg, fast := set(5, false, "boolean"); msg != "" || fast != false {
		t.Fatalf("valid clearing setter: error %q, fast %v, want no error and false", msg, fast)
	}
}

// configModeCalls returns the session/set_config_option requests that name
// the MODE option.
func configModeCalls(h *harness) []map[string]any {
	_, _, _, setOptions, _ := h.agent.snapshot()
	return slices.DeleteFunc(setOptions, func(params map[string]any) bool { return params["configId"] != "mode" })
}

// TestModeRoutingFollowsAdvertisement covers an agent that advertises
// dedicated session modes and a MODE option with disjoint ids: a dedicated id
// uses session/set_mode, an id of the option alone uses
// session/set_config_option, and an unadvertised id keeps the rejection of
// the dedicated path.
func TestModeRoutingFollowsAdvertisement(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.agent.modeOption = "quiet"
	h.agent.configReply = func(id json.RawMessage, params map[string]any) {
		value, _ := params["value"].(string)
		h.agent.reply(id, configSnapshot(modeOption(value)))
	}
	h.run()
	idle := h.waitIdle()
	permission := sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE

	// An id of the option alone reaches session/set_config_option, and the
	// dedicated modes keep the mode projection.
	accepted := h.waitAccepted(idle+1, h.write(modeInput("quick")))
	config := h.waitKind(accepted+1, "config_options")
	if got := h.events()[config].GetConfigOptions().GetOptions()[0].GetCurrentValueId(); got != "quick" {
		t.Fatalf("mode option after set = %q, want quick", got)
	}
	calls := configModeCalls(h)
	if len(calls) != 1 || calls[0]["value"] != "quick" {
		t.Fatalf("mode option calls = %v, want one call with quick", calls)
	}
	if _, _, setModes, _, _ := h.agent.snapshot(); !slices.Equal(setModes, []string{"bypassPermissions"}) {
		t.Fatalf("set_mode calls after an option id = %v, want only the start switch", setModes)
	}

	// A dedicated id keeps session/set_mode.
	accepted = h.waitAccepted(config+1, h.write(modeInput("plan")))
	h.requireProjectedMode(accepted+1, "plan", 3, permission)
	if _, _, setModes, _, _ := h.agent.snapshot(); !slices.Equal(setModes, []string{"bypassPermissions", "plan"}) {
		t.Fatalf("set_mode calls = %v, want the start switch and plan", setModes)
	}
	if calls := configModeCalls(h); len(calls) != 1 {
		t.Fatalf("mode option calls after a dedicated id = %v, want the earlier one only", calls)
	}

	// An unadvertised id is rejected by the dedicated path, and the option
	// is not called.
	last := h.waitKind(accepted+1, "mode_changed")
	accepted = h.waitAccepted(last+1, h.write(modeInput("unknown")))
	failed := h.waitKind(accepted+1, "bridge_error")
	if kind := h.events()[failed].GetBridgeError().GetKind(); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED {
		t.Fatalf("unadvertised id error = %s, want OPTION_REJECTED", kind)
	}
	if _, _, setModes, _, _ := h.agent.snapshot(); !slices.Equal(setModes, []string{"bypassPermissions", "plan", "unknown"}) {
		t.Fatalf("set_mode calls = %v, want the unadvertised id sent to session/set_mode", setModes)
	}
	if calls := configModeCalls(h); len(calls) != 1 {
		t.Fatalf("mode option calls after an unadvertised id = %v, want the earlier one only", calls)
	}
	h.checkLog()
}

// TestPermissionModeUsesConfigOnlyVendorMode covers a vendor mode that the
// agent advertises only as a MODE option value while it offers other
// dedicated modes: the permission switch must call the option for it and
// session/set_mode for the dedicated one.
func TestPermissionModeUsesConfigOnlyVendorMode(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.agent.modes = []string{"default", "plan"}
	h.agent.currentMode = "plan"
	h.agent.modeOption = "quiet"
	h.agent.modeValues = []string{"quiet", "bypassPermissions"}
	h.agent.configReply = func(id json.RawMessage, params map[string]any) {
		value, _ := params["value"].(string)
		h.agent.reply(id, configSnapshot(modeOptionWith(value, "quiet", "bypassPermissions")))
	}
	h.run()
	idle := h.waitIdle()

	// The start switch to the auto-approve mode uses the option.
	calls := configModeCalls(h)
	if len(calls) != 1 || calls[0]["value"] != "bypassPermissions" {
		t.Fatalf("mode option calls at start = %v, want bypassPermissions", calls)
	}
	if _, _, setModes, _, _ := h.agent.snapshot(); len(setModes) != 0 {
		t.Fatalf("set_mode calls at start = %v, want none", setModes)
	}

	// The ask mode is dedicated.
	accepted := h.waitAccepted(idle+1, h.write(permissionInput(sandcrewv1.PermissionMode_PERMISSION_MODE_ASK)))
	h.requireProjectedMode(accepted+1, "default", 2, sandcrewv1.PermissionMode_PERMISSION_MODE_ASK)
	if _, _, setModes, _, _ := h.agent.snapshot(); !slices.Equal(setModes, []string{"default"}) {
		t.Fatalf("set_mode calls for ask = %v, want default", setModes)
	}

	// Back to auto-approve uses the option again.
	last := len(h.events())
	h.waitAccepted(last, h.write(permissionInput(sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE)))
	h.requireProjectedMode(last, "default", 2, sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE)
	if calls := configModeCalls(h); len(calls) != 2 || calls[1]["value"] != "bypassPermissions" {
		t.Fatalf("mode option calls = %v, want a second bypassPermissions call", calls)
	}
	if _, _, setModes, _, _ := h.agent.snapshot(); !slices.Equal(setModes, []string{"default"}) {
		t.Fatalf("set_mode calls = %v, want only default", setModes)
	}
	h.checkLog()
}

func permissionInput(mode sandcrewv1.PermissionMode) *sandcrewv1.BridgeInput {
	return &sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetMode{SetMode: &sandcrewv1.SetModeInput{
		Target: &sandcrewv1.SetModeInput_PermissionMode{PermissionMode: mode},
	}}}
}

// TestBooleanModeOptionUsesACPBoolean covers an agent whose MODE option is a
// boolean and that offers no dedicated modes: both choices sent as modes use
// the typed ACP boolean of the direct option path.
func TestBooleanModeOptionUsesACPBoolean(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.agent.withoutModes = true
	h.agent.booleanMode = true
	h.agent.configReply = func(id json.RawMessage, params map[string]any) {
		value, _ := params["value"].(bool)
		h.agent.reply(id, configSnapshot(booleanModeOption(value)))
	}
	h.run()
	last := h.waitIdle()
	for _, value := range []string{"true", "false"} {
		for _, route := range []struct {
			name  string
			input *sandcrewv1.BridgeInput
		}{{"direct", configInput("mode", value)}, {"mode", modeInput(value)}} {
			before := len(configModeCalls(h))
			accepted := h.waitAccepted(last+1, h.write(route.input))
			last = h.waitKind(accepted+1, "config_options")
			calls := configModeCalls(h)
			if len(calls) != before+1 {
				t.Fatalf("%s %s: mode option calls = %v, want one more", route.name, value, calls)
			}
			call := calls[before]
			if call["type"] != "boolean" || call["value"] != (value == "true") {
				t.Fatalf("%s %s: set_config_option params = %v, want type boolean and a JSON boolean", route.name, value, call)
			}
		}
	}
	h.checkLog()
}
