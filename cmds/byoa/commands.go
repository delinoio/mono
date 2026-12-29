// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/delinoio/mono/go/byoa/agent"
	"github.com/delinoio/mono/go/byoa/serve"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

func (a *app) status(ctx context.Context, arguments []string) error {
	set := a.flags("status", "")
	asJSON := set.Bool("json", false, "print the ListAgentsResponse message as JSON")
	positional, err := a.parse(set, arguments)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return a.usageError(set, "status takes no argument")
	}
	drivers := a.drivers(a.logger())
	response := serve.ListAgents(ctx, drivers)
	var closing sync.WaitGroup
	for _, driver := range drivers {
		closing.Go(driver.Close)
	}
	closing.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if *asJSON {
		text, err := protojson.Marshal(response)
		if err != nil {
			return err
		}
		fmt.Fprintln(a.stdout, string(text))
		return nil
	}
	table := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "AGENT\tVERSION\tSTATE")
	for i, status := range response.GetAgents() {
		fmt.Fprintf(table, "%s\t%s\t%s\n", agentNames[i].name, orDash(status.GetVersion()), describe(status, agentNames[i].login))
	}
	return table.Flush()
}

func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func describe(status *byoav1.AgentStatus, login string) string {
	switch status.GetInstallState() {
	case byoav1.InstallState_INSTALL_STATE_NOT_INSTALLED:
		return "not installed"
	case byoav1.InstallState_INSTALL_STATE_INCOMPATIBLE:
		return "too old, needs " + status.GetMinimumVersion() + " or later"
	}
	switch status.GetLoginState() {
	case byoav1.LoginState_LOGIN_STATE_LOGGED_OUT:
		if login != "" {
			return "logged out, run: " + login
		}
		return "logged out"
	case byoav1.LoginState_LOGIN_STATE_LOGGED_IN:
		text := "ready"
		account := status.GetAccount()
		var details []string
		for _, detail := range []string{account.GetDisplayName(), account.GetPlanName()} {
			if detail != "" {
				details = append(details, printableLine(detail))
			}
		}
		if account.GetKind() == byoav1.AccountKind_ACCOUNT_KIND_API_KEY {
			details = append(details, "API key")
		}
		if len(details) > 0 {
			text += " (" + strings.Join(details, ", ") + ")"
		}
		return text
	default:
		return "login state unknown"
	}
}

func (a *app) login(ctx context.Context, arguments []string) error {
	set := a.flags("login", "<agent>")
	deviceCode := set.Bool("device-code", false, "log in with a one-time code")
	positional, err := a.parse(set, arguments)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return a.usageError(set, "login needs one agent")
	}
	for _, entry := range agentNames {
		if entry.name == positional[0] && entry.login != "" {
			return fmt.Errorf("%s has its own login; run: %s", entry.label, entry.login)
		}
	}
	driver, err := a.driver(positional[0], a.logger())
	if err != nil {
		return err
	}
	defer driver.Close()
	status := driver.Status(ctx)
	if len(status.GetLoginMethods()) == 0 {
		return errors.New(describe(status, ""))
	}
	method := status.GetLoginMethods()[0]
	if *deviceCode {
		method = byoav1.LoginMethod_LOGIN_METHOD_DEVICE_CODE
	}
	err = driver.Login(ctx, method, func(progress *byoav1.LoginProgress) {
		if browser := progress.GetBrowser(); browser != nil {
			if browser.GetOpenedByAgent() {
				fmt.Fprintln(a.stderr, "Complete the login in your browser. If no browser opened, open this page:")
			} else {
				fmt.Fprintln(a.stderr, "Open this page to log in:")
			}
			fmt.Fprintln(a.stderr, printableLine(browser.GetUrl()))
		}
		if code := progress.GetDeviceCode(); code != nil {
			fmt.Fprintf(a.stderr, "Open this page and enter the code %s:\n%s\n", printableLine(code.GetUserCode()), printableLine(code.GetVerificationUrl()))
		}
	})
	if err != nil {
		return err
	}
	fmt.Fprintln(a.stderr, agentLabel(driver.Agent())+" is logged in.")
	return nil
}

func (a *app) logout(ctx context.Context, arguments []string) error {
	set := a.flags("logout", "<agent>")
	positional, err := a.parse(set, arguments)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return a.usageError(set, "logout needs one agent")
	}
	driver, err := a.driver(positional[0], a.logger())
	if err != nil {
		return err
	}
	defer driver.Close()
	if err := driver.Logout(ctx); err != nil {
		return err
	}
	fmt.Fprintln(a.stderr, agentLabel(driver.Agent())+" is logged out for all programs.")
	return nil
}

// directories is the value of the repeated flag --allow-dir.
type directories []string

func (d *directories) String() string { return "" }

func (d *directories) Set(value string) error {
	*d = append(*d, value)
	return nil
}

func (a *app) serve(ctx context.Context, arguments []string) error {
	set := a.flags("serve", "")
	stdio := set.Bool("stdio", false, "read requests from stdin and write answers to stdout (required)")
	var allowed directories
	set.Var(&allowed, "allow-dir", "permit runs in this `directory` and its subdirectories; can be repeated")
	autoApprove := set.Bool("allow-auto-approve", false, "permit runs that act without asking")
	persistentRules := set.Bool("allow-codex-persistent-rules", false, "offer approvals that save rules for all Codex sessions and projects")
	denyPersistentRules := set.Bool("deny-codex-persistent-rules", false, "require support for blocking persistent Codex approvals and keep them disabled")
	a.logLevel = slog.LevelInfo
	// The help shows the default of this command, not the one of the others.
	set.Lookup("log-level").DefValue = a.logLevel.String()
	positional, err := a.parse(set, arguments)
	if err != nil {
		return err
	}
	if len(positional) > 0 || !*stdio {
		return a.usageError(set, "serve needs --stdio and takes no argument")
	}
	if *persistentRules && *denyPersistentRules {
		return a.usageError(set, "--allow-codex-persistent-rules and --deny-codex-persistent-rules cannot be used together")
	}
	policy, err := serve.NewPolicy(allowed, *autoApprove)
	if err != nil {
		return err
	}
	if *persistentRules {
		policy = policy.AllowCodexPersistentRules()
	}
	// By default, a write to a closed stdout ends a Go program at once. After a
	// crash of the application, byoa must first stop its agents. Notify makes
	// the write fail instead, and unlike Ignore it does not change the signal
	// for the child processes.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	log := a.logger()
	return serve.Serve(ctx, serve.Options{
		Drivers: a.drivers(log), Policy: policy, Log: log, Input: a.stdin, Output: a.stdout,
		Overdue: func() {
			// The application that started byoa can be gone, so nobody else ends a
			// program that hangs. The agents lose their stdin and end themselves.
			logged := make(chan struct{})
			go func() {
				defer close(logged)
				log.Error("server_stop_overdue")
			}()
			// The application can also be the reader of the log.
			select {
			case <-logged:
			case <-time.After(time.Second):
			}
			os.Exit(exitFailure)
		},
	})
}

func (a *app) runTurn(ctx context.Context, arguments []string) error {
	set := a.flags("run", "<prompt>")
	name := set.String("agent", "codex", "the `agent` to run")
	directory := set.String("dir", ".", "the working `directory`")
	model := set.String("model", "", "the `model` to use (default: the agent's default)")
	sessionID := set.String("session", "", "continue the session with this `ID`")
	autoApprove := set.Bool("auto-approve", false, "let the agent act without asking")
	persistentRules := set.Bool("allow-codex-persistent-rules", false, "offer approvals that save rules for all Codex sessions and projects")
	set.BoolVar(&a.noColor, "no-color", os.Getenv("NO_COLOR") != "", "disable color (also: NO_COLOR)")
	positional, err := a.parse(set, arguments)
	if err != nil {
		return err
	}
	if len(positional) == 0 {
		return a.usageError(set, "run needs a prompt")
	}
	prompt := strings.Join(positional, " ")
	// The questions go to stderr, so the user must see it too.
	canAsk := isTerminal(a.stdin) && isTerminal(os.Stderr)
	if prompt == "-" {
		text, err := readAll(ctx, a.stdin)
		if err != nil {
			return err
		}
		prompt, canAsk = text, false
	}
	if strings.TrimSpace(prompt) == "" {
		return a.usageError(set, "the prompt is empty")
	}
	if *model != "" && !agent.ValidIdentifier(*model) || *sessionID != "" && !agent.ValidSessionID(*sessionID) {
		return a.usageError(set, "the model or the session ID is malformed")
	}
	path, err := filepath.Abs(*directory)
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return err
	}
	driver, err := a.driver(*name, a.logger())
	if err != nil {
		return err
	}
	defer driver.Close()

	var input io.Reader
	if canAsk {
		input = a.stdin
	}
	return a.execute(ctx, driver, agent.RunRequest{
		Prompt: prompt, Directory: path, AutoApprove: *autoApprove, SessionID: *sessionID, Model: *model,
		AllowCodexPersistentRules: *persistentRules,
	}, input)
}

// errCannotReject stops a run whose request nobody can answer.
var errCannotReject = errors.New("the agent asks for permission and gives no option to reject it, so byoa stopped the run")

// execute runs one turn. input is nil when nobody can answer a question.
func (a *app) execute(ctx context.Context, driver agent.Driver, request agent.RunRequest, input io.Reader) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var execution *agent.Execution
	shown := newTerminal(
		&printer{app: a, color: !a.noColor && isTerminal(os.Stderr), agent: agentLabel(driver.Agent())}, input, a.stderr,
		func(requestID, optionID string) {
			if optionID == "" {
				stop(errCannotReject)
				return
			}
			_ = execution.Answer(requestID, optionID)
		},
	)
	execution = agent.NewExecution(driver, request, shown.event)
	outcome, err := execution.Run(ctx)
	shown.end()
	if errors.Is(context.Cause(ctx), errCannotReject) {
		return errCannotReject
	}
	if err != nil {
		return err
	}
	switch outcome {
	case byoav1.RunOutcome_RUN_OUTCOME_REFUSED:
		return errors.New("the model refused the request")
	case byoav1.RunOutcome_RUN_OUTCOME_REJECTED:
		return errors.New("the agent stopped after the rejected action")
	case byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED:
		return errors.New("the agent stopped at its own limit")
	default:
		return nil
	}
}

// readAll reads the input to its end, unless ctx ends first. A read of a
// terminal or a pipe cannot be interrupted, so its goroutine then stays until
// the program ends.
func readAll(ctx context.Context, input io.Reader) (string, error) {
	type result struct {
		text []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		text, err := io.ReadAll(input)
		done <- result{text: text, err: err}
	}()
	select {
	case read := <-done:
		return string(read.text), read.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func isTerminal(file *os.File) bool {
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0 && file.Name() != os.DevNull
}

func rejection(request *byoav1.PermissionRequest) string {
	for _, option := range request.GetOptions() {
		switch option.GetKind() {
		case byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE,
			byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ALWAYS:
			return option.GetOptionId()
		}
	}
	return ""
}

// printer writes the answer to stdout and everything else to stderr.
type printer struct {
	app    *app
	agent  string
	color  bool
	textID string
	shown  map[string]struct{}
	// session is printed at the end, so that the user can continue it.
	session string
}

func (p *printer) event(event *byoav1.RunEvent) {
	switch value := event.GetEvent().(type) {
	case *byoav1.RunEvent_Started:
		p.session = value.Started.GetSessionId()
		if model := value.Started.GetModel(); model != "" {
			p.note(p.agent + ", " + printableLine(model))
		}
	case *byoav1.RunEvent_MessageChunk:
		if p.textID != value.MessageChunk.GetTextId() {
			p.breakText()
			p.textID = value.MessageChunk.GetTextId()
		}
		fmt.Fprint(p.app.stdout, printable(value.MessageChunk.GetText()))
	case *byoav1.RunEvent_ToolCall:
		p.toolCall(value.ToolCall)
	}
}

// permission describes the action of a request.
func (p *printer) permission(request *byoav1.PermissionRequest) {
	p.breakText()
	call := request.GetToolCall()
	fmt.Fprintf(p.app.stderr, "%s asks for permission: %s\n", p.agent, printableBlock(call.GetTitle()))
	if command := call.GetCommand(); command != "" && command != call.GetTitle() {
		fmt.Fprintln(p.app.stderr, "Command: "+printableBlock(command))
	}
	if call.GetWorkingDirectory() != "" {
		fmt.Fprintln(p.app.stderr, "Working directory: "+printableLine(call.GetWorkingDirectory()))
	}
	if call.GetWorkingDirectoryOutsideRun() {
		fmt.Fprintln(p.app.stderr, "This tool is working outside the run directory.")
	}
	for _, path := range otherPaths(call) {
		fmt.Fprintln(p.app.stderr, "Path: "+printableLine(path))
	}
	if reason := request.GetReason(); reason != "" {
		fmt.Fprintln(p.app.stderr, "Reason: "+printableBlock(reason))
	}
	for _, diff := range call.GetDiffs() {
		fmt.Fprintln(p.app.stderr, "File: "+printableLine(diff.GetPath()))
		if text := strings.TrimSuffix(diff.GetUnifiedDiff(), "\n"); text != "" {
			fmt.Fprintln(p.app.stderr, blockPrefix+printableBlock(text))
		}
	}
	if call.GetTruncated() {
		fmt.Fprintln(p.app.stderr, "The action is too long. byoa shows only a part of it.")
	}
}

// otherPaths returns the paths that neither the title nor a diff shows. It
// compares complete texts, because a path can be a part of another path.
func otherPaths(call *byoav1.ToolCall) []string {
	if call.GetTitle() == strings.Join(call.GetPaths(), ", ") {
		return nil
	}
	shown := map[string]struct{}{call.GetTitle(): {}}
	for _, diff := range call.GetDiffs() {
		shown[diff.GetPath()] = struct{}{}
	}
	var result []string
	for _, path := range call.GetPaths() {
		if _, found := shown[path]; !found {
			shown[path] = struct{}{}
			result = append(result, path)
		}
	}
	return result
}

func (p *printer) toolCall(call *byoav1.ToolCall) {
	state := ""
	switch call.GetStatus() {
	case byoav1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS:
		state = "started"
	case byoav1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED:
		if call.GetWorkingDirectory() == "" && !call.GetWorkingDirectoryOutsideRun() {
			return
		}
		state = "completed"
	case byoav1.ToolCallStatus_TOOL_CALL_STATUS_FAILED:
		state = "failed"
	default:
		return
	}
	// An agent can report the same state several times.
	key := fmt.Sprintf("%s\x00%s\x00%s\x00%t\x00%t", call.GetToolCallId(), state,
		call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun(), call.GetTruncated())
	if _, shown := p.shown[key]; shown {
		return
	}
	if p.shown == nil {
		p.shown = map[string]struct{}{}
	}
	p.shown[key] = struct{}{}
	verb := map[byoav1.ToolKind]string{
		byoav1.ToolKind_TOOL_KIND_READ: "Read", byoav1.ToolKind_TOOL_KIND_EDIT: "Edit",
		byoav1.ToolKind_TOOL_KIND_SEARCH: "Search", byoav1.ToolKind_TOOL_KIND_EXECUTE: "Run",
		byoav1.ToolKind_TOOL_KIND_FETCH: "Fetch",
	}[call.GetKind()]
	if verb == "" {
		verb = "Tool"
	}
	title := call.GetTitle()
	isFile := call.GetKind() == byoav1.ToolKind_TOOL_KIND_EDIT || call.GetKind() == byoav1.ToolKind_TOOL_KIND_READ
	if isFile && len(call.GetPaths()) > 0 {
		title = strings.Join(call.GetPaths(), ", ")
	}
	text := verb + ": " + printableLine(title)
	if call.GetWorkingDirectory() != "" {
		text += " (" + printableLine(call.GetWorkingDirectory()) + ")"
	}
	if call.GetWorkingDirectoryOutsideRun() {
		text += " (outside run directory)"
	}
	if state == "failed" {
		text += " (failed)"
	} else if state == "completed" {
		text += " (completed)"
	}
	p.note(text)
}

func (p *printer) note(text string) {
	p.breakText()
	if p.color {
		text = "\x1b[2m" + text + "\x1b[0m"
	}
	fmt.Fprintln(p.app.stderr, text)
}

func (p *printer) breakText() {
	if p.textID != "" {
		fmt.Fprintln(p.app.stdout)
		p.textID = ""
	}
}

func (p *printer) end() {
	p.breakText()
	if p.session != "" {
		p.note("Session: " + printableLine(p.session))
	}
}

// printableLine also removes line feeds, so that a label or a name cannot look
// like another line of byoa.
func printableLine(text string) string {
	return strings.NewReplacer("\n", " ", "\t", " ").Replace(printable(text))
}

// blockPrefix marks the lines of a text that has several lines.
const blockPrefix = "  | "

// printableBlock marks each line after the first one, so that no line of an
// agent can look like an option or a question of byoa.
func printableBlock(text string) string {
	return strings.ReplaceAll(printable(text), "\n", "\n"+blockPrefix)
}

// printable removes control characters, because the text of an agent must not
// control the terminal. It also removes the characters that change the text
// direction, because they can show a command in another order.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < ' ' || r >= 0x7f && r < 0xa0 || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, text)
}
