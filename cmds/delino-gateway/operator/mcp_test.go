// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/connect"
	"github.com/delinoio/mono/cmds/delino-gateway/internal/login"
	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/oss-servers/gateway/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Build the real shared command once, before running it with isolated logins.
var buildDelino func() (string, error)

func delinoBuilder(dir string, env []string) func() (string, error) {
	return sync.OnceValues(func() (string, error) {
		// TestMain sets XDG_CONFIG_HOME to dir, so dir/delino must remain available for configuration.
		path := filepath.Join(dir, "bin", "delino")
		if runtime.GOOS == "windows" {
			path += ".exe"
		}
		cmd := exec.Command("go", "build", "-o", path, "../../delino")
		cmd.Env = env
		if output, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("build delino: %w: %s", err, output)
		}
		return path, nil
	})
}

func delinoPath(t *testing.T) string {
	t.Helper()
	path, err := buildDelino()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func mcpCommand(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(delinoPath(t), append([]string{"mcp"}, args...)...)
	cmd.Env = append(os.Environ(), "DISPLAY=", "WAYLAND_DISPLAY=", "HTTPS_PROXY=http://127.0.0.1:1", "NO_PROXY=127.0.0.1,localhost", "NO_COLOR=1")
	return cmd
}

func executeParams(name string, args any) *mcp.CallToolParams {
	if args == nil {
		args = map[string]any{}
	}
	raw, _ := json.Marshal(args)
	return &mcp.CallToolParams{Name: "execute", Arguments: map[string]string{"code": fmt.Sprintf("async () => call(%q, %s)", name, raw)}}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// recorder keeps every byte that the server sends to the client.
type recorder struct {
	mcp.Transport
	log *lockedBuffer
}

func (r recorder) Connect(ctx context.Context) (mcp.Connection, error) {
	return (&mcp.LoggingTransport{Transport: r.Transport, Writer: r.log}).Connect(ctx)
}

type mcpClientProcess struct {
	t            *testing.T
	session      *mcp.ClientSession
	wire, stderr *lockedBuffer
	asked        []string
}

// startMCP runs the server as a client does: as a process over stdio. answer is
// nil for a client that cannot ask the person.
func startMCP(t *testing.T, answer func(string) bool, args ...string) *mcpClientProcess {
	t.Helper()
	p := &mcpClientProcess{t: t, wire: &lockedBuffer{}, stderr: &lockedBuffer{}}
	options := &mcp.ClientOptions{}
	if answer != nil {
		options.ElicitationHandler = func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			p.asked = append(p.asked, req.Params.Message)
			if answer(req.Params.Message) {
				return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": true}}, nil
			}
			return &mcp.ElicitResult{Action: "decline"}, nil
		}
	}
	// The context of the test ends before its clean-up, which closes the session.
	command := mcpCommand(t, args...)
	command.Stderr = p.stderr
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, options).Connect(t.Context(), recorder{&mcp.CommandTransport{Command: command}, p.wire}, nil)
	if err != nil {
		t.Fatal(err, p.stderr)
	}
	p.session = session
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
		if strings.Contains(p.wire.String()+p.stderr.String(), vendorKey) {
			t.Error("the server disclosed the provider key")
		}
	})
	return p
}

func (p *mcpClientProcess) call(name string, args any, out any) string {
	p.t.Helper()
	res, err := p.session.CallTool(p.t.Context(), executeParams(name, args))
	if err != nil {
		p.t.Fatal(name, err, p.stderr)
	}
	text := ""
	if len(res.Content) > 0 {
		text = res.Content[0].(*mcp.TextContent).Text
	}
	if res.IsError {
		if out != nil {
			p.t.Fatal(name, text)
		}
		return text
	}
	if out != nil {
		reflect.ValueOf(out).Elem().SetZero()
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil || json.Unmarshal(raw, out) != nil {
			p.t.Fatal(name, text)
		}
	}
	return ""
}

type gatedResult struct {
	Status, Confirmation, Instructions string
	Preview                            struct{ Summary string }
	Result                             json.RawMessage
}

type connectionResult struct {
	Session, State, URL, Error string
	Instructions               string
	Result                     *connect.Result
}

// connectByForm acts as the person who pastes the key.
func (p *mcpClientProcess) connectByForm(tool string, args map[string]any, key string, check bool) connectionResult {
	p.t.Helper()
	var c connectionResult
	p.call(tool, args, &c)
	if c.State != "waiting_for_person" || !pagePattern.MatchString(c.URL) {
		p.t.Fatalf("%+v", c)
	}
	if status, body := fillForm(p.t, c.URL, url.Values{"key": {key}, "own": {"yes"}}); status != 200 {
		p.t.Fatal(status, body)
	}
	// Without the check, wait only until the gateway saved the key.
	saved := func() bool { return strings.HasPrefix(c.Instructions, "The gateway saved the key") }
	for end := time.Now().Add(time.Minute); c.State == "waiting_for_person" || c.State == "checking" && (check || !saved()); {
		if time.Now().After(end) {
			p.t.Fatalf("%+v", c)
		}
		wait := 0
		if check {
			wait = 50
		}
		p.call("get_account_connection", map[string]any{"session": c.Session, "wait_seconds": wait}, &c)
	}
	return c
}

func TestMCPOnInstallation(t *testing.T) {
	m := liveGateway(t, login.Installation)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	must(t, m, "provider.set", map[string]any{"Name": "vendor", "BaseURL": vendor(t), "RequiresKey": true, "Operations": []string{"/v1/chat/completions", "/v1/models"}}, nil)
	must(t, m, "credential.set", map[string]any{"Name": "mine", "Provider": "vendor", "Secret": "sk-wrong", "OwnAccount": true}, nil)
	must(t, m, "pool.set", map[string]any{"Name": "mine", "Members": []map[string]any{{"Key": "mine"}}}, nil)

	p := startMCP(t, func(string) bool { return true }, "--allow", "manage")
	var overview struct {
		Level, Workspace string
		Accounts         []struct{ Name string }
	}
	p.call("gateway_overview", nil, &overview)
	if overview.Level != "manage" || overview.Workspace != os.Getenv("DELINO_GATEWAY_WORKSPACE") || len(overview.Accounts) != 1 {
		t.Fatalf("%+v", overview)
	}
	// The person replaces the wrong key. The free check then proves the new one.
	c := p.connectByForm("reconnect_account", map[string]any{"name": "mine"}, vendorKey, true)
	if c.State != "completed" || c.Result.Status != connect.Connected || c.Result.CheckedBy != connect.ByModelList || !c.Result.Replaced {
		t.Fatalf("%+v %+v", c, c.Result)
	}
	c = p.connectByForm("connect_account", map[string]any{"service": "opencode-go", "name": "go-1", "pool": "plans", "plan": "Go", "renews": "2030-01-15"}, "sk-second-key", false)
	var accounts struct{ Accounts []connect.Report }
	p.call("list_accounts", map[string]any{"name": "go-1"}, &accounts)
	if len(accounts.Accounts) != 1 || accounts.Accounts[0].Plan != "Go" {
		t.Fatalf("%+v %+v", c, c.Result)
	}
	// The second call replaces the alias and returns the previous one.
	for range 2 {
		p.call("set_alias", map[string]any{"name": "coding", "routes": []map[string]any{{"Pool": "mine", "Model": vendorModel}}}, &struct{}{})
	}
	p.call("set_pool", map[string]any{"name": "mine", "members": []map[string]any{{"Key": "mine"}}}, &struct{}{})
	var models struct {
		Models []struct{ ID, InputUSD string }
	}
	p.call("list_models", map[string]any{"provider": "vendor"}, &models)
	if len(models.Models) != 1 || models.Models[0].InputUSD == "" {
		t.Fatalf("%+v", models)
	}
	// Send one request, and one that the key may not make.
	var issued struct{ KeyID, Token string }
	must(t, m, "key.issue", map[string]any{"Name": "client", "Models": []string{vendorModel}}, &issued)
	var played []struct {
		RequestID string
		Status    int
	}
	must(t, m, "playground", map[string]any{"Token": issued.Token, "Text": "Hello", "Models": []string{"coding"}, "Confirm": true}, &played)
	if played[0].Status != 200 {
		t.Fatalf("%+v", played)
	}
	must(t, m, "policy.set", map[string]any{"Key": issued.KeyID, "Access": map[string]any{"Models": []string{"other"}}}, nil)
	must(t, m, "playground", map[string]any{"Token": issued.Token, "Text": "Hello", "Models": []string{"coding"}, "Confirm": true}, &played)
	var d struct {
		Healthy  bool
		Findings []struct{ Code, Text, RequestID string }
	}
	p.call("diagnose_gateway", nil, &d)
	i := slices.IndexFunc(d.Findings, func(f struct{ Code, Text, RequestID string }) bool { return f.RequestID == played[0].RequestID })
	if i < 0 {
		t.Fatalf("%+v", d)
	}
	p.call("diagnose_gateway", map[string]any{"request_id": played[0].RequestID}, &d)
	if raw, _ := json.Marshal(d); d.Healthy || !strings.Contains(string(raw), "does not permit this model") {
		t.Fatalf("%s", raw)
	}
	var usage struct {
		Total  struct{ Requests int }
		Groups []struct{ Group string }
	}
	p.call("usage_report", map[string]any{"group_by": "model"}, &usage)
	if usage.Total.Requests != 1 || len(usage.Groups) != 1 || usage.Groups[0].Group != vendorModel {
		t.Fatalf("%+v", usage)
	}

	// The configuration returns as it was after a change.
	var document struct{ JSON string }
	p.call("get_config", nil, &document)
	next := strings.Replace(document.JSON, `"DefaultAlias":""`, `"DefaultAlias":"coding"`, 1)
	var preview struct{ Changes []struct{ Path string } }
	p.call("preview_config", map[string]any{"yaml": next}, &preview)
	if len(preview.Changes) != 1 || preview.Changes[0].Path != "/DefaultAlias" {
		t.Fatalf("%+v", preview)
	}
	var g gatedResult
	p.call("apply_config", map[string]any{"yaml": next}, &g)
	if g.Status != "done" || !strings.Contains(p.asked[len(p.asked)-1], "/DefaultAlias") {
		t.Fatalf("%+v %q", g, p.asked)
	}
	p.call("get_config", map[string]any{"section": "DefaultAlias"}, &document)
	if document.JSON != `"coding"` {
		t.Fatal(document.JSON)
	}
	p.call("apply_config", map[string]any{"yaml": strings.Replace(next, `"DefaultAlias":"coding"`, `"DefaultAlias":""`, 1)}, &g)
	p.call("run_action", map[string]any{"action": "config.rollback", "input": map[string]any{"Version": 1, "confirmation": "x"}}, &g)
	if g.Status != "done" {
		t.Fatalf("%+v", g)
	}

	// A new secret stays hidden, and an input with a secret is refused.
	p.call("run_action", map[string]any{"action": "key.rotate", "input": map[string]any{"KeyID": issued.KeyID}}, &g)
	if g.Status != "done" || strings.Contains(string(g.Result), "dgv_") || !strings.Contains(string(g.Result), "********") {
		t.Fatalf("%s", g.Result)
	}
	for action, input := range map[string]map[string]any{
		"credential.set": {"Name": "x", "Provider": "vendor", "sEcret": "hidden-value"}, "login": {}, "playground": {}, "key.issue": {}, "account.connect": {}, "backup.create": {}, "config.apply": {}, "nothing": {},
	} {
		if text := p.call("run_action", map[string]any{"action": action, "input": input}, nil); text == "" || strings.Contains(text, "hidden-value") {
			t.Error(action, text)
		}
	}

	// setup writes the key to its private file.
	p.call("issue_client_key", map[string]any{"client": "codex", "model": "coding"}, &g)
	key, err := os.ReadFile(filepath.Join(setupPrivate(t), "codex.key"))
	if err != nil || g.Status != "done" || !strings.HasPrefix(string(key), "dgv_") || strings.Contains(p.wire.String(), strings.TrimSpace(string(key))) {
		t.Fatal(err, string(g.Result))
	}
	p.call("remove_account", map[string]any{"name": "go-1"}, &g)
	if g.Status != "done" {
		t.Fatalf("%+v", g)
	}
	if text := p.call("list_accounts", map[string]any{"name": "go-1"}, nil); !strings.Contains(text, "not_found") {
		t.Fatal(text)
	}
	// Standard output carries only the protocol, and the logs no input.
	if strings.Contains(p.stderr.String(), "go-1") || !strings.Contains(p.stderr.String(), "tool=remove_account") {
		t.Fatal(p.stderr)
	}
}

func TestMCPOnCloud(t *testing.T) {
	liveGateway(t, login.Cloud)
	t.Setenv("HOME", t.TempDir())
	p := startMCP(t, nil, "--cloud", "--url", os.Getenv("DELINO_GATEWAY_URL"), "--allow", "manage")
	c := p.connectByForm("connect_account", map[string]any{"service": "opencode-go", "name": "go-1", "pool": "plans"}, vendorKey, true)
	if c.State != "completed" || c.Result.Status != connect.Unverified {
		t.Fatalf("%+v %+v", c, c.Result)
	}
	if i := slices.IndexFunc(c.Result.NextSteps, func(s connect.Step) bool { return s.Code == connect.StepRoute }); i < 0 || c.Result.NextSteps[i].Tool != "set_alias" || !strings.Contains(c.Result.NextSteps[i].Command, "delino-gateway cloud rpc") {
		t.Fatalf("%+v", c.Result.NextSteps)
	}
	var actions struct {
		Actions []struct{ Name, Refused string }
	}
	p.call("describe_action", nil, &actions)
	for _, a := range actions.Actions {
		if a.Name == "monitor.replay" && a.Refused == "" {
			t.Error("offers an action that Cloud does not support")
		}
	}
	// Without a dialog of the client, the person sees a preview first.
	var g gatedResult
	p.call("remove_account", map[string]any{"name": "go-1"}, &g)
	if g.Status != "confirmation_required" || g.Confirmation == "" || !strings.Contains(g.Preview.Summary, "go-1") {
		t.Fatalf("%+v", g)
	}
	p.call("remove_account", map[string]any{"name": "go-1", "confirmation": g.Confirmation}, &g)
	if g.Status != "done" {
		t.Fatalf("%+v", g)
	}
}

func TestMCPWithoutLogin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := startMCP(t, nil)
	if text := p.call("gateway_overview", nil, nil); !strings.Contains(text, "login EMAIL --save") {
		t.Fatal(text)
	}
}

// The server must end with its client, also when the client sends a signal and
// keeps the streams open.
func TestMCPStops(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no SIGTERM")
	}
	t.Setenv("HOME", t.TempDir())
	command := mcpCommand(t)
	in, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	_ = command.Process.Signal(syscall.SIGTERM)
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		_ = command.Process.Kill()
		t.Fatal("the server did not stop")
	}
}

func TestParseMCP(t *testing.T) { //nolint:paralleltest // Not parallel: setupHome changes the process environment.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"install", "codex", "--dry-run", "--allow", "configure", "--cloud"}, "configure"},
		{[]string{"install", "codex", "--dry-run"}, "read"},
	} {
		setupHome(t)
		if out, err := mcpCommand(t, tc.args...).CombinedOutput(); err != nil || !strings.Contains(string(out), tc.want) {
			t.Fatal(string(out), err)
		}
	}
	if _, err := command(t, "", nil, "mcp"); err == nil {
		t.Error("legacy Gateway MCP command still works")
	}
	for _, args := range [][]string{{"--allow"}, {"--allow", "all"}, {"install"}, {"install", "other"}, {"--dry-run"}, {"--undo"}, {"install", "codex", "--undo", "--cloud"}, {"x"}, {"--x"}} {
		if _, err := mcpCommand(t, args...).CombinedOutput(); err == nil {
			t.Error("accepted", args)
		}
	}
}

func install(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, err := mcpCommand(t, append([]string{"install"}, args...)...).CombinedOutput()
	return string(out), err
}

func TestInstallMCPReplacesManagedGatewayEntry(t *testing.T) { //nolint:paralleltest // Not parallel: setupHome changes the process environment.
	home := setupHome(t)
	path := filepath.Join(home, ".codex/config.toml")
	const before = "[mcp_servers.other]\ncommand = \"other\"\n"
	setupWrite(t, path, before)
	files, err := newSetupFiles(clientCodex + "-mcp")
	if err != nil {
		t.Fatal(err)
	}
	// Reproduce the undo record written by the former Gateway installer.
	legacy := setupEdit{[]string{"mcp_servers", "delino-gateway"}, text(`[mcp_servers.delino-gateway]
command = "delino-gateway"
args = ["mcp", "--allow", "read"]`)}
	plan, err := planConfig(setupClients[clientCodex], files, "legacy install", path, "", []setupEdit{legacy})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plan.commit(""); err != nil {
		t.Fatal(err)
	}
	if out, err := install(t, "codex", "--org", "org"); err != nil {
		t.Fatal(out, err)
	}
	after := setupRead(t, path)
	if strings.Contains(after, "[mcp_servers.delino-gateway]") || !strings.Contains(after, "[mcp_servers.delino]") || !strings.Contains(after, `"--org","org"`) || !strings.Contains(after, before) {
		t.Fatal(after)
	}
	if out, err := install(t, "codex", "--undo"); err != nil || setupRead(t, path) != before {
		t.Fatal(out, err, setupRead(t, path))
	}
}

func TestInstallMCP(t *testing.T) { //nolint:paralleltest // Not parallel: setupHome changes the process environment.
	home := setupHome(t)
	for client, file := range map[setupClient]string{clientClaudeCode: ".claude.json", clientCodex: ".codex/config.toml", clientOpenCode: ".config/opencode/opencode.jsonc"} {
		path := filepath.Join(home, file)
		before := map[setupClient]string{
			clientClaudeCode: "{\n  \"numStartups\": 4,\n  \"mcpServers\": {\n    \"other\": {\"type\": \"http\", \"url\": \"https://example.org\"}\n  }\n}\n",
			clientCodex:      "# mine\nmodel = \"x\"\n\n[mcp_servers.other]\ncommand = \"y\"\n",
			clientOpenCode:   "{\n  // mine\n  \"model\": \"x\"\n}\n",
		}[client]
		setupWrite(t, path, before)
		if out, err := install(t, string(client), "--dry-run"); err != nil || !strings.Contains(out, "Dry run") || setupRead(t, path) != before {
			t.Fatal(client, out, err)
		}
		if out, err := install(t, string(client), "--cloud", "--allow", "configure", "--workspace", "w"); err != nil {
			t.Fatal(client, out, err)
		}
		after := setupRead(t, path)
		decoded, err := setupClients[client].format.decode([]byte(after))
		if err != nil {
			t.Fatal(client, err, after)
		}
		at := map[setupClient][]string{clientClaudeCode: {"mcpServers", "delino"}, clientCodex: {"mcp_servers", "delino"}, clientOpenCode: {"mcp", "servers", "delino"}}[client]
		entry, ok := lookup(decoded, at)
		raw, _ := json.Marshal(entry)
		if !ok || !strings.Contains(string(raw), `"mcp","--allow","configure","--cloud","--workspace","w"`) || !strings.Contains(after, "x") {
			t.Fatal(client, string(raw), after)
		}
		// A second installation changes the level, and undo returns the file.
		if out, err := install(t, string(client)); err != nil || strings.Contains(setupRead(t, path), "configure") {
			t.Fatal(client, out, err)
		}
		if out, err := install(t, string(client), "--undo"); err != nil || setupRead(t, path) != before {
			t.Fatal(client, out, err, setupRead(t, path))
		}
	}
	// The record of the server does not affect the record of setup.
	if _, err := command(t, setupTestKey, nil, "setup", "codex", "--model", "coding"); err != nil {
		t.Fatal(err)
	}
	if out, err := install(t, "codex"); err != nil {
		t.Fatal(out, err)
	}
	if _, err := command(t, "", nil, "setup", "codex", "--undo"); err != nil {
		t.Fatal(err)
	}
	if after := setupRead(t, filepath.Join(home, ".codex/config.toml")); !strings.Contains(after, "mcp_servers.delino") || strings.Contains(after, "model_provider") {
		t.Fatal(after)
	}
}

func TestSkill(t *testing.T) {
	home := setupHome(t)
	if out, err := command(t, "", nil, "skill"); err != nil || out != skills.Gateway || !strings.HasPrefix(out, "---\nname: delino-gateway\ndescription: ") {
		t.Fatal(out, err)
	}
	for client, dir := range map[string]string{"claude-code": ".claude/skills", "codex": ".agents/skills", "opencode": ".config/opencode/skills"} {
		path := filepath.Join(home, dir, "delino-gateway", "SKILL.md")
		if _, err := command(t, "", nil, "skill", "install", client, "--dry-run"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); err == nil {
			t.Fatal("the dry run wrote a file")
		}
		for range 2 {
			if _, err := command(t, "", nil, "skill", "install", client); err != nil || setupRead(t, path) != skills.Gateway {
				t.Fatal(client, err)
			}
		}
		if _, err := command(t, "", nil, "skill", "install", client, "--undo"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Dir(path)); err == nil {
			t.Fatal("the skill is still there")
		}
	}
	path := filepath.Join(home, ".claude/skills/delino-gateway/SKILL.md")
	setupWrite(t, path, "mine")
	if _, err := command(t, "", nil, "skill", "install", "claude-code"); err == nil || setupRead(t, path) != "mine" {
		t.Fatal("replaced a skill of the person")
	}
	setupWrite(t, path, skills.Gateway)
	for _, args := range [][]string{{"skill", "install", "claude-code"}, {"skill", "install", "claude-code", "--undo"}} {
		if _, err := command(t, "", nil, args...); err != nil {
			t.Fatal(err)
		}
	}
	if setupRead(t, path) != skills.Gateway {
		t.Fatal("removed a file that the command did not create")
	}
	// The record belongs to the directory of the installation. The same skill in
	// another directory is not ours.
	other := t.TempDir()
	copied := filepath.Join(other, "skills/delino-gateway/SKILL.md")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := command(t, "", nil, "skill", "install", "claude-code"); err != nil {
		t.Fatal(err)
	}
	setupWrite(t, copied, skills.Gateway)
	t.Setenv("CLAUDE_CONFIG_DIR", other)
	if _, err := command(t, "", nil, "skill", "install", "claude-code"); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatal("lost the record of the first installation", err)
	}
	if _, err := command(t, "", nil, "skill", "install", "claude-code", "--undo"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err == nil || setupRead(t, copied) != skills.Gateway {
		t.Fatal("the undo removed the wrong file")
	}
	if _, err := command(t, "", nil, "skill", "install", "claude-code", "--undo"); err == nil {
		t.Fatal("kept the record after the undo")
	}
	for _, args := range [][]string{{"skill", "x"}, {"skill", "install"}, {"skill", "install", "other"}, {"skill", "install", "codex", "--undo"}} {
		if _, err := command(t, "", nil, args...); err == nil {
			t.Error("accepted", args)
		}
	}
}

func TestSkillRestoresRecordAfterFailedWrite(t *testing.T) { //nolint:paralleltest // Not parallel: setupHome changes the process environment.
	home := setupHome(t)
	if os.Getuid() == 0 {
		t.Skip("permission bits do not stop root")
	}
	path := filepath.Join(home, ".claude/skills/delino-gateway/SKILL.md")
	files, err := newSetupFiles(clientClaudeCode + "-skill")
	if err != nil {
		t.Fatal(err)
	}
	install := func(args ...string) string {
		t.Helper()
		out, err := command(t, "", nil, append([]string{"skill", "install", "claude-code"}, args...)...)
		if err != nil {
			t.Fatal(args, out, err)
		}
		return out
	}
	failInstall := func() {
		t.Helper()
		if err := os.Chmod(filepath.Dir(path), 0o500); err != nil {
			t.Fatal(err)
		}
		_, err := command(t, "", nil, "skill", "install", "claude-code")
		if e := os.Chmod(filepath.Dir(path), 0o700); e != nil {
			t.Fatal(e)
		}
		if err == nil || err.Error() != "could not write "+path {
			t.Fatalf("error %v", err)
		}
	}

	// A failed first installation leaves no record.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	failInstall()
	if _, err := os.Lstat(files.state); !os.IsNotExist(err) {
		t.Fatal("kept a record for a file that was not written", err)
	}

	// Make the file and the record of an older version.
	older := "older skill\n"
	outdate := func() string {
		t.Helper()
		install()
		setupWrite(t, path, older)
		record, err := json.Marshal(setupState{Config: path, Created: true, Written: digest([]byte(older))})
		if err != nil {
			t.Fatal(err)
		}
		if err := files.store(files.state, record); err != nil {
			t.Fatal(err)
		}
		return string(record)
	}
	record := outdate()
	failInstall()
	if setupRead(t, path) != older || setupRead(t, files.state) != record {
		t.Fatal("the failed update changed the file or the record", setupRead(t, files.state))
	}
	if out := install("--undo"); strings.Contains(out, "it was kept") {
		t.Fatal(out)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("the undo kept the file", err)
	}
	outdate()
	failInstall()
	if install(); setupRead(t, path) != skills.Gateway {
		t.Fatal("did not update the skill")
	}

	// A file that somebody changed stays, also after the rollback.
	record = outdate()
	setupWrite(t, path, "mine")
	if _, err := command(t, "", nil, "skill", "install", "claude-code"); err == nil || setupRead(t, path) != "mine" || setupRead(t, files.state) != record {
		t.Fatal("replaced a skill of the person", err)
	}
	if install("--undo"); setupRead(t, path) != "mine" {
		t.Fatal("removed a skill of the person")
	}
}

// A command that reads the record while another one changes it must not restore
// that stale record over the other installation.
func TestSkillWaitsForAnotherCommand(t *testing.T) { //nolint:paralleltest // Not parallel: setupHome changes the process environment.
	home := setupHome(t)
	path := filepath.Join(home, ".claude/skills/delino-gateway/SKILL.md")
	files, err := newSetupFiles(clientClaudeCode + "-skill")
	if err != nil {
		t.Fatal(err)
	}
	older := "older skill\n"
	record, err := json.Marshal(setupState{Config: path, Created: true, Written: digest([]byte(older))})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	// The test holds the lock in the place of the other command.
	err = credstore.Store{Dir: files.directory}.WithLock(func() error {
		go func() {
			_, err := command(t, "", nil, "skill", "install", "claude-code")
			done <- err
		}()
		select {
		case err := <-done:
			return fmt.Errorf("the installation did not wait: %v", err)
		case <-time.After(200 * time.Millisecond):
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(older), 0o600); err != nil {
			return err
		}
		return files.store(files.state, record)
	})
	if err != nil {
		t.Fatal(err)
	}
	// It reads the file and the record that the other command left.
	if err := <-done; err != nil || setupRead(t, path) != skills.Gateway {
		t.Fatal("did not update the other installation", err)
	}
}
