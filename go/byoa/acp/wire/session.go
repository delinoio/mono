// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// SessionStart holds both replies of a new session. Sequence places the
// session state relative to updates that arrived during startup.
type SessionStart struct {
	Initialized InitializeResponse
	Session     NewSessionResponse
	Sequence    Sequence
}

// StartSession initializes a fresh connection, optionally authenticates
// with an advertised method, and creates a session without client tools.
func (c *Conn) StartSession(ctx context.Context, client Implementation, authMethodID, cwd string) (SessionStart, error) {
	return c.StartSessionWithMeta(ctx, client, authMethodID, cwd, nil)
}

// StartSessionWithMeta is StartSession with optional adapter metadata on
// session/new. No metadata is sent during initialization or authentication.
func (c *Conn) StartSessionWithMeta(ctx context.Context, client Implementation, authMethodID, cwd string, meta map[string]any) (SessionStart, error) {
	var start SessionStart
	init := InitializeRequest{ProtocolVersion: ProtocolVersion, ClientInfo: &client}
	if err := c.Call(ctx, MethodInitialize, init, &start.Initialized); err != nil {
		return SessionStart{}, fmt.Errorf("agent: initialize: %w", err)
	}
	if start.Initialized.ProtocolVersion != ProtocolVersion {
		return SessionStart{}, fmt.Errorf("agent: initialize: unsupported ACP protocol version %d", start.Initialized.ProtocolVersion)
	}
	if authMethodID != "" {
		if !slices.ContainsFunc(start.Initialized.AuthMethods, func(method AuthMethod) bool { return method.ID == authMethodID }) {
			return SessionStart{}, fmt.Errorf("agent: the agent does not offer the %s authentication method", authMethodID)
		}
		if err := c.Call(ctx, MethodAuthenticate, AuthenticateRequest{MethodID: authMethodID}, nil); err != nil {
			return SessionStart{}, fmt.Errorf("agent: authenticate: %w", err)
		}
	}
	request := struct {
		NewSessionRequest
		Meta map[string]any `json:"_meta,omitempty"`
	}{NewSessionRequest: NewSessionRequest{CWD: cwd, MCPServers: []any{}}, Meta: meta}
	sequence, err := c.CallWithSequence(ctx, MethodSessionNew, request, &start.Session)
	if err != nil {
		return SessionStart{}, fmt.Errorf("agent: session/new: %w", err)
	}
	if start.Session.SessionID == "" {
		return SessionStart{}, errors.New("agent: session/new returned no session ID")
	}
	start.Sequence = sequence
	return start, nil
}

// Prompt reports write completion through sent before it returns the stop
// reason. The caller can use sent to order a cancellation after the prompt.
func (c *Conn) Prompt(ctx context.Context, request PromptRequest, sent func(bool)) (string, error) {
	var resp PromptResponse
	if err := c.CallSent(ctx, MethodSessionPrompt, request, &resp, sent); err != nil {
		return "", err
	}
	if resp.StopReason == "" {
		return "", errors.New("agent: session/prompt result has no stop reason")
	}
	return resp.StopReason, nil
}

// ErrMalformedConfigOptionsReply means the reply did not confirm an option list.
var ErrMalformedConfigOptionsReply = errors.New("agent: session/set_config_option requires a valid configOptions array")

// SetConfigOption returns the complete option list and its position in the stream.
func (c *Conn) SetConfigOption(ctx context.Context, sessionID, configID string, value any) ([]json.RawMessage, Sequence, error) {
	req := SetConfigOptionRequest{SessionID: sessionID, ConfigID: configID, Value: value}
	if _, ok := value.(bool); ok {
		req.Type = "boolean"
	}
	var raw json.RawMessage
	sequence, err := c.CallWithSequence(ctx, MethodSessionSetConfig, req, &raw)
	if err != nil {
		return nil, 0, err
	}
	var resp SetConfigOptionResponse
	if err := json.Unmarshal(raw, &resp); err != nil || resp.ConfigOptions == nil {
		return nil, 0, ErrMalformedConfigOptionsReply
	}
	return resp.ConfigOptions, sequence, nil
}
