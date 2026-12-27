// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway/config"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
)

// largeState holds records whose tags make an archive larger than the Connect
// limit of other management actions.
func largeState(t *testing.T, ws string, records, tagSize int) map[string]metering.Record {
	t.Helper()
	usage := map[string]metering.Record{}
	tag := strings.Repeat("a", tagSize)
	for range records {
		id := newID()
		usage[id] = metering.Record{ID: id, Workspace: ws, At: time.Now().UTC(), Tags: map[string]string{"blob": tag}}
	}
	return usage
}

func TestLargeArchiveRestoreOverConnect(t *testing.T) {
	t.Parallel()
	g, owner := newInstallation(t)
	ctx := t.Context()
	source := owner.Workspace
	var destination string
	if err := g.db.Update(ctx, func(s *state) error {
		team := s.Identity.Workspaces[source].Team
		if _, err := s.Identity.Execute(owner.Actor, "workspace.create", json.RawMessage(`{"Name":"empty","Team":"`+team+`"}`), time.Now().UTC()); err != nil {
			return err
		}
		for id := range s.Identity.Workspaces {
			if id != source {
				destination = id
			}
		}
		if s.Usage.Records == nil {
			s.Usage.Records = map[string]map[string]metering.Record{}
		}
		s.Usage.Records[source] = largeState(t, source, 200, 100<<10)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, handler := g.managementHandler()
	server := httptest.NewServer(handler)
	defer server.Close()
	client := gatewayv1connect.NewManagementServiceClient(server.Client(), server.URL, connect.WithProtoJSON())
	call := func(token, ws, action string, input any) (string, error) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req := connect.NewRequest(&v1.ExecuteRequest{Action: action, Workspace: ws, InputJson: string(raw)})
		if token != "" {
			req.Header().Set("Authorization", "Bearer "+token)
		}
		res, err := client.Execute(ctx, req)
		if err != nil {
			return "", err
		}
		return res.Msg.ResultJson, nil
	}
	refused := func(err error, code connect.Code, name, text string) {
		t.Helper()
		var e *connect.Error
		if !errors.As(err, &e) || e.Code() != code || e.Message() != name || len(e.Details()) != 1 {
			t.Fatalf("got %v, want %s %s", err, code, name)
		}
		v, err := e.Details()[0].Value()
		if detail, ok := v.(*v1.Failure); err != nil || !ok || !strings.Contains(detail.Message, text) || detail.RequestId == "" {
			t.Fatalf("got detail %v, want %q", v, text)
		}
	}
	snapshot := func() string {
		t.Helper()
		var out []byte
		if err := g.db.View(ctx, func(s *state) error {
			var err error
			out, err = json.Marshal([]any{s.Spaces, s.Usage.Records, s.Identity.Bindings, s.Audit})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return string(out)
	}

	created, err := call(owner.Token, source, "backup.create", map[string]string{"Password": fixturePassword})
	if err != nil {
		t.Fatal(err)
	}
	var backup struct{ Archive string }
	if err := json.Unmarshal([]byte(created), &backup); err != nil || len(backup.Archive) <= managementReadLimit {
		t.Fatal("the archive does not exceed the common limit", len(backup.Archive), err)
	}
	input := map[string]string{"Password": fixturePassword, "Archive": backup.Archive, "SourceWorkspace": source}

	// Refusals change no state and name the limit.
	before := snapshot()
	_, err = call(owner.Token, destination, "config.preview", map[string]string{"YAML": backup.Archive})
	refused(err, connect.CodeResourceExhausted, "request_too_large", "16 MiB")
	_, err = call(owner.Token, destination, "backup.restore", map[string]string{"Password": fixturePassword, "Archive": strings.Repeat("A", restoreReadLimit)})
	refused(err, connect.CodeResourceExhausted, "request_too_large", "64 MiB")
	_, err = call("", destination, "backup.restore", input)
	refused(err, connect.CodeUnauthenticated, "authentication_required", "16 MiB")
	_, err = call("dgs_wrong", destination, "backup.restore", input)
	refused(err, connect.CodeUnauthenticated, "authentication_required", "16 MiB")
	// A compressed request keeps the common limit.
	compressed := gatewayv1connect.NewManagementServiceClient(server.Client(), server.URL, connect.WithProtoJSON(), connect.WithSendGzip())
	large := connect.NewRequest(&v1.ExecuteRequest{Action: "backup.restore", Workspace: destination, InputJson: `{"Archive":"` + strings.Repeat("A", managementReadLimit) + `"}`})
	large.Header().Set("Authorization", "Bearer "+owner.Token)
	if _, err := compressed.Execute(ctx, large); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatal(err)
	}
	if snapshot() != before {
		t.Fatal("a refused request changed state")
	}

	preview, err := call(owner.Token, destination, "backup.restore", input)
	if err != nil {
		t.Fatal(err)
	}
	var shown config.Preview
	if err := json.Unmarshal([]byte(preview), &shown); err != nil || shown.Confirmation == "" || len(shown.Changes) == 0 {
		t.Fatal("bad preview", preview, err)
	}
	input["Confirmation"] = shown.Confirmation
	if _, err := call(owner.Token, destination, "backup.restore", input); err != nil {
		t.Fatal(err)
	}
	if err := g.db.View(ctx, func(s *state) error {
		if len(s.Usage.Records[destination]) != len(s.Usage.Records[source]) {
			t.Error("restored a different number of records", len(s.Usage.Records[destination]))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A chunked request does not declare its length.
	body, err := json.Marshal(map[string]string{"action": "config.preview", "workspace": destination, "inputJson": `{"YAML":"` + strings.Repeat("A", managementReadLimit) + `"}`})
	if err != nil {
		t.Fatal(err)
	}
	for token, want := range map[string]string{owner.Token: "request_too_large", "": "larger than configured max"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+gatewayv1connect.ManagementServiceExecuteProcedure, io.MultiReader(strings.NewReader(string(body))))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		answer, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(answer), want) {
			t.Fatal(res.StatusCode, string(answer), err)
		}
	}
}

func TestBackupRefusesUnrestorableArchive(t *testing.T) {
	t.Parallel()
	// The archive holds the records, the sealing overhead and the salt, so its
	// Base64 text is about 4/3 of the record bytes.
	const mebibyte = 1 << 20
	for name, records := range map[string]struct {
		count int
		ok    bool
	}{
		"below": {46, true},
		"above": {48, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var s state
			s.Usage.Records = map[string]map[string]metering.Record{"src": largeState(t, "src", records.count, mebibyte)}
			result := settingsCall(t, &s, "src", "backup.create", map[string]string{"Password": fixturePassword}, records.ok)
			if !records.ok {
				return
			}
			archive := result.(map[string][]byte)["Archive"]
			if size := base64.StdEncoding.EncodedLen(len(archive)); size > archiveTextLimit {
				t.Fatal("returned an archive above the limit", size)
			}
		})
	}
}

func TestOversizedArchiveRefusalIsAudited(t *testing.T) {
	t.Parallel()
	g, owner := newInstallation(t)
	ctx := t.Context()
	ws := owner.Workspace
	if err := g.db.Update(ctx, func(s *state) error {
		s.Usage.Records = map[string]map[string]metering.Record{ws: largeState(t, ws, 48, 1<<20)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err := executeAction(ctx, g, owner.Token, ws, "backup.create", map[string]string{"Password": fixturePassword})
	var refusal *connect.Error
	if !errors.As(err, &refusal) || refusal.Code() != connect.CodeResourceExhausted || refusal.Message() != "archive_too_large" {
		t.Fatal(err)
	}
	if err := g.db.View(ctx, func(s *state) error {
		var entries []audit
		for _, entry := range s.Audit {
			if entry.Action == "backup.create" {
				entries = append(entries, entry)
			}
		}
		if len(entries) != 1 || entries[0].Outcome != "archive_too_large" || !entries[0].Rejected || entries[0].Actor != owner.Actor {
			t.Error("unexpected audit entries", entries)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
