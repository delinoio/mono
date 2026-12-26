// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// An import command succeeds only with its own result variant. A result
// without an error that lacks it records no copy and fails the waiting create.
func TestImportResultRequiresImportVariant(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// result is the answer to the import command, without its command ID.
		result *ownsandv1.AgentCommandResult
		// invalid marks a result that the server rejects by its variant.
		invalid bool
		state   ownsandv1.SandboxState
		copies  int
	}{
		{name: "no variant", result: &ownsandv1.AgentCommandResult{}, invalid: true,
			state: ownsandv1.SandboxState_SANDBOX_STATE_FAILED},
		{name: "another variant", result: &ownsandv1.AgentCommandResult{
			Result: &ownsandv1.AgentCommandResult_CreateSandbox{CreateSandbox: &ownsandv1.CreateSandboxResult{}},
		}, invalid: true, state: ownsandv1.SandboxState_SANDBOX_STATE_FAILED},
		{name: "empty import result", result: &ownsandv1.AgentCommandResult{
			Result: &ownsandv1.AgentCommandResult_ImportSnapshot{ImportSnapshot: &ownsandv1.ImportSnapshotResult{}},
		}, state: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, copies: 1},
		{name: "import failure", result: &ownsandv1.AgentCommandResult{
			Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "rejected by the test"},
		}, state: ownsandv1.SandboxState_SANDBOX_STATE_FAILED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t)
			org := env.NewOrg("alice")
			snapID, devB, agentB := importFixture(t, env, org)
			importID := withholdImportResult(agentB)
			sandboxID, cmdID := startWithheldImportSandbox(t, org, snapID, devB.ID, agentB, importID)

			tc.result.CommandId = cmdID
			agentB.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: tc.result}})

			waitState(t, org.OwnerClient, org.ID, sandboxID, tc.state)
			if n := copyRowCount(t, env, snapID, devB.ID); n != tc.copies {
				t.Fatalf("copy rows = %d, want %d", n, tc.copies)
			}
			created := false
			for _, e := range agentB.Received() {
				if e.GetCommand().GetCreateSandbox().GetSandboxId() == sandboxID {
					created = true
				}
			}
			if want := tc.copies > 0; created != want {
				t.Fatalf("create command sent = %t, want %t", created, want)
			}
			if got := strings.Contains(env.Logs.String(), `"snapshot_import_result_invalid"`); got != tc.invalid {
				t.Fatalf("invalid result logged = %t, want %t", got, tc.invalid)
			}
		})
	}
}
