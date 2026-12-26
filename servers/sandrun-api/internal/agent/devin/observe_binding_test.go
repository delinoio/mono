// SPDX-License-Identifier: FSL-1.1-ALv2

package devin

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/vendorhttp"
)

func TestObserveBinding(t *testing.T) {
	const claimed = `"status":{"phase":"claimed","acceptor_id":"sandrun-req","session_status":"claimed"}`
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		scope   string
		want    agent.AdmissionOwner
		wantErr bool
	}{
		{name: "matching claim", scope: "outpost-1", want: agent.AdmissionOurs,
			body: `{"metadata":{"session_id":"ses-1","outpost_id":"outpost-1"},` + claimed + `}`},
		{name: "other outpost", scope: "outpost-1", want: agent.AdmissionUnknown, wantErr: true,
			body: `{"metadata":{"session_id":"ses-1","outpost_id":"outpost-2"},` + claimed + `}`},
		{name: "missing outpost", scope: "outpost-1", want: agent.AdmissionUnknown, wantErr: true,
			body: `{"metadata":{"session_id":"ses-1"},` + claimed + `}`},
		{name: "marker without a scope", want: agent.AdmissionOurs,
			body: `{"metadata":{"session_id":"ses-1","outpost_id":"outpost-1"},` + claimed + `}`},
		{name: "other acceptor", scope: "outpost-1", want: agent.AdmissionNotOurs,
			body: `{"metadata":{"session_id":"ses-1","outpost_id":"outpost-1"},"status":{"phase":"claimed","acceptor_id":"other","session_status":"claimed"}}`},
		{name: "pending entry", scope: "outpost-1", want: agent.AdmissionNotOurs,
			body: `{"metadata":{"session_id":"ses-1","outpost_id":"outpost-1"},"status":{"phase":"pending"}}`},
		{name: "missing session", scope: "outpost-1", status: http.StatusNotFound, want: agent.AdmissionNotOurs},
		{name: "lookup failure", scope: "outpost-1", status: http.StatusServiceUnavailable, want: agent.AdmissionUnknown, wantErr: true},
		{name: "other session", scope: "outpost-1", want: agent.AdmissionUnknown, wantErr: true,
			body: `{"metadata":{"session_id":"ses-2","outpost_id":"outpost-1"},` + claimed + `}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			c := &vendorhttp.Client{Vendor: "DEVIN", BaseURL: server.URL, Logger: slog.New(slog.DiscardHandler)}
			owner, err := (&Vendor{}).observeBinding(t.Context(), c,
				&agent.Claim{VendorRequestID: "ses-1", WorkerID: "sandrun-req", Scope: tc.scope})
			if owner != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("observeBinding = %v, %v, want %v, error %v", owner, err, tc.want, tc.wantErr)
			}
		})
	}
}
