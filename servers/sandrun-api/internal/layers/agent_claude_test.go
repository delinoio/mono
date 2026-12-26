// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// These tests cover data that a release with Claude Code sessions stored. No
// API can create this data anymore, so they turn stored Cursor rows into
// Claude Code rows.

func (w *cursorWorld) retireToClaude(t *testing.T) {
	t.Helper()
	claude := int16(sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE)
	err := pgx.BeginFunc(t.Context(), w.env.DB.Pool, func(tx pgx.Tx) error {
		for sql, args := range map[string][]any{
			"UPDATE agent_integrations SET vendor = $2, pool_name = '' WHERE agent_integration_id = $1": {w.integrationID, claude},
			"UPDATE agent_claims SET vendor = $2 WHERE agent_integration_id = $1":                       {w.integrationID, claude},
			"UPDATE requests SET source = $2 WHERE runner_profile_id = $1":                              {w.profileID, int16(work.SourceClaudeCode)},
			"UPDATE agent_integration_credentials SET credential = $2 WHERE agent_integration_id = $1":  {w.integrationID, int16(sandrunv1.AgentCredential_AGENT_CREDENTIAL_ENVIRONMENT_KEY)},
		} {
			if _, err := tx.Exec(t.Context(), sql, args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// deleteClaude deletes the profile and then the integration.
func (w *cursorWorld) deleteClaude(t *testing.T) {
	t.Helper()
	admin := w.env.User(w.org.Admin)
	if _, err := admin.Profile.DeleteRunnerProfile(t.Context(), connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: w.profileID,
	})); err != nil {
		t.Fatalf("delete the profile: %v", err)
	}
	if _, err := admin.Integration.DeleteAgentIntegration(t.Context(), connect.NewRequest(&sandrunv1.DeleteAgentIntegrationRequest{
		OrganizationId: w.org.ID, AgentIntegrationId: w.integrationID,
	})); err != nil {
		t.Fatalf("delete the integration: %v", err)
	}
}

// TestRetiredClaudeConfiguration checks that a stored Claude Code integration
// and its profile can be read and deleted, but not changed or used again.
func TestRetiredClaudeConfiguration(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.retireToClaude(t)
	ctx := t.Context()
	admin := w.env.User(w.org.Admin)

	got, err := admin.Integration.GetAgentIntegration(ctx, connect.NewRequest(&sandrunv1.GetAgentIntegrationRequest{
		OrganizationId: w.org.ID, AgentIntegrationId: w.integrationID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if in := got.Msg.GetIntegration(); in.GetVendor() != sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE || in.GetClaudeCode() == nil ||
		len(in.GetCredentials()) != 1 || !in.GetCredentials()[0].GetCredentialSet() {
		t.Fatalf("stored integration = %v", in)
	}
	for _, req := range []*sandrunv1.UpdateAgentIntegrationRequest{
		{Name: "renamed", UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}}},
		{Credentials: &sandrunv1.UpdateAgentIntegrationRequest_ClaudeCodeCredentials{ClaudeCodeCredentials: &sandrunv1.ClaudeCodeCredentials{EnvironmentKey: "k"}},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"claude_code_credentials"}}},
	} {
		req.OrganizationId, req.AgentIntegrationId = w.org.ID, w.integrationID
		_, err := admin.Integration.UpdateAgentIntegration(ctx, connect.NewRequest(req))
		wantCode(t, "update "+req.GetUpdateMask().GetPaths()[0], err, connect.CodeFailedPrecondition)
	}
	_, err = admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
		OrganizationId: w.org.ID, Profile: agentProfileProto("claude-again", w.integrationID, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour),
	}))
	wantCode(t, "create a profile", err, connect.CodeInvalidArgument)
	_, err = admin.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: w.profileID,
		Profile: &sandrunv1.RunnerProfile{WarmCount: 1}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"warm_count"}},
	}))
	wantCode(t, "set a warm count", err, connect.CodeInvalidArgument)

	w.deleteClaude(t)
}

// TestRetiredClaudeQueuedRequest checks that a queued request ends without a
// sandbox and that its claim does not block the deletion of the integration.
func TestRetiredClaudeQueuedRequest(t *testing.T) {
	t.Parallel()
	w := newQueuedCursorWorld(t)
	// Wait for the first pass of the Cursor request, so that its sandbox call
	// is not counted below.
	id := w.queueCursorClaim(t, "bc-queued")
	w.retireToClaude(t)
	creates := w.fake.Calls("CreateSandbox")

	// The next dispatcher pass checks the claim of the queued request.
	w.l.Engine.Pass(t.Context(), w.org.ID)
	ended := w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_CANCELED)
	if ended.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
		t.Fatalf("end reason = %s, want CANCELED_BY_SOURCE", ended.GetEndReason())
	}
	if c, err := w.l.Agents.Claim(t.Context(), id); err != nil || c.State != agent.ClaimReleased {
		t.Fatalf("claim = %+v, %v, want released", c, err)
	}
	if n := w.fake.Calls("CreateSandbox"); n != creates {
		t.Fatalf("CreateSandbox calls = %d, want %d", n, creates)
	}
	w.deleteClaude(t)
}

// TestRetiredClaudeRunningSession checks that a session that started before
// the retirement runs to its end and that its claim is then released without
// a vendor call.
func TestRetiredClaudeRunningSession(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.cursor.AddRequest("bc-running", true)
	id := w.requestBySource(t, "bc-running").GetRequestId()
	runner := w.eventuallyBoundRunner(t, "a started runner", id, func(r *sandrunv1.Runner) bool {
		return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	w.retireToClaude(t)

	w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_BUSY)
	w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if err := w.guest.exitProgram(runner.GetOwnsandSandboxId(), 0); err != nil {
		t.Fatal(err)
	}
	w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_ENDED)
	eventually(t, "the release of the claim", func() bool {
		c, err := w.l.Agents.Claim(t.Context(), id)
		return err == nil && c.State == agent.ClaimReleased
	})
	if n := w.cursor.Released("bc-running"); n != 0 {
		t.Fatalf("Cursor releases = %d, want none", n)
	}
	w.deleteClaude(t)
}
