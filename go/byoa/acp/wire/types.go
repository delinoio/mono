// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"bytes"
	"encoding/json"
	"errors"
)

// ProtocolVersion is the ACP major version that the client speaks.
const ProtocolVersion = 1

// ACP method names.
const (
	MethodInitialize        = "initialize"
	MethodAuthenticate      = "authenticate"
	MethodSessionNew        = "session/new"
	MethodSessionPrompt     = "session/prompt"
	MethodSessionCancel     = "session/cancel"
	MethodSessionSetMode    = "session/set_mode"
	MethodSessionSetConfig  = "session/set_config_option"
	MethodSessionUpdate     = "session/update"
	MethodRequestPermission = "session/request_permission"
)

// InitializeRequest is the params of `initialize`.
type InitializeRequest struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities"`
	ClientInfo         *Implementation    `json:"clientInfo,omitempty"`
}

// ClientCapabilities: the client offers no file system or terminal
// capability, so the agent uses its own tools in the sandbox.
type ClientCapabilities struct {
	FS       FileSystemCapability `json:"fs"`
	Terminal bool                 `json:"terminal"`
}

// FileSystemCapability is the client file system capability.
type FileSystemCapability struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

// Implementation names a client or an agent.
type Implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

// InitializeResponse is the result of `initialize`.
type InitializeResponse struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AuthMethods       []AuthMethod      `json:"authMethods"`
	AgentInfo         *Implementation   `json:"agentInfo"`
}

// AgentCapabilities are the optional capabilities of the agent.
type AgentCapabilities struct {
	LoadSession         bool                `json:"loadSession"`
	SessionCapabilities SessionCapabilities `json:"sessionCapabilities"`
}

// SessionCapabilities: a present object marks a supported method.
type SessionCapabilities struct {
	Resume json.RawMessage `json:"resume,omitempty"`
}

// SupportsResume reports whether the agent advertises `session/resume`.
func (c SessionCapabilities) SupportsResume() bool {
	// Only an object marks a supported method; null, booleans, strings,
	// numbers and arrays are malformed advertisements. A raw message is
	// valid JSON here, so the first non-space byte identifies its kind.
	trimmed := bytes.TrimSpace(c.Resume)
	return len(trimmed) > 0 && trimmed[0] == '{'
}

// AuthMethod is an authentication method of the agent.
type AuthMethod struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AuthenticateRequest is the params of `authenticate`.
type AuthenticateRequest struct {
	MethodID string `json:"methodId"`
}

// NewSessionRequest is the params of `session/new`.
type NewSessionRequest struct {
	CWD        string `json:"cwd"`
	MCPServers []any  `json:"mcpServers"`
}

// NewSessionResponse is the result of `session/new`.
type NewSessionResponse struct {
	SessionID     string            `json:"sessionId"`
	Modes         *SessionModeState `json:"modes"`
	ConfigOptions []json.RawMessage `json:"configOptions"`
}

// SessionModeState is the mode state of a session. ACP requires both fields
// of a present state. A field that is absent or null decodes to nil, while an
// explicit empty string or array does not; see HasRequiredFields.
type SessionModeState struct {
	CurrentModeID  *string       `json:"currentModeId"`
	AvailableModes []SessionMode `json:"availableModes"`
}

// HasRequiredFields reports whether the agent sent both required fields.
func (s SessionModeState) HasRequiredFields() bool {
	return s.CurrentModeID != nil && s.AvailableModes != nil
}

// ValidModes returns the advertised modes that carry both required fields,
// in order, and the number of modes that it dropped. A mode whose id or name
// is absent or null is not a usable choice; an explicit empty string is a
// value of its field and stays.
func (s SessionModeState) ValidModes() (modes []Mode, dropped int) {
	modes = make([]Mode, 0, len(s.AvailableModes))
	for _, mode := range s.AvailableModes {
		if mode.ID == nil || mode.Name == nil {
			dropped++
			continue
		}
		modes = append(modes, Mode{ID: *mode.ID, Name: *mode.Name, Description: mode.Description})
	}
	return modes, dropped
}

// SessionMode is one mode as the agent advertises it. ACP requires id and
// name; a field that is absent or null decodes to nil, while an explicit
// empty string does not. SessionModeState.ValidModes yields the usable ones.
type SessionMode struct {
	ID          *string `json:"id"`
	Name        *string `json:"name"`
	Description string  `json:"description,omitempty"`
}

// Mode is an advertised session mode that carries both required fields.
type Mode struct {
	ID          string
	Name        string
	Description string
}

// ContentBlock is an ACP content block that the client sends.
type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// PromptRequest is the params of `session/prompt`.
type PromptRequest struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

// TextPrompt builds one turn with a single text block.
func TextPrompt(sessionID, text string) PromptRequest {
	return PromptRequest{SessionID: sessionID, Prompt: []ContentBlock{{Type: "text", Text: text}}}
}

// PromptResponse is the result of `session/prompt`.
type PromptResponse struct {
	StopReason string `json:"stopReason"`
}

// CancelNotification is the params of `session/cancel`.
type CancelNotification struct {
	SessionID string `json:"sessionId"`
}

// SetModeRequest is the params of `session/set_mode`.
type SetModeRequest struct {
	SessionID string `json:"sessionId"`
	ModeID    string `json:"modeId"`
}

// SetConfigOptionRequest is the params of `session/set_config_option`.
// Value is a value ID for a select option. For a boolean option, Type is
// "boolean" and Value a JSON boolean.
type SetConfigOptionRequest struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Type      string `json:"type,omitempty"`
	Value     any    `json:"value"`
}

// SetConfigOptionResponse is the result of `session/set_config_option`.
type SetConfigOptionResponse struct {
	ConfigOptions []json.RawMessage `json:"configOptions"`
}

// SessionNotification is the params of `session/update`.
type SessionNotification struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

// RequestPermissionRequest is the params of `session/request_permission`.
type RequestPermissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  json.RawMessage    `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

// PermissionOption is one answer of a permission request.
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// errMalformedPermissionOption is the decoding error of a permission option
// that lacks a required field. It never repeats agent content.
var errMalformedPermissionOption = errors.New("acp: permission option without a string optionId, name or kind")

// UnmarshalJSON decodes a permission option and fails when `optionId`, `name`
// or `kind` is absent, null or not a string. ACP requires all three, and a Go
// string cannot tell an absent member from an explicit empty string, so
// without this check a malformed option would reach the console as a blank
// button or an automatic answer without an `optionId`. An explicit empty
// string stays a value; an unrecognized kind string is kept for the caller to
// map.
func (o *PermissionOption) UnmarshalJSON(data []byte) error {
	var fields struct {
		OptionID *string `json:"optionId"`
		Name     *string `json:"name"`
		Kind     *string `json:"kind"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields.OptionID == nil || fields.Name == nil || fields.Kind == nil {
		return errMalformedPermissionOption
	}
	*o = PermissionOption{OptionID: *fields.OptionID, Name: *fields.Name, Kind: *fields.Kind}
	return nil
}

// Permission option kinds.
const (
	PermissionAllowOnce    = "allow_once"
	PermissionAllowAlways  = "allow_always"
	PermissionRejectOnce   = "reject_once"
	PermissionRejectAlways = "reject_always"
)

// RequestPermissionResponse is the result of `session/request_permission`.
type RequestPermissionResponse struct {
	Outcome PermissionOutcome `json:"outcome"`
}

// PermissionOutcome is "selected" with an option ID or "cancelled".
type PermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

// MarshalJSON includes optionId for a selected outcome even when the ID is empty.
func (o PermissionOutcome) MarshalJSON() ([]byte, error) {
	var optionID *string
	if o.Outcome == OutcomeSelected {
		optionID = &o.OptionID
	}
	return json.Marshal(struct {
		Outcome  string  `json:"outcome"`
		OptionID *string `json:"optionId,omitempty"`
	}{Outcome: o.Outcome, OptionID: optionID})
}

// Permission outcomes.
const (
	OutcomeSelected  = "selected"
	OutcomeCancelled = "cancelled"
)
