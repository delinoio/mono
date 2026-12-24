// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// names holds the command-line name of each agent.
var names = map[byoav1.Agent]string{
	byoav1.Agent_AGENT_CODEX:       "codex",
	byoav1.Agent_AGENT_CLAUDE_CODE: "claude-code",
	byoav1.Agent_AGENT_GROK:        "grok",
	byoav1.Agent_AGENT_OPENCODE:    "opencode",
}

// Name returns the command-line name of an agent.
func Name(id byoav1.Agent) string {
	if name, ok := names[id]; ok {
		return name
	}
	return "unknown"
}

// ParseName returns the agent with the command-line name.
func ParseName(name string) (byoav1.Agent, error) {
	valid := make([]string, 0, len(names))
	for _, id := range Known() {
		if names[id] == name {
			return id, nil
		}
		valid = append(valid, names[id])
	}
	return byoav1.Agent_AGENT_UNSPECIFIED, fmt.Errorf("unknown agent %q; use one of %s", name, strings.Join(valid, ", "))
}

// Known returns every agent in the order of the protocol.
func Known() []byoav1.Agent {
	known := slices.Collect(maps.Keys(names))
	slices.Sort(known)
	return known
}
