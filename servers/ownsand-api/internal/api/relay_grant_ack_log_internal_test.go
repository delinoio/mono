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
	}, func() string { return "grant" })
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
	ack("unknown")
	ack(g.ID) // a duplicate acknowledgement is not correlated with a pending grant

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
	for _, record := range records[1:] {
		if record.DurationMS != nil {
			t.Fatalf("uncorrelated record %+v has a duration", record)
		}
	}
}
