// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// downloadCountingStore counts the download signer calls of an in-memory
// store, so a test can prove that a denied request never reached the signer.
type downloadCountingStore struct {
	*objectstore.Memory
	gets atomic.Int64
}

// PresignGet implements objectstore.Store.
func (s *downloadCountingStore) PresignGet(key string, ttl time.Duration) (string, time.Time, error) {
	s.gets.Add(1)
	return s.Memory.PresignGet(key, ttl)
}

// importSigningEnv starts a control plane with a counting object store and
// the given import wait.
func importSigningEnv(t *testing.T, importWait time.Duration, opts ...testenv.Option) (*testenv.Env, *downloadCountingStore) {
	t.Helper()
	store := &downloadCountingStore{}
	timing := api.Timing{HeartbeatTimeout: 45 * time.Second, CommandWait: time.Second, EventPoll: 50 * time.Millisecond, OfflineSweep: 100 * time.Millisecond, CleanupPoll: time.Hour, ImportWait: importWait}
	env := testenv.New(t, func(o *app.Options) {
		store.Memory = objectstore.NewMemory(o.Now)
		o.Objects = store
		o.Timing = &timing
		for _, opt := range opts {
			opt(o)
		}
	})
	return env, store
}

// requestDownloadURLs asks for the download URLs of parts 1 and 2 and
// returns the grant.
func requestDownloadURLs(agent *testenv.FakeAgent, snapshotID, requestID string) *ownsandv1.SignedUrlGrant {
	agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SignedUrlRequest{SignedUrlRequest: &ownsandv1.SignedUrlRequest{
		RequestId: requestID, SnapshotId: snapshotID, Operation: ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_DOWNLOAD, PartNumbers: []int32{1, 2},
	}}})
	return waitGrant(agent, requestID)
}

// requireDenied checks that a grant is a failed-precondition refusal without
// URLs.
func requireDenied(t *testing.T, grant *ownsandv1.SignedUrlGrant) {
	t.Helper()
	if grant.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION || len(grant.GetPartUrls()) != 0 {
		t.Fatalf("grant = %v, want a failed-precondition error and no URLs", grant)
	}
}

// withholdImportResult installs a hook that leaves imports unanswered.
// The accessor uses the first recorded import. The read loop records each
// command before it starts the asynchronous hook.
func withholdImportResult(agent *testenv.FakeAgent) func() string {
	agent.SetOnCommand(func(fa *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetImportSnapshot() != nil {
			return nil
		}
		return fa.DefaultAnswer(cmd)
	})
	return func() string {
		return agent.WaitFor("import command", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetCommand().GetImportSnapshot() != nil
		}).GetCommand().GetCommandId()
	}
}

func TestWithheldImportKeepsFirstRecordedCommand(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	firstID := withholdImportResult(agent)
	withhold := agent.OnCommand
	conn := env.App.Service.Hub.Live(dev.ID)
	if conn == nil {
		t.Fatal("agent is not connected")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	started := make(chan string, 2)
	finished := make(chan *ownsandv1.AgentCommandResult, 2)
	release := make(chan struct{})
	agent.SetOnCommand(func(fa *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetImportSnapshot() == nil {
			return fa.DefaultAnswer(cmd)
		}
		started <- cmd.GetCommandId()
		select {
		case <-release:
		case <-ctx.Done():
			return nil
		}
		result := withhold(fa, cmd)
		finished <- result
		return result
	})

	want := []string{"first-import", "duplicate-import"}
	for _, id := range want {
		err := conn.Send(ctx, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: &ownsandv1.AgentCommand{
			CommandId: id,
			Command: &ownsandv1.AgentCommand_ImportSnapshot{ImportSnapshot: &ownsandv1.ImportSnapshotCommand{
				Snapshot: &ownsandv1.SnapshotStateEntry{SnapshotId: "snapshot"},
			}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-started:
			if got != id {
				t.Fatalf("callback started for %q, want %q", got, id)
			}
		case <-ctx.Done():
			t.Fatalf("callback did not start for %q: %v", id, ctx.Err())
		}
	}
	// Both callbacks are still held. The first envelope already supplies the ID.
	if got := firstID(); got != want[0] {
		t.Fatalf("first import before releasing the callbacks = %q, want %q", got, want[0])
	}
	close(release)
	for range want {
		select {
		case res := <-finished:
			if res != nil {
				t.Fatalf("withheld import returned a result: %v", res)
			}
		case <-ctx.Done():
			t.Fatalf("import callback did not finish: %v", ctx.Err())
		}
	}
	if got := firstID(); got != want[0] {
		t.Fatalf("first import after both callbacks = %q, want %q", got, want[0])
	}
	var recorded []string
	for _, cmd := range agent.Commands() {
		if cmd.GetImportSnapshot() != nil {
			recorded = append(recorded, cmd.GetCommandId())
		}
	}
	if !slices.Equal(recorded, want) {
		t.Fatalf("recorded import commands = %v, want %v", recorded, want)
	}
}

func sendImportResult(agent *testenv.FakeAgent, commandID string) {
	agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{
		CommandId: commandID, Result: &ownsandv1.AgentCommandResult_ImportSnapshot{ImportSnapshot: &ownsandv1.ImportSnapshotResult{}},
	}}})
}

// TestDownloadURLsNeedAssignedImport checks that a compatible device without
// an assigned import gets an error grant and no URL, and that the signer is
// never called.
func TestDownloadURLsNeedAssignedImport(t *testing.T) {
	t.Parallel()
	env, store := importSigningEnv(t, 10*time.Second)
	org := env.NewOrg("alice")
	snapID, _, agentB := importFixture(t, env, org)

	requireDenied(t, requestDownloadURLs(agentB, snapID, "no-assignment"))
	if got := store.gets.Load(); got != 0 {
		t.Fatalf("download signer called %d times", got)
	}
	logs := env.Logs.String()
	if got := strings.Count(logs, `"msg":"signed_url_denied"`); got != 1 {
		t.Fatalf("signed_url_denied logged %d times, want 1", got)
	}
	for _, want := range []string{`"msg":"signed_url_denied"`, `"device_id":"`, `"snapshot_id":"` + snapID + `"`, `"channel_id":"`, `"operation":"SIGNED_URL_OPERATION_DOWNLOAD"`, `"reason":"`} {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs lack %s", want)
		}
	}
	if strings.Contains(logs, "memory://") {
		t.Fatal("a signed URL appears in the logs")
	}
}

// TestDownloadURLsDuringAssignedImport checks that the channel that runs the
// import gets URLs (and fresh URLs for a refresh), that another device of the
// organization does not, and that the channel gets none after the result.
func TestDownloadURLsDuringAssignedImport(t *testing.T) {
	t.Parallel()
	env, store := importSigningEnv(t, 10*time.Second)
	ctx := context.Background()
	org := env.NewOrg("alice")
	c := org.OwnerClient
	snapID, devB, agentB := importFixture(t, env, org)
	_, agentC := setupAgent(t, env, org, nil)
	withholdImportResult(agentB)

	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID)))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	importCmd := agentB.WaitFor("import command for the requested snapshot", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetImportSnapshot().GetSnapshot().GetSnapshotId() == snapID
	}).GetCommand()

	for _, id := range []string{"first", "refresh"} {
		grant := requestDownloadURLs(agentB, snapID, id)
		if grant.GetError() != nil || len(grant.GetPartUrls()) != 2 {
			t.Fatalf("%s grant = %v", id, grant)
		}
	}
	if got := store.gets.Load(); got != 4 {
		t.Fatalf("signer calls after two grants = %d, want 4", got)
	}
	// A different device of the organization with the same platform is not
	// the importing device.
	requireDenied(t, requestDownloadURLs(agentC, snapID, "other-device"))
	if got := store.gets.Load(); got != 4 {
		t.Fatalf("signer called for the other device: %d", got)
	}

	sendImportResult(agentB, importCmd.GetCommandId())
	waitState(t, c, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	requireDenied(t, requestDownloadURLs(agentB, snapID, "after-result"))
	if got := store.gets.Load(); got != 4 {
		t.Fatalf("signer called after the import ended: %d", got)
	}
}

// TestDownloadURLsDeniedToReplacementChannel checks that a new channel of the
// importing device gets no URL without a new assignment.
func TestDownloadURLsDeniedToReplacementChannel(t *testing.T) {
	t.Parallel()
	env, store := importSigningEnv(t, 10*time.Second)
	ctx := context.Background()
	org := env.NewOrg("alice")
	c := org.OwnerClient
	snapID, devB, agentB := importFixture(t, env, org)
	withholdImportResult(agentB)

	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID))); err != nil {
		t.Fatal(err)
	}
	agentB.WaitFor("import command", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetImportSnapshot() != nil })
	if grant := requestDownloadURLs(agentB, snapID, "original"); grant.GetError() != nil || len(grant.GetPartUrls()) != 2 {
		t.Fatalf("original channel grant = %v", grant)
	}
	before := store.gets.Load()

	agent2 := env.NewFakeAgent(devB)
	agent2.Connect()
	select {
	case <-agentB.Closed():
	case <-time.After(5 * time.Second):
		t.Fatal("the original channel stayed open")
	}
	requireDenied(t, requestDownloadURLs(agent2, snapID, "replacement"))
	if got := store.gets.Load(); got != before {
		t.Fatalf("signer called for the replacement channel: %d, want %d", got, before)
	}
}

// TestDownloadURLsDeniedAfterImportTimeout checks that the assignment ends
// with the import wait.
func TestDownloadURLsDeniedAfterImportTimeout(t *testing.T) {
	t.Parallel()
	env, store := importSigningEnv(t, 300*time.Millisecond)
	ctx := context.Background()
	org := env.NewOrg("alice")
	c := org.OwnerClient
	snapID, devB, agentB := importFixture(t, env, org)
	withholdImportResult(agentB)

	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID)))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, c, org.ID, created.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	requireDenied(t, requestDownloadURLs(agentB, snapID, "after-timeout"))
	if got := store.gets.Load(); got != 0 {
		t.Fatalf("download signer called %d times", got)
	}
}

// TestDownloadURLsDeniedWhileImportTimeoutCompensationRuns checks that an
// import whose wait expired authorizes no URL while the compensation of the
// expired wait still runs: a transient database error holds the transition
// that fails the create, so the waiter has not released the assignment yet.
func TestDownloadURLsDeniedWhileImportTimeoutCompensationRuns(t *testing.T) {
	t.Parallel()
	env, store := importSigningEnv(t, 300*time.Millisecond, createFailTiming(10*time.Second, 50*time.Millisecond))
	ctx := context.Background()
	org := env.NewOrg("alice")
	c := org.OwnerClient
	snapID, devB, agentB := importFixture(t, env, org)
	withholdImportResult(agentB)
	fault := sandboxFailFault(t, env)
	fault.on("40001", 1<<30)

	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID)))
	if err != nil {
		t.Fatal(err)
	}
	// The compensation retries, so the import goroutine is still inside
	// finishSnapshotImport and its deferred cleanup has not run.
	waitLog(t, env, `"msg":"create_fail_transition_retry"`)
	requireDenied(t, requestDownloadURLs(agentB, snapID, "during-compensation"))
	if got := store.gets.Load(); got != 0 {
		t.Fatalf("download signer called %d times during the compensation", got)
	}
	fault.off()
	waitState(t, c, org.ID, created.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
}
