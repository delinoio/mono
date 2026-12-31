// SPDX-License-Identifier: FSL-1.1-ALv2

package analytics

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestCapture(t *testing.T) {
	t.Parallel()
	ch := make(chan map[string]any, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Method != "POST" || r.URL.Path != "/i/v0/e/" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid capture")
		}
		ch <- body
	}))
	defer srv.Close()
	c := Client{Host: srv.URL}
	p := Properties{Vendor: 1, GuestOS: 2, PermissionMode: 2, Kind: 1, Scope: 2}
	if err := c.Capture(t.Context(), "user", "org", SessionCreated, p); err != nil || len(ch) != 0 {
		t.Fatal("disabled")
	}
	c.APIKey = "project"
	for _, event := range []Event{SessionCreated, MessageSent, TurnCancelled, ModeChanged, SessionResumed, SessionDeleted, SessionRestarted, CredentialRegistered} {
		if err := c.Capture(t.Context(), "user", "org", event, p); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"$groups": map[string]any{"organization": "org"}}
		switch event {
		case SessionCreated:
			want["vendor"] = "CLAUDE_CODE"
			want["guest_os"] = "MACOS"
		case ModeChanged:
			want["permission_mode"] = "ASK"
		case CredentialRegistered:
			want["kind"] = "API_KEY"
			want["scope"] = "USER"
		}
		got := <-ch
		if len(got) != 4 || got["api_key"] != "project" || got["distinct_id"] != "user" || got["event"] != string(event) || !reflect.DeepEqual(got["properties"], want) {
			t.Error(event, got)
		}
	}
	if c.Capture(t.Context(), "user", "org", "prompt", p) == nil || len(ch) != 0 {
		t.Fatal("unexpected capture")
	}
}
