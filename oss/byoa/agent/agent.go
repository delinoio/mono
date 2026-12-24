// SPDX-License-Identifier: Apache-2.0

// Package agent defines the interface between BYOA and one coding agent. A
// driver implements Driver for one vendor program and converts the vendor
// messages to the types of the package delino.byoa.v1. The owning contract is
// docs/cmds-byoa-foundation.md.
package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// Driver controls the installation of one agent. The methods are safe for
// concurrent use.
type Driver interface {
	// Agent returns the agent of the driver.
	Agent() byoav1.Agent
	// Status reads the installation and login state. A problem is part of the
	// status, so Status returns no error.
	Status(ctx context.Context) *byoav1.AgentStatus
	// Login runs one login until the vendor confirms or rejects it. The end of
	// ctx cancels the login. The driver calls progress in order.
	Login(ctx context.Context, method byoav1.LoginMethod, progress func(*byoav1.LoginProgress)) error
	// Logout removes the login of the installation.
	Logout(ctx context.Context) error
	// Run runs one turn and returns after the agent ended it. The end of ctx
	// cancels the turn. The driver then stops only this turn, and it stops the
	// agent process when the agent does not end the turn in CancelTimeout.
	Run(ctx context.Context, request RunRequest, sink Sink) (byoav1.RunOutcome, error)
	// Close stops the agent processes of the driver. Active calls end with an
	// error.
	Close()
}

// CancelTimeout is the time that an agent has to end a cancelled turn.
const CancelTimeout = 10 * time.Second

// RunRequest is one turn. The engine checked the policy of the host
// application before it calls a driver.
type RunRequest struct {
	Prompt string
	// WorkingDirectory is absolute and has no symbolic links.
	WorkingDirectory string
	// SessionID continues a session. Empty starts a new session.
	SessionID string
	// Model is empty for the default of the agent.
	Model string
	// AutoApprove is true when the sink allows each permission request without
	// the user. A driver must send the requests to the sink in both cases.
	AutoApprove bool
}

// Sink receives the events of one run. A driver calls Started first and uses
// the sink only until Run returns. The methods are safe for concurrent use,
// and they can block while the client reads slowly.
type Sink interface {
	// Started reports the session. When it returns an error, the driver must
	// not send the prompt and returns the error.
	Started(sessionID, model string) error
	// Message and Reasoning append a part of a text.
	Message(textID, text string)
	Reasoning(textID, text string)
	// ToolCall reports the complete state of a tool call.
	ToolCall(call *byoav1.ToolCall)
	// Permission waits for the decision about a permission request. It returns
	// false when the request closed without an answer, also at the end of ctx.
	// The driver then rejects the action.
	Permission(ctx context.Context, request *byoav1.PermissionRequest) (optionID string, answered bool)
}

// Error is a failure with a stable code for the client.
type Error struct {
	Code byoav1.ErrorCode
	// Message is a diagnostic text without credentials, prompts, paths or agent
	// output.
	Message string
	// RetryTime is zero when it is unknown.
	RetryTime time.Time
}

func (e *Error) Error() string { return e.Message }

// Errorf returns an Error with a formatted message.
func Errorf(code byoav1.ErrorCode, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// AsError converts err to an Error. An error without a code is a defect, and
// its text can hold data of the agent, so AsError replaces it.
func AsError(err error) *Error {
	var known *Error
	switch {
	case errors.As(err, &known):
		return known
	case errors.Is(err, context.Canceled):
		return &Error{Code: byoav1.ErrorCode_ERROR_CODE_CANCELLED, Message: "the request was cancelled"}
	default:
		return &Error{Code: byoav1.ErrorCode_ERROR_CODE_INTERNAL, Message: "internal error"}
	}
}
