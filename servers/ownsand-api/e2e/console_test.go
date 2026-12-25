// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
)

// EnvConsoleE2E enables TestConsole in addition to EnvE2E. The test needs a
// Chromium that the other tests of this package do not need.
const EnvConsoleE2E = "OWNSAND_CONSOLE_E2E"

// consoleLauncherTimeout bounds the browser suite: the start of the
// development server, every test and one retry in CI.
const consoleLauncherTimeout = 8 * time.Minute

// consoleLogtoAppID names the Logto session that the browser suite stores.
const consoleLogtoAppID = "e2e-console"

// TestConsole runs the browser suite apps/ownsand/e2e-api against the real
// control plane and a real device agent. It needs the workspace dependencies
// (`pnpm install`), the built packages of the console and Chromium. Because
// EnvConsoleE2E asks for the suite, a missing pnpm fails the test.
func TestConsole(t *testing.T) {
	t.Parallel()
	requireE2E(t)
	if os.Getenv(EnvConsoleE2E) != "1" {
		t.Skipf("%s is not 1; skipping the browser suite of the console", EnvConsoleE2E)
	}
	if reason := noSandboxProcessRuntimeSkip(runtime.GOOS); reason != "" {
		t.Skip(reason)
	}
	pnpm, err := exec.LookPath("pnpm")
	if err != nil {
		t.Fatal(err)
	}

	// The control plane needs the console origin at startup. Hold the port
	// until the launcher starts, so that no other process of the stack takes
	// it.
	consolePort, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer consolePort.Close()
	consoleURL := "http://" + consolePort.Addr().String()

	// A macOS host without a base image runs the suite without its sandbox
	// test, so the other tests stay available there.
	runtimeKind, reason := defaultLinuxGuestRuntime(runtime.GOOS, os.Getenv(envVZKernel), os.Getenv(envVZRootfs))
	sandboxes := runtimeKind != linuxGuestRuntimeUnavailable
	if !sandboxes {
		t.Logf("the browser suite skips its sandbox test: %s", reason)
	}
	s := newStack(t, stackOptions{
		noSandboxes: !sandboxes,
		apiEnv:      []string{"CORS_ORIGINS=" + consoleURL},
	})
	control := s.consoleControl()

	ctx, cancel := context.WithTimeout(t.Context(), consoleLauncherTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, pnpm, "exec", "e2e", "run",
		"--config", "e2e-api.config.ts", "--reporter", "list,junit")
	cmd.Dir = filepath.Join(moduleRoot(t), "apps", "ownsand")
	cmd.Env = append(os.Environ(),
		"OWNSAND_E2E_API_URL="+s.apiURL,
		"OWNSAND_E2E_CONSOLE_URL="+consoleURL,
		"OWNSAND_E2E_CONTROL_URL="+control.URL,
		"OWNSAND_E2E_LOGTO_APP_ID="+consoleLogtoAppID,
		"OWNSAND_E2E_LOGTO_ENDPOINT="+strings.TrimSuffix(testIssuer, "/oidc"),
		"OWNSAND_E2E_ORG="+s.orgID,
		"OWNSAND_E2E_SANDBOXES="+strconv.FormatBool(sandboxes),
	)
	if err := consolePort.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := runTypeScriptSDKCommand(cmd)
	if err != nil {
		t.Fatalf("console browser suite: %v\n%s", err, out)
	}
	t.Logf("console browser suite:\n%s", out)
}

// consoleUser is the response of the console control endpoint. The names
// match the HarnessUser interface of apps/ownsand/e2e-api/session.ts.
type consoleUser struct {
	UserID             string `json:"userId"`
	AccessToken        string `json:"accessToken"`
	BillingAccountName string `json:"billingAccountName"`
}

// consoleControl serves the users of the browser suite on loopback.
// `POST /users` creates a user of the test issuer who owns a new billing
// account in the fake delino-accounts, and `POST /users/device-owner` returns
// the owner of the organization that has the enrolled device.
func (s *stack) consoleControl() *httptest.Server {
	s.t.Helper()
	respond := func(w http.ResponseWriter, sub, billingAccountName string) {
		token, err := s.signUserToken(sub)
		if err != nil {
			http.Error(w, "sign the access token: "+err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(consoleUser{UserID: sub, AccessToken: token, BillingAccountName: billingAccountName})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /users", func(w http.ResponseWriter, _ *http.Request) {
		id, err := uuidv7.NewString()
		if err != nil {
			http.Error(w, "create the user: "+err.Error(), http.StatusInternalServerError)
			return
		}
		sub, name := "e2e-user-"+id, "Billing "+id
		s.accounts.AddAccount(id, name, map[string]accountsv1.BillingAccountRole{
			sub: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER,
		})
		respond(w, sub, name)
	})
	mux.HandleFunc("POST /users/device-owner", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, s.userSub, "e2e")
	})
	srv := httptest.NewServer(mux)
	s.t.Cleanup(srv.Close)
	return srv
}
