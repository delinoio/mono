// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"errors"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// placementReason returns the placement failure reason of the error details,
// or UNSPECIFIED when the error has none.
func placementReason(t *testing.T, err error) ownsandv1.PlacementFailureReason {
	t.Helper()
	var ce *connect.Error
	if !errors.As(err, &ce) {
		t.Fatalf("not a Connect error: %v", err)
	}
	for _, detail := range ce.Details() {
		value, err := detail.Value()
		if err != nil {
			t.Fatal(err)
		}
		if d, ok := value.(*ownsandv1.ErrorDetail); ok {
			return d.GetPlacementFailureReason()
		}
	}
	return ownsandv1.PlacementFailureReason_PLACEMENT_FAILURE_REASON_UNSPECIFIED
}

// A transient placement refusal carries NO_DEVICE_AVAILABLE and rolls back
// the whole reservation. A permanent refusal carries no reason.
func TestCreatePlacementRefusalReason(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	client := org.OwnerClient.Sandbox
	ctx := t.Context()

	rows := func() (counts [3]int) {
		t.Helper()
		if err := env.DB.Pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM sandboxes WHERE organization_id = $1),
			(SELECT count(*) FROM sandbox_create_keys WHERE organization_id = $1),
			(SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2)`,
			org.ID, int16(ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_CREATED)).Scan(&counts[0], &counts[1], &counts[2]); err != nil {
			t.Fatal(err)
		}
		return counts
	}
	refused := func(req *ownsandv1.CreateSandboxRequest, code connect.Code, message string, reason ownsandv1.PlacementFailureReason) {
		t.Helper()
		before := rows()
		_, err := client.CreateSandbox(ctx, connect.NewRequest(req))
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Code() != code || ce.Message() != message {
			t.Fatalf("CreateSandbox = %v, want %v %q", err, code, message)
		}
		if got := placementReason(t, err); got != reason {
			t.Fatalf("placement_failure_reason = %v, want %v", got, reason)
		}
		if after := rows(); after != before {
			t.Fatalf("sandbox, key and audit rows = %v, want %v", after, before)
		}
	}
	const noDevice = ownsandv1.PlacementFailureReason_PLACEMENT_FAILURE_REASON_NO_DEVICE_AVAILABLE
	const unspecified = ownsandv1.PlacementFailureReason_PLACEMENT_FAILURE_REASON_UNSPECIFIED

	// Two creates of 2 vCPUs hold the whole limit of 4 vCPUs.
	for range 2 {
		if _, err := client.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID))); err != nil {
			t.Fatal(err)
		}
	}
	if got := rows(); got != [3]int{2, 2, 2} {
		t.Fatalf("rows after two creates = %v", got)
	}
	full := createReq(org.ID)
	refused(full, connect.CodeUnavailable, "no device can run the sandbox: running sandboxes hold the vCPU capacity", noDevice)

	overLimit := createReq(org.ID)
	overLimit.Resources.VcpuCount = 5
	refused(overLimit, connect.CodeFailedPrecondition, "no device can run the sandbox: the request has more vCPUs than the device vCPU limit", unspecified)

	agent.Close()
	waitDeviceOffline(t, org, dev.ID)
	refused(createReq(org.ID), connect.CodeUnavailable, "no device can run the sandbox: the device is offline", noDevice)
}
