// SPDX-License-Identifier: Apache-2.0

// Package cli implements the SandRun command-line interface and starts the
// sandrun mcp MCP server, on the SandRun Go SDK. The owning contract is
// docs/cmds-sandrun-cli-foundation.md.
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
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/internal/atomicfile"
)

// Version is the version of the binary. Release builds set it with
// -ldflags "-X github.com/delinoio/mono/cmds/sandrun/internal/cli.Version=<v>".
var Version = "dev"

// Environment variables of the CLI.
const (
	EnvAPIKey        = "SANDRUN_API_KEY"
	EnvAPIURL        = "SANDRUN_API_URL"
	EnvOrganization  = "SANDRUN_ORG"
	EnvConfigDir     = "SANDRUN_CONFIG_DIR"
	EnvLogtoEndpoint = "SANDRUN_LOGTO_ENDPOINT"
	EnvLogtoAppID    = "SANDRUN_LOGTO_APP_ID"
	EnvLogtoResource = "SANDRUN_LOGTO_RESOURCE"
	EnvLogtoScopes   = "SANDRUN_LOGTO_SCOPES"
	EnvNoColor       = "NO_COLOR"
)

// Exit statuses. The exec statuses follow ownsand sandbox exec.
const (
	ExitOK              = 0
	ExitError           = 1
	ExitUsage           = 2
	ExitExecTimedOut    = 124
	ExitSandboxEnded    = 125
	ExitCommandNotStart = 127
	ExitSignalBase      = 128
	ExitInterrupted     = 130
	ExitDataPath        = 255
)

// Format is the output format.
type Format int

const (
	FormatText Format = iota
	FormatJSON
)

func parseFormat(s string) (Format, error) {
	switch s {
	case "text", "table", "":
		return FormatText, nil
	case "json":
		return FormatJSON, nil
	}
	return FormatText, fmt.Errorf("unknown output format %q (want text or json)", s)
}

// Env is the process environment of one CLI run.
type Env struct {
	Args   []string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// StdinCloser is optional. An embedder sets it when closing it releases
	// a blocked read of Stdin that is not an *os.File. sandrun mcp closes it
	// when the server stops, possibly more than once, so Close must be safe
	// to repeat. A nil value means the CLI never closes Stdin: its owner
	// does. An *os.File Stdin is always closed by sandrun mcp, as before.
	StdinCloser io.Closer
	// LookupEnv reads environment variables; nil means os.LookupEnv.
	LookupEnv func(string) (string, bool)
	// HTTPClient overrides the HTTP client of the SDK and of Logto (tests).
	HTTPClient *http.Client
	// LoginPollInterval overrides the 5-second device flow polling (tests).
	LoginPollInterval time.Duration
	// Getwd overrides os.Getwd (tests).
	Getwd func() (string, error)
}

// exitError ends a run with a status and an optional message.
type exitError struct {
	code  int
	msg   string
	usage bool
}

func (e *exitError) Error() string { return e.msg }

func usageErr(format string, args ...any) error {
	return &exitError{code: ExitUsage, usage: true, msg: fmt.Sprintf(format, args...)}
}

// globals are the flags that every command accepts.
type globals struct {
	apiURL  string
	org     string
	output  string
	noColor bool
	verbose bool

	apiURLSet bool
	orgSet    bool
	outputSet bool

	// outputErr is the format error of the first unsupported --output
	// occurrence, so that a later valid value does not hide it.
	outputErr error
}

type app struct {
	env    Env
	g      globals
	fmt    Format
	color  bool
	logger *slog.Logger
	client *sandrun.Client
	// tokens is the Logto token source of client, or nil with an API key.
	// Every caller in one invocation must use it: a second source would
	// refresh with a refresh token that the first one already rotated.
	tokens sandrun.TokenSource
	// ctx is the context of the invocation that a.run received. Client
	// setup is synchronous and has no context parameter, so it reads the
	// invocation context here to keep the first credential read cancelable.
	// It is nil until run sets it; invocationContext handles that case.
	ctx context.Context
	// onRotationWait is a test checkpoint. The Logto token source calls it
	// after an invalid_grant refresh rejection and an unchanged credential
	// reload, immediately before it waits for another process to publish the
	// rotated refresh token. It is nil in production. Tests use it, instead
	// of matching diagnostic log text, to act or measure from the start of
	// that wait.
	onRotationWait func()

	// publications tracks the refresh results that the MCP server has yet to
	// store. It is nil outside sandrun mcp, where the process waits for each
	// refresh itself.
	publications *publicationGroup
}

// invocationContext returns the context of the running invocation, or the
// background context for an app that run has not started.
func (a *app) invocationContext() context.Context {
	if a.ctx == nil {
		return context.Background()
	}
	return a.ctx
}

func (a *app) getenv(k string) string {
	v, _ := a.env.LookupEnv(k)
	return v
}

func (a *app) colorEnabled() bool {
	_, noColorEnv := a.env.LookupEnv(EnvNoColor)
	return !a.g.noColor && !noColorEnv
}

// Run runs one CLI invocation and returns the exit status.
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
	if env.Getwd == nil {
		env.Getwd = os.Getwd
	}
	a := &app{env: env}
	a.color = a.colorEnabled()
	a.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	err := a.run(ctx, env.Args)
	if err == nil {
		return ExitOK
	}
	var ee *exitError
	if errors.As(err, &ee) {
		if ee.msg != "" {
			if ee.usage {
				// Parsing may have accepted --no-color before it failed.
				a.color = a.colorEnabled()
			}
			a.errorf("%s", ee.msg)
		}
		if ee.usage {
			fmt.Fprintln(a.env.Stderr, "Run 'sandrun help' for usage.")
		}
		return ee.code
	}
	a.errorf("%s", describeError(err))
	return ExitError
}

// describeError formats an error for standard error: the Connect code and
// the message.
func describeError(err error) string {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return fmt.Sprintf("%s: %s", ce.Code(), ce.Message())
	}
	return err.Error()
}

func (a *app) errorf(format string, args ...any) {
	msg := safeText(fmt.Sprintf(format, args...))
	fmt.Fprintf(a.env.Stderr, "%s %s\n", a.paint(ansiRed, "error:"), msg)
}

func (a *app) warnf(format string, args ...any) error {
	_, err := a.env.Stderr.Write(a.warningLine(format, args...))
	return err
}

// warningLine formats one escaped and colored warning line. The returned
// slice is owned by the caller, so a writer that outlives the call, such as an
// abandoned cancelableWriter write, never shares it with later output.
func (a *app) warningLine(format string, args ...any) []byte {
	msg := safeText(fmt.Sprintf(format, args...))
	return fmt.Appendf(nil, "%s %s\n", a.paint(ansiYellow, "warning:"), msg)
}

func (a *app) registerGlobals(fs *flag.FlagSet) {
	fs.StringVar(&a.g.apiURL, "api-url", a.g.apiURL, "API origin (env "+EnvAPIURL+")")
	fs.StringVar(&a.g.org, "org", a.g.org, "organization ID (env "+EnvOrganization+"; default: the organization of 'sandrun org use')")
	fs.StringVar(&a.g.output, "output", a.g.output, "output format: text or json")
	fs.Var(&noColorFlag{target: &a.g.noColor}, "no-color", "disable ANSI color (env "+EnvNoColor+")")
	fs.BoolVar(&a.g.verbose, "verbose", a.g.verbose, "write structured debug logs to standard error")
}

// noColorFlag is the boolean value of --no-color. Unlike the flag package's
// own boolean value, it keeps the last good value when a parse fails: the
// standard value stores false even for an invalid input such as
// "--no-color=invalid", which would turn the color of the usage error back on.
type noColorFlag struct {
	target *bool
}

func (f *noColorFlag) Set(s string) error {
	v, err := strconv.ParseBool(s)
	if err != nil {
		return errors.New("parse error")
	}
	*f.target = v
	return nil
}

func (f *noColorFlag) String() string {
	if f == nil || f.target == nil {
		return "false"
	}
	return strconv.FormatBool(*f.target)
}

// IsBoolFlag lets "--no-color" stand alone, like a standard boolean flag.
func (f *noColorFlag) IsBoolFlag() bool { return true }

func (a *app) newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	a.registerGlobals(fs)
	return fs
}

// parse parses fs and applies the global settings. Flags may follow
// positional arguments; "--" ends flag parsing.
func (a *app) parse(fs *flag.FlagSet, args []string) ([]string, error) {
	operands, _, err := a.parseUntil(fs, args, -1)
	return operands, err
}

// parseUntil is parse that stops reading flags after stopAfter positional
// arguments (-1: never), so that `session exec <id> <command> -flag` keeps
// the command's own flags. It also reports whether it consumed a terminator.
func (a *app) parseUntil(fs *flag.FlagSet, args []string, stopAfter int) ([]string, bool, error) {
	var positional []string
	var terminated bool
	// strictHelp is set for the explicit help and version commands. They take
	// no operands and validate every option, so a help flag must not hide an
	// invalid output format, an unknown flag, a missing flag value or an extra
	// operand, whether it comes before or after the help flag.
	strictHelp := fs.Name() == helpFlagSetName || fs.Name() == versionFlagSetName
	var helpRequested bool
	for {
		err := fs.Parse(args)
		rest := fs.Args()
		outputs, endedByTerminator := scanConsumed(fs, args[:len(args)-len(rest)])
		for _, v := range outputs {
			if a.g.outputErr == nil {
				_, a.g.outputErr = parseFormat(v)
			}
		}
		if err != nil {
			if errors.Is(err, flag.ErrHelp) {
				if strictHelp {
					// The flag package treats the unregistered help flag as
					// a valueless trigger and drops an attached value such as
					// "--help=bogus". The help flag takes no value, so reject
					// any attached value, also a valid boolean, before it
					// can request help.
					if consumed := args[:len(args)-len(rest)]; len(consumed) > 0 {
						token := consumed[len(consumed)-1]
						if _, value, hasValue := strings.Cut(token, "="); hasValue {
							return nil, false, usageErr("%s: help flag takes no value, got %q", fs.Name(), value)
						}
					}
					// The flag package stops at the help flag and leaves
					// the tokens after it in fs.Args(). Keep parsing them
					// and print the usage after all of them are validated.
					helpRequested = true
					args = rest
					continue
				}
				if a.g.outputErr != nil {
					return nil, false, usageErr("%v", a.g.outputErr)
				}
				if err := a.printFlags(fs); err != nil {
					return nil, false, err
				}
				return nil, false, &exitError{code: ExitOK}
			}
			return nil, false, usageErr("%s: %v", fs.Name(), err)
		}
		terminated = endedByTerminator
		if len(rest) == 0 || terminated {
			if terminated && len(positional) > 0 && stopAfter >= 0 {
				positional = append(positional, "--")
			}
			positional = append(positional, rest...)
			break
		}
		positional = append(positional, rest[0])
		args = rest[1:]
		if stopAfter >= 0 && len(positional) >= stopAfter {
			positional = append(positional, args...)
			break
		}
	}
	if err := a.applyGlobals(); err != nil {
		return nil, false, err
	}
	if helpRequested {
		if len(positional) > 0 {
			return nil, false, usageErr("usage: %s", commandUsage(fs.Name()))
		}
		if err := a.printFlags(fs); err != nil {
			return nil, false, err
		}
		return nil, false, &exitError{code: ExitOK}
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "api-url":
			a.g.apiURLSet = true
		case "org":
			a.g.orgSet = true
		case "output":
			a.g.outputSet = true
		}
	})
	return positional, terminated, nil
}

// scanConsumed reads the tokens that fs.Parse consumed. It returns the value
// of every --output occurrence, because the flag set keeps only the last one,
// and reports whether the tokens end with a "--" terminator (and not with "--"
// as a flag value). A custom flag.Value is not used for --output, because it
// would change the flag list that help prints.
func scanConsumed(fs *flag.FlagSet, consumed []string) (outputs []string, terminated bool) {
	for i := 0; i < len(consumed); i++ {
		tok := consumed[i]
		if tok == "--" {
			return outputs, true
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(tok, "-"), "-"), "=")
		if !hasValue {
			if f := fs.Lookup(name); f != nil {
				if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
					continue
				}
			}
			i++
			if i >= len(consumed) {
				break
			}
			value = consumed[i]
		}
		if name == "output" {
			outputs = append(outputs, value)
		}
	}
	return outputs, false
}

const (
	rootFlagSetName    = "sandrun"
	helpFlagSetName    = "help"
	versionFlagSetName = "version"
)

func (a *app) printFlags(fs *flag.FlagSet) error {
	if fs.Name() == rootFlagSetName || fs.Name() == helpFlagSetName {
		return a.usage(a.env.Stdout)
	}
	// PrintDefaults has no error return. Capture the first write error
	// across the header and flag list.
	w := &stickyWriter{w: a.env.Stdout}
	fmt.Fprintf(w, "Usage: %s\n\n", commandUsage(fs.Name()))
	if fs.Name() == "github install-url" {
		fmt.Fprintf(w, "%s\n\n", githubInstallBrowserSignIn)
	}
	fmt.Fprintln(w, "Flags:")
	previousOutput := fs.Output()
	fs.SetOutput(w)
	fs.PrintDefaults()
	fs.SetOutput(previousOutput)
	return w.err
}

func (a *app) applyGlobals() error {
	if a.g.outputErr != nil {
		return usageErr("%v", a.g.outputErr)
	}
	f, err := parseFormat(a.g.output)
	if err != nil {
		return usageErr("%v", err)
	}
	a.fmt = f
	a.color = a.colorEnabled()
	if a.g.verbose {
		a.logger = slog.New(newLogHandler(a.env.Stderr, a.color, slog.LevelDebug))
	} else {
		a.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return nil
}

func (a *app) run(ctx context.Context, args []string) error {
	a.ctx = ctx
	a.g.output = "text"
	root := a.newFlags(rootFlagSetName)
	rest, terminated, err := a.parseUntil(root, args, 1)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		_ = a.usage(a.env.Stderr)
		return &exitError{code: ExitUsage, usage: true}
	}
	group := rest[0]
	// After the flag terminator, "-h" and "--help" are operands, not help flags.
	if !terminated && (group == "-h" || group == "--help") {
		return a.usage(a.env.Stdout)
	}
	dispatch := func(cmd commandFunc, name string, operands []string) error {
		if terminated {
			// Restore the flag boundary for the handler's flag set. Any
			// separator between the session ID and guest command stays in place.
			operands = append([]string{"--"}, operands...)
		}
		return cmd(a, ctx, name, operands)
	}
	if cmd, ok := singleCommands[group]; ok {
		return dispatch(cmd, group, rest[1:])
	}
	subs, ok := commandTable[group]
	if !ok {
		return usageErr("unknown command %q", group)
	}
	if len(rest) < 2 {
		return usageErr("sandrun %s needs a subcommand: %s", group, strings.Join(subNames(subs), ", "))
	}
	cmd, ok := subs[rest[1]]
	if !ok {
		return usageErr("unknown command %q %q; subcommands: %s", group, rest[1], strings.Join(subNames(subs), ", "))
	}
	return dispatch(cmd, group+" "+rest[1], rest[2:])
}

type commandFunc func(a *app, ctx context.Context, name string, args []string) error

func subNames(m map[string]commandFunc) []string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

var (
	singleCommands map[string]commandFunc
	commandTable   map[string]map[string]commandFunc
)

func init() {
	singleCommands = map[string]commandFunc{
		helpFlagSetName: (*app).help,
		"login":         (*app).login,
		"logout":        (*app).logout,
		"status":        (*app).status,
		"mcp":           (*app).mcp,
		"version":       (*app).version,
	}
	commandTable = map[string]map[string]commandFunc{
		"org": {
			"list": (*app).orgList, "create": (*app).orgCreate, "use": (*app).orgUse, "delete": (*app).orgDelete,
		},
		"member": {
			"list": (*app).memberList, "invite": (*app).memberInvite, "revoke-invite": (*app).memberRevokeInvite,
			"set-role": (*app).memberSetRole, "remove": (*app).memberRemove, "leave": (*app).memberLeave,
		},
		"ownsand": {
			"link": (*app).ownsandLink, "show": (*app).ownsandShow, "unlink": (*app).ownsandUnlink,
		},
		"github": {
			"install-url": (*app).githubInstallURL, "list": (*app).githubList, "runner-groups": (*app).githubRunnerGroups,
			"set-runner-group": (*app).githubSetRunnerGroup, "unlink": (*app).githubUnlink,
		},
		"integration": {
			"create": (*app).integrationCreate, "list": (*app).integrationList, "get": (*app).integrationGet,
			"update": (*app).integrationUpdate, "delete": (*app).integrationDelete,
		},
		"profile": {
			"create": (*app).profileCreate, "list": (*app).profileList, "get": (*app).profileGet,
			"update": (*app).profileUpdate, "delete": (*app).profileDelete,
		},
		"request": {
			"list": (*app).requestList, "get": (*app).requestGet, "cancel": (*app).requestCancel,
		},
		"runner": {
			"list": (*app).runnerList, "get": (*app).runnerGet, "delete": (*app).runnerDelete,
		},
		"api-key": {
			"create": (*app).apiKeyCreate, "list": (*app).apiKeyList, "revoke": (*app).apiKeyRevoke,
		},
		"session": {
			"profiles": (*app).sessionProfiles, "create": (*app).sessionCreate, "wait": (*app).sessionWait,
			"list": (*app).sessionList, "get": (*app).sessionGet, "exec": (*app).sessionExec,
			"attach": (*app).sessionAttach, "sync": (*app).sessionSync, "download": (*app).sessionDownload,
			"pause": (*app).sessionPause, "resume": (*app).sessionResume, "delete": (*app).sessionDelete,
		},
		"org-settings": {
			"get": (*app).orgSettingsGet, "set-dev-session-limit": (*app).orgSettingsSetLimit,
			"clear-dev-session-limit": (*app).orgSettingsClearLimit,
		},
	}
}

func (a *app) usage(out io.Writer) error {
	w := &stickyWriter{w: out}
	fmt.Fprint(w, `Usage: sandrun [global flags] <command> [subcommand] [flags] [arguments]

Commands:
  login                      sign in with the Logto device flow
  logout                     delete the stored tokens
  status                     show the queue, the runners and the device pool
  mcp                        serve the MCP server on standard input and output
  version                    print the version
`)
	groups := make([]string, 0, len(commandTable))
	for g := range commandTable {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	for _, g := range groups {
		fmt.Fprintf(w, "  %-26s %s\n", g, strings.Join(subNames(commandTable[g]), ", "))
	}
	fmt.Fprint(w, `
Global flags:
  --api-url URL        API origin (env SANDRUN_API_URL, default https://sandrun.api.delino.io)
  --org ID             organization (env SANDRUN_ORG, default: 'sandrun org use')
  --output text|json   output format (default text)
  --no-color           disable ANSI color (env NO_COLOR)
  --verbose            write structured debug logs to standard error

Authentication: SANDRUN_API_KEY selects a personal API key, which works only
for 'sandrun session' and 'sandrun mcp'; otherwise the CLI uses the tokens that
'sandrun login' stored. Credentials are read from standard input or from the
file of a --*-file flag, never from command-line arguments.
`)
	return w.err
}

// store returns the credential store.
func (a *app) store() (credstore.Store, error) {
	dir, err := a.configDir()
	if err != nil {
		return credstore.Store{}, err
	}
	return credstore.Store{Dir: dir, Program: "sandrun"}, nil
}

func (a *app) configDir() (string, error) {
	if dir := a.getenv(EnvConfigDir); dir != "" {
		return dir, nil
	}
	return credstore.DefaultDir("sandrun")
}

func (a *app) apiURL() string {
	if a.g.apiURL != "" {
		return a.g.apiURL
	}
	if v := a.getenv(EnvAPIURL); v != "" {
		return v
	}
	return sandrun.DefaultBaseURL
}

// configFile is the CLI settings file next to the credentials. It holds no
// secret.
const configFile = "config.json"

// settingsReplaceRetryTimeout bounds the Windows rename retry of the settings
// file, the same budget as the credential file.
const settingsReplaceRetryTimeout = 2 * time.Second

type settings struct {
	OrganizationID string `json:"organization_id,omitempty"`
}

func (a *app) loadSettings() (settings, error) {
	dir, err := a.configDir()
	if err != nil {
		return settings{}, err
	}
	b, err := os.ReadFile(filepath.Join(dir, configFile))
	if errors.Is(err, os.ErrNotExist) {
		return settings{}, nil
	}
	if err != nil {
		return settings{}, err
	}
	var s settings
	if err := json.Unmarshal(b, &s); err != nil {
		return settings{}, fmt.Errorf("the settings file %s is not valid JSON; run 'sandrun org use' again", filepath.Join(dir, configFile))
	}
	return s, nil
}

func (a *app) saveSettings(s settings) error {
	dir, err := a.configDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(filepath.Join(dir, configFile), b, atomicfile.Options{
		Perm:                0o600,
		Sync:                true,
		ReplaceRetryTimeout: settingsReplaceRetryTimeout,
	})
}

// saveSelection stores org as the saved organization of 'sandrun org use'. It
// writes under the store lock, so that it cannot interleave with a leave or
// delete cleanup of the same configuration directory. check runs under the
// same lock and receives that directory; its error stops the write. A settings
// file that cannot be read or is not valid JSON is replaced, so that 'org use'
// can repair it.
func (a *app) saveSelection(org string, check func(dir string) error) error {
	st, err := a.store()
	if err != nil {
		return err
	}
	return st.WithLock(func() error {
		if err := check(st.Dir); err != nil {
			return err
		}
		s, err := a.loadSettings()
		if err != nil {
			s = settings{}
		}
		s.OrganizationID = org
		return a.saveSettings(s)
	})
}

// clearSavedOrganization records the departure from org for a concurrent
// 'sandrun org use' and removes the saved organization when it is org, compared
// as UUID text without regard to letter case, as 'sandrun org list' does. A
// different saved organization stays, and a missing settings file stays
// missing. It runs after a confirmed leave or deletion of org and reports a
// failure, which the caller treats as a warning because the operation itself
// succeeded. A settings file that cannot be read or parsed is a failure too:
// it can still hold org, so it stays as it is.
func (a *app) clearSavedOrganization(org string) error {
	st, err := a.store()
	if err != nil {
		return err
	}
	return st.WithLock(func() error {
		// Record first, so that unreadable settings cannot let an older
		// 'org use' save org. Each step runs when the other one fails.
		recordErr := recordDeparture(st.Dir, org)
		return errors.Join(recordErr, a.removeSelection(org))
	})
}

// removeSelection clears the saved organization when it is org. The caller
// holds the store lock.
func (a *app) removeSelection(org string) error {
	s, err := a.loadSettings()
	if err != nil {
		return err
	}
	if s.OrganizationID == "" || !strings.EqualFold(s.OrganizationID, org) {
		return nil
	}
	s.OrganizationID = ""
	return a.saveSettings(s)
}

// forgetOrganization clears the saved selection of org after a successful
// leave or deletion. A cleanup failure only warns: the server already applied
// the operation, so a failing exit status would make scripts repeat it.
func (a *app) forgetOrganization(org string) {
	if err := a.clearSavedOrganization(org); err != nil {
		// The warning must not change the exit status, so a failed write of it is ignored.
		_ = a.warnf("could not clear the saved organization %s: %v", org, err)
	}
}

// orgID returns the organization of --org, SANDRUN_ORG or 'sandrun org use'.
func (a *app) orgID() (string, error) {
	if a.g.org != "" {
		return a.g.org, nil
	}
	if v := a.getenv(EnvOrganization); v != "" {
		return v, nil
	}
	s, err := a.loadSettings()
	if err != nil {
		return "", err
	}
	return s.OrganizationID, nil
}

// requireOrg fails before any request when no organization is selected.
func (a *app) requireOrg() (string, error) {
	// An explicitly empty --org must not fall back to SANDRUN_ORG or the saved
	// organization: a script that expands an unset variable into the flag
	// would otherwise act on an organization it did not choose.
	if a.g.orgSet && a.g.org == "" {
		return "", usageErr("--org requires a nonempty organization ID")
	}
	org, err := a.orgID()
	if err != nil {
		return "", err
	}
	if org == "" {
		return "", usageErr("this command needs an organization: pass --org, set %s or run 'sandrun org use <organization-id>'", EnvOrganization)
	}
	return org, nil
}

// sdk returns the SDK client. SANDRUN_API_KEY takes precedence over the
// stored Logto tokens.
func (a *app) sdk() (*sandrun.Client, error) {
	if a.client != nil {
		return a.client, nil
	}
	key := a.getenv(EnvAPIKey)
	var src sandrun.TokenSource
	if key == "" {
		var err error
		src, err = a.tokenSource()
		if err != nil {
			return nil, err
		}
	}
	c, err := a.newSDK(key, src)
	if err != nil {
		return nil, err
	}
	a.client, a.tokens = c, src
	return c, nil
}

func (a *app) newSDK(key string, src sandrun.TokenSource) (*sandrun.Client, error) {
	kind := "logto"
	if key != "" {
		kind = "api_key"
	}
	a.logger.Debug("SandRun credential selected", "kind", kind)
	c, err := sandrun.New(sandrun.Options{
		BaseURL: a.apiURL(), HTTPClient: a.env.HTTPClient, Logger: a.logger, APIKey: key, TokenSource: src,
	})
	if err != nil {
		return nil, usageErr("%v", err)
	}
	return c, nil
}

// orgSetup prepares a command that needs an organization and a client.
func (a *app) orgSetup() (string, *sandrun.Client, error) {
	org, err := a.requireOrg()
	if err != nil {
		return "", nil, err
	}
	c, err := a.sdk()
	if err != nil {
		return "", nil, err
	}
	return org, c, nil
}
