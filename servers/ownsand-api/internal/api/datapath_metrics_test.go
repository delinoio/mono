// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

const dataPathSignalingMetric = "ownsand_data_path_signaling"

// signalingCounts reads the data path signaling counter: one count for each
// attribute set, keyed by "rpc/transport". It also fails when a data point has
// an attribute other than rpc and transport.
func signalingCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != dataPathSignalingMetric {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || !sum.IsMonotonic {
				t.Fatalf("%s is %T, want a monotonic int64 counter", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				if n := dp.Attributes.Len(); n != 2 {
					t.Fatalf("%s data point has %d attributes (%v), want rpc and transport only", m.Name, n, dp.Attributes)
				}
				rpc, _ := dp.Attributes.Value(attribute.Key("rpc"))
				transport, _ := dp.Attributes.Value(attribute.Key("transport"))
				counts[rpc.AsString()+"/"+transport.AsString()] += dp.Value
			}
		}
	}
	return counts
}

// TestDataPathSignalingMetrics checks that a successful OpenSession and a
// successful AuthorizeRelay each add one to the signaling counter, labeled
// with the RPC and the DataPathTransport that it signals, and that a failed
// call adds nothing.
func TestDataPathSignalingMetrics(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	env := testenv.New(t, func(o *app.Options) { o.Metrics = provider })
	org, _, sandboxID := runningSandbox(t, env)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	if got := signalingCounts(t, reader); len(got) != 0 {
		t.Fatalf("counts before any signaling call = %v, want none", got)
	}

	// A rejected OpenSession records nothing.
	bad := openSessionRequest(org.ID, "00000000-0000-7000-8000-000000000000")
	if _, err := org.OwnerClient.DataPath.OpenSession(ctx, bad); err == nil {
		t.Fatal("open session of an unknown sandbox succeeded")
	}
	if got := signalingCounts(t, reader); len(got) != 0 {
		t.Fatalf("counts after a failed OpenSession = %v, want none", got)
	}

	if _, err := org.OwnerClient.DataPath.OpenSession(ctx, openSessionRequest(org.ID, sandboxID)); err != nil {
		t.Fatalf("open session: %v", err)
	}
	want := map[string]int64{"OpenSession/DATA_PATH_TRANSPORT_PEER_TO_PEER": 1}
	if got := signalingCounts(t, reader); !equalCounts(got, want) {
		t.Fatalf("counts after OpenSession = %v, want %v", got, want)
	}

	exec := newExec(org.ID, sandboxID)
	authID, _ := uuidv7.NewString()
	if _, err := org.OwnerClient.DataPath.AuthorizeRelay(ctx, connect.NewRequest(&ownsandv1.AuthorizeRelayRequest{
		OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: exec.GetExecId(), RequestDigest: relaybinding.ExecDigest(exec), AuthorizationId: authID,
	})); err != nil {
		t.Fatalf("authorize relay: %v", err)
	}
	want["AuthorizeRelay/DATA_PATH_TRANSPORT_RELAY"] = 1
	if got := signalingCounts(t, reader); !equalCounts(got, want) {
		t.Fatalf("counts after AuthorizeRelay = %v, want %v", got, want)
	}
}

func equalCounts(a, b map[string]int64) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
