// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

type relayGrantAckRecord struct {
	Message    string   `json:"msg"`
	DeviceID   string   `json:"device_id"`
	GrantID    string   `json:"grant_id"`
	Result     string   `json:"result"`
	DurationMS *float64 `json:"duration_ms"`
}

func decodeRelayGrantAckRecords(t *testing.T, logs *bytes.Buffer) []relayGrantAckRecord {
	t.Helper()
	var records []relayGrantAckRecord
	for line := range bytes.SplitSeq(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
		var record relayGrantAckRecord
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if record.Message == "relay_grant_ack" {
			records = append(records, record)
		}
	}
	return records
}

// TestRelayGrantAckLogDuration checks that the relay_grant_ack record carries
// the acknowledgement duration for a correlated grant and only the result for
// a grant that the registry does not know.
func TestRelayGrantAckLogDuration(t *testing.T) {
	t.Parallel()
	const deviceID = "device"
	now := time.Unix(1000, 0)
	registry := grants.New(func() time.Time { return now })
	var logs bytes.Buffer
	deviceHub := hub.New()
	channel := deviceHub.Register(t.Context(), deviceID, "org")
	plane := &DataPlane{
		S:      &Service{Hub: deviceHub, Logger: slog.New(slog.NewJSONHandler(&logs, nil)), Now: time.Now},
		Grants: registry,
		// An acknowledgement of an unknown grant adds a revocation.
		revocations: map[string]revocation{},
	}
	g, _, err := registry.Reserve(grants.Request{
		AuthorizationID: "auth", OrgID: "org", SandboxID: "sandbox", DeviceID: deviceID, ChannelGen: channel.Generation,
		Principal: auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_USER, ID: "user"},
		Kind:      ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, OperationID: "op", Digest: []byte("digest"),
	}, newID)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2500 * time.Millisecond)
	ack := func(grantID string) {
		plane.HandleEnvelope(t.Context(), channel, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RelayGrantAck{
			RelayGrantAck: &ownsandv1.RelayGrantAck{GrantId: grantID, Result: ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED},
		}})
	}
	ack(g.ID)
	const unknownGrantID = "01945EC1-0E00-7123-8123-0123456789AB"
	ack(unknownGrantID)
	ack(g.ID) // a duplicate acknowledgement is not correlated with a pending grant

	if n := plane.PendingRevocations(); n != 1 {
		t.Fatalf("pending revocations = %d, want 1", n)
	}
	if n := channel.PendingOutbound(); n != 1 {
		t.Fatalf("queued messages = %d, want 1", n)
	}
	message, ok := channel.ReceiveOutbound()
	if got := message.GetSessionRevocation().GetRelayGrantId(); !ok || got != unknownGrantID {
		t.Fatalf("queued grant revocation = %q, want %q", got, unknownGrantID)
	}

	records := decodeRelayGrantAckRecords(t, &logs)
	if len(records) != 3 {
		t.Fatalf("relay_grant_ack records = %+v, want 3", records)
	}
	first := records[0]
	if first.DeviceID != deviceID || first.GrantID != g.ID || first.Result != ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED.String() {
		t.Fatalf("first record = %+v", first)
	}
	if first.DurationMS == nil || *first.DurationMS != 2500 {
		t.Fatalf("first record duration_ms = %v, want 2500", first.DurationMS)
	}
	if records[1].GrantID != unknownGrantID {
		t.Errorf("unknown grant log ID = %q, want %q", records[1].GrantID, unknownGrantID)
	}
	for _, record := range records[1:] {
		if record.DurationMS != nil {
			t.Fatalf("uncorrelated record %+v has a duration", record)
		}
	}
}

func TestRelayGrantReportsIgnoreInvalidGrantID(t *testing.T) {
	t.Parallel()
	const invalidID = "not-a-uuid"
	var logs bytes.Buffer
	deviceHub := hub.New()
	channel := deviceHub.Register(t.Context(), "device", "org")
	plane := &DataPlane{
		S:           &Service{Hub: deviceHub, Logger: slog.New(slog.NewJSONHandler(&logs, nil)), Now: time.Now},
		Grants:      grants.New(time.Now),
		revocations: map[string]revocation{},
	}

	ack := &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RelayGrantAck{
		RelayGrantAck: &ownsandv1.RelayGrantAck{GrantId: invalidID, Result: ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED},
	}}
	release := &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RelayGrantRelease{
		RelayGrantRelease: &ownsandv1.RelayGrantRelease{GrantId: invalidID},
	}}
	if !plane.HandleEnvelope(t.Context(), channel, ack) || !plane.HandleEnvelope(t.Context(), channel, release) {
		t.Fatal("the channel did not handle both grant reports")
	}

	if n := plane.PendingRevocations(); n != 0 {
		t.Errorf("pending revocations = %d, want 0", n)
	}
	if n := channel.PendingOutbound(); n != 0 {
		t.Errorf("queued messages = %d, want 0", n)
	}
	if bytes.Contains(logs.Bytes(), []byte(invalidID)) {
		t.Error("the invalid grant ID appeared in the logs")
	}
	if err := channel.Context().Err(); err != nil {
		t.Errorf("channel closed: %v", err)
	}
	decoder := json.NewDecoder(&logs)
	for _, event := range []string{"relay_grant_ack", "relay_grant_released"} {
		var record map[string]any
		if err := decoder.Decode(&record); err != nil {
			t.Fatalf("decode %s log: %v", event, err)
		}
		if record["msg"] != event || record["grant_id"] != "" {
			t.Errorf("log = %q with grant_id %q, want %q with an empty grant_id", record["msg"], record["grant_id"], event)
		}
	}
}
