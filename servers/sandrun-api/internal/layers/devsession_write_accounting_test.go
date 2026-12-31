// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// ackFixtureProvider wraps the fake OwnSand client to report a validated
// chunk acknowledgement with a context error, as the Go SDK does when the
// caller's context ends after the guest acknowledged the chunk.
type ackFixtureProvider struct {
	*ownsandfake.Fake
	beforeForward func(context.Context) error
	afterAck      func(context.Context) error
	forwarded     atomic.Int32
}

func (p *ackFixtureProvider) New(orgID, key string) (ownsandclient.Client, error) {
	client, err := p.Fake.New(orgID, key)
	if err != nil {
		return nil, err
	}
	return &ackFixtureClient{Client: client, provider: p}, nil
}

type ackFixtureClient struct {
	ownsandclient.Client
	provider *ackFixtureProvider
}

func (c *ackFixtureClient) OpenFileWrite(sandboxID string, params ownsand.FileWriteParams) (ownsandclient.FileWrite, error) {
	write, err := c.Client.OpenFileWrite(sandboxID, params)
	if err != nil {
		return nil, err
	}
	return &ackFixtureWrite{FileWrite: write, provider: c.provider}, nil
}

type ackFixtureWrite struct {
	ownsandclient.FileWrite
	provider *ackFixtureProvider
}

// elapsedDeadlineContext models a caller deadline that has passed while its
// context still reports no error, as when a deadline timer callback has not
// fired yet.
type elapsedDeadlineContext struct {
	context.Context
	elapsed atomic.Bool
}

func (c *elapsedDeadlineContext) Deadline() (time.Time, bool) {
	if c.elapsed.Load() {
		return time.Now().Add(-time.Second), true
	}
	return c.Context.Deadline()
}

type lateAckTrigger struct {
	expire func(error)
}

func (w *ackFixtureWrite) WriteChunk(ctx context.Context, offset int64, data []byte) (*ownsandv1.WriteFileResponse, error) {
	if w.provider.beforeForward != nil {
		if err := w.provider.beforeForward(ctx); err != nil {
			return nil, err
		}
	}
	res, err := w.FileWrite.WriteChunk(ctx, offset, data)
	if err != nil {
		return nil, err
	}
	w.provider.forwarded.Add(1)
	if w.provider.afterAck != nil {
		if err := w.provider.afterAck(ctx); err != nil {
			return res, err
		}
	}
	return res, nil
}

func (w *ackFixtureWrite) Finish(ctx context.Context, offset int64, data []byte, sizeBytes int64, mode uint32) (*ownsandv1.WriteFileResponse, error) {
	if w.provider.beforeForward != nil {
		if err := w.provider.beforeForward(ctx); err != nil {
			return nil, err
		}
	}
	res, err := w.FileWrite.Finish(ctx, offset, data, sizeBytes, mode)
	if err != nil {
		return nil, err
	}
	w.provider.forwarded.Add(1)
	if w.provider.afterAck != nil {
		if err := w.provider.afterAck(ctx); err != nil {
			return res, err
		}
	}
	return res, nil
}

func TestDevSessionFileWriteCapacityReleasedOnAcknowledgedCanceledFinish(t *testing.T) {
	t.Parallel()
	var late atomic.Pointer[lateAckTrigger]
	provider := &ackFixtureProvider{Fake: ownsandfake.New()}
	provider.afterAck = func(context.Context) error {
		trigger := late.Load()
		if trigger == nil {
			return nil
		}
		trigger.expire(context.Canceled)
		return context.Canceled
	}
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := meterProvider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	w := newWorkWorldWithOptions(t, provider.Fake, layers.Options{OwnSand: provider, DevSessionTiming: devsession.Timing{}},
		func(o *app.Options) { o.Metrics = meterProvider })
	s, _ := w.runningSession(t)

	handler := w.env.App.Handler()
	httpClient, baseURL := startStreamH2C(t, http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Test-Write-Late-Ack") == "true" {
			req.Header.Del("Connect-Timeout-Ms")
			c := &expiringContext{done: make(chan struct{})}
			c.Context = req.Context()
			late.Store(&lateAckTrigger{expire: c.expire})
			req = req.WithContext(c)
		}
		handler.ServeHTTP(rw, req)
	}), 1<<16)

	client := sandrunv1connect.NewDevSessionServiceClient(httpClient, baseURL)
	write := func(path, id string, offset int64, data []byte, final, lateAck bool) (*sandrunv1.WriteDevSessionFileResponse, error) {
		req := connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(), WriteId: id,
			Path: path, Offset: offset, Data: data, Final: final,
		})
		req.Header().Set("Authorization", "Bearer "+testenv.UserTokenPrefix+w.org.Member)
		if lateAck {
			req.Header().Set("X-Test-Write-Late-Ack", "true")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		res, err := client.WriteDevSessionFile(ctx, req)
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}

	const openWrites = 63
	for i := range openWrites {
		res, err := write("open.txt", api.NewID(), 0, []byte("a"), false, false)
		if err != nil || res.GetLength() != 1 || res.GetFinished() {
			t.Fatalf("open write %d: %v, %v", i, res, err)
		}
	}
	if got := uploadTransferBytes(t, reader); got != openWrites {
		t.Fatalf("upload transfer bytes after %d open writes = %d, want %d", openWrites, got, openWrites)
	}

	finalID := api.NewID()
	_, err := write("fixture.txt", finalID, 0, []byte("abc"), true, true)
	var rpcErr *connect.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeCanceled || rpcErr.Message() != context.Canceled.Error() {
		t.Fatalf("canceled acknowledged finish returned %v, want canceled %q", err, context.Canceled.Error())
	}
	if got := uploadTransferBytes(t, reader); got != openWrites+3 {
		t.Fatalf("upload transfer bytes after acknowledged canceled finish = %d, want %d", got, openWrites+3)
	}
	late.Store(nil)

	if res, err := write("open.txt", api.NewID(), 0, []byte("a"), false, false); err != nil || res.GetFinished() {
		t.Fatalf("open write after acknowledged canceled finish at capacity: %v, %v", res, err)
	}
	if got := uploadTransferBytes(t, reader); got != openWrites+4 {
		t.Fatalf("upload transfer bytes after the next open write = %d, want %d", got, openWrites+4)
	}

	res, err := write("fixture.txt", finalID, 0, []byte("abc"), true, false)
	if err != nil || !res.GetFinished() || res.GetOffset() != 0 || res.GetLength() != 3 || res.GetSizeBytes() != 3 {
		t.Fatalf("replay of acknowledged canceled finish at capacity: %v, %v", res, err)
	}
	if got := uploadTransferBytes(t, reader); got != openWrites+7 {
		t.Fatalf("upload transfer bytes after replaying the finish = %d, want %d", got, openWrites+7)
	}
}

func uploadTransferBytes(t *testing.T, reader *sdkmetric.ManualReader) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	want := attribute.NewSet(attribute.String("direction", "upload"), attribute.String("guest_os", "LINUX"))
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "sandrun_dev_session_transfer_bytes" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("transfer metric data = %T, want Sum[int64]", m.Data)
			}
			for _, dp := range sum.DataPoints {
				if !dp.Attributes.Equals(&want) {
					t.Fatalf("transfer metric labels = %v, want %v", dp.Attributes.ToSlice(), want.ToSlice())
				}
				total += dp.Value
			}
		}
	}
	return total
}

func TestDevSessionFileWriteAccountingOnLateAck(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                string
		final               bool
		lateAck             bool
		rejectBeforeForward bool
		elapsedDeadline     bool
		contextErr          error
		wantCode            connect.Code
		wantMessage         string
		wantBytes           int64
		wantForwarded       int32
	}{
		{name: "successful chunk", wantBytes: 3, wantForwarded: 1},
		{name: "late acknowledged chunk", lateAck: true, contextErr: context.DeadlineExceeded, wantCode: connect.CodeDeadlineExceeded, wantBytes: 3, wantForwarded: 1},
		{name: "canceled late acknowledged chunk", lateAck: true, contextErr: context.Canceled, wantCode: connect.CodeCanceled, wantBytes: 3, wantForwarded: 1},
		{name: "elapsed deadline late acknowledged chunk", lateAck: true, elapsedDeadline: true, contextErr: context.DeadlineExceeded, wantCode: connect.CodeDeadlineExceeded, wantMessage: "request deadline exceeded", wantBytes: 3, wantForwarded: 1},
		{name: "late acknowledged finish", final: true, lateAck: true, contextErr: context.Canceled, wantCode: connect.CodeCanceled, wantBytes: 3, wantForwarded: 1},
		{name: "elapsed deadline late acknowledged finish", final: true, lateAck: true, elapsedDeadline: true, contextErr: context.DeadlineExceeded, wantCode: connect.CodeDeadlineExceeded, wantMessage: "request deadline exceeded", wantBytes: 3, wantForwarded: 1},
		{name: "rejected before forwarding", rejectBeforeForward: true, contextErr: context.Canceled, wantCode: connect.CodeCanceled, wantBytes: 0, wantForwarded: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var late atomic.Pointer[lateAckTrigger]
			provider := &ackFixtureProvider{Fake: ownsandfake.New()}
			hook := func(context.Context) error {
				if c := late.Load(); c != nil {
					c.expire(tc.contextErr)
				}
				return tc.contextErr
			}
			if tc.lateAck {
				provider.afterAck = hook
			}
			if tc.rejectBeforeForward {
				provider.beforeForward = hook
			}
			reader := sdkmetric.NewManualReader()
			meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() {
				if err := meterProvider.Shutdown(context.Background()); err != nil {
					t.Error(err)
				}
			})
			w := newWorkWorldWithOptions(t, provider.Fake, layers.Options{OwnSand: provider, DevSessionTiming: devsession.Timing{}},
				func(o *app.Options) { o.Metrics = meterProvider })
			s, _ := w.runningSession(t)

			handler := w.env.App.Handler()
			httpClient, baseURL := startStreamH2C(t, http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				if req.Header.Get("X-Test-Write-Late-Ack") == "true" {
					// End the server context after forwarding but keep the
					// client able to receive the handler's context error.
					req.Header.Del("Connect-Timeout-Ms")
					if tc.elapsedDeadline {
						c := &elapsedDeadlineContext{Context: req.Context()}
						late.Store(&lateAckTrigger{expire: func(error) { c.elapsed.Store(true) }})
						req = req.WithContext(c)
					} else {
						c := &expiringContext{done: make(chan struct{})}
						c.Context = req.Context()
						late.Store(&lateAckTrigger{expire: c.expire})
						req = req.WithContext(c)
					}
				}
				handler.ServeHTTP(rw, req)
			}), 1<<16)

			client := sandrunv1connect.NewDevSessionServiceClient(httpClient, baseURL)
			req := connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
				OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(), WriteId: api.NewID(),
				Path: "fixture.txt", Data: []byte("abc"), Final: tc.final,
			})
			req.Header().Set("Authorization", "Bearer "+testenv.UserTokenPrefix+w.org.Member)
			if tc.contextErr != nil {
				req.Header().Set("X-Test-Write-Late-Ack", "true")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			res, err := client.WriteDevSessionFile(ctx, req)
			if tc.contextErr == nil {
				if err != nil || res.Msg.GetLength() != 3 || res.Msg.GetFinished() != tc.final {
					t.Fatalf("write returned %v, %v; want length 3 finished %t", res, err, tc.final)
				}
			} else {
				var rpcErr *connect.Error
				wantMessage := tc.contextErr.Error()
				if tc.wantMessage != "" {
					wantMessage = tc.wantMessage
				}
				if ctx.Err() != nil || !errors.As(err, &rpcErr) || rpcErr.Code() != tc.wantCode || rpcErr.Message() != wantMessage {
					t.Fatalf("write returned %v with client context %v, want server response %s %q", err, ctx.Err(), tc.wantCode, wantMessage)
				}
			}
			if got := provider.forwarded.Load(); got != tc.wantForwarded {
				t.Fatalf("forwarded chunks = %d, want %d", got, tc.wantForwarded)
			}
			if got := uploadTransferBytes(t, reader); got != tc.wantBytes {
				t.Fatalf("upload transfer bytes = %d, want %d", got, tc.wantBytes)
			}
		})
	}
}
