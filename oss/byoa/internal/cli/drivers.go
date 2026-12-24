// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/agent/acp"
	"github.com/delinoio/mono/oss/byoa/agent/claudecode"
	"github.com/delinoio/mono/oss/byoa/agent/codex"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// Drivers returns the driver of each enabled agent in the order of the
// protocol.
func Drivers(options DriverOptions) []agent.Driver {
	drivers := []agent.Driver{
		codex.New(codex.Options{Path: options.Paths[byoav1.Agent_AGENT_CODEX], Logger: options.Logger}),
	}
	// Off by default until Anthropic confirms that the use is permitted.
	if options.Enabled[byoav1.Agent_AGENT_CLAUDE_CODE] {
		drivers = append(drivers, claudecode.New(claudecode.Options{Path: options.Paths[byoav1.Agent_AGENT_CLAUDE_CODE], Logger: options.Logger}))
	}
	return append(drivers,
		acp.NewGrok(acp.Options{Path: options.Paths[byoav1.Agent_AGENT_GROK], Logger: options.Logger}),
		acp.NewOpenCode(acp.Options{Path: options.Paths[byoav1.Agent_AGENT_OPENCODE], Logger: options.Logger}),
	)
}
