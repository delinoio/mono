// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/delinoio/mono/oss/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// fakeDriver asks for one permission and reports the decision.
type fakeDriver struct{ request agent.RunRequest }

func (d *fakeDriver) Agent() byoav1.Agent { return byoav1.Agent_AGENT_CODEX }
func (d *fakeDriver) Status(context.Context) *byoav1.AgentStatus {
	return &byoav1.AgentStatus{Agent: byoav1.Agent_AGENT_CODEX, Version: "1.2.3", InstallState: byoav1.InstallState_INSTALL_STATE_INSTALLED, LoginState: byoav1.LoginState_LOGIN_STATE_LOGGED_OUT}
}
func (d *fakeDriver) Login(_ context.Context, method byoav1.LoginMethod, progress func(*byoav1.LoginProgress)) error {
	progress(&byoav1.LoginProgress{Step: &byoav1.LoginProgress_Browser{Browser: &byoav1.BrowserLogin{Url: "https://example.com/" + method.String()}}})
	return nil
}
func (d *fakeDriver) Logout(context.Context) error { return nil }
func (d *fakeDriver) Close()                       {}
func (d *fakeDriver) Run(ctx context.Context, request agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
	d.request = request
	if err := sink.Started("session-1", ""); err != nil {
		return 0, err
	}
	sink.Message("m", "\x1b]0;title\x07hello\u202e")
	option, _ := sink.Permission(ctx, &byoav1.PermissionRequest{
		ToolCall: &byoav1.ToolCall{ToolCallId: "t", Command: "rm x"},
		Options: []*byoav1.PermissionOption{
			{OptionId: "yes", Label: "Allow", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE},
			{OptionId: "no", Label: "Reject", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE},
		},
	})
	sink.Message("n", "decision "+option)
	if request.Prompt == "limit" {
		return byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED, nil
	}
	return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
}

type commandResult struct {
	code           int
	stdout, stderr string
	driver         *fakeDriver
	options        DriverOptions
}

func command(t *testing.T, stdin string, args ...string) commandResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	r := commandResult{driver: &fakeDriver{}}
	r.code = Run(t.Context(), Env{
		Args: args, Stdin: strings.NewReader(stdin), Stdout: &stdout, Stderr: &stderr, Version: "9.9.9",
		Drivers: func(options DriverOptions) []agent.Driver {
			r.options = options
			return []agent.Driver{r.driver}
		},
	})
	r.stdout, r.stderr = stdout.String(), stderr.String()
	return r
}

func TestRunAsksInTheTerminal(t *testing.T) {
	dir := t.TempDir()
	for name, tc := range map[string]struct {
		stdin, want string
		args        []string
	}{
		"allow":        {"7\n1\n", "decision yes", nil},
		"reject":       {"2\n", "decision no", nil},
		"no input":     {"", "decision no", nil},
		"auto approve": {"", "decision yes", []string{"--auto-approve"}},
	} {
		got := command(t, tc.stdin, slices.Concat([]string{"run", "codex", "--dir", dir}, tc.args, []string{"do it"})...)
		if got.code != ExitOK || !strings.Contains(got.stdout, "hello\n") || !strings.Contains(got.stdout, tc.want) || !strings.Contains(got.stderr, "Session: session-1") {
			t.Errorf("%s: exit %d\n%s\n%s", name, got.code, got.stdout, got.stderr)
		}
		if strings.ContainsAny(got.stdout, "\x1b\x07\u202e") {
			t.Errorf("%s: the output has control characters of the agent: %q", name, got.stdout)
		}
		if asked := strings.Contains(got.stdout, "Permission needed: rm x"); asked == (name == "auto approve") {
			t.Errorf("%s: asked %v", name, asked)
		}
		if got.driver.request.Prompt != "do it" {
			t.Errorf("%s: request %+v", name, got.driver.request)
		}
	}
	if got := command(t, "1\n", "run", "codex", "--dir", dir, "limit"); got.code != ExitFailure {
		t.Errorf("limit: exit %d", got.code)
	}
	if got := command(t, "1\n", "run", "codex", "--dir", dir, "--", "--not-an-option"); got.driver.request.Prompt != "--not-an-option" {
		t.Errorf("prompt %q", got.driver.request.Prompt)
	}
}

func TestStatusAndLogin(t *testing.T) {
	if got := command(t, "", "status"); got.code != ExitOK || !strings.Contains(got.stdout, "codex  1.2.3    installed     logged out  -") {
		t.Errorf("status: %q", got.stdout)
	}
	if got := command(t, "", "status", "--json"); !strings.Contains(got.stdout, `"AGENT_CODEX"`) {
		t.Errorf("json: %q", got.stdout)
	}
	if got := command(t, "", "login", "codex", "--device-code"); got.code != ExitOK || !strings.Contains(got.stdout, "LOGIN_METHOD_DEVICE_CODE") {
		t.Errorf("login: %q", got.stdout)
	}
	if got := command(t, "", "logout", "codex"); got.code != ExitOK {
		t.Errorf("logout: %q", got.stderr)
	}
	if got := command(t, "", "login", "grok"); got.code != ExitFailure || !strings.Contains(got.stderr, "not enabled") {
		t.Errorf("agent without a driver: %q", got.stderr)
	}
}

func TestOptions(t *testing.T) {
	got := command(t, "", "status", "--enable-agent", "claude-code", "--agent-path", "grok=/opt/grok=1")
	if !got.options.Enabled[byoav1.Agent_AGENT_CLAUDE_CODE] || got.options.Paths[byoav1.Agent_AGENT_GROK] != "/opt/grok=1" {
		t.Errorf("options %+v", got.options)
	}
	for _, args := range [][]string{
		{}, {"unknown"}, {"serve"}, {"serve", "--stdio", "extra"}, {"run"}, {"run", "codex"}, {"run", "codex", "a", "b"},
		{"run", "other", "a"}, {"status", "--agent-path", "grok"}, {"status", "--enable-agent", "x"}, {"status", "--log-level", "INFO+1"}, {"status", "--no-such"},
	} {
		if got := command(t, "", args...); got.code != ExitUsage || !strings.Contains(got.stderr, "Usage:") {
			t.Errorf("%q: exit %d, %q", args, got.code, got.stderr)
		}
	}
	if got := command(t, "", "serve", "--stdio", "--allow-dir", "/no/such/dir"); got.code != ExitFailure {
		t.Errorf("missing directory: exit %d", got.code)
	}
	if got := command(t, "", "version"); got.stdout != "byoa 9.9.9\n" {
		t.Errorf("version %q", got.stdout)
	}
}

func TestServeWritesOnlyMessagesToStdout(t *testing.T) {
	reader, writer := io.Pipe()
	go func() {
		_, _ = io.WriteString(writer, `{"id":"1","hello":{"protocolVersion":{"major":1}}}`+"\n")
		_ = writer.Close()
	}()
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), Env{Args: []string{"serve", "--stdio"}, Stdin: reader, Stdout: &stdout, Stderr: &stderr, Version: "9.9.9", Drivers: Drivers})
	if code != ExitOK || strings.Count(stdout.String(), "\n") != 1 || !strings.HasPrefix(stdout.String(), `{"requestId":"1"`) || !strings.Contains(stderr.String(), "client_connected") {
		t.Errorf("exit %d\n%s\n%s", code, stdout.String(), stderr.String())
	}
}

// Claude Code is off until Anthropic confirms that the use is permitted.
func TestAgentsThatAreOnByDefault(t *testing.T) {
	names := func(options DriverOptions) string {
		options.Logger = slog.New(slog.DiscardHandler)
		var list []string
		for _, driver := range Drivers(options) {
			list = append(list, agent.Name(driver.Agent()))
		}
		return strings.Join(list, " ")
	}
	if got := names(DriverOptions{}); got != "codex grok opencode" {
		t.Errorf("default agents %s", got)
	}
	if got := names(DriverOptions{Enabled: map[byoav1.Agent]bool{byoav1.Agent_AGENT_CLAUDE_CODE: true}}); got != "codex claude-code grok opencode" {
		t.Errorf("all agents %s", got)
	}
}
