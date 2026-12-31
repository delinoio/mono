// SPDX-License-Identifier: FSL-1.1-ALv2

// Package engine creates SandFlow runs and applies owner interventions to
// the execution state shared with the Rust worker.
package engine

import (
	"encoding/json"
	"time"
)

type Mode string

const (
	ModeTypeScript Mode = "typescript"
	ModeGoal       Mode = "goal"
)

type Definition struct {
	Mode            Mode
	Source          string
	Constraints     string
	AllowDelegation bool
}

type Kind string

const (
	KindManager          Kind = "manager"
	KindScript           Kind = "script"
	KindAgent            Kind = "agent"
	KindCommand          Kind = "command"
	KindApproval         Kind = "approval"
	KindSleep            Kind = "sleep"
	KindEvent            Kind = "event"
	KindSandboxProvision Kind = "sandbox_provision"
	KindSandboxExec      Kind = "sandbox_exec"
	KindSandboxReadFile  Kind = "sandbox_read_file"
	KindSandboxWriteFile Kind = "sandbox_write_file"
	KindSandboxSnapshot  Kind = "sandbox_snapshot"
	KindSandboxPause     Kind = "sandbox_pause"
	KindSandboxResume    Kind = "sandbox_resume"
	KindSandboxRelease   Kind = "sandbox_release"
	KindDevicesList      Kind = "devices_list"
	KindCrewSend         Kind = "crew_send"
)

type Action string

const (
	ActionRetry   Action = "retry"
	ActionApprove Action = "approve"
	ActionReject  Action = "reject"
	ActionEvent   Action = "event"
	ActionCancel  Action = "cancel"
	ActionResolve Action = "resolve"
)

type Status string

const (
	StatusRunning   Status = "running"
	StatusWaiting   Status = "waiting"
	StatusPaused    Status = "paused"
	StatusSucceeded Status = "succeeded"
	StatusCancelled Status = "cancelled"
)

// Run is the complete state saved by the worker. The public RPC returns
// only the owner's execution history, never the private poll state.
type Run struct {
	ID, WorkflowID       string
	Definition           Definition
	Input                json.RawMessage `json:",omitempty"`
	Memory               string
	Status               Status
	Steps                []Step
	CreatedAt, UpdatedAt time.Time
	WakeAt               *time.Time
	Output               json.RawMessage `json:",omitempty"`
	Error                string
	// ManagerState belongs to this run and is never copied to a new one.
	ManagerSessionID string
	ManagerState     json.RawMessage `json:",omitempty"`
}

type Step struct {
	ID, Name, ParentID, GroupID string
	Kind                        Kind
	Status                      Status
	Payload                     json.RawMessage `json:",omitempty"`
	Attempts                    []Attempt
	Result                      json.RawMessage `json:",omitempty"`
	Error                       string
	WakeAt                      *time.Time

	// Replay identity is the invocation's ordinal, independent of its
	// display name, UUID, and the number of failed attempts.
	Ordinal int
	Parent  int
	Group   string
	Retries int
	// Gate marks an engine-generated owner approval. A workflow approval
	// cannot stand in for one.
	Gate bool
}

type Attempt struct {
	ID, DeviceID, SessionID, Error string
	Manual                         bool
	StartedAt                      time.Time
	EndedAt                        *time.Time
	Output                         json.RawMessage `json:",omitempty"`
	State                          json.RawMessage `json:",omitempty"`
}
