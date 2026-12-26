// SPDX-License-Identifier: FSL-1.1-ALv2

package ownsandclient_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

func TestInstrumentedCountsLogsAndReportsUnauthenticated(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	m, err := metrics.New(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	fake := ownsandfake.New()
	key := "osk_" + strings.Repeat("a", 43)
	fake.AddOrg("org-1", key)
	inner, _ := fake.New("org-1", key)
	unauth := 0
	c := &ownsandclient.Instrumented{Inner: inner, Metrics: m, Logger: slog.New(slog.NewJSONHandler(&logs, nil)), OrganizationID: "sandrun-org", OnUnauthenticated: func() { unauth++ }}
	ctx := context.Background()
	if _, err := c.ListDevices(ctx); err != nil {
		t.Fatal(err)
	}
	fake.RevokeKey("org-1")
	if _, err := c.ListDevices(ctx); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("revoked: %v", err)
	}
	if unauth != 1 {
		t.Fatalf("OnUnauthenticated ran %d times", unauth)
	}
	if !strings.Contains(logs.String(), `"rpc":"ListDevices","code":"ok"`) || !strings.Contains(logs.String(), `"code":"unauthenticated"`) ||
		strings.Contains(logs.String(), key) {
		t.Fatalf("logs: %s", logs.String())
	}
	got := ownsandCallCounts(t, reader)
	if got["ListDevices/ok"] != 1 || got["ListDevices/unauthenticated"] != 1 {
		t.Fatalf("metrics %v", got)
	}
	if ownsandclient.Code(nil) != "ok" || ownsandclient.Code(context.Canceled) != "canceled" {
		t.Fatal("code strings")
	}
}

func TestCodeKeepsExplicitConnectCodes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "success", err: nil, want: "ok"},
		{name: "bare canceled", err: context.Canceled, want: "canceled"},
		{name: "bare deadline", err: context.DeadlineExceeded, want: "deadline_exceeded"},
		{name: "wrapped canceled", err: fmt.Errorf("call: %w", context.Canceled), want: "canceled"},
		{name: "wrapped deadline", err: fmt.Errorf("call: %w", context.DeadlineExceeded), want: "deadline_exceeded"},
		{name: "plain error", err: errors.New("boom"), want: "unknown"},
		{name: "explicit code", err: connect.NewError(connect.CodeNotFound, errors.New("missing")), want: "not_found"},
		{
			name: "unavailable wrapping deadline",
			err:  connect.NewError(connect.CodeUnavailable, fmt.Errorf("relay: %w", context.DeadlineExceeded)),
			want: "unavailable",
		},
		{
			name: "unavailable wrapping canceled",
			err:  connect.NewError(connect.CodeUnavailable, fmt.Errorf("relay: %w", context.Canceled)),
			want: "unavailable",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := ownsandclient.Code(test.err); got != test.want {
				t.Fatalf("Code(%v) = %q, want %q", test.err, got, test.want)
			}
		})
	}
}

// failingClient fails every listing with err.
type failingClient struct {
	ownsandclient.Client
	err error
}

func (c failingClient) ListDevices(context.Context) ([]*ownsandv1.Device, error) { return nil, c.err }

// TestInstrumentedReportsExplicitCodeWrappingContextError checks that the
// metric label, the log code and the returned status agree when the cause of
// an explicit Connect code wraps a context error.
func TestInstrumentedReportsExplicitCodeWrappingContextError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "unavailable wrapping deadline",
			err:  connect.NewError(connect.CodeUnavailable, fmt.Errorf("relay: %w", context.DeadlineExceeded)),
			want: "unavailable",
		},
		{
			name: "unavailable wrapping canceled",
			err:  connect.NewError(connect.CodeUnavailable, fmt.Errorf("relay: %w", context.Canceled)),
			want: "unavailable",
		},
		{name: "uncoded deadline", err: fmt.Errorf("relay: %w", context.DeadlineExceeded), want: "deadline_exceeded"},
		{name: "uncoded canceled", err: context.Canceled, want: "canceled"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
			m, err := metrics.New(provider)
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			client := &ownsandclient.Instrumented{
				Inner: failingClient{err: test.err}, Metrics: m,
				Logger: slog.New(slog.NewJSONHandler(&logs, nil)), OrganizationID: "sandrun-org",
			}
			_, gotErr := client.ListDevices(t.Context())
			if gotErr == nil {
				t.Fatal("ListDevices succeeded")
			}
			if got := ownsandclient.Code(gotErr); got != test.want {
				t.Fatalf("returned error code = %q, want %q", got, test.want)
			}
			if got := ownsandCallCounts(t, reader); !maps.Equal(got, map[string]int64{"ListDevices/" + test.want: 1}) {
				t.Fatalf("metrics = %v, want one ListDevices/%s", got, test.want)
			}
			if log := logs.String(); !strings.Contains(log, `"rpc":"ListDevices","code":"`+test.want+`"`) {
				t.Fatalf("log = %s, want code %q", log, test.want)
			}
		})
	}
}

func TestInstrumentedListDevicesCountsPageResults(t *testing.T) {
	t.Parallel()

	const nextToken = "next-page"
	tests := []struct {
		name          string
		paginate      bool
		wantError     connect.Code
		wantDevices   []string
		invalidations int
		counts        map[string]int64
	}{
		{
			name: "one successful page", wantDevices: []string{"device-1"},
			counts: map[string]int64{"ListDevices/ok": 1},
		},
		{
			name: "two successful pages", paginate: true, wantDevices: []string{"device-1", "device-2"},
			counts: map[string]int64{"ListDevices/ok": 2},
		},
		{
			name: "second page unavailable", paginate: true, wantError: connect.CodeUnavailable,
			counts: map[string]int64{"ListDevices/ok": 1, "ListDevices/unavailable": 1},
		},
		{
			name: "second page rejects key", paginate: true, wantError: connect.CodeUnauthenticated,
			invalidations: 1, counts: map[string]int64{"ListDevices/ok": 1, "ListDevices/unauthenticated": 1},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			procedure := ownsandv1connect.DeviceServiceListDevicesProcedure
			mux := http.NewServeMux()
			mux.Handle(procedure, connect.NewUnaryHandler(procedure,
				func(_ context.Context, req *connect.Request[ownsandv1.ListDevicesRequest]) (*connect.Response[ownsandv1.ListDevicesResponse], error) {
					switch token := req.Msg.GetPageToken(); token {
					case "":
						if test.paginate {
							return connect.NewResponse(&ownsandv1.ListDevicesResponse{
								Devices: []*ownsandv1.Device{{DeviceId: "device-1"}}, NextPageToken: nextToken,
							}), nil
						}
					case nextToken:
						if !test.paginate {
							t.Error("unexpected second page")
						}
					default:
						t.Errorf("unexpected page token %q", token)
						return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("unexpected page token"))
					}
					if test.wantError != 0 {
						return nil, connect.NewError(test.wantError, errors.New("list failed"))
					}
					id := "device-1"
					if req.Msg.GetPageToken() == nextToken {
						id = "device-2"
					}
					return connect.NewResponse(&ownsandv1.ListDevicesResponse{
						Devices: []*ownsandv1.Device{{DeviceId: id}},
					}), nil
				}))
			server := httptest.NewUnstartedServer(mux)
			server.Config.Protocols = new(http.Protocols)
			server.Config.Protocols.SetUnencryptedHTTP2(true)
			server.Start()
			t.Cleanup(server.Close)

			key := "osk_" + strings.Repeat("a", 43)
			inner, err := (ownsandclient.SDKFactory{BaseURL: server.URL}).New("ownsand-org", key)
			if err != nil {
				t.Fatal(err)
			}
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
			m, err := metrics.New(provider)
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			invalidations := 0
			client := &ownsandclient.Instrumented{
				Inner: inner, Metrics: m, Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
				OrganizationID: "sandrun-org", OnUnauthenticated: func() { invalidations++ },
			}
			devices, err := client.ListDevices(t.Context())
			if (err == nil) != (test.wantError == 0) || (err != nil && connect.CodeOf(err) != test.wantError) {
				t.Fatalf("ListDevices error = %v, want code %d", err, test.wantError)
			}
			var ids []string
			for _, device := range devices {
				ids = append(ids, device.GetDeviceId())
			}
			if !slices.Equal(ids, test.wantDevices) {
				t.Fatalf("device IDs = %v, want %v", ids, test.wantDevices)
			}
			if got := ownsandCallCounts(t, reader); !maps.Equal(got, test.counts) {
				t.Fatalf("metrics = %v, want %v", got, test.counts)
			}
			if invalidations != test.invalidations {
				t.Fatalf("invalidations = %d, want %d", invalidations, test.invalidations)
			}
			log := logs.String()
			if strings.Count(log, "\n") != 1 || !strings.Contains(log, `"msg":"ownsand_call"`) ||
				!strings.Contains(log, `"rpc":"ListDevices","code":"`+ownsandclient.Code(err)+`"`) ||
				strings.Contains(log, key) {
				t.Fatalf("listing log: %s", log)
			}
		})
	}
}

func TestInstrumentedTemplateGuestOSCountsAlternateClientLookup(t *testing.T) {
	const templateID = "target-template"
	tests := []struct {
		name          string
		revoke        bool
		wantGuest     ownsandv1.GuestOs
		wantError     connect.Code
		invalidations int
		counts        map[string]int64
	}{
		{name: "success", wantGuest: ownsandv1.GuestOs_GUEST_OS_LINUX, counts: map[string]int64{"ListTemplates/ok": 1}},
		{name: "template missing", wantError: connect.CodeNotFound, counts: map[string]int64{"ListTemplates/not_found": 1}},
		{
			name: "key rejected", revoke: true, wantError: connect.CodeUnauthenticated, invalidations: 1,
			counts: map[string]int64{"ListTemplates/unauthenticated": 1},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
			m, err := metrics.New(provider)
			if err != nil {
				t.Fatal(err)
			}
			fake := ownsandfake.New()
			key := "osk_" + strings.Repeat("a", 43)
			fake.AddOrg("org-1", key)
			if test.wantError != connect.CodeNotFound {
				fake.SetTemplate("org-1", templateID, ownsandv1.GuestOs_GUEST_OS_LINUX)
			}
			inner, _ := fake.New("org-1", key)
			if test.revoke {
				fake.RevokeKey("org-1")
			}
			var logs bytes.Buffer
			invalidations := 0
			client := &ownsandclient.Instrumented{
				Inner: inner, Metrics: m, Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
				OrganizationID: "sandrun-org", OnUnauthenticated: func() { invalidations++ },
			}
			guest, err := client.TemplateGuestOS(t.Context(), templateID)
			if guest != test.wantGuest || (err == nil) != (test.wantError == 0) ||
				(err != nil && connect.CodeOf(err) != test.wantError) {
				t.Fatalf("lookup = (%s, %v), want guest %s and error code %d", guest, err, test.wantGuest, test.wantError)
			}
			if got := ownsandCallCounts(t, reader); !maps.Equal(got, test.counts) {
				t.Fatalf("metrics = %v, want %v", got, test.counts)
			}
			if invalidations != test.invalidations {
				t.Fatalf("invalidations = %d, want %d", invalidations, test.invalidations)
			}
			log := logs.String()
			if strings.Count(log, "\n") != 1 || !strings.Contains(log, `"rpc":"ListTemplates","code":"`+ownsandclient.Code(err)+`"`) ||
				strings.Contains(log, key) {
				t.Fatalf("lookup log: %s", log)
			}
		})
	}
}

func ownsandCallCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, metric := range sm.Metrics {
			if metric.Name != "sandrun_ownsand_calls" {
				continue
			}
			for _, dp := range metric.Data.(metricdata.Sum[int64]).DataPoints {
				rpc, hasRPC := dp.Attributes.Value("rpc")
				code, hasCode := dp.Attributes.Value("code")
				if !hasRPC || !hasCode || dp.Attributes.Len() != 2 {
					t.Fatalf("unexpected OwnSand metric attributes: %v", dp.Attributes.ToSlice())
				}
				got[rpc.AsString()+"/"+code.AsString()] = dp.Value
			}
		}
	}
	return got
}

func TestInventoryScansRejectRepeatedPageTokens(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name       string
		nextTokens []string
	}{
		{name: "same page", nextTokens: []string{"first", "first"}},
		{name: "earlier page", nextTokens: []string{"first", "second", "first"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var deviceCalls, templateCalls atomic.Int32
			nextPage := func(token string, calls *atomic.Int32) (string, error) {
				i := int(calls.Add(1)) - 1
				if i >= len(test.nextTokens) {
					t.Errorf("unexpected repeat request for page token %q", token)
					return "", connect.NewError(connect.CodeInvalidArgument, errors.New("unexpected page request"))
				}
				wantToken := ""
				if i > 0 {
					wantToken = test.nextTokens[i-1]
				}
				if token != wantToken {
					t.Errorf("request %d used page token %q, want %q", i+1, token, wantToken)
				}
				return test.nextTokens[i], nil
			}

			mux := http.NewServeMux()
			devicesProcedure := ownsandv1connect.DeviceServiceListDevicesProcedure
			mux.Handle(devicesProcedure, connect.NewUnaryHandler(devicesProcedure,
				func(_ context.Context, req *connect.Request[ownsandv1.ListDevicesRequest]) (*connect.Response[ownsandv1.ListDevicesResponse], error) {
					next, err := nextPage(req.Msg.GetPageToken(), &deviceCalls)
					if err != nil {
						return nil, err
					}
					return connect.NewResponse(&ownsandv1.ListDevicesResponse{
						Devices: []*ownsandv1.Device{{DeviceId: "device"}}, NextPageToken: next,
					}), nil
				}))
			templatesProcedure := ownsandv1connect.SnapshotServiceListTemplatesProcedure
			mux.Handle(templatesProcedure, connect.NewUnaryHandler(templatesProcedure,
				func(_ context.Context, req *connect.Request[ownsandv1.ListTemplatesRequest]) (*connect.Response[ownsandv1.ListTemplatesResponse], error) {
					next, err := nextPage(req.Msg.GetPageToken(), &templateCalls)
					if err != nil {
						return nil, err
					}
					return connect.NewResponse(&ownsandv1.ListTemplatesResponse{NextPageToken: next}), nil
				}))
			server := httptest.NewUnstartedServer(mux)
			server.Config.Protocols = new(http.Protocols)
			server.Config.Protocols.SetUnencryptedHTTP2(true)
			server.Start()
			t.Cleanup(server.Close)

			key := "osk_" + strings.Repeat("a", 43)
			client, err := (ownsandclient.SDKFactory{BaseURL: server.URL}).New("ownsand-org", key)
			if err != nil {
				t.Fatal(err)
			}
			devices, err := client.ListDevices(t.Context())
			if devices != nil || connect.CodeOf(err) != connect.CodeInternal {
				t.Errorf("ListDevices = (%v, %v), want no devices and an internal error", devices, err)
			}
			guest, err := client.TemplateGuestOS(t.Context(), "missing-template")
			if guest != ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED || connect.CodeOf(err) != connect.CodeInternal {
				t.Errorf("TemplateGuestOS = (%v, %v), want no guest OS and an internal error", guest, err)
			}
			wantCalls := int32(len(test.nextTokens))
			if devices, templates := deviceCalls.Load(), templateCalls.Load(); devices != wantCalls || templates != wantCalls {
				t.Errorf("device calls = %d, template calls = %d, want %d each", devices, templates, wantCalls)
			}
		})
	}
}

func TestInstrumentedTemplateGuestOSCountsRPCResults(t *testing.T) {
	const (
		orgID      = "ownsand-org"
		templateID = "target-template"
		snapshotID = "source-snapshot"
		nextToken  = "next-page"
		linux      = ownsandv1.GuestOs_GUEST_OS_LINUX
	)
	tests := []struct {
		name          string
		paginate      bool
		hasTemplate   bool
		hasNextPage   bool
		listError     connect.Code
		snapshotError connect.Code
		// snapshotHTTP401 answers GetSnapshot with a plain HTTP 401, as an
		// intermediary does, instead of a Connect error.
		snapshotHTTP401 bool
		// wantLogRPC is the RPC of the lookup log; empty means ListTemplates.
		wantLogRPC    string
		wantGuest     ownsandv1.GuestOs
		wantError     connect.Code
		invalidations int
		counts        map[string]int64
	}{
		{
			name: "match on second page", paginate: true, hasTemplate: true, wantGuest: linux,
			counts: map[string]int64{"ListTemplates/ok": 2, "GetSnapshot/ok": 1},
		},
		{
			name: "match on first page with more pages", hasTemplate: true, hasNextPage: true, wantGuest: linux,
			counts: map[string]int64{"ListTemplates/ok": 1, "GetSnapshot/ok": 1},
		},
		{
			name: "snapshot unavailable", hasTemplate: true,
			snapshotError: connect.CodeUnavailable, wantError: connect.CodeUnavailable, wantLogRPC: "GetSnapshot",
			counts: map[string]int64{"ListTemplates/ok": 1, "GetSnapshot/unavailable": 1},
		},
		{
			name: "local miss", paginate: true, wantError: connect.CodeNotFound,
			counts: map[string]int64{"ListTemplates/ok": 2},
		},
		{
			name: "key rejected by list", listError: connect.CodeUnauthenticated,
			wantError: connect.CodeUnauthenticated, invalidations: 1,
			counts: map[string]int64{"ListTemplates/unauthenticated": 1},
		},
		{
			name: "second page unavailable", paginate: true, listError: connect.CodeUnavailable,
			wantError: connect.CodeUnavailable,
			counts:    map[string]int64{"ListTemplates/ok": 1, "ListTemplates/unavailable": 1},
		},
		{
			name: "key rejected by snapshot", hasTemplate: true, snapshotError: connect.CodeUnauthenticated,
			wantError: connect.CodeUnauthenticated, invalidations: 1, wantLogRPC: "GetSnapshot",
			counts: map[string]int64{"ListTemplates/ok": 1, "GetSnapshot/unauthenticated": 1},
		},
		{
			name: "intermediary 401 on snapshot", hasTemplate: true, snapshotHTTP401: true,
			wantError: connect.CodeUnauthenticated, wantLogRPC: "GetSnapshot",
			counts: map[string]int64{"ListTemplates/ok": 1, "GetSnapshot/unauthenticated": 1},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var snapshots atomic.Int32
			mux := http.NewServeMux()
			listProcedure := ownsandv1connect.SnapshotServiceListTemplatesProcedure
			mux.Handle(listProcedure, connect.NewUnaryHandler(listProcedure,
				func(_ context.Context, req *connect.Request[ownsandv1.ListTemplatesRequest]) (*connect.Response[ownsandv1.ListTemplatesResponse], error) {
					token := req.Msg.GetPageToken()
					if test.paginate && token == "" {
						return connect.NewResponse(&ownsandv1.ListTemplatesResponse{NextPageToken: nextToken}), nil
					}
					if (test.paginate && token != nextToken) || (!test.paginate && token != "") {
						t.Errorf("unexpected page token %q", token)
					}
					if test.listError != 0 {
						return nil, connect.NewError(test.listError, errors.New("list failed"))
					}
					res := &ownsandv1.ListTemplatesResponse{}
					if test.hasTemplate {
						res.Templates = []*ownsandv1.Template{{TemplateId: templateID, SnapshotId: snapshotID}}
					}
					if test.hasNextPage {
						res.NextPageToken = nextToken
					}
					return connect.NewResponse(res), nil
				}))
			getProcedure := ownsandv1connect.SnapshotServiceGetSnapshotProcedure
			getSnapshot := connect.NewUnaryHandler(getProcedure,
				func(_ context.Context, req *connect.Request[ownsandv1.GetSnapshotRequest]) (*connect.Response[ownsandv1.GetSnapshotResponse], error) {
					snapshots.Add(1)
					if req.Msg.GetSnapshotId() != snapshotID {
						t.Errorf("snapshot ID = %q, want %q", req.Msg.GetSnapshotId(), snapshotID)
					}
					if test.snapshotError != 0 {
						return nil, connect.NewError(test.snapshotError, errors.New("snapshot failed"))
					}
					return connect.NewResponse(&ownsandv1.GetSnapshotResponse{Snapshot: &ownsandv1.Snapshot{GuestOs: linux}}), nil
				})
			if test.snapshotHTTP401 {
				mux.HandleFunc(getProcedure, func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusUnauthorized)
				})
			} else {
				mux.Handle(getProcedure, getSnapshot)
			}
			server := httptest.NewUnstartedServer(mux)
			server.Config.Protocols = new(http.Protocols)
			server.Config.Protocols.SetUnencryptedHTTP2(true)
			server.Start()
			t.Cleanup(server.Close)

			key := "osk_" + strings.Repeat("a", 43)
			inner, err := (ownsandclient.SDKFactory{BaseURL: server.URL}).New(orgID, key)
			if err != nil {
				t.Fatal(err)
			}
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
			m, err := metrics.New(provider)
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			invalidations := 0
			client := &ownsandclient.Instrumented{
				Inner: inner, Metrics: m, Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
				OrganizationID: "sandrun-org", OnUnauthenticated: func() { invalidations++ },
			}
			guest, err := client.TemplateGuestOS(t.Context(), templateID)
			if guest != test.wantGuest || (err == nil) != (test.wantError == 0) ||
				(err != nil && connect.CodeOf(err) != test.wantError) {
				t.Fatalf("lookup = (%s, %v), want guest %s and error code %d", guest, err, test.wantGuest, test.wantError)
			}
			if !test.hasTemplate && snapshots.Load() != 0 {
				t.Fatalf("unexpected snapshot requests: %d", snapshots.Load())
			}
			if invalidations != test.invalidations {
				t.Fatalf("invalidations = %d, want %d", invalidations, test.invalidations)
			}
			if got := ownsandCallCounts(t, reader); !maps.Equal(got, test.counts) {
				t.Fatalf("metrics = %v, want %v", got, test.counts)
			}
			log := logs.String()
			wantLogRPC := test.wantLogRPC
			if wantLogRPC == "" {
				wantLogRPC = "ListTemplates"
			}
			if strings.Count(log, "\n") != 1 || !strings.Contains(log, `"msg":"ownsand_call"`) ||
				!strings.Contains(log, `"rpc":"`+wantLogRPC+`","code":"`+ownsandclient.Code(err)+`"`) ||
				!strings.Contains(log, `"ownsand_template_id":"`+templateID+`"`) || strings.Contains(log, key) {
				t.Fatalf("lookup log: %s", log)
			}
		})
	}
}

func TestSDKDeleteSandboxDeadline(t *testing.T) {
	client := newDeleteSandboxFixture(t, http.NotFoundHandler())
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()

	if _, err := client.DeleteSandbox(ctx, "sandbox-1"); connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("DeleteSandbox error = %v, want deadline_exceeded", err)
	}
}

func TestSDKDeleteSandboxCancellation(t *testing.T) {
	const wait = 5 * time.Second
	testCtx := t.Context()
	arrived := make(chan string)
	canceled := make(chan struct{})
	client := newDeleteSandboxFixture(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case arrived <- r.URL.Path:
		case <-r.Context().Done():
			return
		case <-testCtx.Done():
			return
		}
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-testCtx.Done():
		}
	}))

	ctx, cancel := context.WithCancel(testCtx)
	defer cancel()

	result := make(chan error, 1)
	go func() {
		_, err := client.DeleteSandbox(ctx, "sandbox-1")
		result <- err
	}()

	select {
	case path := <-arrived:
		if want := ownsandv1connect.SandboxServiceDeleteSandboxProcedure; path != want {
			t.Fatalf("request path = %q, want %q", path, want)
		}
	case err := <-result:
		t.Fatalf("DeleteSandbox returned before reaching the h2c fixture: %v", err)
	case <-time.After(wait):
		t.Fatal("timed out waiting for DeleteSandbox to reach the h2c fixture")
	}

	cancel()
	select {
	case err := <-result:
		if connect.CodeOf(err) != connect.CodeCanceled {
			t.Fatalf("DeleteSandbox error = %v, want canceled", err)
		}
	case <-time.After(wait):
		t.Fatal("timed out waiting for DeleteSandbox to return after cancellation")
	}
	select {
	case <-canceled:
	case <-time.After(wait):
		t.Fatal("the server did not observe request cancellation")
	}
}

func newDeleteSandboxFixture(t *testing.T, handler http.Handler) ownsandclient.Client {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.Config.Protocols = new(http.Protocols)
	server.Config.Protocols.SetUnencryptedHTTP2(true)
	server.Start()
	t.Cleanup(server.Close)

	factory := ownsandclient.SDKFactory{BaseURL: server.URL}
	client, err := factory.New("org-1", "osk_"+strings.Repeat("a", 43))
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// listDevicesErrorClient fails ListDevices with err and every other call too.
type listDevicesErrorClient struct {
	ownsandclient.Client
	err error
}

func (c listDevicesErrorClient) ListDevices(context.Context) ([]*ownsandv1.Device, error) {
	return nil, c.err
}

// TestInstrumentedInvalidatesOnlyOnWireUnauthenticated verifies that an
// intermediary's plain HTTP 401, which the Connect client reports as
// unauthenticated, does not mark a valid key INVALID.
func TestInstrumentedInvalidatesOnlyOnWireUnauthenticated(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name             string
		err              error
		wantInvalidation int
	}{
		{name: "wire unauthenticated", err: connect.NewWireError(connect.CodeUnauthenticated, errors.New("invalid API key")), wantInvalidation: 1},
		{name: "intermediary unauthenticated", err: connect.NewError(connect.CodeUnauthenticated, errors.New("proxy authentication required"))},
		{name: "wire unavailable", err: connect.NewWireError(connect.CodeUnavailable, errors.New("device busy"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, err := metrics.New(sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewManualReader())))
			if err != nil {
				t.Fatal(err)
			}
			invalidations := 0
			c := &ownsandclient.Instrumented{
				Inner: listDevicesErrorClient{err: tc.err}, Metrics: m, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
				OrganizationID: "sandrun-org", OnUnauthenticated: func() { invalidations++ },
			}
			if _, err := c.ListDevices(t.Context()); connect.CodeOf(err) != connect.CodeOf(tc.err) {
				t.Fatalf("ListDevices error = %v, want code %s", err, connect.CodeOf(tc.err))
			}
			if invalidations != tc.wantInvalidation {
				t.Fatalf("invalidations = %d, want %d", invalidations, tc.wantInvalidation)
			}
		})
	}
}

// TestSDKPauseAndResumeSandbox sends the pause and the resume of one sandbox to
// the OwnSand API and returns the sandbox that it answers.
func TestSDKPauseAndResumeSandbox(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle(ownsandv1connect.SandboxServicePauseSandboxProcedure, connect.NewUnaryHandler(ownsandv1connect.SandboxServicePauseSandboxProcedure,
		func(_ context.Context, req *connect.Request[ownsandv1.PauseSandboxRequest]) (*connect.Response[ownsandv1.PauseSandboxResponse], error) {
			return connect.NewResponse(&ownsandv1.PauseSandboxResponse{Sandbox: &ownsandv1.Sandbox{
				OrganizationId: req.Msg.GetOrganizationId(), SandboxId: req.Msg.GetSandboxId(), State: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED}}), nil
		}))
	mux.Handle(ownsandv1connect.SandboxServiceResumeSandboxProcedure, connect.NewUnaryHandler(ownsandv1connect.SandboxServiceResumeSandboxProcedure,
		func(context.Context, *connect.Request[ownsandv1.ResumeSandboxRequest]) (*connect.Response[ownsandv1.ResumeSandboxResponse], error) {
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("no free capacity"))
		}))
	client := newDeleteSandboxFixture(t, mux)
	sb, err := client.PauseSandbox(t.Context(), "sandbox-1")
	if err != nil || sb.GetSandboxId() != "sandbox-1" || sb.GetOrganizationId() == "" || sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("PauseSandbox = %v, %v", sb, err)
	}
	sb, err = client.ResumeSandbox(t.Context(), "sandbox-1")
	if sb != nil || connect.CodeOf(err) != connect.CodeUnavailable || !connect.IsWireError(err) {
		t.Fatalf("ResumeSandbox = %v, %v, want a wire unavailable error", sb, err)
	}
}
