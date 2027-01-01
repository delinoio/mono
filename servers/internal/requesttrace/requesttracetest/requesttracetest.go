// SPDX-License-Identifier: FSL-1.1-ALv2

// Package requesttracetest checks the request spans of a production handler:
// it sends requests to the handler and returns what a fake OTLP/HTTP receiver
// got from the shared telemetry package.
package requesttracetest

import (
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/servers/internal/telemetry"
)

// Secret is the sensitive value of the requests that Check sends.
const Secret = "synthetic-sensitive-value"

const (
	traceID  = "4bf92f3577b34da6a3ce929d0e0e4736"
	parentID = "00f067aa0ba902b7"
)

type span struct {
	service, name, traceID, parentID, encoded string
}

// Check builds the handler with the tracer provider of a telemetry setup that
// exports traces, sends it GET /healthz and a call of procedure without
// credentials, and checks the two exported spans. It returns the status of the
// call. It sets environment variables, so the test cannot run in parallel.
func Check(t *testing.T, serviceName, procedure string, build func(trace.TracerProvider) http.Handler) int {
	t.Helper()
	var mu sync.Mutex
	var spans []span
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		var req coltracepb.ExportTraceServiceRequest
		if err == nil {
			err = proto.Unmarshal(data, &req)
		}
		if err != nil || r.URL.Path != "/v1/traces" {
			t.Errorf("OTLP request to %s: %v", r.URL.Path, err)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, rs := range req.GetResourceSpans() {
			service := ""
			for _, kv := range rs.GetResource().GetAttributes() {
				if kv.GetKey() == "service.name" {
					service = kv.GetValue().GetStringValue()
				}
			}
			for _, ss := range rs.GetScopeSpans() {
				for _, s := range ss.GetSpans() {
					spans = append(spans, span{
						service: service, name: s.GetName(), traceID: hex.EncodeToString(s.GetTraceId()),
						parentID: hex.EncodeToString(s.GetParentSpanId()), encoded: s.String(),
					})
				}
			}
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer receiver.Close()

	// Only the traces endpoint is set, so no other signal reaches the receiver.
	for _, name := range []string{telemetry.EnvOTLPEndpoint, telemetry.EnvOTLPMetricsEndpoint, telemetry.EnvOTLPLogsEndpoint, "OTEL_RESOURCE_ATTRIBUTES", "OTEL_SERVICE_NAME", "OTEL_TRACES_SAMPLER"} {
		t.Setenv(name, "")
	}
	t.Setenv(telemetry.EnvOTLPTracesEndpoint, receiver.URL+"/v1/traces")
	tel, err := telemetry.New(t.Context(), telemetry.Options{
		ServiceName: serviceName, Stdout: io.Discard,
		LookupEnv: func(name string) (string, bool) {
			if !strings.HasPrefix(name, "OTEL_") {
				return "", false
			}
			return os.LookupEnv(name)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(build(tel.TracerProvider))
	defer srv.Close()

	send := func(method, target, body string) (int, string) {
		req, err := http.NewRequest(method, srv.URL+target, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Traceparent", "00-"+traceID+"-"+parentID+"-01")
		// Each test server owns its transport. Closing another httptest server
		// closes idle connections on the default transport while a request can
		// be in progress.
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(data)
	}
	if status, body := send(http.MethodGet, "/healthz", ""); status != http.StatusOK || !strings.Contains(body, `"ok"`) {
		t.Errorf("GET /healthz = %d %s", status, body)
	}
	status, _ := send(http.MethodPost, procedure+"?token="+Secret, "{}")
	srv.Close()
	if err := tel.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	names := map[string]bool{}
	for _, s := range spans {
		names[s.name] = true
		if s.service != serviceName || s.traceID != traceID || s.parentID != parentID {
			t.Errorf("span %q: service %q, trace %s, parent %s", s.name, s.service, s.traceID, s.parentID)
		}
		if strings.Contains(s.encoded, Secret) {
			t.Errorf("span %q holds the sensitive value", s.name)
		}
	}
	if len(spans) != 2 || !names["GET /healthz"] || !names["POST "+procedure] {
		t.Errorf("exported spans = %v", names)
	}
	return status
}
