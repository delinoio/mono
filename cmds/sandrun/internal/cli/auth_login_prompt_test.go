// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/internal/logto"
)

func TestLoginPreservesSharedLogtoConfigError(t *testing.T) {
	a := &app{env: Env{LookupEnv: func(string) (string, bool) { return "", false }}}
	err := a.login(t.Context(), "login", nil)
	if !errors.Is(err, logto.ErrMissingConfig) || !strings.Contains(err.Error(), EnvLogtoEndpoint) || !strings.Contains(err.Error(), EnvLogtoAppID) {
		t.Fatalf("login error = %v, want the shared configuration error with both SandRun settings", err)
	}
}

func TestLoginReportsSafeOAuthError(t *testing.T) {
	f := newFixture(t)
	lg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":"invalid_client","error_description":"synthetic-description-marker"}`)
	}))
	defer lg.Close()
	f.env[EnvLogtoEndpoint] = lg.URL
	f.env[EnvLogtoAppID] = "app"
	if got := f.run("", "login"); got != (result{code: ExitError, stderr: "error: logto: invalid_client\n"}) {
		t.Fatalf("login = %+v, want a fixed OAuth error", got)
	}
}

func TestLoginRejectsInvalidTokenLifetime(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing credentials=%t", existing), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/oidc/device/auth":
					io.WriteString(w, `{"device_code":"device","user_code":"ABCD","verification_uri":"https://login.example/verify","expires_in":60}`)
				case r.URL.Path == "/oidc/token" && r.FormValue("grant_type") == "urn:ietf:params:oauth:grant-type:device_code":
					io.WriteString(w, `{"refresh_token":"device-refresh"}`)
				case r.URL.Path == "/oidc/token" && r.FormValue("grant_type") == "refresh_token":
					io.WriteString(w, `{"access_token":"bad-access","refresh_token":"bad-rotation","expires_in":9223372037}`)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			store := credstore.Store{Dir: t.TempDir(), Program: "sandrun"}
			if existing {
				if err := store.Save(&credstore.Credentials{RefreshToken: "existing"}); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.ReadFile(store.Path())
			if existing && err != nil {
				t.Fatal(err)
			}

			vars := map[string]string{
				EnvConfigDir: store.Dir, EnvLogtoEndpoint: server.URL, EnvLogtoAppID: "app", EnvNoColor: "1",
			}
			var stdout, stderr bytes.Buffer
			status := Run(t.Context(), Env{
				Args: []string{"login"}, Stdout: &stdout, Stderr: &stderr,
				LookupEnv: func(key string) (string, bool) {
					value, ok := vars[key]
					return value, ok
				},
				HTTPClient: server.Client(), LoginPollInterval: time.Millisecond,
			})
			const want = "Open https://login.example/verify in a browser and enter the code ABCD to sign in.\n" +
				"error: logto: invalid token response: expires_in must be an integer in the supported duration range\n"
			if status != ExitError || stdout.Len() != 0 || stderr.String() != want {
				t.Errorf("login = %d, stdout %q, stderr %q, want exit %d, empty stdout and stderr %q", status, &stdout, &stderr, ExitError, want)
			}
			after, err := os.ReadFile(store.Path())
			if existing {
				if err != nil || !bytes.Equal(after, before) {
					t.Errorf("login changed the existing credential file: %v", err)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Errorf("credential file after rejected login: %v, want no file", err)
			}
		})
	}
}

func TestLoginPromptWrite(t *testing.T) {
	writeErr := errors.New("stderr write rejected")
	for _, tt := range []struct {
		name       string
		writeErr   error
		recover    bool
		wantExit   int
		wantGrants []string
		wantStderr string
	}{
		{
			name: "stderr always fails", writeErr: writeErr, wantExit: ExitError,
		},
		{
			name: "stderr recovers", writeErr: writeErr, recover: true, wantExit: ExitError,
			wantStderr: "write the sign-in instructions: " + writeErr.Error(),
		},
		{
			name: "stderr is writable", wantExit: ExitOK,
			wantGrants: []string{"urn:ietf:params:oauth:grant-type:device_code", "refresh_token"},
			wantStderr: "Open https://login.example/verify?code=ABCD in a browser and enter the code ABCD to sign in.\nSigned in.\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			var deviceRequests int
			var grants []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/oidc/device/auth":
					deviceRequests++
					io.WriteString(w, `{"device_code":"device","user_code":"ABCD","verification_uri":"https://login.example/verify","verification_uri_complete":"https://login.example/verify?code=ABCD","expires_in":60}`)
				case "/oidc/token":
					grant := r.FormValue("grant_type")
					grants = append(grants, grant)
					if tt.writeErr != nil {
						http.Error(w, `{"error":"access_denied"}`, http.StatusBadRequest)
						return
					}
					switch grant {
					case "urn:ietf:params:oauth:grant-type:device_code":
						io.WriteString(w, `{"refresh_token":"device-refresh"}`)
					case "refresh_token":
						io.WriteString(w, `{"access_token":"api-access","refresh_token":"api-refresh","expires_in":3600}`)
					default:
						http.Error(w, `{"error":"unsupported_grant_type"}`, http.StatusBadRequest)
					}
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)

			store := credstore.Store{Dir: t.TempDir(), Program: "sandrun"}
			existing := []byte(`{"refresh_token":"existing"}`)
			if err := os.WriteFile(store.Path(), existing, 0o600); err != nil {
				t.Fatal(err)
			}
			vars := map[string]string{
				EnvConfigDir: store.Dir, EnvLogtoEndpoint: server.URL, EnvLogtoAppID: "app", EnvNoColor: "1",
			}
			var stdout, stderr bytes.Buffer
			status := Run(t.Context(), Env{
				Args: []string{"login"}, Stdout: &stdout,
				Stderr: &loginPromptStderr{Writer: &stderr, err: tt.writeErr, recover: tt.recover},
				LookupEnv: func(key string) (string, bool) {
					value, ok := vars[key]
					return value, ok
				},
				HTTPClient: server.Client(), LoginPollInterval: time.Millisecond,
			})

			if status != tt.wantExit {
				t.Errorf("login exit = %d, want %d", status, tt.wantExit)
			}
			if stdout.Len() != 0 {
				t.Errorf("login stdout = %q, want empty output", stdout.String())
			}
			mu.Lock()
			if deviceRequests != 1 || !slices.Equal(grants, tt.wantGrants) {
				t.Errorf("device requests = %d, token grants = %v, want 1 and %v", deviceRequests, grants, tt.wantGrants)
			}
			mu.Unlock()
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("login stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
			if tt.writeErr != nil {
				got, err := os.ReadFile(store.Path())
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, existing) {
					t.Error("login changed the existing credential file")
				}
				return
			}
			creds, err := store.Load()
			if err != nil {
				t.Fatal(err)
			}
			if creds.AccessToken != "api-access" || creds.RefreshToken != "api-refresh" || creds.SessionID == "" {
				t.Error("login did not store the API tokens and a new session ID")
			}
		})
	}
}

// loginPromptDeviceCode is a synthetic device code that must never be printed.
const loginPromptDeviceCode = "secret-device-code"

func TestLoginPromptEscapesProviderFields(t *testing.T) {
	for _, tt := range []struct {
		name     string
		complete string
		color    bool
		want     string
	}{
		{
			name: "complete URL, no color", complete: `"https://login.example/v\u001b[2Jerify?code=AB\nCD"`,
			want: `Open https://login.example/v\x1b[2Jerify?code=AB\nCD in a browser and enter the code AB\x07CD to sign in.` + "\n",
		},
		{
			name: "complete URL, color", complete: `"https://login.example/v\u001b[2Jerify?code=AB\nCD"`, color: true,
			want: "Open \x1b[1mhttps://login.example/v\\x1b[2Jerify?code=AB\\nCD\x1b[0m in a browser and enter the code \x1b[1mAB\\x07CD\x1b[0m to sign in.\n",
		},
		{
			name: "fallback URL, no color", complete: `""`,
			want: `Open https://login.example/ver\x0bify in a browser and enter the code AB\x07CD to sign in.` + "\n",
		},
		{
			name: "fallback URL, color", complete: `""`, color: true,
			want: "Open \x1b[1mhttps://login.example/ver\\x0bify\x1b[0m in a browser and enter the code \x1b[1mAB\\x07CD\x1b[0m to sign in.\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/oidc/device/auth" {
					io.WriteString(w, `{"device_code":"`+loginPromptDeviceCode+`","user_code":"AB\u0007CD","verification_uri":"https://login.example/ver\u000bify","verification_uri_complete":`+tt.complete+`,"expires_in":60}`)
					return
				}
				http.Error(w, `{"error":"access_denied"}`, http.StatusBadRequest)
			}))
			t.Cleanup(server.Close)
			vars := map[string]string{
				EnvConfigDir: t.TempDir(), EnvLogtoEndpoint: server.URL, EnvLogtoAppID: "app",
			}
			if !tt.color {
				vars[EnvNoColor] = "1"
			}
			var stdout, stderr bytes.Buffer
			Run(t.Context(), Env{
				Args: []string{"login"}, Stdout: &stdout, Stderr: &stderr,
				LookupEnv: func(key string) (string, bool) {
					value, ok := vars[key]
					return value, ok
				},
				HTTPClient: server.Client(), LoginPollInterval: time.Millisecond,
			})
			wantStderr := tt.want + "error: logto: the sign-in was denied\n"
			if tt.color {
				wantStderr = tt.want + "\x1b[31merror:\x1b[0m logto: the sign-in was denied\n"
			}
			if err := checkLoginPromptOutput(stdout.String(), stderr.String(), wantStderr); err != nil {
				t.Error(err)
			}
		})
	}
}

// checkLoginPromptOutput verifies the complete login output: stdout stays
// empty, stderr equals the escaped prompt plus the final diagnostic, and the
// device code appears in neither stream.
func checkLoginPromptOutput(stdout, stderr, wantStderr string) error {
	if strings.Contains(stdout, loginPromptDeviceCode) || strings.Contains(stderr, loginPromptDeviceCode) {
		return fmt.Errorf("login printed the device code: stdout %q, stderr %q", stdout, stderr)
	}
	if stdout != "" {
		return fmt.Errorf("login stdout = %q, want empty output", stdout)
	}
	if stderr != wantStderr {
		return fmt.Errorf("login stderr = %q, want %q", stderr, wantStderr)
	}
	return nil
}

func TestCheckLoginPromptOutputRejectsUnexpectedOutput(t *testing.T) {
	const want = "prompt\nerror: denied\n"
	if err := checkLoginPromptOutput("", want, want); err != nil {
		t.Fatalf("control output rejected: %v", err)
	}
	for _, tt := range []struct{ name, stdout, stderr string }{
		{"device code on stdout", loginPromptDeviceCode + "\n", want},
		{"device code on stderr", "", want + loginPromptDeviceCode + "\n"},
		{"extra stdout text", "provider text\n", want},
		{"extra stderr text", "", want + "provider text\n"},
		{"extra text before the prompt", "", "provider text\n" + want},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := checkLoginPromptOutput(tt.stdout, tt.stderr, want); err == nil {
				t.Error("output check accepted unexpected output")
			}
		})
	}
}

type loginPromptStderr struct {
	io.Writer
	err     error
	recover bool
}

func (w *loginPromptStderr) Write(p []byte) (int, error) {
	if w.err != nil {
		err := w.err
		if w.recover {
			w.err = nil
		}
		return 0, err
	}
	return w.Writer.Write(p)
}
