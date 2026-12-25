// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestAuthorizeRelayLogsGrantAcknowledgementDuration authorizes a relay grant
// through the RPC and checks that the relay_grant_ack record of the agent's
// acknowledgement names the grant, the result and a duration.
func TestAuthorizeRelayLogsGrantAcknowledgementDuration(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org, _, sandboxID := runningSandbox(t, env)
	req := newExec(org.ID, sandboxID)
	authID, _ := uuidv7.NewString()
	resp, err := org.OwnerClient.DataPath.AuthorizeRelay(context.Background(), connect.NewRequest(&ownsandv1.AuthorizeRelayRequest{
		OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: req.GetExecId(), RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: authID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	grantID := resp.Msg.GetGrantId()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, line := range strings.Split(env.Logs.String(), "\n") {
			var record struct {
				Message    string   `json:"msg"`
				GrantID    string   `json:"grant_id"`
				Result     string   `json:"result"`
				DurationMS *float64 `json:"duration_ms"`
			}
			if json.Unmarshal([]byte(line), &record) != nil || record.Message != "relay_grant_ack" || record.GrantID != grantID {
				continue
			}
			if record.Result != ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED.String() {
				t.Fatalf("relay_grant_ack result = %q", record.Result)
			}
			if record.DurationMS == nil || *record.DurationMS < 0 {
				t.Fatalf("relay_grant_ack duration_ms = %v, want a non-negative duration", record.DurationMS)
			}
			t.Logf("relay_grant_ack record: %s", line)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no relay_grant_ack record for grant %s", grantID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
