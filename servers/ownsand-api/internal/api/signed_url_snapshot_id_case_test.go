// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// requestUploadURLsFor sends an UPLOAD signed URL request for part 1 with the
// snapshot ID text as given.
func requestUploadURLsFor(agent *testenv.FakeAgent, snapshotID, requestID string) *ownsandv1.SignedUrlGrant {
	agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SignedUrlRequest{SignedUrlRequest: &ownsandv1.SignedUrlRequest{
		RequestId: requestID, SnapshotId: snapshotID, Operation: ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_UPLOAD, PartNumbers: []int32{1},
	}}})
	return waitGrant(agent, requestID)
}

// TestSignedURLGrantSnapshotIDIsLowercase checks that the grant carries the
// lowercase snapshot ID when the agent sends a valid ID with uppercase hex
// digits, for a granted request, for a denied request and for a request with
// the lowercase ID.
func TestSignedURLGrantSnapshotIDIsLowercase(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, func(o *app.Options) { o.Objects = objectstore.NewMemory(o.Now) })
	org := env.NewOrg("alice")
	snapshotID, agent := exportingSnapshot(t, env, org)

	lower := requestUploadURLsFor(agent, snapshotID, "lower")
	if lower.GetError() != nil || len(lower.GetPartUrls()) != 1 || lower.GetSnapshotId() != snapshotID {
		t.Fatalf("lowercase grant = %v, want one URL for %s", lower, snapshotID)
	}

	upper := requestUploadURLsFor(agent, strings.ToUpper(snapshotID), "upper")
	if upper.GetError() != nil || len(upper.GetPartUrls()) != 1 || upper.GetSnapshotId() != snapshotID {
		t.Fatalf("uppercase grant = %v, want one URL and snapshot_id %s", upper, snapshotID)
	}
	const unknown = "01900000-0000-7000-8000-00000000c0a6"
	denied := requestUploadURLsFor(agent, strings.ToUpper(unknown), "denied")
	if denied.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || denied.GetSnapshotId() != unknown {
		t.Fatalf("denied grant = %v, want not_found and snapshot_id %s", denied, unknown)
	}
}
