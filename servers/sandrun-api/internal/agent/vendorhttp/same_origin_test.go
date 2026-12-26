// SPDX-License-Identifier: FSL-1.1-ALv2

package vendorhttp

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// originClient returns a client of https://api.example.test with SameOrigin
// whose transport answers the first request with a redirect to location and
// every later request with a successful answer of the requested kind. sent
// records the requested URLs.
func originClient(status int, location string, sent *[]string) *Client {
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		*sent = append(*sent, r.URL.String())
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r}
		body := `{"ok":true}`
		if r.Header.Get("Accept") == "text/event-stream" {
			resp.Header.Set("Content-Type", "text/event-stream")
			body = "data: ok\n\n"
		}
		if len(*sent) == 1 && location != "" {
			resp.StatusCode, body = status, ""
			resp.Header.Set("Location", location)
		}
		resp.Body = io.NopCloser(strings.NewReader(body))
		return resp, nil
	})
	return &Client{Vendor: "TEST", BaseURL: "https://api.example.test", SameOrigin: true,
		HTTP: &http.Client{Transport: transport}, Logger: slog.New(slog.DiscardHandler)}
}

func TestSameOrigin(t *testing.T) {
	const start = "https://api.example.test/v0/items"
	for _, tc := range []struct {
		name     string
		location string
		followed string // The URL of the followed request; empty when refused.
	}{
		{name: "no redirect"},
		{name: "relative", location: "/v0/moved", followed: "https://api.example.test/v0/moved"},
		{name: "explicit default port", location: "https://API.example.test:443/v0/moved", followed: "https://API.example.test:443/v0/moved"},
		{name: "other host", location: "https://other.example.test/v0/items"},
		{name: "subdomain", location: "https://eu.api.example.test/v0/items"},
		{name: "other port", location: "https://api.example.test:8443/v0/items"},
		{name: "other scheme", location: "http://api.example.test/v0/items"},
		{name: "protocol relative", location: "//other.example.test/v0/items"},
	} {
		for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
			for _, method := range []string{http.MethodGet, http.MethodPost, "STREAM"} {
				t.Run(tc.name+"/"+method+"/"+http.StatusText(status), func(t *testing.T) {
					var sent []string
					c := originClient(status, tc.location, &sent)
					var out struct{ OK bool }
					var events []string
					var err error
					if method == "STREAM" {
						err = c.Stream(t.Context(), "watch", "/v0/items", nil, nil, func(e Event) error {
							events = append(events, string(e.Data))
							return nil
						})
					} else {
						err = c.Do(t.Context(), "items", method, "/v0/items", url.Values{}, nil, &out)
					}
					want := []string{start}
					if tc.followed != "" {
						want = append(want, tc.followed)
					}
					if !slices.Equal(sent, want) {
						t.Fatalf("sent %q, want %q", sent, want)
					}
					if tc.location != "" && tc.followed == "" {
						if !errors.Is(err, ErrCrossOriginRedirect) || Status(err) != 0 || out.OK || len(events) != 0 {
							t.Fatalf("error %v, decoded %v, events %q, want a refused redirect without a result", err, out.OK, events)
						}
						return
					}
					if err != nil || (method == "STREAM") == out.OK || (method == "STREAM" && !slices.Equal(events, []string{"ok"})) {
						t.Fatalf("error %v, decoded %v, events %q, want a result", err, out.OK, events)
					}
				})
			}
		}
	}
}

// TestSameOriginKeepsRedirectLimit checks that a redirect loop within the
// origin still ends.
func TestSameOriginKeepsRedirectLimit(t *testing.T) {
	var sent int
	c := originClient(0, "", new([]string))
	c.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		sent++
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"/v0/items"}},
			Body: http.NoBody, Request: r}, nil
	})}
	err := c.Do(t.Context(), "items", http.MethodGet, "/v0/items", nil, nil, nil)
	if err == nil || errors.Is(err, ErrCrossOriginRedirect) || sent != maxRedirects {
		t.Fatalf("error %v after %d requests, want the redirect limit after %d", err, sent, maxRedirects)
	}
}
