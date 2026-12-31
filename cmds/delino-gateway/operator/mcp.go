// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/connect"
	"github.com/delinoio/mono/cmds/delino-gateway/internal/login"
	"github.com/delinoio/mono/cmds/delino-gateway/internal/mcpserver"
	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/oss-servers/gateway/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MCPOptions selects the Gateway target and authority at startup.
type MCPOptions struct {
	client                             setupClient
	allow                              mcpserver.Level
	cloud, noBrowser, dryRun, undoMode bool
	url, workspace                     string
}

const MCPInstructions = mcpserver.Instructions

func (o *MCPOptions) Flags(fs *flag.FlagSet) {
	o.allow = mcpserver.Read
	fs.Func("allow", "Gateway access level: read (default), configure or manage", func(v string) error {
		if !mcpserver.Level(v).Valid() {
			return errors.New("--allow must be read, configure or manage")
		}
		o.allow = mcpserver.Level(v)
		return nil
	})
	fs.BoolVar(&o.cloud, "cloud", false, "use Gateway Cloud")
	fs.BoolVar(&o.noBrowser, "no-browser", false, "do not launch the Gateway account page automatically")
	fs.StringVar(&o.url, "url", "", "Gateway URL")
	fs.StringVar(&o.workspace, "workspace", "", "Gateway workspace")
	fs.BoolVar(&o.dryRun, "dry-run", false, "preview client installation")
	fs.BoolVar(&o.undoMode, "undo", false, "undo client installation")
}

// Validate accepts no operands for serving and two for installing.
func (o *MCPOptions) Validate(words []string, fs *flag.FlagSet) error {
	if len(words) == 0 && !o.dryRun && !o.undoMode {
		return nil
	}
	if len(words) == 2 && words[0] == "install" {
		o.client = setupClient(words[1])
		other := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "undo" && f.Name != "dry-run" && f.Name != "output" && f.Name != "no-color" {
				other = true
			}
		})
		if _, ok := setupClients[o.client]; ok && !(o.undoMode && other) {
			return nil
		}
	}
	return errors.New("use delino mcp [flags], delino mcp install claude-code|codex|opencode [flags], or delino mcp install CLIENT --undo")
}

func (args MCPOptions) options() options {
	return options{flags: login.Request{Kind: login.Installation, URL: args.url, Workspace: args.workspace}}
}

// Register adds Gateway management to the shared session. Closing it drains
// account pages and reports a signal deferred during credential rotation.
func (args MCPOptions) Register(server *mcp.Server, release string, logger *slog.Logger) func() os.Signal {
	o := args.options()
	m := o.manager(args.cloud)
	cfg := mcpserver.Config{
		Caller: m, Commands: connect.Commands{Cloud: args.cloud, URL: o.flags.URL, Workspace: o.flags.Workspace},
		Level: args.allow, Version: release, Logger: logger,
		Target: func(ctx context.Context) (mcpserver.Target, error) {
			c, err := m.connection(ctx)
			return mcpserver.Target{URL: c.URL, Workspace: c.Workspace}, err
		},
		SetUp: func(ctx context.Context, key mcpserver.ClientKey, dryRun bool) (any, error) {
			return m.setUp(ctx, args.cloud, key, dryRun)
		},
	}
	if !args.noBrowser && connect.BrowserAvailable() {
		cfg.OpenBrowser = connect.OpenBrowser
	}
	gateway := mcpserver.Register(server, cfg)
	return func() os.Signal {
		gateway.Close()
		if interrupted := m.interruptedRefresh(); interrupted != nil {
			return interrupted.Signal
		}
		return nil
	}
}

// setUp runs setup --issue-key with the login of the server.
func (m *manager) setUp(ctx context.Context, cloud bool, key mcpserver.ClientKey, dryRun bool) (any, error) {
	if runtime.GOOS == "windows" {
		return nil, errors.New("setup supports Linux and macOS")
	}
	input := []string{key.Client, "--model", key.Model, "--issue-key"}
	if key.Context > 0 {
		input = append(input, "--context", fmt.Sprint(key.Context))
	}
	args, err := parseSetup(input)
	if err != nil {
		return nil, err
	}
	args.cloud, args.dryRun = cloud, dryRun
	c, err := m.connection(ctx)
	if err != nil {
		return nil, err
	}
	files, err := newSetupFiles(args.client)
	if err != nil {
		return nil, err
	}
	o := options{flags: login.Request{URL: c.URL, Workspace: c.Workspace}}
	result, err := o.runSetup(ctx, strings.NewReader(""), setupClients[args.client], files, args, m.resolveLogin)
	result.Client, result.DryRun = args.client, args.dryRun
	return result, err
}

const mcpServerName = "delino"

// mcpClient describes where a client documents its user-level MCP servers.
func mcpClient(client setupClient) (clientSpec, func(command string, args []string) setupEdit) {
	spec := setupClients[client]
	switch client {
	case clientClaudeCode:
		// https://code.claude.com/docs/en/mcp#user-scope. The file is in the
		// home directory and not in .claude, unless CLAUDE_CONFIG_DIR is set.
		spec.directory, spec.files = "", []string{".claude.json"}
		return spec, func(command string, args []string) setupEdit {
			return setupEdit{[]string{"mcpServers", mcpServerName}, text(jsonText(map[string]any{"type": "stdio", "command": command, "args": args, "env": map[string]string{}}))}
		}
	case clientCodex:
		// https://learn.chatgpt.com/docs/extend/mcp
		return spec, func(command string, args []string) setupEdit {
			table := "[mcp_servers." + mcpServerName + "]\ncommand = " + jsonText(command) + "\nargs = " + jsonText(args)
			return setupEdit{[]string{"mcp_servers", mcpServerName}, &table}
		}
	}
	// https://opencode.ai/docs/mcp-servers
	return spec, func(command string, args []string) setupEdit {
		return setupEdit{[]string{"mcp", "servers", mcpServerName}, text(jsonText(map[string]any{"type": "local", "command": append([]string{command}, args...)}))}
	}
}

// Install edits a client entry using the same backups and undo rules as setup.
func (args MCPOptions) Install(out io.Writer, jsonOutput bool, extra []string) error {
	o := args.options()
	o.json = jsonOutput
	if runtime.GOOS == "windows" {
		return errors.New("mcp install supports Linux and macOS. Register the command delino mcp in the client")
	}
	spec, entry := mcpClient(args.client)
	files, err := newSetupFiles(args.client + "-mcp")
	if err != nil {
		return err
	}
	var result setupResult
	if args.undoMode {
		result, err = undoSetup(spec, files, args.dryRun)
	} else {
		result, err = o.registerMCP(spec, files, entry, args, extra)
	}
	if err != nil {
		return err
	}
	result.Client, result.DryRun = args.client, args.dryRun
	if o.json {
		return json.NewEncoder(out).Encode(result)
	}
	return writeInstall(out, result, "MCP server "+mcpServerName+" for "+spec.title, "delino mcp install "+string(args.client))
}

// commandPath prefers the path from PATH, because an update of a package can
// move the file behind it.
func commandPath() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", errors.New("could not find the path of this command")
	}
	found, err := exec.LookPath("delino")
	if err != nil || !filepath.IsAbs(found) {
		return self, nil
	}
	a, errA := filepath.EvalSymlinks(found)
	b, errB := filepath.EvalSymlinks(self)
	if errA == nil && errB == nil && a == b {
		return found, nil
	}
	return self, nil
}

func (o options) registerMCP(spec clientSpec, files setupFiles, entry func(string, []string) setupEdit, args MCPOptions, extra []string) (setupResult, error) {
	var result setupResult
	command, err := commandPath()
	if err != nil {
		return result, err
	}
	// The client keeps the arguments. They select a server and contain no token.
	input := []string{"mcp", "--allow", string(args.allow)}
	if args.cloud {
		input = append(input, "--cloud")
	}
	if args.noBrowser {
		input = append(input, "--no-browser")
	}
	base := o.flags.URL
	if base != "" {
		if base, err = login.BaseURL(base); err != nil {
			return result, err
		}
		input = append(input, "--url", base)
	}
	if o.flags.Workspace != "" {
		input = append(input, "--workspace", o.flags.Workspace)
	}
	input = append(input, extra...)
	config, err := spec.config()
	if err != nil {
		return result, err
	}
	plan, err := planConfig(spec, files, "delino mcp install "+string(args.client), config, base, []setupEdit{entry(command, input)})
	if err != nil {
		return result, err
	}
	result = setupResult{Config: config, URL: base, Changes: plan.changes}
	result.Notes = append(result.Notes, "Gateway uses the login saved by delino-gateway login --save or delino-gateway cloud login --save. SandRun uses delino login or SANDRUN_API_KEY. An environment variable works only if the client passes it on.")
	if args.dryRun {
		return result, nil
	}
	result.Backup, err = plan.commit("")
	return result, err
}

func writeInstall(out io.Writer, r setupResult, title, command string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\nFile: %s\n", title, escaped(r.Config))
	if r.Backup != "" {
		fmt.Fprintf(&b, "Backup: %s\n", escaped(r.Backup))
	}
	for _, change := range r.Changes {
		fmt.Fprintf(&b, "  %s %s\n", change.Action, change.Setting)
		if change.Value != "" {
			fmt.Fprintf(&b, "    %s\n", strings.ReplaceAll(escapedLines(change.Value), "\n", "\n    "))
		}
	}
	if len(r.Changes) == 0 {
		b.WriteString("  No change was necessary.\n")
	}
	for _, note := range r.Notes {
		fmt.Fprintf(&b, "Note: %s\n", escaped(note))
	}
	switch {
	case r.DryRun:
		b.WriteString("Dry run. No file was written.\n")
	case r.Undone:
		b.WriteString("The previous state is active again. Restart running sessions.\n")
	default:
		b.WriteString("Restart running sessions. Run " + command + " --undo to remove it.\n")
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func escapedLines(s string) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = escapedText(lines[i])
	}
	return strings.Join(lines, "\n")
}

// skillDirectory returns the user-level directory from which a client loads
// skills.
func skillDirectory(client setupClient) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", errors.New("could not find the home directory")
	}
	switch client {
	case clientClaudeCode:
		// https://code.claude.com/docs/en/skills
		if dir := os.Getenv("CLAUDE_CONFIG_DIR"); filepath.IsAbs(dir) {
			return filepath.Join(dir, "skills"), nil
		}
		return filepath.Join(home, ".claude", "skills"), nil
	case clientCodex:
		// https://learn.chatgpt.com/docs/build-skills
		return filepath.Join(home, ".agents", "skills"), nil
	case clientOpenCode:
		// https://opencode.ai/docs/skills
		if dir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
			return filepath.Join(dir, "opencode", "skills"), nil
		}
		return filepath.Join(home, ".config", "opencode", "skills"), nil
	}
	return "", errors.New("use claude-code, codex or opencode")
}

// skill prints the agent skill or installs it for one client.
func (o options) skill(out io.Writer) error {
	args := o.args[1:]
	usage := errors.New("use skill, or skill install claude-code|codex|opencode [--dry-run], or skill install CLIENT --undo")
	if len(args) == 0 {
		_, err := io.WriteString(out, skills.Gateway)
		return err
	}
	dryRun, undo := false, false
	args = slices.DeleteFunc(slices.Clone(args), func(arg string) bool {
		dryRun, undo = dryRun || arg == "--dry-run", undo || arg == "--undo"
		return arg == "--dry-run" || arg == "--undo"
	})
	if len(args) != 2 || args[0] != "install" {
		return usage
	}
	client := setupClient(args[1])
	root, err := skillDirectory(client)
	if err != nil {
		return usage
	}
	files, err := newSetupFiles(client + "-skill")
	if err != nil {
		return err
	}
	var result setupResult
	change := func() (err error) {
		result, err = changeSkill(client, root, files, dryRun, undo)
		return err
	}
	if dryRun {
		err = change()
	} else {
		// Commands must not overlap from the read of the record to its last
		// write. A failed installation restores the record that it read, which
		// would replace the record of an installation that finished meanwhile.
		locked := false
		err = credstore.Store{Dir: files.directory}.WithLock(func() error {
			locked = true
			// Git must also ignore the lock file when the command stores nothing.
			// A failure also stops the later write of the record, which reports it.
			_ = files.ignoreSelf()
			return change()
		})
		if err != nil && !locked {
			return errors.New("could not lock the records in " + files.directory)
		}
	}
	if err != nil {
		return err
	}
	if o.json {
		return json.NewEncoder(out).Encode(result)
	}
	return writeInstall(out, result, "Skill "+skills.Name, "delino-gateway skill install "+string(client))
}

// changeSkill installs or removes the skill of one client. A dry run only
// computes the changes.
func changeSkill(client setupClient, root string, files setupFiles, dryRun, undo bool) (setupResult, error) {
	path := filepath.Join(root, skills.Name, "SKILL.md")
	// The person can keep the skills in a dotfiles checkout. Keep its link.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	} else if directory, err := resolveDirectory(filepath.Dir(path)); err == nil {
		path = filepath.Join(directory, filepath.Base(path))
	}
	state, err := files.load()
	if err != nil {
		return setupResult{}, err
	}
	// The directory of the client can change after the installation. The record
	// describes only the file that it names.
	if state != nil && state.Config != path {
		if !undo {
			return setupResult{}, errors.New("the skill is installed at " + state.Config + ". Run skill install " + string(client) + " --undo first")
		}
		path = state.Config
	}
	current, mode, err := readConfig(path)
	if err != nil {
		return setupResult{}, err
	}
	ours := state != nil && current != nil && digest(current) == state.Written
	result := setupResult{Client: client, Config: path, DryRun: dryRun}
	next := []byte(skills.Gateway)
	switch {
	case undo && state == nil:
		return result, errors.New("the skill was not installed for this client by this command")
	case undo:
		next, result.Undone = nil, !dryRun
		if current != nil && (!ours || !state.Created) {
			result.Notes = append(result.Notes, "The file existed before the installation or changed after it, so it was kept.")
			next = current
		} else if current != nil {
			result.Changes = []setupChange{{Setting: path, Action: setupRemove}}
		}
	case current != nil && !ours && digest(current) != digest(next):
		return result, errors.New(path + " is a different skill, or somebody changed it. Move or delete it first")
	case current == nil || digest(current) != digest(next):
		result.Changes = []setupChange{{Setting: path, Action: setupSet}}
	}
	if !dryRun {
		if undo {
			if current != nil {
				if err := replaceConfig(path, current, next, mode); err != nil {
					return result, err
				}
				// Remove only the empty directory of the skill.
				_ = os.Remove(filepath.Dir(path))
			}
			if err := os.Remove(files.state); err != nil {
				return result, errors.New("could not remove " + files.state)
			}
		} else {
			rollback, err := files.snapshot()
			if err != nil {
				return result, err
			}
			// Write the record before the file that it describes, so that --undo
			// knows every file that the command wrote.
			record, err := json.Marshal(setupState{Config: path, Created: current == nil || state != nil && state.Created, Written: digest(next)})
			if err != nil || files.store(files.state, record) != nil {
				return result, errors.New("could not write the record of the skill")
			}
			if err := replaceConfig(path, current, next, mode); err != nil {
				// The file did not change, so only the previous record describes it.
				if rollback() != nil {
					return result, errors.New(err.Error() + ". Could not restore the previous files in " + files.directory)
				}
				return result, err
			}
		}
	}
	return result, nil
}
