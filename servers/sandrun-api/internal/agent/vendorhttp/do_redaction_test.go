// SPDX-License-Identifier: FSL-1.1-ALv2

package vendorhttp

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A transport error from net/http carries the whole request URL, and the URL
// can hold query values such as cursors. Do must not pass it on.
func TestDoRedactsTransportURLErrors(t *testing.T) {
	sentinel := errors.New("fixture failure")
	c := &Client{
		Vendor: "TEST", BaseURL: "https://vendor.example",
		HTTP: &http.Client{Transport: streamTransport(func(*http.Request) (*http.Response, error) {
			return nil, sentinel
		})},
	}
	var out struct{}
	err := c.Do(t.Context(), "list", http.MethodGet, "/items", url.Values{"marker": {"fixture-only"}}, nil, &out)
	if !errors.Is(err, sentinel) {
		t.Fatalf("Do returned %v, want an error matching the underlying cause", err)
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		t.Errorf("Do error still exposes %v", ue)
	}
	if !strings.HasPrefix(err.Error(), "TEST list: ") {
		t.Errorf("Do error %q lost the vendor and operation prefix", err)
	}
	for _, leaked := range []string{"vendor.example", "marker", "fixture-only"} {
		if strings.Contains(err.Error(), leaked) {
			t.Errorf("diagnostic %q contains %q", err, leaked)
		}
	}
}
