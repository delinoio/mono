// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
)

// cursorOrigin is the transport of the production Cursor origin. It redirects
// one operation to another origin and records the origin of every request. It
// opens no connection.
type cursorOrigin struct {
	redirected string // The path of the redirected operation.
	mu         sync.Mutex
	origins    []string
	paths      []string
}

func (o *cursorOrigin) RoundTrip(r *http.Request) (*http.Response, error) {
	o.mu.Lock()
	o.origins = append(o.origins, r.URL.Scheme+"://"+r.URL.Host)
	o.paths = append(o.paths, r.URL.Path)
	o.mu.Unlock()
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r}
	body := `{"requests":[],"streamCursor":"c1"}`
	if strings.HasSuffix(r.URL.Path, "/stream") {
		resp.Header.Set("Content-Type", "text/event-stream")
		body = ""
	}
	// Another origin answers as Cursor would, with a pending request.
	if r.URL.Host != "api.cursor.com" {
		body = `{"requests":[{"id":"bc-other-origin","createdAtMs":1}],"streamCursor":"c1"}`
		if strings.HasSuffix(r.URL.Path, "/stream") {
			body = "event: created\ndata: {\"id\":\"bc-other-origin\",\"createdAtMs\":1}\n\n"
		}
	} else if r.URL.Path == o.redirected {
		resp.StatusCode, body = http.StatusTemporaryRedirect, ""
		resp.Header.Set("Location", "https://other.example.test"+r.URL.Path)
	}
	resp.Body = io.NopCloser(strings.NewReader(body))
	return resp, nil
}

func (o *cursorOrigin) requests(path string) (origins []string, count int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, p := range o.paths {
		if p == path {
			count++
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(o.origins))), count
}

// TestCursorRefusesOtherOriginRedirect runs the watcher of the Cursor vendor
// with the production base URL and checks that neither a list nor a stream
// follows a redirect to another origin.
func TestCursorRefusesOtherOriginRedirect(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/v0/private-workers/pending-requests", "/v0/private-workers/pending-requests/stream"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			origin := &cursorOrigin{redirected: path}
			w := newAgentWorld(t, layers.Options{
				Cursor:      cursor.Options{HTTP: &http.Client{Transport: origin}, RelistInterval: time.Hour},
				AgentTiming: fastAgentTiming(),
			})
			integrationID := w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
				Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR, Name: "cursor",
				Settings:    &sandrunv1.CreateAgentIntegrationRequest_Cursor{Cursor: &sandrunv1.CursorSettings{PoolName: "sandrun-pool"}},
				Credentials: &sandrunv1.CreateAgentIntegrationRequest_CursorCredentials{CursorCredentials: &sandrunv1.CursorCredentials{ServiceAccountApiKey: cursorKey}},
			})
			w.createProfile(t, agentProfileProto("cursor-agents", integrationID, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))
			// A second attempt shows that the watcher handled the failure of
			// the first one.
			eventuallyCtx(t, "the watcher to retry after the refused redirect", func(context.Context) (bool, error) {
				_, count := origin.requests(path)
				return count >= 2 && strings.Contains(w.env.Logs.String(), "redirect to another origin refused"), nil
			})
			if origins, _ := origin.requests(path); !slices.Equal(origins, []string{"https://api.cursor.com"}) {
				t.Fatalf("requests went to %q, want the Cursor origin only", origins)
			}
			w.assertNoRequestsOrClaims(t)
		})
	}
}
