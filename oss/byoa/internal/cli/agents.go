// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"unicode"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/engine"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

func runStatus(ctx context.Context, env Env, args []string) error {
	c := newCommon("status", slog.LevelWarn)
	var asJSON bool
	c.flags.BoolVar(&asJSON, "json", false, "")
	rest, err := c.parse(args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usageError("status has no argument %q", rest[0])
	}
	e, _, err := c.engine(env, engine.Policy{})
	if err != nil {
		return err
	}
	defer e.Close()
	response, err := e.ListAgents(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		line, err := protojson.Marshal(response)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(env.Stdout, "%s\n", line)
		return err
	}
	table := tabwriter.NewWriter(env.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "AGENT\tVERSION\tINSTALLATION\tLOGIN\tACCOUNT")
	for _, status := range response.GetAgents() {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n",
			agent.Name(status.GetAgent()), orDash(printable(status.GetVersion())),
			word(status.GetInstallState().String(), "INSTALL_STATE_"), word(status.GetLoginState().String(), "LOGIN_STATE_"),
			orDash(printable(status.GetAccount().GetDisplayName())))
	}
	return table.Flush()
}

func word(value, prefix string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(value, prefix), "_", " "))
}

func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

// parseAgent reads the agent argument.
func (c *common) parseAgent(rest []string) (byoav1.Agent, []string, error) {
	if len(rest) == 0 {
		return 0, nil, usageError("select an agent")
	}
	id, err := agent.ParseName(rest[0])
	if err != nil {
		return 0, nil, usageError("%v", err)
	}
	return id, rest[1:], nil
}

func runLogin(ctx context.Context, env Env, args []string) error {
	c := newCommon("login", slog.LevelWarn)
	var deviceCode bool
	c.flags.BoolVar(&deviceCode, "device-code", false, "")
	rest, err := c.parse(args)
	if err != nil {
		return err
	}
	id, rest, err := c.parseAgent(rest)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usageError("login has no argument %q", rest[0])
	}
	e, _, err := c.engine(env, engine.Policy{})
	if err != nil {
		return err
	}
	defer e.Close()
	method := byoav1.LoginMethod_LOGIN_METHOD_BROWSER
	if deviceCode {
		method = byoav1.LoginMethod_LOGIN_METHOD_DEVICE_CODE
	}
	response, err := e.Login(ctx, &byoav1.LoginRequest{Agent: id, Method: method}, func(progress *byoav1.LoginProgress) {
		switch step := progress.GetStep().(type) {
		case *byoav1.LoginProgress_Browser:
			fmt.Fprintf(env.Stdout, "Open this page in a browser on this machine:\n%s\n", printable(step.Browser.GetUrl()))
		case *byoav1.LoginProgress_DeviceCode:
			fmt.Fprintf(env.Stdout, "Open %s and enter the code %s\n", printable(step.DeviceCode.GetVerificationUrl()), printable(step.DeviceCode.GetUserCode()))
		}
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "Logged in to %s.\n", agent.Name(response.GetStatus().GetAgent()))
	return nil
}

func runLogout(ctx context.Context, env Env, args []string) error {
	c := newCommon("logout", slog.LevelWarn)
	rest, err := c.parse(args)
	if err != nil {
		return err
	}
	id, rest, err := c.parseAgent(rest)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usageError("logout has no argument %q", rest[0])
	}
	e, _, err := c.engine(env, engine.Policy{})
	if err != nil {
		return err
	}
	defer e.Close()
	if _, err := e.Logout(ctx, &byoav1.LogoutRequest{Agent: id}); err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "Logged out of %s for every program that uses it.\n", agent.Name(id))
	return nil
}

func runRun(ctx context.Context, env Env, args []string) error {
	c := newCommon("run", slog.LevelWarn)
	request := &byoav1.StartRunRequest{PermissionMode: byoav1.PermissionMode_PERMISSION_MODE_ASK}
	directory, autoApprove := ".", false
	c.flags.StringVar(&directory, "dir", directory, "")
	c.flags.StringVar(&request.Model, "model", "", "")
	c.flags.StringVar(&request.SessionId, "session", "", "")
	c.flags.BoolVar(&autoApprove, "auto-approve", false, "")
	rest, err := c.parse(args)
	if err != nil {
		return err
	}
	id, rest, err := c.parseAgent(rest)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError("run needs one prompt; put it in quotation marks")
	}
	// The user of the terminal selects the directory, so it is the policy.
	policy := engine.Policy{AllowedDirectories: []string{directory}, AllowAutoApprove: autoApprove}
	e, _, err := c.engine(env, policy)
	if err != nil {
		return fmt.Errorf("--dir is not an existing directory: %w", err)
	}
	defer e.Close()
	if request.WorkingDirectory, err = absolute(directory); err != nil {
		return err
	}
	request.Agent, request.Prompt = id, rest[0]
	if autoApprove {
		request.PermissionMode = byoav1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	}

	const runID = "run"
	view := &runView{out: env.Stdout, color: c.color(env)}
	answers := newAnswerReader(env.Stdin)
	response, err := e.StartRun(ctx, runID, request, func(event *byoav1.RunEvent) {
		view.show(event)
		if asked := event.GetPermissionRequest(); asked != nil {
			// The engine waits for the answer, so read it on another goroutine.
			go answers.ask(asked, func(option string) {
				_ = e.AnswerPermission(&byoav1.AnswerPermissionRequest{RunId: runID, PermissionRequestId: asked.GetPermissionRequestId(), OptionId: option})
			})
		}
	})
	view.end()
	if err != nil {
		return err
	}
	if view.session != "" {
		fmt.Fprintf(env.Stderr, "Session: %s\n", view.session)
	}
	if outcome := response.GetOutcome(); outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		return fmt.Errorf("the run ended: %s", word(outcome.String(), "RUN_OUTCOME_"))
	}
	return nil
}

// answerReader reads the numbers that the user types for permission requests.
type answerReader struct {
	mu    sync.Mutex
	lines chan string
}

func newAnswerReader(stdin interface{ Read([]byte) (int, error) }) *answerReader {
	a := &answerReader{lines: make(chan string)}
	go func() {
		scanner := bufio.NewScanner(stdin)
		for scanner.Scan() {
			a.lines <- strings.TrimSpace(scanner.Text())
		}
		close(a.lines)
	}()
	return a
}

// ask waits for a valid number. At the end of the input it selects a
// rejection, because nobody can answer.
func (a *answerReader) ask(request *byoav1.PermissionRequest, answer func(option string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	options := request.GetOptions()
	for line := range a.lines {
		if number, err := strconv.Atoi(line); err == nil && number >= 1 && number <= len(options) {
			answer(options[number-1].GetOptionId())
			return
		}
	}
	for _, option := range options {
		switch option.GetKind() {
		case byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE, byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ALWAYS:
			answer(option.GetOptionId())
			return
		}
	}
}

// printable removes the control characters of agent output, so that it cannot
// send commands to the terminal.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, text)
}
