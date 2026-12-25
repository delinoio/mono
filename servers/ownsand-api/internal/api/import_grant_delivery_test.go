// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// queuedGrant is a download grant whose signing transaction passed while the
// outbound queue of the importing channel is full.
type queuedGrant struct {
	env       *testenv.Env
	org       *testenv.Org
	agent     *testenv.FakeAgent
	deviceID  string
	sandboxID string
	expiry    *api.ManualImportExpiry
}

// queueDownloadGrant starts an import that the agent never answers,
// saturates the channel of the importing device, and requests download URLs.
// It returns after the server signed the URLs inside its transaction, so the
// grant is on its way to the full outbound queue and the assignment that the
// transaction checked can still end before the grant is queued. The import
// flow ends only when the test expires it, so the test does not depend on how
// long its own setup takes.
func queueDownloadGrant(t *testing.T) *queuedGrant {
	t.Helper()
	env, store := importSigningEnv(t, time.Hour)
	env.App.Service.Hub.QueueFullWait = committedStateQueueFullWait
	expiry := env.App.Service.UseManualImportExpiryForTest(func() string { return "" })
	org := env.NewOrg("alice")
	snapID, dev, agent := importFixture(t, env, org)
	withholdImportResult(agent)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(context.Background(), connect.NewRequest(importCreateReq(org.ID, snapID, dev.ID)))
	if err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("import command", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetImportSnapshot() != nil })
	saturate(t, env, agent)
	agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SignedUrlRequest{SignedUrlRequest: &ownsandv1.SignedUrlRequest{
		RequestId: "queued", SnapshotId: snapID, Operation: ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_DOWNLOAD, PartNumbers: []int32{1, 2},
	}}})
	// The signer runs inside the eligibility transaction, so two signed
	// parts prove that the assignment check passed. Everything after it is
	// the delivery of the grant.
	testenv.Eventually(t, "download URLs signed", func() bool { return store.gets.Load() == 2 })
	return &queuedGrant{env: env, org: org, agent: agent, deviceID: dev.ID, sandboxID: created.Msg.GetSandbox().GetSandboxId(), expiry: expiry}
}

// downloadIssuedLogs counts the signed_urls_issued records of DOWNLOAD
// grants. The export of the fixture logs UPLOAD records.
func downloadIssuedLogs(logs string) int {
	n := 0
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, `"msg":"signed_urls_issued"`) && strings.Contains(line, `"operation":"SIGNED_URL_OPERATION_DOWNLOAD"`) {
			n++
		}
	}
	return n
}

// TestQueuedDownloadGrantDeniedAfterImportExpiry checks that an assignment
// that expires while its signed grant waits for room in a full outbound queue
// cannot authorize the grant: the agent gets a failed-precondition grant
// without URLs, one signed_url_denied is logged, and the import timeout keeps
// its outcome (CREATE_FAILED, import_timeout_create_failed).
func TestQueuedDownloadGrantDeniedAfterImportExpiry(t *testing.T) {
	t.Parallel()
	f := queueDownloadGrant(t)
	f.expiry.Expire()
	assertImportCreateFailed(t, f.org, f.sandboxID, f.deviceID)
	testenv.Eventually(t, "import timeout logged", func() bool {
		return logHasEvent(f.env.Logs.String(), "import_timeout_create_failed", f.sandboxID)
	})

	// The agent reads again: the waiting send reserves a slot, finds the
	// assignment expired and sends the denial instead of the URLs.
	f.agent.ResumeReads()
	grant := waitGrant(f.agent, "queued")
	requireDenied(t, grant)
	if got := grant.GetError().GetMessage(); got != "no import of the snapshot is assigned to this channel" {
		t.Fatalf("denial reason = %q", got)
	}
	logs := f.env.Logs.String()
	if got := strings.Count(logs, `"msg":"signed_url_denied"`); got != 1 {
		t.Fatalf("signed_url_denied logged %d times, want 1", got)
	}
	if got := downloadIssuedLogs(logs); got != 0 {
		t.Fatalf("signed_urls_issued logged %d times for a download grant that was not delivered", got)
	}
	if strings.Contains(logs, "memory://") {
		t.Fatal("a signed URL appears in the logs")
	}
	if conn := f.env.App.Service.Hub.Get(f.deviceID); conn == nil || conn.Context().Err() != nil {
		t.Fatal("the refused grant must not close the channel")
	}
}

// TestQueuedDownloadGrantDeliveredForActiveImport checks that an assignment
// that is still active when the queued grant gets its slot receives the URLs.
func TestQueuedDownloadGrantDeliveredForActiveImport(t *testing.T) {
	t.Parallel()
	f := queueDownloadGrant(t)
	f.agent.ResumeReads()
	grant := waitGrant(f.agent, "queued")
	if grant.GetError() != nil || len(grant.GetPartUrls()) != 2 {
		t.Fatalf("grant = %v, want two part URLs", grant)
	}
	testenv.Eventually(t, "issued logged", func() bool { return downloadIssuedLogs(f.env.Logs.String()) == 1 })
	if got := strings.Count(f.env.Logs.String(), `"msg":"signed_url_denied"`); got != 0 {
		t.Fatalf("signed_url_denied logged %d times, want 0", got)
	}
}
