// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"io"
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

type unreadOwnSandKey struct{ t *testing.T }

func (r unreadOwnSandKey) Read([]byte) (int, error) {
	r.t.Error("the CLI read the OwnSand API key from standard input")
	return 0, io.EOF
}

func TestOwnSandLinkEmptyAPIKeyFile(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags []string
	}{
		{name: "equals form", flags: []string{"--api-key-file="}},
		{name: "separate value", flags: []string{"--api-key-file", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			requests := 0
			var mu sync.Mutex
			f.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				mu.Lock()
				requests++
				mu.Unlock()
				return http.DefaultTransport.RoundTrip(r)
			})}
			var stdout, stderr bytes.Buffer
			args := append([]string{"--org", f.org, "ownsand", "link", "--ownsand-org", "os-org"}, tc.flags...)
			code := Run(t.Context(), Env{
				Args: args, Stdin: unreadOwnSandKey{t}, Stdout: &stdout, Stderr: &stderr,
				LookupEnv:  func(k string) (string, bool) { v, ok := f.env[k]; return v, ok },
				Getwd:      func() (string, error) { return f.wd, nil },
				HTTPClient: f.httpClient,
			})
			if code != ExitUsage || !strings.Contains(stderr.String(), "--api-key-file requires a nonempty path") {
				t.Fatalf("exit = %d, stderr = %q, want %d and the nonempty path diagnostic", code, stderr.String(), ExitUsage)
			}
			mu.Lock()
			defer mu.Unlock()
			if requests != 0 {
				t.Fatalf("requests = %d, want 0", requests)
			}
		})
	}

	t.Run("omitted reads standard input", func(t *testing.T) {
		f := newFixture(t)
		f.ok("stdin-key\n", "--org", f.org, "ownsand", "link", "--ownsand-org", "os-org")
		if _, key := f.srv.OwnSandLink(f.org); key != "stdin-key" {
			t.Fatalf("stored key = %q, want stdin-key", key)
		}
	})
}
