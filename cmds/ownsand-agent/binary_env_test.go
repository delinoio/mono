// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"strings"
)

// agentEnvPrefix starts the name of every environment variable of the agent.
const agentEnvPrefix = "OWNSAND_AGENT_"

// withoutAgentEnv returns env without any OWNSAND_AGENT_* entry, so that a
// subprocess of a test sees only the fixture values and never a setting
// inherited from the caller's shell. Other entries (PATH, HOME, ...) stay.
func withoutAgentEnv(env []string) []string {
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		if strings.HasPrefix(entry, agentEnvPrefix) {
			continue
		}
		kept = append(kept, entry)
	}
	return kept
}

// guestLogLevelEnv is the variable that supplies the default log level of
// the guest helper. The process runtime starts the helper with the
// environment of the agent, so a level in the caller's shell reaches it.
const guestLogLevelEnv = "OWNSAND_GUEST_LOG_LEVEL"

// withKnownGuestLogLevel returns env with OWNSAND_GUEST_LOG_LEVEL set to
// info and any inherited value removed. The helper exits before it listens
// when the level is invalid, which would stop the fixtures of the process
// runtime before the sandbox and restart checks they exist for. The helper
// still validates its level; only the fixtures supply a known one.
func withKnownGuestLogLevel(env []string) []string {
	kept := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, guestLogLevelEnv+"=") {
			continue
		}
		kept = append(kept, entry)
	}
	return append(kept, guestLogLevelEnv+"=info")
}

// guestGrowDiskEnv is the variable that makes the guest helper grow its
// system disk at start. It is set to 1 only inside guest images. The process
// runtime starts the helper with the environment of the agent, so a value of 1
// in the caller's shell would reach the helper that runs on the host.
const guestGrowDiskEnv = "OWNSAND_GUEST_GROW_DISK"

// withGuestGrowDiskDisabled returns env with OWNSAND_GUEST_GROW_DISK set to 0
// and any inherited value removed. The helper enables disk growth only for the
// value 1, so the fixtures never run the guest system-disk growth path on the
// host, whatever the caller exported.
func withGuestGrowDiskDisabled(env []string) []string {
	kept := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, guestGrowDiskEnv+"=") {
			continue
		}
		kept = append(kept, entry)
	}
	return append(kept, guestGrowDiskEnv+"=0")
}
