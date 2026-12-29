// SPDX-License-Identifier: Apache-2.0

// Package agent runs installed coding agents. It defines
// the Driver interface that each agent implements, and Execution, which turns
// the reports of a driver into the ordered events of the BYOA protocol.
//
// The package is public, so that other Go programs can use the drivers. The
// owning contract is docs/cmds-byoa-foundation.md.
package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Version is the version of byoa that the drivers report to the agents. The
// release build of the command sets it.
var Version = "0.0.0-dev"

// Driver controls one agent. Its methods are safe for concurrent use.
type Driver interface {
	// Agent names the agent of the driver.
	Agent() byoav1.Agent
	// Status reads the current state. It never fails: a state that the driver
	// cannot read is part of the result. An idle agent process is replaced
	// first, because an agent can keep an old login in memory.
	Status(ctx context.Context) *byoav1.AgentStatus
	// Login completes a login. It calls progress each time the user has a new
	// step to do. The caller runs one login at a time.
	Login(ctx context.Context, method byoav1.LoginMethod, progress func(*byoav1.LoginProgress)) error
	// Logout logs the agent out for every program that uses it.
	Logout(ctx context.Context) error
	// Run completes one turn and reports it to sink. When ctx ends, Run stops
	// the turn before it returns. RUN_OUTCOME_REJECTED means that the agent
	// cancelled the turn although the caller did not, as an agent can do after
	// a rejected action. Execution checks that the user rejected an action.
	Run(ctx context.Context, request RunRequest, sink Sink) (byoav1.RunOutcome, error)
	// Close stops the processes of the driver and waits for their end. No
	// other method may run or start afterwards.
	Close()
}

// RunRequest is one turn. The caller checked the policy before.
type RunRequest struct {
	Prompt string
	// Directory is an absolute path without symbolic links.
	Directory string
	// AutoApprove lets the agent act without a permission request. A request
	// that the agent sends anyway is answered by Execution.
	AutoApprove bool
	// AllowCodexPersistentRules lets an interactive Codex approval save a
	// command prefix in the user's rules for future sessions and projects.
	AllowCodexPersistentRules bool
	// SessionID continues a session. Empty starts a new one.
	SessionID string
	// Model is empty for the default model of the agent.
	Model string
}

// Sink receives the reports of a run in their order. Its methods do not block
// on the user, so a driver can call them from its read loop.
type Sink interface {
	// Started is the first report of a run that reached the agent.
	Started(sessionID, model string)
	// Message and Reasoning append text to the text with this ID.
	Message(textID, text string)
	Reasoning(textID, text string)
	// ToolCall replaces the state of a tool call. The sink keeps the value.
	ToolCall(call *byoav1.ToolCall)
	// Permission reports a permission request. The sink assigns the
	// permission_request_id and calls answer exactly once with the selected
	// option ID, or with an empty string when the request closed without an
	// answer. It can call answer before Permission returns. The returned
	// function closes the request when the agent withdraws it.
	Permission(request *byoav1.PermissionRequest, answer func(optionID string)) (withdraw func())
}

// Error is a failure with a stable code.
type Error struct {
	Code byoav1.ErrorCode
	// Message is a diagnostic text without credentials, prompts or agent output.
	Message string
	// RetryTime is zero when it is unknown.
	RetryTime time.Time
}

func (e *Error) Error() string { return e.Message }

// Errorf returns an Error. The arguments must follow the rule of
// Error.Message.
func Errorf(code byoav1.ErrorCode, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// ProtoError converts an error to its protocol message. An error that is not
// an Error is a defect of byoa or a cancellation, and its text stays private.
func ProtoError(err error) *byoav1.Error {
	var known *Error
	switch {
	case errors.As(err, &known):
		result := &byoav1.Error{Code: known.Code, Message: known.Message}
		if !known.RetryTime.IsZero() {
			result.RetryTime = timestamppb.New(known.RetryTime)
		}
		return result
	case errors.Is(err, context.Canceled):
		return &byoav1.Error{Code: byoav1.ErrorCode_ERROR_CODE_CANCELLED, Message: "the request was cancelled"}
	default:
		return &byoav1.Error{Code: byoav1.ErrorCode_ERROR_CODE_INTERNAL, Message: "internal error"}
	}
}
