// SPDX-License-Identifier: Apache-2.0

// Command byoa finds, logs in to and runs the coding agents that the user
// installed. See docs/cmds-byoa-foundation.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/delinoio/mono/cmds/byoa/internal/version"
	"github.com/delinoio/mono/go/byoa/acp"
	"github.com/delinoio/mono/go/byoa/agent"
	"github.com/delinoio/mono/go/byoa/claude"
	"github.com/delinoio/mono/go/byoa/codex"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// Exit codes.
const (
	exitOK          = 0
	exitFailure     = 1
	exitUsage       = 2
	exitInterrupted = 130
)

func main() {
	agent.Version = version.Version
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// The first signal stops the agent. A second one ends byoa at once.
	context.AfterFunc(ctx, stop)
	command := &app{
		stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr,
		// Permission questions go to stderr and their answers come from stdin.
		interactive: isTerminal(os.Stdin) && isTerminal(os.Stderr),
	}
	code := command.run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

type app struct {
	stdin       *os.File
	stdout      io.Writer
	stderr      io.Writer
	interactive bool

	logLevel   slog.Level
	agentPaths agentPaths
	noColor    bool
}

const usage = `BYOA runs the coding agents that you installed, with your own login.

Usage:
  byoa status [--json]                 Show the agents and their login state
  byoa login [--device-code] <agent>   Log in with the agent's own program
  byoa logout <agent>                  Log the agent out for all programs
  byoa run [flags] <prompt>            Run one turn ("-" reads the prompt from stdin)
  byoa serve --stdio [flags]           Serve the BYOA protocol to an application
  byoa version                         Show the version

Agents: codex, claude-code, grok, antigravity, opencode

Run "byoa <command> --help" for a command's flags.
`

// errUsage marks an error that the flag package or a command already printed.
var errUsage = errors.New("usage")

// unknownAgentError reports an agent name that the user typed and byoa does not
// support. It is wrong arguments, so the command exits with exitUsage, but no
// command printed it yet.
type unknownAgentError struct{ name string }

func (e *unknownAgentError) Error() string {
	return fmt.Sprintf("unknown agent %q; use codex, claude-code, grok, antigravity or opencode", e.name)
}

func (a *app) run(ctx context.Context, arguments []string) int {
	if len(arguments) == 0 {
		fmt.Fprint(a.stderr, usage)
		return exitUsage
	}
	commands := map[string]func(context.Context, []string) error{
		"status": a.status, "login": a.login, "logout": a.logout, "run": a.runTurn, "serve": a.serve,
	}
	var err error
	switch name := arguments[0]; name {
	case "help", "-h", "--help":
		fmt.Fprint(a.stdout, usage)
	case "version", "--version":
		// The release build compares this output with the version.
		fmt.Fprintln(a.stdout, version.Version)
	default:
		command := commands[name]
		if command == nil {
			fmt.Fprintf(a.stderr, "byoa: unknown command %q\n\n%s", name, usage)
			return exitUsage
		}
		err = command(ctx, arguments[1:])
	}
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return exitOK
	case errors.Is(err, errUsage):
		return exitUsage
	case errors.As(err, new(*unknownAgentError)):
		fmt.Fprintln(a.stderr, "byoa: "+err.Error())
		return exitUsage
	case errors.Is(err, context.Canceled), ctx.Err() != nil:
		// The error of a stopped agent is a result of the interruption.
		return exitInterrupted
	default:
		fmt.Fprintln(a.stderr, "byoa: "+err.Error())
		return exitFailure
	}
}

// flags returns a flag set with the flags of every command.
func (a *app) flags(name, arguments string) *flag.FlagSet {
	set := flag.NewFlagSet("byoa "+name, flag.ContinueOnError)
	set.SetOutput(a.stderr)
	set.Usage = func() {
		fmt.Fprintf(a.stderr, "Usage: byoa %s [flags] %s\n\nFlags:\n", name, arguments)
		set.PrintDefaults()
	}
	a.agentPaths = agentPaths{}
	set.Var(a.agentPaths, "agent-path", "select the executable of an agent, as `agent=path`; can be repeated")
	a.logLevel = slog.LevelWarn
	set.TextVar(&a.logLevel, "log-level", a.logLevel, "log `level` on stderr: debug, info, warn or error")
	return set
}

// parse returns the arguments after the flags. Flags can follow arguments.
func (a *app) parse(set *flag.FlagSet, arguments []string) ([]string, error) {
	var positional []string
	for {
		if err := set.Parse(arguments); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, errUsage
		}
		rest := set.Args()
		if len(rest) == 0 {
			return positional, nil
		}
		// Parse stops at "--" too. Everything after it is an argument.
		if consumed := len(arguments) - len(rest); consumed > 0 && arguments[consumed-1] == "--" {
			return append(positional, rest...), nil
		}
		positional = append(positional, rest[0])
		arguments = rest[1:]
	}
}

func (a *app) usageError(set *flag.FlagSet, message string) error {
	fmt.Fprintln(a.stderr, "byoa: "+message)
	set.Usage()
	return errUsage
}

func (a *app) logger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(a.stderr, &slog.HandlerOptions{Level: a.logLevel}))
}

// agentNames are the names in the arguments, in the order of the output.
var agentNames = []struct {
	name  string
	label string
	agent byoav1.Agent
	// login is the command for an agent whose login byoa does not start.
	login string
}{
	{"codex", "Codex", byoav1.Agent_AGENT_CODEX, ""},
	{"claude-code", "Claude Code", byoav1.Agent_AGENT_CLAUDE_CODE, "claude auth login"},
	{"grok", "Grok", byoav1.Agent_AGENT_GROK, ""},
	{"antigravity", "Antigravity", byoav1.Agent_AGENT_ANTIGRAVITY, ""},
	{"opencode", "OpenCode", byoav1.Agent_AGENT_OPENCODE, "opencode auth login"},
}

func agentByName(name string) (byoav1.Agent, bool) {
	for _, entry := range agentNames {
		if entry.name == name {
			return entry.agent, true
		}
	}
	return byoav1.Agent_AGENT_UNSPECIFIED, false
}

func agentLabel(value byoav1.Agent) string {
	for _, entry := range agentNames {
		if entry.agent == value {
			return entry.label
		}
	}
	return value.String()
}

// agentPaths is the value of the repeated flag --agent-path.
type agentPaths map[byoav1.Agent]string

func (p agentPaths) String() string { return "" }

func (p agentPaths) Set(value string) error {
	name, path, found := strings.Cut(value, "=")
	agent, known := agentByName(name)
	if !found || !known || path == "" {
		return errors.New("must be <agent>=<path> with a known agent")
	}
	p[agent] = path
	return nil
}

// drivers returns one driver for each supported agent.
func (a *app) drivers(log *slog.Logger) []agent.Driver {
	return []agent.Driver{
		codex.New(a.agentPaths[byoav1.Agent_AGENT_CODEX], log),
		claude.New(a.agentPaths[byoav1.Agent_AGENT_CLAUDE_CODE], log),
		acp.NewGrok(a.agentPaths[byoav1.Agent_AGENT_GROK], log),
		acp.NewAntigravity(a.agentPaths[byoav1.Agent_AGENT_ANTIGRAVITY], log),
		acp.NewOpenCode(a.agentPaths[byoav1.Agent_AGENT_OPENCODE], log),
	}
}

// driver returns the driver of the agent that the user named.
func (a *app) driver(name string, log *slog.Logger) (agent.Driver, error) {
	wanted, known := agentByName(name)
	if !known {
		return nil, &unknownAgentError{name: name}
	}
	var selected agent.Driver
	for _, driver := range a.drivers(log) {
		if driver.Agent() == wanted {
			selected = driver
		}
	}
	return selected, nil
}
