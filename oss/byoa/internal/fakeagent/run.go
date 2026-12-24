// SPDX-License-Identifier: Apache-2.0

package fakeagent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/delinoio/mono/oss/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// Result is a completed run. Events has one short text for each event.
type Result struct {
	Events  []string
	Outcome byoav1.RunOutcome
	Err     error
}

// Code returns the error code of the run.
func (r Result) Code() byoav1.ErrorCode {
	if r.Err == nil {
		return byoav1.ErrorCode_ERROR_CODE_UNSPECIFIED
	}
	return agent.ProtoError(r.Err).GetCode()
}

// Expect compares the events.
func (r Result) Expect(t *testing.T, want ...string) {
	t.Helper()
	if got, want := strings.Join(r.Events, "\n"), strings.Join(want, "\n"); got != want {
		t.Errorf("events:\n%s\nwant:\n%s", got, want)
	}
}

// Execute runs a driver. onEvent gets each text and returns the option that
// answers a permission request, or an empty string for no answer.
func Execute(ctx context.Context, driver agent.Driver, request agent.RunRequest, onEvent func(text string) string) Result {
	var result Result
	var answering sync.WaitGroup
	var execution *agent.Execution
	execution = agent.NewExecution(driver, request, func(event *byoav1.RunEvent) {
		text := describe(event)
		result.Events = append(result.Events, text)
		if onEvent == nil {
			return
		}
		option := onEvent(text)
		if permission := event.GetPermissionRequest(); permission != nil && option != "" {
			answering.Go(func() { _ = execution.Answer(permission.GetPermissionRequestId(), option) })
		}
	})
	result.Outcome, result.Err = execution.Run(ctx)
	answering.Wait()
	return result
}

func describe(event *byoav1.RunEvent) string {
	switch value := event.GetEvent().(type) {
	case *byoav1.RunEvent_Started:
		return fmt.Sprintf("started %s %s", value.Started.GetSessionId(), value.Started.GetModel())
	case *byoav1.RunEvent_MessageChunk:
		return fmt.Sprintf("message %s %q", value.MessageChunk.GetTextId(), value.MessageChunk.GetText())
	case *byoav1.RunEvent_ReasoningChunk:
		return fmt.Sprintf("reasoning %s %q", value.ReasoningChunk.GetTextId(), value.ReasoningChunk.GetText())
	case *byoav1.RunEvent_ToolCall:
		return "tool " + describeCall(value.ToolCall)
	case *byoav1.RunEvent_PermissionRequest:
		text := "permission " + describeCall(value.PermissionRequest.GetToolCall())
		if reason := value.PermissionRequest.GetReason(); reason != "" {
			text += " reason=" + reason
		}
		for _, option := range value.PermissionRequest.GetOptions() {
			text += fmt.Sprintf(" [%s:%s:%s]", option.GetOptionId(),
				strings.TrimPrefix(option.GetKind().String(), "PERMISSION_OPTION_KIND_"), option.GetLabel())
		}
		return text
	case *byoav1.RunEvent_PermissionResolved:
		return "resolved " + value.PermissionResolved.GetOptionId()
	default:
		return "unknown"
	}
}

func describeCall(call *byoav1.ToolCall) string {
	text := fmt.Sprintf("%s %s %s %q", call.GetToolCallId(),
		strings.TrimPrefix(call.GetKind().String(), "TOOL_KIND_"),
		strings.TrimPrefix(call.GetStatus().String(), "TOOL_CALL_STATUS_"), call.GetTitle())
	if len(call.GetPaths()) > 0 {
		text += " paths=" + strings.Join(call.GetPaths(), ",")
	}
	for _, diff := range call.GetDiffs() {
		text += fmt.Sprintf(" diff=%q", diff.GetUnifiedDiff())
	}
	if call.GetOutput() != "" {
		text += fmt.Sprintf(" output=%q", call.GetOutput())
	}
	return text
}
