// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestRequestCancel(t *testing.T) {
	f := newFixture(t)
	f.srv.AddRequest(&sandrunv1.Request{RequestId: "r1", OrganizationId: f.org, State: sandrunv1.RequestState_REQUEST_STATE_QUEUED, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB})
	if r := f.run("", "--org", f.org, "request", "cancel", "r1"); r.code != 0 {
		t.Fatalf("cancel = %d %s", r.code, r.stderr)
	}
	// The exit code alone passes for a no-op command, so read the request back
	// through the CLI and check the state change.
	got := f.ok("", "--org", f.org, "--output", "json", "request", "get", "r1")
	var request sandrunv1.Request
	if err := protojson.Unmarshal([]byte(got.stdout), &request); err != nil {
		t.Fatalf("decode request get output %q: %v", got.stdout, err)
	}
	if request.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
		request.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER {
		t.Fatalf("request after cancel: state = %s, end reason = %s", request.GetState(), request.GetEndReason())
	}
}
