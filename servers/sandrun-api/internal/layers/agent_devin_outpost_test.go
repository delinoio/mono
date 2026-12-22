// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin/devinfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
)

// outpostProxy serves scripted outpost pages in front of the Devin fake and
// records the outpost filter of every queue request, including requests that
// the fake would not count.
type outpostProxy struct {
	mu      sync.Mutex
	lookups int
	queue   []string
}

func (p *outpostProxy) seen() (int, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lookups, slices.Clone(p.queue)
}

func newOutpostProxy(t *testing.T, fake *devinfake.Fake, pages map[string]map[string]any) (*outpostProxy, string) {
	t.Helper()
	target, err := url.Parse(fake.Server.URL)
	if err != nil {
		t.Fatal(err)
	}
	forward := httputil.NewSingleHostReverseProxy(target)
	forward.FlushInterval = -1
	p := &outpostProxy{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/opbeta/outposts" {
			p.mu.Lock()
			p.lookups++
			p.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(pages[r.URL.Query().Get("cursor")])
			return
		}
		if r.URL.Path == "/opbeta/outposts/devins" {
			p.mu.Lock()
			p.queue = append(p.queue, r.URL.Query().Get("outpost"))
			p.mu.Unlock()
		}
		forward.ServeHTTP(w, r)
	}))
	// Close before the fake: its streams keep proxied requests open.
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	return p, srv.URL
}

func outpostRow(id, name string) map[string]any {
	return map[string]any{"metadata": map[string]any{"outpost_id": id}, "spec": map[string]any{"name": name}}
}

// TestDevinOutpostLookupSkipsMatchWithoutID: a name match without an ID does
// not end the lookup, and the queue list and watch use the ID of a later page.
func TestDevinOutpostLookupSkipsMatchWithoutID(t *testing.T) {
	t.Parallel()
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	proxy, baseURL := newOutpostProxy(t, fake, map[string]map[string]any{
		"":       {"items": []any{outpostRow("", "sandrun-outpost")}, "has_next_page": true, "cursor": "page-2"},
		"page-2": {"items": []any{outpostRow(fake.OutpostID, "sandrun-outpost")}, "has_next_page": false},
	})
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{Devin: devin.Options{BaseURL: baseURL, ReleaseGrace: time.Minute}})
	w.full()
	eventually(t, "the Devin watch", func() bool { return fake.Streams() == 1 })
	fake.AddSession("ses-later-page", true)
	w.requestBySource(t, "ses-later-page")

	_, queue := proxy.seen()
	if len(queue) < 2 || slices.ContainsFunc(queue, func(id string) bool { return id != fake.OutpostID }) {
		t.Fatalf("queue request outposts %q, want the list and the watch with %q", queue, fake.OutpostID)
	}
}

// TestDevinOutpostLookupWithoutUsableMatch: when no matching row has an ID,
// the lookup fails and retries without any queue request.
func TestDevinOutpostLookupWithoutUsableMatch(t *testing.T) {
	t.Parallel()
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	proxy, baseURL := newOutpostProxy(t, fake, map[string]map[string]any{
		"":       {"items": []any{outpostRow("", "sandrun-outpost")}, "has_next_page": true, "cursor": "page-2"},
		"page-2": {"items": []any{outpostRow("outpost_env-other", "other")}, "has_next_page": false},
	})
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{Devin: devin.Options{BaseURL: baseURL, ReleaseGrace: time.Minute}})
	eventually(t, "a second outpost lookup", func() bool {
		lookups, _ := proxy.seen()
		return lookups >= 4 && strings.Contains(w.env.Logs.String(), "no Devin outpost is named")
	})
	if _, queue := proxy.seen(); len(queue) != 0 {
		t.Fatalf("queue requests for outposts %q, want none", queue)
	}
}
