// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAPIResponseMustEndWithinReadLimit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		size int
		// end is what the body returns after its bytes.
		end     error
		wantErr string
	}{
		{name: "complete small body", size: 2, end: io.EOF},
		{name: "complete body at the limit", size: apiResponseLimit, end: io.EOF},
		{name: "complete body over the limit", size: apiResponseLimit + 1, end: io.EOF, wantErr: "exceeds"},
		{name: "unfinished body below the limit", size: apiResponseLimit - 1, end: io.ErrUnexpectedEOF, wantErr: "read response"},
		{name: "unfinished body at the limit", size: apiResponseLimit, end: io.ErrUnexpectedEOF, wantErr: "read response"},
		{name: "unfinished body over the limit", size: apiResponseLimit + 1, end: io.ErrUnexpectedEOF, wantErr: "exceeds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := &apiClient{hc: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				body := io.MultiReader(strings.NewReader(strings.Repeat("a", tc.size)), errReader{tc.end})
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}, nil
			})}}
			err := c.call(context.Background(), http.MethodGet, "/", nil)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("call() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("call() = %v, want an error with %q", err, tc.wantErr)
			}
		})
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }
