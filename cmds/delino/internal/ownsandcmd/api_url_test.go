// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/signin/signintest"
	ownsand "github.com/delinoio/mono/go/ownsand"
)

type testCredential int

const (
	credentialAPIKey testCredential = iota
	credentialSignIn
	credentialNone
)

func (c testCredential) String() string {
	switch c {
	case credentialAPIKey:
		return "api key"
	case credentialSignIn:
		return "stored sign-in"
	}
	return "no credential"
}

// TestInvalidAPIURL checks that an API origin that the SDK rejects is a usage
// error, whether it comes from --api-url or from OWNSAND_API_URL, with an API
// key, a stored sign-in or no credential. A valid origin still reaches the
// transport with a credential and reports the missing sign-in without one.
func TestInvalidAPIURL(t *testing.T) {
	t.Parallel()
	const org = "01890f42-98c4-7cc3-9f9b-5d5b5a7c1e11"
	const usageHint = "Run 'delino ownsand help' for usage.\n"
	errNoServer := errors.New("fixture: no server")
	for _, tc := range []struct {
		name         string
		apiURL       string
		fromEnv      bool
		wantCode     int
		wantRequests int64
		wantStderr   string
	}{
		{"path", "http://127.0.0.1:1/path", false, ExitUsage, 0, "error: ownsand: invalid base URL: want an origin without path, query, fragment or user info\n" + usageHint},
		{"path from environment", "http://127.0.0.1:1/path", true, ExitUsage, 0, "error: ownsand: invalid base URL: want an origin without path, query, fragment or user info\n" + usageHint},
		{"query", "http://127.0.0.1:1?x=1", false, ExitUsage, 0, "error: ownsand: invalid base URL: want an origin without path, query, fragment or user info\n" + usageHint},
		{"fragment", "http://127.0.0.1:1#x", false, ExitUsage, 0, "error: ownsand: invalid base URL: want an origin without path, query, fragment or user info\n" + usageHint},
		{"scheme", "ftp://127.0.0.1:1", false, ExitUsage, 0, "error: ownsand: invalid base URL: want an http or https origin\n" + usageHint},
		{"port range", "http://127.0.0.1:65536", false, ExitUsage, 0, "error: ownsand: invalid base URL: want an http or https origin\n" + usageHint},
		{"origin", "http://127.0.0.1:1", false, ExitError, 1, "error: "},
		{"origin with root path", "http://127.0.0.1:1/", false, ExitError, 1, "error: "},
		{"origin from environment", "http://127.0.0.1:1", true, ExitError, 1, "error: "},
	} {
		for _, credential := range []testCredential{credentialAPIKey, credentialSignIn, credentialNone} {
			t.Run(tc.name+"/"+credential.String(), func(t *testing.T) {
				var requests atomic.Int64
				client := &http.Client{Transport: confirmationTransport(func(*http.Request) (*http.Response, error) {
					requests.Add(1)
					return nil, errNoServer
				})}
				args := []string{"--no-color", "org", "list"}
				env := map[string]string{
					ownsand.EnvOrganization: org,
					signin.EnvConfigDir:     t.TempDir(),
				}
				switch credential {
				case credentialAPIKey:
					env[ownsand.EnvAPIKey] = "osk_fixture"
				case credentialSignIn:
					signintest.Store(t, env[signin.EnvConfigDir], "https://logto.example", "session", "refresh",
						[]string{signin.OwnSand.Resource}, map[string]string{signin.OwnSand.Resource: "access"})
				}
				wantCode, wantRequests, wantPrefix := tc.wantCode, tc.wantRequests, tc.wantStderr
				if credential == credentialNone && tc.wantCode != ExitUsage {
					wantRequests = 0
					wantPrefix = "error: not signed in: run 'delino login' or set OWNSAND_API_KEY\n"
				}
				if tc.fromEnv {
					env[EnvAPIURL] = tc.apiURL
				} else {
					args = append([]string{"--api-url", tc.apiURL}, args...)
				}
				var stdout, stderr bytes.Buffer
				code := Run(context.Background(), Env{
					Args:       args,
					Stdout:     &stdout,
					Stderr:     &stderr,
					HTTPClient: client,
					LookupEnv: func(key string) (string, bool) {
						v, ok := env[key]
						return v, ok
					},
				})
				if code != wantCode {
					t.Errorf("exit %d, want %d (stderr %q)", code, wantCode, stderr.String())
				}
				if stdout.Len() != 0 {
					t.Errorf("stdout %q, want empty", stdout.String())
				}
				if got := requests.Load(); got != wantRequests {
					t.Errorf("%d requests, want %d", got, wantRequests)
				}
				if wantCode == ExitUsage {
					if stderr.String() != tc.wantStderr {
						t.Errorf("stderr %q, want %q", stderr.String(), tc.wantStderr)
					}
				} else if !strings.HasPrefix(stderr.String(), wantPrefix) || strings.Contains(stderr.String(), "Run 'delino ownsand help'") {
					t.Errorf("stderr %q, want an operational error without the usage hint", stderr.String())
				}
			})
		}
	}
}
