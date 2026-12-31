// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/signin/signintest"
	"github.com/delinoio/mono/cmds/delino/internal/term"
	"github.com/delinoio/mono/cmds/delino/internal/version"
)

type result struct {
	code           int
	stdout, stderr string
}

func run(ctx context.Context, env map[string]string, args ...string) result {
	var stdout, stderr bytes.Buffer
	code := Run(ctx, Env{
		Args: args, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, LoginPollInterval: time.Millisecond,
		LookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok },
	})
	return result{code, stdout.String(), stderr.String()}
}

func plainEnv(t *testing.T) map[string]string {
	return map[string]string{signin.EnvConfigDir: t.TempDir(), term.EnvNoColor: "1"}
}

func TestHelpAndVersion(t *testing.T) {
	t.Parallel()
	env := plainEnv(t)
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}} {
		r := run(t.Context(), env, args...)
		if r.code != ExitOK || r.stderr != "" || !strings.HasPrefix(r.stdout, "Usage: delino <command>") {
			t.Fatalf("%v: %+v", args, r)
		}
		for _, c := range commands() {
			if !strings.Contains(r.stdout, "\n  "+c.name+" ") {
				t.Fatalf("the help lacks %s", c.name)
			}
		}
	}
	for _, args := range [][]string{{"version"}, {"--version"}} {
		if r := run(t.Context(), env, args...); r.code != ExitOK || r.stdout != version.Version+"\n" {
			t.Fatalf("%v: %+v", args, r)
		}
	}
	if r := run(t.Context(), env, "version", "--output=json"); r.stdout != `{"version":"`+version.Version+"\"}\n" {
		t.Fatalf("version JSON: %+v", r)
	}
	for _, s := range services {
		if r := run(t.Context(), env, s.name, "help"); r.code != ExitOK || !strings.HasPrefix(r.stdout, "Usage: delino "+s.name+" ") {
			t.Fatalf("%s help: %+v", s.name, r)
		}
	}
	if r := run(t.Context(), env, "login", "--help"); r.code != ExitOK || !strings.HasPrefix(r.stdout, "Usage: delino login [flags]\n") {
		t.Fatalf("login help: %+v", r)
	}
}

func TestUsageErrors(t *testing.T) {
	t.Parallel()
	env := plainEnv(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "Usage: delino"},
		{[]string{"nope"}, `unknown command "nope"`},
		{[]string{"--output", "json", "login"}, `unknown option "--output"; options follow the command`},
		{[]string{"help", "login"}, "usage: delino help"},
		{[]string{"login", "extra"}, "usage: delino login [flags]"},
		{[]string{"logout", "--", "extra"}, "usage: delino logout [flags]"},
		{[]string{"whoami", "--output", "yaml"}, `unknown output format "yaml"`},
		{[]string{"whoami", "--help", "--nope"}, "flag provided but not defined"},
	} {
		r := run(t.Context(), env, tc.args...)
		if r.code != ExitUsage || r.stdout != "" || !strings.Contains(r.stderr, tc.want) {
			t.Fatalf("%v: %+v, want exit %d with %q", tc.args, r, ExitUsage, tc.want)
		}
	}
}

func TestSignInCommands(t *testing.T) {
	t.Parallel()
	l := signintest.NewLogto(t)
	env := l.Env(t.TempDir())
	env[term.EnvNoColor] = "1"
	if r := run(t.Context(), env, "whoami"); r.code != ExitError || r.stderr != "error: not signed in: run 'delino login'\n" {
		t.Fatalf("whoami without a sign-in: %+v", r)
	}
	env[signin.OwnSand.EnvAPIKey] = "secret-key"
	r := run(t.Context(), env, "login")
	if r.code != ExitOK || r.stdout != "" || strings.Contains(r.stderr, "secret-key") {
		t.Fatalf("login: %+v", r)
	}
	for _, want := range []string{
		"warning: OWNSAND_API_KEY is set; 'delino ownsand' uses the API key and ignores the sign-in\n",
		"Open https://login.example/device in a browser and enter the code ABCD-EFGH to sign in.\n",
		"Signed in to ownsand, sandrun, sandcrew, sandflow.\n",
		"which only your user can read.\n",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Fatalf("login wrote %q, want %q", r.stderr, want)
		}
	}
	if r := run(t.Context(), env, "whoami"); r.code != ExitOK || !strings.Contains(r.stdout, "user_id: "+signintest.UserID+"\n") {
		t.Fatalf("whoami: %+v", r)
	}
	var status struct {
		UserID   string   `json:"user_id"`
		Services []string `json:"services"`
		Storage  string   `json:"storage"`
	}
	r = run(t.Context(), env, "whoami", "--output", "json")
	if err := json.Unmarshal([]byte(r.stdout), &status); err != nil || status.UserID != signintest.UserID || len(status.Services) != 4 || status.Storage != "file" {
		t.Fatalf("whoami JSON: %+v, %v", r, err)
	}
	if r := run(t.Context(), env, "logout"); r.code != ExitOK || r.stderr != "Signed out.\n" || !l.Revoked() {
		t.Fatalf("logout: %+v", r)
	}
	if r := run(t.Context(), env, "logout"); r.code != ExitOK {
		t.Fatalf("second logout: %+v", r)
	}
}

func TestLoginWithoutConfiguration(t *testing.T) {
	t.Parallel()
	r := run(t.Context(), plainEnv(t), "login")
	if r.code != ExitError || !strings.Contains(r.stderr, signin.EnvLogtoEndpoint) || !strings.Contains(r.stderr, signin.EnvLogtoAppID) {
		t.Fatalf("%+v", r)
	}
}

// The file is gone when an interrupt ends the revocation, so the command must
// report both.
func TestInterruptedLogout(t *testing.T) {
	t.Parallel()
	l := signintest.NewLogto(t)
	env := l.Env(t.TempDir())
	env[term.EnvNoColor] = "1"
	l.SignIn(t, env[signin.EnvConfigDir], nil)
	ctx, cancel := context.WithCancel(t.Context())
	l.OnRevocation(cancel)
	l.FailRevocation(true)
	r := run(ctx, env, "logout")
	if r.code != ExitInterrupted || r.stderr != "warning: "+signin.NotRevoked+"\nerror: interrupted\n" {
		t.Fatalf("%+v", r)
	}
	if r := run(t.Context(), env, "whoami"); r.code != ExitError {
		t.Fatalf("whoami: %+v", r)
	}
}

// Without an interrupt, an unconfirmed revocation stays a warning.
func TestLogoutWithoutConfirmedRevocation(t *testing.T) {
	t.Parallel()
	l := signintest.NewLogto(t)
	env := l.Env(t.TempDir())
	env[term.EnvNoColor] = "1"
	l.SignIn(t, env[signin.EnvConfigDir], nil)
	l.FailRevocation(true)
	if r := run(t.Context(), env, "logout"); r.code != ExitOK || r.stderr != "warning: "+signin.NotRevoked+"\nSigned out.\n" {
		t.Fatalf("%+v", r)
	}
}

// A keychain that cannot be read keeps the sign-in, so the command must neither
// report a revocation nor claim that the user signed out.
func TestLogoutWithoutAReadableKeychain(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	keyring.MockInit()
	l := signintest.NewLogto(t)
	env := l.Env(t.TempDir())
	env[term.EnvNoColor] = "1"
	delete(env, signin.EnvLoginStore)
	if r := run(t.Context(), env, "login"); r.code != ExitOK {
		t.Fatalf("login: %+v", r)
	}
	keyring.MockInitWithError(errors.New("locked"))
	t.Cleanup(keyring.MockInit)
	r := run(t.Context(), env, "logout")
	if r.code != ExitError || !strings.HasPrefix(r.stderr, "error: the logout is not complete: cannot read the OS keychain") || strings.Contains(r.stderr, "Signed out.") || strings.Contains(r.stderr, signin.NotRevoked) {
		t.Fatalf("logout: %+v", r)
	}
	if r := run(t.Context(), env, "whoami"); r.code != ExitOK {
		t.Fatalf("whoami: %+v", r)
	}
}

func TestInterruptedLogin(t *testing.T) {
	t.Parallel()
	l := signintest.NewLogto(t)
	l.SetPending(1 << 30)
	env := l.Env(t.TempDir())
	env[term.EnvNoColor] = "1"
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	r := run(ctx, env, "login")
	if r.code != ExitInterrupted || !strings.HasSuffix(r.stderr, "error: interrupted\n") {
		t.Fatalf("%+v", r)
	}
	if r := run(t.Context(), env, "whoami"); r.code != ExitError {
		t.Fatalf("the interrupted login stored a sign-in: %+v", r)
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestFailedOutputIsAnError(t *testing.T) {
	t.Parallel()
	broken := errors.New("disk full")
	for _, args := range [][]string{{"help"}, {"version"}, {"login", "--help"}} {
		var stderr bytes.Buffer
		code := Run(t.Context(), Env{
			Args: args, Stdout: failingWriter{broken}, Stderr: &stderr,
			LookupEnv: func(k string) (string, bool) { return "1", k == term.EnvNoColor },
		})
		if code != ExitError || stderr.String() != "error: disk full\n" {
			t.Fatalf("%v: exit %d, stderr %q", args, code, stderr.String())
		}
	}
}
