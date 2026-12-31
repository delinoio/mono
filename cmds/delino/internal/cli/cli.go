// SPDX-License-Identifier: Apache-2.0

// Package cli implements the top level of the delino command: the shared
// sign-in, the version and the selection of a service. The owning contract is
// docs/cmds-delino-cli-foundation.md.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/cmds/delino/internal/ownsandcmd"
	"github.com/delinoio/mono/cmds/delino/internal/sandcmd"
	"github.com/delinoio/mono/cmds/delino/internal/sandcrewcmd"
	"github.com/delinoio/mono/cmds/delino/internal/sandflowcmd"
	"github.com/delinoio/mono/cmds/delino/internal/sandruncmd"
	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/term"
	"github.com/delinoio/mono/cmds/delino/internal/version"
)

// Exit statuses of the top-level commands.
const (
	ExitOK    = 0
	ExitError = 1
	ExitUsage = 2
	// ExitInterrupted is the status of a command that an interrupt (Ctrl-C)
	// ended: 128 plus SIGINT.
	ExitInterrupted = 130
)

// Env is the process environment of one run.
type Env struct {
	Args   []string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// LookupEnv reads environment variables; nil means os.LookupEnv.
	LookupEnv func(string) (string, bool)
	// HTTPClient overrides the HTTP client of Logto (tests).
	HTTPClient *http.Client
	// LoginPollInterval overrides the 5-second device flow polling (tests).
	LoginPollInterval time.Duration
}

// exitError ends a run with a status and an optional message.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

func usageErr(format string, args ...any) error {
	return &exitError{code: ExitUsage, msg: fmt.Sprintf(format, args...)}
}

// service is one command group that owns its own flags, commands and exit
// statuses.
type service struct {
	name    string
	summary string
	run     func(ctx context.Context, env Env) int
}

// services are the command groups of the delino services, in help order.
var services = []service{
	{"ownsand", "sandboxes on your team's devices", runOwnSand},
	{"sandcrew", "coding agent sessions on OwnSand", sandService(sandcrewcmd.Run)},
	{"sandflow", "programmable workflows and runs", sandService(sandflowcmd.Run)},
	{"sandrun", "GitHub Actions CI runners", runSandRun},
}

func sandService(run func(context.Context, sandcmd.Env) int) func(context.Context, Env) int {
	return func(ctx context.Context, env Env) int {
		return run(ctx, sandcmd.Env{Args: env.Args, Stdin: env.Stdin, Stdout: env.Stdout, Stderr: env.Stderr, LookupEnv: env.LookupEnv, HTTPClient: env.HTTPClient})
	}
}

func runOwnSand(ctx context.Context, env Env) int {
	return ownsandcmd.Run(ctx, ownsandcmd.Env{
		Args: env.Args, Stdin: env.Stdin, Stdout: env.Stdout, Stderr: env.Stderr,
		LookupEnv: env.LookupEnv, HTTPClient: env.HTTPClient,
	})
}

func runSandRun(ctx context.Context, env Env) int {
	return sandruncmd.Run(ctx, sandruncmd.Env{
		Args: env.Args, Stdin: env.Stdin, Stdout: env.Stdout, Stderr: env.Stderr,
		LookupEnv: env.LookupEnv, HTTPClient: env.HTTPClient,
	})
}

// command is one command of the shared part of the CLI. It takes no operands.
type command struct {
	name    string
	summary string
	run     func(a *app, ctx context.Context) error
}

func commands() []command {
	return []command{
		{"login", "sign in once for every service", (*app).login},
		{"logout", "sign out and delete the stored sign-in", (*app).logout},
		{"whoami", "show the stored sign-in", (*app).whoami},
		{"version", "print the version", (*app).version},
	}
}

type app struct {
	env    Env
	json   bool
	color  bool
	signin *signin.Client
}

func (a *app) getenv(k string) string {
	v, _ := a.env.LookupEnv(k)
	return v
}

// Run runs one invocation and returns the exit status.
func Run(ctx context.Context, env Env) int {
	if env.LookupEnv == nil {
		env.LookupEnv = os.LookupEnv
	}
	if env.Stdin == nil {
		env.Stdin = os.Stdin
	}
	if env.Stdout == nil {
		env.Stdout = os.Stdout
	}
	if env.Stderr == nil {
		env.Stderr = os.Stderr
	}
	if len(env.Args) > 0 {
		if env.Args[0] == "mcp" {
			return sandruncmd.RunMCP(ctx, sandruncmd.Env{Args: env.Args, Stdin: env.Stdin, Stdout: env.Stdout, Stderr: env.Stderr, LookupEnv: env.LookupEnv, HTTPClient: env.HTTPClient})
		}
		for _, s := range services {
			if s.name == env.Args[0] {
				env.Args = env.Args[1:]
				return s.run(ctx, env)
			}
		}
	}
	a := &app{env: env}
	a.color = a.getenv(term.EnvNoColor) == ""
	err := a.run(ctx)
	if err == nil {
		return ExitOK
	}
	var ee *exitError
	switch {
	case errors.As(err, &ee):
	case ctx.Err() == context.Canceled && errors.Is(err, context.Canceled):
		ee = &exitError{code: ExitInterrupted, msg: "interrupted"}
	default:
		ee = &exitError{code: ExitError, msg: err.Error()}
	}
	if ee.msg != "" {
		fmt.Fprintf(env.Stderr, "%s %s\n", term.Paint(a.color, term.Red, "error:"), term.SafeText(ee.msg))
	}
	if ee.code == ExitUsage && ee.msg != "" {
		fmt.Fprintln(env.Stderr, "Run 'delino help' for usage.")
	}
	return ee.code
}

func (a *app) run(ctx context.Context) error {
	if len(a.env.Args) == 0 {
		// A failed write of the usage cannot be reported anywhere else.
		_ = usage(a.env.Stderr)
		return &exitError{code: ExitUsage}
	}
	name, args := a.env.Args[0], a.env.Args[1:]
	switch name {
	case "help", "-h", "--help":
		if len(args) > 0 {
			return usageErr("usage: delino help")
		}
		return usage(a.env.Stdout)
	case "--version":
		name = "version"
	}
	i := slices.IndexFunc(commands(), func(c command) bool { return c.name == name })
	if i < 0 {
		if strings.HasPrefix(name, "-") {
			return usageErr("unknown option %q; options follow the command", name)
		}
		return usageErr("unknown command %q", name)
	}
	c := commands()[i]
	help, err := a.parse(name, args)
	if err != nil {
		return err
	}
	if help {
		w := &term.StickyWriter{W: a.env.Stdout}
		fmt.Fprintf(w, "Usage: delino %s [flags]\n\n%s\n\nFlags:\n%s", c.name, sentence(c.summary), flagHelp)
		return w.Err
	}
	return c.run(a, ctx)
}

func sentence(s string) string { return strings.ToUpper(s[:1]) + s[1:] + "." }

const flagHelp = `  --output text|json   output format (default text)
  --no-color           disable ANSI color (env NO_COLOR)
  --verbose            write structured debug logs to standard error
`

// parse reads the flags of a top-level command, which takes no operands.
func (a *app) parse(name string, args []string) (help bool, err error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	output := fs.String("output", "text", "")
	noColor := fs.Bool("no-color", false, "")
	verbose := fs.Bool("verbose", false, "")
	fs.BoolVar(&help, "h", false, "")
	fs.BoolVar(&help, "help", false, "")
	err = fs.Parse(args)
	a.color = a.color && !*noColor
	switch {
	case err != nil:
		return false, usageErr("%s: %v", name, err)
	case fs.NArg() > 0:
		return false, usageErr("usage: delino %s [flags]", name)
	case *output != "text" && *output != "json":
		return false, usageErr("unknown output format %q (want text or json)", *output)
	}
	a.json = *output == "json"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if *verbose {
		logger = slog.New(term.NewLogHandler(a.env.Stderr, a.color, slog.LevelDebug))
	}
	a.signin = signin.New(signin.Options{LookupEnv: a.env.LookupEnv, HTTPClient: a.env.HTTPClient, Logger: logger})
	return help, nil
}

func usage(out io.Writer) error {
	w := &term.StickyWriter{W: out}
	fmt.Fprint(w, "Usage: delino <command> [flags]\n       delino <service> <command> [flags] [arguments]\n\nCommands:\n")
	for _, c := range commands() {
		fmt.Fprintf(w, "  %-12s %s\n", c.name, c.summary)
	}
	fmt.Fprint(w, "  mcp          serve Gateway, OwnSand, SandCrew, SandFlow and SandRun over stdio, or install a client entry\n")
	fmt.Fprint(w, "\nServices:\n")
	for _, s := range services {
		fmt.Fprintf(w, "  %-12s %s\n", s.name, s.summary)
	}
	fmt.Fprint(w, "\nRun 'delino <service> help' for the commands of a service.\n")
	fmt.Fprint(w, "\nCommand flags:\n", flagHelp)
	return w.Err
}

func (a *app) warnf(format string, args ...any) {
	fmt.Fprintf(a.env.Stderr, "%s %s\n", term.Paint(a.color, term.Yellow, "warning:"), term.SafeText(fmt.Sprintf(format, args...)))
}

// keyWarnings names each service whose API key variable replaces the sign-in.
func (a *app) keyWarnings() {
	for _, s := range signin.Services {
		if a.getenv(s.EnvAPIKey) != "" {
			a.warnf("%s is set; 'delino %s' uses the API key and ignores the sign-in", s.EnvAPIKey, s.Name)
		}
	}
}

func (a *app) login(ctx context.Context) error {
	a.keyWarnings()
	bold := func(s string) string { return term.Paint(a.color, term.Bold, term.SafeText(s)) }
	s, err := a.signin.Login(ctx, func(url, code string) error {
		_, err := fmt.Fprintf(a.env.Stderr, "Open %s in a browser and enter the code %s to sign in.\n", bold(url), bold(code))
		return err
	}, a.env.LoginPollInterval)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.env.Stderr, "Signed in to %s.\n", strings.Join(s.Services, ", "))
	if s.Storage == signin.File {
		fmt.Fprintf(a.env.Stderr, "The sign-in is in %s, which only your user can read.\n", term.SafeText(s.Path))
	}
	if a.json {
		return a.printSession(s)
	}
	return nil
}

func (a *app) logout(ctx context.Context) error {
	revoked, err := a.signin.Logout(ctx)
	var incomplete *signin.IncompleteLogoutError
	if errors.As(err, &incomplete) && incomplete.Cause != nil {
		// The error of an interrupt does not tell what the logout left.
		a.warnf("%s", incomplete.Left)
	}
	if err != nil {
		return err
	}
	if !revoked {
		a.warnf("%s", signin.NotRevoked)
	}
	fmt.Fprintln(a.env.Stderr, "Signed out.")
	return nil
}

func (a *app) whoami(ctx context.Context) error {
	s, err := a.signin.Status(ctx)
	if err != nil {
		return err
	}
	a.keyWarnings()
	return a.printSession(s)
}

func (a *app) printSession(s signin.Session) error {
	signedInAt := s.SignedInAt.UTC().Format(time.RFC3339)
	if a.json {
		return a.writeJSON(struct {
			UserID        string         `json:"user_id"`
			LogtoEndpoint string         `json:"logto_endpoint"`
			SignedInAt    string         `json:"signed_in_at"`
			Services      []string       `json:"services"`
			Storage       signin.Storage `json:"storage"`
		}{s.UserID, s.LogtoEndpoint, signedInAt, s.Services, s.Storage})
	}
	w := &term.StickyWriter{W: a.env.Stdout}
	for _, l := range [][2]string{
		{"user_id", s.UserID},
		{"logto_endpoint", s.LogtoEndpoint},
		{"signed_in_at", signedInAt},
		{"services", strings.Join(s.Services, ", ")},
		{"storage", string(s.Storage)},
	} {
		fmt.Fprintf(w, "%s: %s\n", term.Paint(a.color, term.Cyan, l[0]), term.SafeText(l[1]))
	}
	return w.Err
}

func (a *app) version(context.Context) error {
	if a.json {
		return a.writeJSON(map[string]string{"version": version.Version})
	}
	w := &term.StickyWriter{W: a.env.Stdout}
	fmt.Fprintln(w, version.Version)
	return w.Err
}

func (a *app) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	w := &term.StickyWriter{W: a.env.Stdout}
	_, _ = w.Write(append(b, '\n'))
	return w.Err
}
