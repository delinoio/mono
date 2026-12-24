// SPDX-License-Identifier: Apache-2.0

// Package cli implements the byoa command. The owning contract is
// docs/cmds-byoa-foundation.md.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/engine"
	"github.com/delinoio/mono/oss/byoa/serve"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// Exit codes of the command.
const (
	ExitOK          = 0
	ExitFailure     = 1
	ExitUsage       = 2
	ExitInterrupted = 130
)

// Env is the surroundings of one command.
type Env struct {
	Args    []string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Version string
	// Drivers creates the drivers of the enabled agents.
	Drivers func(DriverOptions) []agent.Driver
}

// DriverOptions is the part of the command line that selects the agents.
type DriverOptions struct {
	// Enabled holds the agents that are off by default and that the user or
	// the host application turned on.
	Enabled map[byoav1.Agent]bool
	// Paths holds the programs that the user selected.
	Paths  map[byoav1.Agent]string
	Logger *slog.Logger
}

const usage = `BYOA by Delino runs the coding agents that you installed.

Usage:
  byoa status [--json]
  byoa login <agent> [--device-code]
  byoa logout <agent>
  byoa run <agent> [--dir <path>] [--model <name>] [--session <id>] [--auto-approve] <prompt>
  byoa serve --stdio [--allow-dir <path>]... [--allow-auto-approve]
  byoa version

Agents: codex, claude-code, grok, opencode

Options of every command that uses agents:
  --enable-agent <agent>      Turn on an agent that is off by default. Repeatable.
  --agent-path <agent>=<path> Use this program for the agent. Repeatable.
  --log-level <level>         debug, info, warn or error. The logs go to stderr.
  --no-color                  Turn off color. NO_COLOR has the same effect.
`

var errUsage = errors.New("usage")

// Run runs one command and returns its exit code.
func Run(ctx context.Context, env Env) int {
	err := run(ctx, env)
	switch {
	case err == nil:
		return ExitOK
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(env.Stdout, usage)
		return ExitOK
	case errors.Is(err, errUsage):
		fmt.Fprintf(env.Stderr, "byoa: %s\n\n%s", strings.TrimPrefix(err.Error(), errUsage.Error()+": "), usage)
		return ExitUsage
	case ctx.Err() != nil:
		return ExitInterrupted
	default:
		var known *agent.Error
		if errors.As(err, &known) {
			fmt.Fprintf(env.Stderr, "byoa: %s (%s)\n", known.Message, known.Code)
		} else {
			fmt.Fprintf(env.Stderr, "byoa: %v\n", err)
		}
		return ExitFailure
	}
}

func usageError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errUsage, fmt.Sprintf(format, args...))
}

func run(ctx context.Context, env Env) error {
	if len(env.Args) == 0 {
		return usageError("select a command")
	}
	name, args := env.Args[0], env.Args[1:]
	switch name {
	case "status":
		return runStatus(ctx, env, args)
	case "login":
		return runLogin(ctx, env, args)
	case "logout":
		return runLogout(ctx, env, args)
	case "run":
		return runRun(ctx, env, args)
	case "serve":
		return runServe(ctx, env, args)
	case "version", "--version":
		fmt.Fprintf(env.Stdout, "byoa %s\n", env.Version)
		return nil
	case "help", "--help", "-h":
		return flag.ErrHelp
	default:
		return usageError("unknown command %q", name)
	}
}

var levels = map[string]slog.Level{
	"debug": slog.LevelDebug,
	"info":  slog.LevelInfo,
	"warn":  slog.LevelWarn,
	"error": slog.LevelError,
}

// common holds the options of every command that uses agents.
type common struct {
	flags   *flag.FlagSet
	enabled map[byoav1.Agent]bool
	paths   map[byoav1.Agent]string
	level   slog.Level
	noColor bool
}

func newCommon(name string, level slog.Level) *common {
	c := &common{
		flags:   flag.NewFlagSet(name, flag.ContinueOnError),
		enabled: map[byoav1.Agent]bool{},
		paths:   map[byoav1.Agent]string{},
		level:   level,
	}
	c.flags.SetOutput(io.Discard)
	c.flags.Func("enable-agent", "", func(value string) error {
		id, err := agent.ParseName(value)
		c.enabled[id] = true
		return err
	})
	c.flags.Func("agent-path", "", func(value string) error {
		name, path, ok := strings.Cut(value, "=")
		if !ok || path == "" {
			return errors.New("use <agent>=<path>")
		}
		id, err := agent.ParseName(name)
		c.paths[id] = path
		return err
	})
	c.flags.Func("log-level", "", func(value string) error {
		level, ok := levels[value]
		if !ok {
			return errors.New("use debug, info, warn or error")
		}
		c.level = level
		return nil
	})
	c.flags.BoolVar(&c.noColor, "no-color", false, "")
	return c
}

// parse reads the options and returns the other arguments. Options and other
// arguments can be mixed until the argument "--".
func (c *common) parse(args []string) ([]string, error) {
	var rest []string
	for {
		if err := c.flags.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, usageError("%v", err)
		}
		consumed := len(args) - c.flags.NArg()
		remaining := c.flags.Args()
		if consumed > 0 && args[consumed-1] == "--" {
			return append(rest, remaining...), nil
		}
		if len(remaining) == 0 {
			return rest, nil
		}
		rest = append(rest, remaining[0])
		args = remaining[1:]
	}
}

func (c *common) engine(env Env, policy engine.Policy) (*engine.Engine, *slog.Logger, error) {
	logger := slog.New(slog.NewTextHandler(env.Stderr, &slog.HandlerOptions{Level: c.level}))
	drivers := env.Drivers(DriverOptions{Enabled: c.enabled, Paths: c.paths, Logger: logger})
	e, err := engine.New(policy, drivers, logger)
	return e, logger, err
}

func (c *common) color(env Env) bool {
	file, ok := env.Stdout.(*os.File)
	if !ok || c.noColor || os.Getenv("NO_COLOR") != "" {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func runServe(ctx context.Context, env Env, args []string) error {
	c := newCommon("serve", slog.LevelInfo)
	var stdio bool
	var policy engine.Policy
	c.flags.BoolVar(&stdio, "stdio", false, "")
	c.flags.BoolVar(&policy.AllowAutoApprove, "allow-auto-approve", false, "")
	c.flags.Func("allow-dir", "", func(value string) error {
		policy.AllowedDirectories = append(policy.AllowedDirectories, value)
		return nil
	})
	rest, err := c.parse(args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usageError("serve has no argument %q", rest[0])
	}
	if !stdio {
		return usageError("serve needs --stdio")
	}
	e, logger, err := c.engine(env, policy)
	if err != nil {
		return fmt.Errorf("--allow-dir is not an existing directory: %w", err)
	}
	return serve.Serve(ctx, serve.Config{Engine: e, Version: env.Version, Logger: logger}, env.Stdin, env.Stdout)
}
