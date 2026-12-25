// SPDX-License-Identifier: Apache-2.0

// Package skills holds the agent skill that the command prints and installs.
package skills

import _ "embed"

// Name is the directory name of the skill.
const Name = "delino-gateway"

// Gateway is the SKILL.md for an agent that operates a gateway.
//
//go:embed delino-gateway/SKILL.md
var Gateway string
