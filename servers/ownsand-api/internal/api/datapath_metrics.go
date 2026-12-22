// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// dataPathMeterName is the instrumentation scope of the data path metrics.
const dataPathMeterName = "github.com/delinoio/mono/servers/ownsand-api/internal/api/datapath"

// dataPathSignalingMetric is the instrument name of the signaling counter.
// It has no _total suffix: the Prometheus exporter adds it. The name and
// labels are recorded in the Data path metrics section of
// docs/servers-ownsand-api-foundation.md.
const dataPathSignalingMetric = "ownsand_data_path_signaling"

// dataPathRPC is the bounded value of the rpc label of the signaling counter.
type dataPathRPC string

const (
	dataPathRPCOpenSession    dataPathRPC = "OpenSession"
	dataPathRPCAuthorizeRelay dataPathRPC = "AuthorizeRelay"
)

// dataPathMetrics holds the data path instruments. Its labels never contain
// organization, user, device, sandbox or session IDs.
type dataPathMetrics struct {
	signaling metric.Int64Counter
}

func newDataPathMetrics(provider metric.MeterProvider) *dataPathMetrics {
	if provider == nil {
		provider = noop.NewMeterProvider()
	}
	c, err := provider.Meter(dataPathMeterName).Int64Counter(dataPathSignalingMetric,
		metric.WithDescription("Successful OpenSession and AuthorizeRelay calls by the DataPathTransport that each signals."))
	if err != nil {
		// The SDK still returns a working instrument; report the error and go on.
		otel.Handle(err)
	}
	return &dataPathMetrics{signaling: c}
}

// recordSignaling counts one successful signaling call. A nil receiver (a
// DataPlane without a metrics provider) records nothing.
func (m *dataPathMetrics) recordSignaling(ctx context.Context, rpc dataPathRPC, transport ownsandv1.DataPathTransport) {
	if m == nil || m.signaling == nil {
		return
	}
	m.signaling.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(
		attribute.String("rpc", string(rpc)),
		attribute.String("transport", transport.String()),
	))
}

// SetMetrics records the data path metrics with provider; a nil provider
// records nothing. The application calls it once, before it serves requests.
func (p *DataPlane) SetMetrics(provider metric.MeterProvider) {
	p.metrics = newDataPathMetrics(provider)
}
