// SPDX-License-Identifier: FSL-1.1-ALv2

package sje

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

func named(value string) bool {
	return len(value) <= 256 && strings.TrimSpace(value) != "" && !strings.ContainsRune(value, 0)
}

// Validate checks a single operation from either the manager or SJE. A
// payload has exactly one field. The executor binds credentials, the owner,
// the organization and the runner profile separately.
func Validate(step Step) error {
	if step.Ordinal < 1 || step.Ordinal > 1024 || step.Parent < 0 || step.Parent >= step.Ordinal {
		return errors.New("invalid step ordinal or parent")
	}
	if !named(step.Name) || step.Group != "" && !named(step.Group) || step.Retries < 0 || step.Retries > 10 {
		return errors.New("invalid step name, group or retry count")
	}
	var payload map[string]json.RawMessage
	if len(step.Payload) > 256<<10 || !utf8.Valid(step.Payload) || json.Unmarshal(step.Payload, &payload) != nil || len(payload) != 1 {
		return errors.New("invalid or oversized step payload")
	}
	switch step.Kind {
	case "command":
		var args []*string
		if json.Unmarshal(payload["command"], &args) != nil || len(args) == 0 {
			return errors.New("expected a command argument list")
		}
		for i, arg := range args {
			if arg == nil || i == 0 && strings.TrimSpace(*arg) == "" || strings.ContainsRune(*arg, 0) {
				return errors.New("invalid command argument")
			}
		}
	case "approval", "agent":
		var prompt string
		if json.Unmarshal(payload["prompt"], &prompt) != nil || strings.TrimSpace(prompt) == "" || strings.ContainsRune(prompt, 0) {
			return errors.New("expected a prompt")
		}
	case "event":
		var event string
		if json.Unmarshal(payload["event"], &event) != nil || !named(event) {
			return errors.New("invalid event name")
		}
	case "sleep":
		var ms *int64
		if json.Unmarshal(payload["ms"], &ms) != nil || ms == nil || *ms < 0 || *ms > 365*24*3600*1000 {
			return errors.New("invalid sleep duration")
		}
	default:
		return errors.New("unknown workflow operation")
	}
	return nil
}
