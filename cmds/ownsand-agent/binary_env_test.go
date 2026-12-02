// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"slices"
	"strings"
	"testing"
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

func TestWithKnownGuestLogLevel(t *testing.T) {
	in := []string{
		"PATH=/usr/bin",
		"OWNSAND_GUEST_LOG_LEVEL=verbose",
		"OWNSAND_GUEST_LOG_LEVEL_OTHER=kept",
		"HOME=/home/test",
	}
	original := slices.Clone(in)
	got := withKnownGuestLogLevel(in)
	want := []string{"PATH=/usr/bin", "OWNSAND_GUEST_LOG_LEVEL_OTHER=kept", "HOME=/home/test", "OWNSAND_GUEST_LOG_LEVEL=info"}
	if !slices.Equal(got, want) {
		t.Fatalf("withKnownGuestLogLevel = %v, want %v", got, want)
	}
	if !slices.Equal(in, original) {
		t.Fatalf("input after withKnownGuestLogLevel = %v, want %v", in, original)
	}
	if got := withKnownGuestLogLevel(nil); !slices.Equal(got, []string{"OWNSAND_GUEST_LOG_LEVEL=info"}) {
		t.Fatalf("withKnownGuestLogLevel(nil) = %v", got)
	}
}

func TestWithoutAgentEnv(t *testing.T) {
	in := []string{
		"PATH=/usr/bin",
		"OWNSAND_AGENT_LOG_LEVEL=invalid-fixture-level",
		"OWNSAND_AGENT_API_URL=http://127.0.0.1:1",
		"HOME=/home/test",
		"OWNSAND_AGENT_STATE_DIR=",
		"OWNSAND_OTHER=kept",
	}
	original := slices.Clone(in)
	got := withoutAgentEnv(in)
	want := []string{"PATH=/usr/bin", "HOME=/home/test", "OWNSAND_OTHER=kept"}
	if !slices.Equal(got, want) {
		t.Fatalf("withoutAgentEnv = %v, want %v", got, want)
	}
	if !slices.Equal(in, original) {
		t.Fatalf("input after withoutAgentEnv = %v, want %v", in, original)
	}
}
