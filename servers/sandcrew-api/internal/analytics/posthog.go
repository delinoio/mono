// SPDX-License-Identifier: FSL-1.1-ALv2

// Package analytics captures only approved SandCrew event metadata.
package analytics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

type Event string

const (
	SessionCreated       Event = "session_created"
	MessageSent          Event = "message_sent"
	TurnCancelled        Event = "turn_cancelled"
	ModeChanged          Event = "mode_changed"
	SessionResumed       Event = "session_resumed"
	SessionDeleted       Event = "session_deleted"
	SessionRestarted     Event = "session_restarted_from_transcript"
	CredentialRegistered Event = "credential_registered"
)

type Properties struct {
	Vendor         pb.AgentVendor
	GuestOS        pb.GuestOs
	PermissionMode pb.PermissionMode
	Kind           pb.VendorCredentialKind
	Scope          pb.CredentialScope
}
type Client struct {
	Host, APIKey string
}

var httpClient = http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (c Client) Capture(ctx context.Context, user, org string, event Event, p Properties) error {
	if c.APIKey == "" {
		return nil
	}
	props := map[string]any{"$groups": map[string]string{"organization": org}}
	switch event {
	case SessionCreated:
		props["vendor"] = strings.TrimPrefix(pb.AgentVendor_name[int32(p.Vendor)], "AGENT_VENDOR_")
		props["guest_os"] = strings.TrimPrefix(pb.GuestOs_name[int32(p.GuestOS)], "GUEST_OS_")
	case ModeChanged:
		props["permission_mode"] = strings.TrimPrefix(pb.PermissionMode_name[int32(p.PermissionMode)], "PERMISSION_MODE_")
	case CredentialRegistered:
		props["kind"] = strings.TrimPrefix(pb.VendorCredentialKind_name[int32(p.Kind)], "VENDOR_CREDENTIAL_KIND_")
		props["scope"] = strings.TrimPrefix(pb.CredentialScope_name[int32(p.Scope)], "CREDENTIAL_SCOPE_")
	case MessageSent, TurnCancelled, SessionResumed, SessionDeleted, SessionRestarted:
	default:
		return errors.New("unsupported analytics event")
	}
	for _, value := range props {
		if v, ok := value.(string); ok && (v == "" || v == "UNSPECIFIED") {
			return errors.New("invalid analytics property")
		}
	}
	body, err := json.Marshal(map[string]any{"api_key": c.APIKey, "event": event, "distinct_id": user, "properties": props})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(c.Host, "/")+"/i/v0/e/", bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid PostHog request")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := httpClient.Do(req)
	if err != nil {
		return errors.New("PostHog capture failed")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return errors.New("PostHog capture rejected")
	}
	return nil
}
