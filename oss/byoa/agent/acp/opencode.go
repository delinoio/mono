// SPDX-License-Identifier: Apache-2.0

package acp

import (
	"context"
	"encoding/json"
	"os"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// configVariable holds a configuration that OpenCode applies after the files
// of the user and of the project.
const configVariable = "OPENCODE_CONFIG_CONTENT"

// NewOpenCode returns the driver for OpenCode.
func NewOpenCode(options Options) *Driver {
	return newDriver(profile{
		agent:          byoav1.Agent_AGENT_OPENCODE,
		command:        "opencode",
		args:           []string{"acp"},
		homeDirs:       []string{".opencode/bin"},
		minimumVersion: "2.6.7",
		askEnv:         func() []string { return []string{configVariable + "=" + askConfig(os.Getenv(configVariable))} },
		account: func(_ context.Context, _ *client, status *byoav1.AgentStatus) error {
			status.LoginState = byoav1.LoginState_LOGIN_STATE_MANAGED_BY_AGENT
			return nil
		},
	}, options)
}

// askActions are the actions that change something or leave the working
// directory. OpenCode allows them by default. The pattern `*_*` covers the
// tools of MCP servers, whose names are `<server>_<tool>`. The other actions
// keep the rules of the user, because a rule here would replace a denial.
var askActions = []string{"edit", "shell", "execute", "webfetch", "websearch", "external_directory", "*_*"}

// askConfig adds rules that ask for permission to a configuration. OpenCode
// uses the last rule that matches. It applies the rules of an agent after the
// general rules, so the default agent also gets them.
func askConfig(existing string) string {
	config := map[string]any{}
	if existing != "" && json.Unmarshal([]byte(existing), &config) != nil {
		// A configuration with comments is valid for OpenCode. Asking is more
		// important than the other settings in it.
		config = map[string]any{}
	}
	appendRules(config)
	agents, _ := config["agents"].(map[string]any)
	if agents == nil {
		agents = map[string]any{}
	}
	build, _ := agents["build"].(map[string]any)
	if build == nil {
		build = map[string]any{}
	}
	appendRules(build)
	agents["build"] = build
	config["agents"] = agents
	encoded, err := json.Marshal(config)
	if err != nil {
		panic(err) // only values that json decoded
	}
	return string(encoded)
}

func appendRules(target map[string]any) {
	rules, _ := target["permissions"].([]any)
	for _, action := range askActions {
		rules = append(rules, map[string]any{"action": action, "resource": "*", "effect": "ask"})
	}
	target["permissions"] = rules
}
