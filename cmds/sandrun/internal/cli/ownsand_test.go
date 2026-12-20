// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestOwnSandLinkAPIKeyInputSize(t *testing.T) {
	const limit = 1 << 20
	setLink := sandrunv1connect.OwnSandLinkServiceSetOwnSandLinkProcedure
	atLimit := strings.Repeat("k", limit)
	for _, tc := range []struct {
		name         string
		stdin        string
		file         string
		wantCode     int
		wantRequests int
		wantKey      string
	}{
		{name: "oversized stdin", stdin: atLimit + "Z", wantCode: ExitUsage},
		{name: "exact limit stdin", stdin: atLimit, wantRequests: 1, wantKey: atLimit},
		{name: "short stdin with CRLF", stdin: "short-key\r\n", wantRequests: 1, wantKey: "short-key"},
		{name: "oversized file", file: atLimit + "Z", wantRequests: 1, wantKey: atLimit + "Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			var mu sync.Mutex
			requests := 0
			f.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, setLink) {
					mu.Lock()
					requests++
					mu.Unlock()
				}
				return http.DefaultTransport.RoundTrip(r)
			})}
			args := []string{"--org", f.org, "ownsand", "link", "--ownsand-org", "os-org"}
			if tc.file != "" {
				path := filepath.Join(t.TempDir(), "key")
				if err := os.WriteFile(path, []byte(tc.file), 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--api-key-file", path)
			}
			r := f.run(tc.stdin, args...)
			if r.code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d: %.200s", r.code, tc.wantCode, r.stderr)
			}
			if tc.wantCode == ExitUsage && !strings.Contains(r.stderr, "exceeds the 1 MiB limit") {
				t.Fatalf("stderr = %.200s, want the limit diagnostic", r.stderr)
			}
			if strings.Contains(r.stdout+r.stderr, "kkkkkkkk") {
				t.Fatal("the credential was printed")
			}
			mu.Lock()
			got := requests
			mu.Unlock()
			if got != tc.wantRequests {
				t.Fatalf("SetOwnSandLink requests = %d, want %d", got, tc.wantRequests)
			}
			if _, key := f.srv.OwnSandLink(f.org); key != tc.wantKey {
				t.Fatalf("stored key has %d bytes, want %d", len(key), len(tc.wantKey))
			}
		})
	}
}
