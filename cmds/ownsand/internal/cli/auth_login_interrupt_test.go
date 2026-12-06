// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// loginStep names the Logto request of the device login that a test holds
// open until the command context ends.
type loginStep string

const (
	loginStepDeviceAuthorization loginStep = "device_authorization"
	loginStepPollToken           loginStep = "device_code"
	loginStepRefresh             loginStep = "refresh_token"
)

// TestLoginInterruptedAtEveryStep cancels the command context while a
// request of each login step is in flight: the device authorization, the
// token polling and the refresh grant. Every step must exit with status 130
// and `error: interrupted`, and no step may store credentials.
func TestLoginInterruptedAtEveryStep(t *testing.T) {
	t.Parallel()
	for _, step := range []loginStep{loginStepDeviceAuthorization, loginStepPollToken, loginStepRefresh} {
		t.Run(string(step), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			held := make(chan struct{}, 1)
			hold := func(w http.ResponseWriter, r *http.Request) {
				held <- struct{}{}
				<-r.Context().Done()
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = r.ParseForm()
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.URL.Path == "/oidc/device/auth":
					if step == loginStepDeviceAuthorization {
						hold(w, r)
						return
					}
					fmt.Fprint(w, `{"device_code":"dev-secret","user_code":"ABCD-EFGH","verification_uri":"https://login.example/device","expires_in":60,"interval":0}`)
				case r.Form.Get("grant_type") == "urn:ietf:params:oauth:grant-type:device_code":
					if step == loginStepPollToken {
						hold(w, r)
						return
					}
					fmt.Fprint(w, `{"access_token":"opaque","refresh_token":"refresh-1","expires_in":3600}`)
				case r.Form.Get("grant_type") == "refresh_token":
					hold(w, r)
				default:
					t.Errorf("unexpected request %s %v", r.URL.Path, r.Form)
				}
			}))
			t.Cleanup(server.Close)
			go func() {
				select {
				case <-held:
					cancel()
				case <-ctx.Done():
				}
			}()
			configDir := t.TempDir()
			env := map[string]string{
				EnvConfigDir:     configDir,
				EnvLogtoEndpoint: server.URL,
				EnvLogtoAppID:    "app",
			}
			var stdout, stderr bytes.Buffer
			code := Run(ctx, Env{
				Args:   []string{"--no-color", "login"},
				Stdout: &stdout,
				Stderr: &stderr,
				// Without a short interval the polling waits the default
				// interval before its first token request.
				LoginPollInterval: time.Millisecond,
				LookupEnv: func(key string) (string, bool) {
					value, ok := env[key]
					return value, ok
				},
			})
			if code != ExitInterrupted || stdout.Len() != 0 {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d and empty stdout", code, stdout.String(), stderr.String(), ExitInterrupted)
			}
			if got := stderr.String(); !bytes.HasSuffix([]byte(got), []byte("error: interrupted\n")) || bytes.Contains([]byte(got), []byte("Signed in.")) {
				t.Fatalf("stderr %q, want it to end with %q and not report a sign-in", got, "error: interrupted\n")
			}
			entries, err := filepath.Glob(filepath.Join(configDir, "*", "credentials.json"))
			if err != nil {
				t.Fatal(err)
			}
			if _, statErr := os.Stat(filepath.Join(configDir, "credentials.json")); statErr == nil || len(entries) != 0 {
				t.Fatalf("login stored credentials after the interrupt (%v)", entries)
			}
		})
	}
}
