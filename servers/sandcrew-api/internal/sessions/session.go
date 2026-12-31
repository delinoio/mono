// SPDX-License-Identifier: FSL-1.1-ALv2

// Package sessions owns the session state machine: creation, the mapping of
// SandRun states, pause and resume, input, the bridge start and the end.
package sessions

import (
	"encoding/json"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

// Session is one row of the table sessions.
type Session struct {
	DelegateClientID                       string
	ID, OrganizationID, OwnerUserID, Label string
	Vendor                                 pb.AgentVendor
	RunnerProfileID                        string
	ExecutorKind                           pb.ExecutorKind
	SandboxOwned                           bool
	SandboxSpecJSON                        json.RawMessage
	OutputSchemaJSON                       string
	FallbackVendors                        []pb.AgentVendor
	GuestOS                                pb.GuestOs
	// DevSessionID is the executor handle, either a SandRun dev session ID or an OwnSand sandbox ID.
	DevSessionID, WorkspacePath string
	DevState                    sandrunv1.RequestState
	// DevCleanup is true until SandRun deleted the dev session of a session
	// that SandCrew ended.
	DevCleanup         bool
	State              pb.SessionState
	EndReason          *pb.SessionEndReason
	PermissionMode     pb.PermissionMode
	CredentialID       string
	UserGeneration     int64
	PreviousSessionID  *string
	ClientRequestID    string
	RequestFingerprint []byte
	BridgeVersion      *string
	ProtocolMajor      *int32
	ProtocolMinor      *int32
	AgentVersion       *string
	LastSequence       uint64
	LogEndOffset       int64
	BridgeExecID       *string
	StdoutOffset       int64
	CreatedAt          time.Time
	StartedAt          *time.Time
	PausedAt           *time.Time
	ScheduledDeletion  *time.Time
	EndedAt            *time.Time
	WaitingSince       *time.Time
	Agent              *pb.AgentInfo
	Runtime            Runtime
}

// Option is one requested configuration option value.
type Option struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

// Choices are the agent mode and the configuration option values that a new
// bridge process applies at its start.
type Choices struct {
	Mode    string   `json:"mode,omitempty"`
	Options []Option `json:"options,omitempty"`
}

// Permission is one permission request that the bridge did not settle yet.
type Permission struct {
	Options []string `json:"options,omitempty"`
	// Answer is the input ID of the accepted answer.
	Answer string `json:"answer,omitempty"`
}

// Runtime is the bookkeeping of the state machine. It holds identifiers and
// flags only, never prompt text or agent output.
type Runtime struct {
	MembershipID   string `json:"membership_id,omitempty"`
	OriginClientID string `json:"origin_client_id,omitempty"`
	// SandRun may omit the device once its dev session ends.
	OwnSandDeviceID string `json:"ownsand_device_id,omitempty"`

	// A restart from a transcript uses the original choices.
	StartPermission pb.PermissionMode `json:"start_permission,omitempty"`
	StartMode       string            `json:"start_mode,omitempty"`
	StartOptions    []Option          `json:"start_options,omitempty"`
	// Latest are the effective choices after a change in a started agent. They
	// replace the choices of the creation when the bridge starts again.
	Latest *Choices `json:"latest,omitempty"`

	// DevRevision counts the changes of the SandRun view, so that the result of
	// an older read never replaces a newer one.
	DevRevision int64 `json:"dev_revision,omitempty"`
	Offline     bool  `json:"offline,omitempty"`
	// Stale asks the worker for a read, because a call had an unknown outcome.
	Stale bool `json:"stale,omitempty"`

	Activity pb.AgentActivity `json:"activity,omitempty"`
	// OpenTurns counts the accepted prompts whose turn did not end yet.
	OpenTurns int `json:"open_turns,omitempty"`
	// TurnStarted is true after the bridge accepted the first prompt.
	TurnStarted bool `json:"turn_started,omitempty"`
	// TurnNotice is true from the end of a turn until its notification.
	TurnNotice  bool                  `json:"turn_notice,omitempty"`
	Permissions map[string]Permission `json:"permissions,omitempty"`

	PauseRequested bool `json:"pause_requested,omitempty"`
	// ResumeAfterPause is true when an input arrived during the pause.
	ResumeAfterPause  bool       `json:"resume_after_pause,omitempty"`
	ResumeWaitExpired bool       `json:"resume_wait_expired,omitempty"`
	ResumeQueuedAt    *time.Time `json:"resume_queued_at,omitempty"`
	// CatchingUp is true after a resume until the collector is attached again.
	CatchingUp bool `json:"catching_up,omitempty"`

	// BridgeStarted is true after SandRun reported the current bridge exec.
	BridgeStarted bool `json:"bridge_started,omitempty"`
	// AcceptedPermissionMode is set only from a settled control-plane input.
	AcceptedPermissionMode *PermissionModeChange `json:"accepted_permission_mode,omitempty"`
	// StdoutPartial is true when the stdout offset can be inside a line, which
	// happens only at the start of the retained output after a truncation.
	StdoutPartial bool `json:"stdout_partial,omitempty"`
	FirstEvent    bool `json:"first_event,omitempty"`
}

type PermissionModeChange struct {
	InputID string            `json:"input_id"`
	Mode    pb.PermissionMode `json:"mode"`
}

// Choices returns what start.json gives to the next bridge process.
func (r *Runtime) Choices() Choices {
	if r.Latest != nil {
		return *r.Latest
	}
	return Choices{Mode: r.StartMode, Options: r.StartOptions}
}

// Ended reports whether the session is in its terminal state.
func (s *Session) Ended() bool { return s.State == pb.SessionState_SESSION_STATE_ENDED }

// BridgeRan reports whether a bridge process ever reported hello.
func (s *Session) BridgeRan() bool { return s.ProtocolMajor != nil }

// SupportedBridge requires authenticated approval inputs in every session.
func SupportedBridge(major, minor uint32) bool {
	return major == 1 && minor >= pb.BridgeControlMinor
}

// UnsupportedBridge also covers a session loaded after its hello was stored.
func (s *Session) UnsupportedBridge() bool {
	return s.BridgeRan() && (s.ProtocolMinor == nil || *s.ProtocolMinor < 0 || !SupportedBridge(uint32(*s.ProtocolMajor), uint32(*s.ProtocolMinor)))
}

// Pausing reports whether SandCrew or the owner asked for a pause that did
// not complete yet.
func (s *Session) Pausing() bool {
	return s.DevState == sandrunv1.RequestState_REQUEST_STATE_PAUSING ||
		s.Runtime.PauseRequested && s.DevState == sandrunv1.RequestState_REQUEST_STATE_RUNNING
}

// Dev names the dev session with its owner as the acting user.
func (s *Session) Dev() sandrun.Dev {
	return sandrun.Dev{User: s.OwnerUserID, OrganizationID: s.OrganizationID, ID: s.DevSessionID}
}

// derive returns the state that the SandRun state, the bridge and the pending
// inputs give.
func (s *Session) derive(pending int) pb.SessionState {
	if s.EndReason != nil {
		return pb.SessionState_SESSION_STATE_ENDED
	}
	var state pb.SessionState
	switch s.DevState {
	case sandrunv1.RequestState_REQUEST_STATE_QUEUED:
		return pb.SessionState_SESSION_STATE_QUEUED
	case sandrunv1.RequestState_REQUEST_STATE_PAUSING:
		state = pb.SessionState_SESSION_STATE_PAUSING
	case sandrunv1.RequestState_REQUEST_STATE_PAUSED:
		state = pb.SessionState_SESSION_STATE_PAUSED
	case sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED:
		state = pb.SessionState_SESSION_STATE_RESUME_QUEUED
	case sandrunv1.RequestState_REQUEST_STATE_RESUMING:
		state = pb.SessionState_SESSION_STATE_RESUMING
	case sandrunv1.RequestState_REQUEST_STATE_RUNNING:
		switch {
		case !s.BridgeRan():
			return pb.SessionState_SESSION_STATE_STARTING
		case s.Runtime.PauseRequested:
			state = pb.SessionState_SESSION_STATE_PAUSING
		case s.Runtime.CatchingUp:
			state = pb.SessionState_SESSION_STATE_RESUMING
		case pending == 0 && (s.Runtime.Activity == pb.AgentActivity_AGENT_ACTIVITY_IDLE ||
			s.Runtime.Activity == pb.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION):
			state = pb.SessionState_SESSION_STATE_WAITING_FOR_INPUT
		default:
			state = pb.SessionState_SESSION_STATE_RUNNING
		}
	default:
		return pb.SessionState_SESSION_STATE_STARTING
	}
	if s.Runtime.Offline {
		return pb.SessionState_SESSION_STATE_DISCONNECTED
	}
	return state
}

// Proto returns the public message for the viewer. Only the owner gets the
// owner-only fields.
func (s *Session) Proto(viewer string) *pb.Session {
	p := &pb.Session{
		SessionId: s.ID, OrganizationId: s.OrganizationID, OwnerUserId: s.OwnerUserID, Label: s.Label, Vendor: s.Vendor,
		ExecutorKind: s.ExecutorKind, SandboxOwned: s.SandboxOwned, RunnerProfileId: s.RunnerProfileID, GuestOs: s.GuestOS, State: s.State, PermissionMode: s.PermissionMode,
		CreatedAt: timestamppb.New(s.CreatedAt), StartedAt: prototime.TimestampPtr(s.StartedAt), PausedAt: prototime.TimestampPtr(s.PausedAt), EndedAt: prototime.TimestampPtr(s.EndedAt),
	}
	if s.EndReason != nil {
		p.EndReason = *s.EndReason
	}
	if s.PreviousSessionID != nil {
		p.PreviousSessionId = *s.PreviousSessionID
	}
	if !s.Ended() && s.DevState == sandrunv1.RequestState_REQUEST_STATE_PAUSED {
		p.ScheduledDeletionTime = prototime.TimestampPtr(s.ScheduledDeletion)
		p.ResumeWaitExpired = s.Runtime.ResumeWaitExpired
	}
	if viewer == s.OwnerUserID {
		if s.ExecutorKind == direct || s.ExecutorKind == attach {
			p.OwnsandSandboxId = s.DevSessionID
		}
		p.OutputSchemaJson = s.OutputSchemaJSON
		p.FallbackVendors = s.FallbackVendors
		p.Agent = s.Agent
		p.OwnsandDeviceId = s.Runtime.OwnSandDeviceID
	}
	return p
}

const columns = `delegate_client_id,session_id::text,organization_id::text,owner_user_id,label,vendor,coalesce(runner_profile_id::text,''),guest_os,coalesce(dev_session_id,ownsand_sandbox_id)::text,
 workspace_path,dev_state,dev_cleanup,state,end_reason,permission_mode,vendor_credential_id::text,user_generation,previous_session_id::text,
 client_request_id::text,request_fingerprint,bridge_version,protocol_major,protocol_minor,agent_version,last_sequence,log_end_offset,
 bridge_exec_id::text,stdout_offset,created_at,started_at,paused_at,scheduled_deletion_at,ended_at,waiting_since,agent_options,runtime,executor_kind,sandbox_owned,sandbox_spec_json,output_schema_json,fallback_vendors`

type scanner interface{ Scan(...any) error }

func scan(row scanner) (*Session, error) {
	s := &Session{}
	var agent, runtime []byte
	if err := row.Scan(&s.DelegateClientID, &s.ID, &s.OrganizationID, &s.OwnerUserID, &s.Label, &s.Vendor, &s.RunnerProfileID, &s.GuestOS, &s.DevSessionID,
		&s.WorkspacePath, &s.DevState, &s.DevCleanup, &s.State, &s.EndReason, &s.PermissionMode, &s.CredentialID, &s.UserGeneration, &s.PreviousSessionID,
		&s.ClientRequestID, &s.RequestFingerprint, &s.BridgeVersion, &s.ProtocolMajor, &s.ProtocolMinor, &s.AgentVersion, &s.LastSequence, &s.LogEndOffset,
		&s.BridgeExecID, &s.StdoutOffset, &s.CreatedAt, &s.StartedAt, &s.PausedAt, &s.ScheduledDeletion, &s.EndedAt, &s.WaitingSince, &agent, &runtime, &s.ExecutorKind, &s.SandboxOwned, &s.SandboxSpecJSON, &s.OutputSchemaJSON, &s.FallbackVendors); err != nil {
		return nil, err
	}
	if agent != nil {
		s.Agent = new(pb.AgentInfo)
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(agent, s.Agent); err != nil {
			return nil, err
		}
	}
	return s, json.Unmarshal(runtime, &s.Runtime)
}

func enumName(name, prefix string) string { return strings.TrimPrefix(name, prefix) }
