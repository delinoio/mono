// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
)

// relayRPCUsage is a slog handler that keeps, for each relay_rpc record, its
// code and the Class A units that were recorded when the record was written.
type relayRPCUsage struct {
	slog.Handler
	usage *memoryUsage

	mu      sync.Mutex
	records []relayRPCUsageRecord
}

type relayRPCUsageRecord struct {
	code  string
	units int64
}

func (h *relayRPCUsage) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "relay_rpc" {
		var rec relayRPCUsageRecord
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "code" {
				rec.code = a.Value.String()
			}
			return true
		})
		rec.units, _ = h.usage.total(ownsandv1.BillingMeter_BILLING_METER_CLASS_A_RPC)
		h.mu.Lock()
		h.records = append(h.records, rec)
		h.mu.Unlock()
	}
	return h.Handler.Handle(ctx, r)
}

// TestRotationMeterTakesFinalResult runs serveStream inside the streaming
// meter. The caller context ends after the handler and its cleanup returned,
// so after the last check of the handler, and before the meter takes the
// result. A rotation without a terminal event then returns the caller error
// and counts no Class A unit. A live rotation and a call that sent its
// terminal event count one. The relay_rpc record and the meter use one
// result, and the record is written after the count.
func TestRotationMeterTakesFinalResult(t *testing.T) {
	t.Parallel()
	for _, protocol := range []struct {
		name        string
		contentType string
		// held is whether the count waits for the end-of-stream write.
		held bool
	}{
		{name: "grpc", contentType: "application/grpc"},
		{name: "connect", contentType: "application/connect+proto", held: true},
	} {
		for _, tc := range []struct {
			name     string
			terminal bool
			// end is the error of the caller context in the window between the
			// handler and the meter; nil keeps the context live.
			end       error
			wantErr   error
			wantCode  string
			wantUnits int64
		}{
			{name: "canceled rotation", end: context.Canceled, wantErr: context.Canceled, wantCode: "canceled"},
			{name: "rotation past the deadline", end: context.DeadlineExceeded, wantErr: context.DeadlineExceeded, wantCode: "deadline_exceeded"},
			{name: "live rotation", wantCode: "ok", wantUnits: 1},
			{name: "canceled after the terminal event", terminal: true, end: context.Canceled, wantCode: "ok", wantUnits: 1},
		} {
			t.Run(protocol.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				timing := pastRotation
				if tc.terminal {
					timing.Rotation = 2 * time.Hour // the harness sets Started one hour in the past
				}
				h := newRotationHarness(t, timing, nil)
				usage := &memoryUsage{}
				records := &relayRPCUsage{Handler: h.plane.S.Logger.Handler(), usage: usage}
				h.plane.S.Logger = slog.New(records)
				h.plane.S.Usage = usage
				h.feed(&ownsandv1.RequestAccepted{})

				// err arms after the handler returned: the next Err call of
				// the request context reports the end of the caller.
				caller := &cleanupCancelContext{Context: context.Background(), cancelAt: 1, err: tc.end}
				handler := (&meterInterceptor{s: h.plane.S}).WrapStreamingHandler(func(ctx context.Context, _ connect.StreamingHandlerConn) error {
					err := h.serve(ctx, func() {
						if !tc.terminal {
							h.feed(stdout("after"))
							return
						}
						h.feed(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{
							Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0},
						}}})
					})
					if tc.end != nil {
						caller.armed.Store(true)
					}
					return err
				})
				egress := &relayEgress{s: h.plane.S}
				ctx := context.WithValue(caller, rpcInfoKey{}, &rpcInfo{
					principal:      auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_API_KEY, ID: "key-1"},
					organizationID: statusWriteOrg,
				})
				ctx = context.WithValue(ctx, relayEgressKey{}, egress)
				err := handler(ctx, headerStreamConn{
					header: http.Header{"Content-Type": {protocol.contentType}},
					spec:   connect.Spec{StreamType: connect.StreamTypeServer, Procedure: ownsandv1connect.RelayServiceExecProcedure},
				})
				h.waitClose()

				if !errors.Is(err, tc.wantErr) {
					t.Errorf("handler = %v, want %v", err, tc.wantErr)
				}
				records.mu.Lock()
				defer records.mu.Unlock()
				if len(records.records) != 1 || records.records[0].code != tc.wantCode {
					t.Fatalf("relay_rpc records = %+v, want one with code %s", records.records, tc.wantCode)
				}
				units, _ := usage.total(ownsandv1.BillingMeter_BILLING_METER_CLASS_A_RPC)
				held := egress.unresolved()
				wantUnits, wantHeld := tc.wantUnits, false
				if protocol.held && tc.wantUnits == 1 {
					wantUnits, wantHeld = 0, true
				}
				if units != wantUnits || (held != nil) != wantHeld {
					t.Errorf("counted %d units and held %+v, want %d units and held %v", units, held, wantUnits, wantHeld)
				}
				// A rotation writes its record after the count.
				if !tc.terminal && records.records[0].units != wantUnits {
					t.Errorf("%d units recorded when relay_rpc was written, want %d", records.records[0].units, wantUnits)
				}
			})
		}
	}
}
