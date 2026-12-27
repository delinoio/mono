// SPDX-License-Identifier: Apache-2.0

// Package ownsandcmd implements the 'delino ownsand' commands on the Go SDK.
// The owning contract is docs/cmds-ownsand-cli-foundation.md.
package ownsandcmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/term"
	ownsand "github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/go/ownsand/validate"
)

// Environment variables of the CLI. OWNSAND_API_KEY and OWNSAND_ORG are the
// SDK variables.
const (
	EnvAPIURL    = "OWNSAND_API_URL"
	EnvTransport = "OWNSAND_TRANSPORT"
	EnvNoColor   = term.EnvNoColor
)

// Exit statuses of the CLI. The exec statuses follow the contract.
const (
	ExitOK              = 0
	ExitError           = 1
	ExitUsage           = 2
	ExitExecTimedOut    = 124
	ExitSandboxEnded    = 125
	ExitCommandNotStart = 127
	ExitSignalBase      = 128
	// ExitInterrupted is the status of a command that an interrupt (Ctrl-C)
	// ended: 128 plus SIGINT.
	ExitInterrupted = 130
	ExitDataPath    = 255
)

// Format is the output format.
type Format int

const (
	FormatText Format = iota
	FormatJSON
)

// parseFormat accepts only "text" and "json". An explicitly empty value is
// unsupported: an omitted --output keeps the "text" default that run sets
// before parsing, so "" can only come from a supplied empty value.
func parseFormat(s string) (Format, error) {
	switch s {
	case "text":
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
	// LookupEnv reads environment variables; nil means os.LookupEnv.
	LookupEnv func(string) (string, bool)
	// HTTPClient overrides the HTTP client of the SDK and of Logto (tests).
	HTTPClient *http.Client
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

// noColorFlag keeps the last valid value if a later occurrence fails to parse.
type noColorFlag bool

func (f *noColorFlag) IsBoolFlag() bool { return true }

func (f *noColorFlag) String() string { return strconv.FormatBool(f != nil && bool(*f)) }

func (f *noColorFlag) Set(s string) error {
	v, err := strconv.ParseBool(s)
	if err != nil {
		return errors.New("parse error")
	}
	*f = noColorFlag(v)
	return nil
}

// formatFlagName is the name of the global output format flag.
const formatFlagName = "output"

// formatFlag is the value of the format flag. It keeps the error of the first
// unsupported occurrence, so a later valid value does not hide it. Set does
// not fail, so that parseUntil reports the format after every other flag
// error.
type formatFlag struct {
	value   string
	invalid error
}

func (f *formatFlag) String() string {
	if f == nil {
		return ""
	}
	return f.value
}

func (f *formatFlag) Set(s string) error {
	if f.invalid == nil {
		_, f.invalid = parseFormat(s)
	}
	f.value = s
	return nil
}

// globals are the flags that every command accepts.
type globals struct {
	apiURL    string
	org       string
	format    formatFlag
	noColor   noColorFlag
	verbose   bool
	transport string
}

type app struct {
	env    Env
	g      globals
	fmt    Format
	color  bool
	logger *slog.Logger
	client *ownsand.Client
	// signin is the shared sign-in. It exists only after a command used it.
	signin              *signin.Client
	rootFlagsTerminated bool
	// validateOnly makes parseUntil return errFlagsValidated once the flags
	// parse, so a command checks its flags without running. The help alias at
	// the root uses it to validate the flags of the command that follows.
	validateOnly bool
	// operands is the operand syntax of the running command, for example
	// " <device-id>". The command sets it before it parses its flags, so the
	// implicit help of the flag set can show it after "[flags]".
	operands string
	// ctx is the context of the invocation that a.run received. Client
	// setup is synchronous and has no context parameter, so it reads the
	// invocation context here to keep the first credential read cancelable.
	// It is nil until run sets it; invocationContext handles that case.
	ctx context.Context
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
	a := &app{env: env}
	err := a.run(ctx, env.Args)
	if a.signin != nil && !a.signin.Drain(signin.DrainTimeout) {
		a.logger.Warn("the command ends before the refreshed sign-in was stored")
	}
	if err == nil {
		return ExitOK
	}
	var ee *exitError
	if errors.As(err, &ee) {
		if ee.msg != "" {
			a.errorf("%s", ee.msg)
		}
		if ee.code == ExitUsage {
			fmt.Fprintln(a.env.Stderr, "Run 'delino ownsand help' for usage.")
		}
		return ee.code
	}
	if isLocalInterrupt(ctx, err) {
		a.errorf("interrupted")
		return ExitInterrupted
	}
	a.errorf("%s", describeError(err))
	return ExitError
}

// isLocalInterrupt reports whether err ends the invocation because the caller
// canceled ctx. It accepts the cancellation of an API request (a connect.Error
// of the client) and the cancellation that the Logto token source returns
// before any request starts (errTokenSourceCanceled). It rejects a
// cancellation that the server reports (a wire error) and any error while ctx
// is not canceled, so a server cancellation, an expired deadline and a
// credential failure keep their diagnostics.
func isLocalInterrupt(ctx context.Context, err error) bool {
	if ctx.Err() != context.Canceled {
		return false
	}
	var tc *errTokenSourceCanceled
	if errors.As(err, &tc) && errors.Is(tc, context.Canceled) {
		return true
	}
	var ce *connect.Error
	return errors.As(err, &ce) && ce.Code() == connect.CodeCanceled && !connect.IsWireError(ce) && errors.Is(ce, context.Canceled)
}

// errTokenSourceCanceled marks a cancellation that the Logto token source
// returned while it refreshed the access token for an API request. The SDK
// wraps the source error in a plain error and returns it before it sends the
// request, so the error is not a connect.Error. The marker lets Run report
// the caller's interrupt with the interrupt status. It does not mark the
// cancellation of the first credential read in sdk, which keeps its status.
type errTokenSourceCanceled struct {
	cause error
}

func (e *errTokenSourceCanceled) Error() string { return e.cause.Error() }

func (e *errTokenSourceCanceled) Unwrap() error { return e.cause }

// markTokenSourceCancellation wraps src so that a cancellation it returns
// carries errTokenSourceCanceled.
func markTokenSourceCancellation(src ownsand.TokenSource) ownsand.TokenSource {
	return func(ctx context.Context) (string, error) {
		tok, err := src(ctx)
		if err != nil && errors.Is(err, context.Canceled) {
			return "", &errTokenSourceCanceled{cause: err}
		}
		return tok, err
	}
}

// describeError formats an error for standard error.
func describeError(err error) string {
	if text, ok := billingErrorText(err); ok {
		return text
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return fmt.Sprintf("%s: %s", ce.Code(), ce.Message())
	}
	return err.Error()
}

func (a *app) errorf(format string, args ...any) {
	msg := term.SafeText(fmt.Sprintf(format, args...))
	if a.color {
		fmt.Fprintf(a.env.Stderr, "%serror:%s %s\n", term.Red, term.Reset, msg)
		return
	}
	fmt.Fprintf(a.env.Stderr, "error: %s\n", msg)
}

func (a *app) warnf(format string, args ...any) {
	msg := term.SafeText(fmt.Sprintf(format, args...))
	if a.color {
		fmt.Fprintf(a.env.Stderr, "%swarning:%s %s\n", term.Yellow, term.Reset, msg)
		return
	}
	fmt.Fprintf(a.env.Stderr, "warning: %s\n", msg)
}

// registerGlobals adds the global flags to fs.
func (a *app) registerGlobals(fs *flag.FlagSet) {
	fs.StringVar(&a.g.apiURL, "api-url", a.g.apiURL, "API origin (env "+EnvAPIURL+")")
	fs.StringVar(&a.g.org, "org", a.g.org, "organization ID (env "+ownsand.EnvOrganization+")")
	fs.Var(&a.g.format, formatFlagName, "output format: text or json")
	fs.Var(&a.g.noColor, "no-color", "disable ANSI color (env "+EnvNoColor+" set to a non-empty value)")
	fs.BoolVar(&a.g.verbose, "verbose", a.g.verbose, "write structured logs to standard error")
	fs.StringVar(&a.g.transport, "transport", a.g.transport, "data path transport: auto, peer-to-peer or relay (env "+EnvTransport+")")
}

// unsetGlobals returns the global settings of an invocation that passes no
// global flag.
func unsetGlobals() globals {
	return globals{format: formatFlag{value: "text"}}
}

func (a *app) newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	a.registerGlobals(fs)
	// The registration takes the current values as defaults, and the flags
	// before the command already set them. The help must show the default of
	// an omitted flag, so copy the defaults of an unset registration. DefValue
	// changes only the help text, not the values.
	unset := flag.NewFlagSet(name, flag.ContinueOnError)
	(&app{g: unsetGlobals()}).registerGlobals(unset)
	unset.VisitAll(func(f *flag.Flag) { fs.Lookup(f.Name).DefValue = f.DefValue })
	return fs
}

// parse parses fs and applies the global settings. Flags may follow
// positional arguments; "--" ends flag parsing.
func (a *app) parse(fs *flag.FlagSet, args []string) ([]string, error) {
	rest, _, err := a.parseUntil(fs, args, -1)
	return rest, err
}

// parseUntil reports whether "--" ended flag parsing. It also stops after
// stopAfter positional arguments (-1: no limit), so sandbox exec can pass the
// guest command's flags through.
func (a *app) parseUntil(fs *flag.FlagSet, args []string, stopAfter int) ([]string, bool, error) {
	if a.rootFlagsTerminated {
		if a.validateOnly {
			return nil, false, errFlagsValidated
		}
		return args, true, nil
	}
	var positional []string
	var terminated bool
	// helpRequested records an implicit -h or --help alias. The help is
	// written only after the remaining arguments parse, so an unknown flag or
	// an invalid format after the alias is a usage error, as it is after the
	// explicit help command.
	var helpRequested bool
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				helpRequested = true
				// fs.Args() holds the tokens after the alias; the flags
				// before it are already set on fs. Parse them again without
				// the alias. A help alias after "--" is not an alias: it is
				// never seen here, because "--" ends the flag parsing.
				args = fs.Args()
				continue
			}
			return nil, false, a.flagUsageErr(fs, "%s: %v", fs.Name(), err)
		}
		rest := fs.Args()
		terminated = endedWithTerminator(fs, args[:len(args)-len(rest)])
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
			// validateOnly means the caller already validated the global
			// flags and passes only the command's own tokens; the guest
			// command's flags of sandbox exec must stay unparsed.
			if helpRequested && !a.validateOnly {
				// The stop leaves the tokens after the group unparsed, but
				// the help is written only after the later arguments parse.
				format := a.g.format
				// The tail of the flag set of sandbox exec holds only the
				// arguments of the guest command, which stay outside the
				// alias. The root flag set validates the tail of the exec
				// command in validateHelpTail, up to the guest command.
				if fs.Name() != execFlagSetName {
					if err := a.validateHelpTail(fs, positional, args); err != nil {
						return nil, false, err
					}
				}
				if fs.Name() == rootFlagSetName {
					if err := a.validateHelpCommand(positional, args, format); err != nil {
						return nil, false, err
					}
				}
			}
			positional = append(positional, args...)
			break
		}
	}
	if a.g.format.invalid != nil {
		return nil, false, a.flagUsageErr(fs, "%v", a.g.format.invalid)
	}
	f, err := parseFormat(a.g.format.value)
	if err != nil {
		return nil, false, a.flagUsageErr(fs, "%v", err)
	}
	a.applyGlobals(f)
	if a.validateOnly {
		return nil, false, errFlagsValidated
	}
	if helpRequested {
		// A failed write of the help (a full disk or a closed pipe) exits
		// with 1 and the write error, as a failed result does.
		if werr := a.printFlags(fs); werr != nil {
			return nil, false, werr
		}
		return nil, false, &exitError{code: ExitOK}
	}
	return positional, terminated, nil
}

// execGroup and execSubcommand name the command whose arguments after the
// sandbox ID belong to the guest command.
const (
	execGroup      = "sandbox"
	execSubcommand = "exec"
	// execFlagSetName is the name of the flag set of sandbox exec, as the
	// command table passes it to the command.
	execFlagSetName = execGroup + " " + execSubcommand
)

// validateHelpTail applies the global flags that fs knows in tail, the tokens
// that parseUntil left unparsed after the group when a help alias was seen at
// the root, so an invalid value after the group (`--help org --output yaml`)
// is a usage error as it is before the group. positional holds the tokens
// parseUntil stopped at. It ignores a flag that fs does not define and every
// positional token, because the subcommand owns them. It stops at a "--" and,
// for sandbox exec, after the sandbox ID and the first word of the guest
// command, so the guest command's own flags stay unparsed.
func (a *app) validateHelpTail(fs *flag.FlagSet, positional, tail []string) error {
	positionals := len(positional)
	isExec := len(positional) > 0 && positional[0] == execGroup
	for i := 0; i < len(tail); i++ {
		tok := tail[i]
		if tok == optionTerminator {
			return nil
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			if isExec && positionals == 1 && tok != execSubcommand {
				isExec = false
			}
			positionals++
			// sandbox exec reads the ID and the first command word after
			// the subcommand; the rest is the guest command's.
			if isExec && positionals >= 4 {
				return nil
			}
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(tok, "-"), "-"), "=")
		f := fs.Lookup(name)
		if f == nil {
			continue
		}
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			if !hasValue {
				value = "true"
			}
		} else if !hasValue {
			if i+1 >= len(tail) {
				return a.flagUsageErr(fs, "%s: flag needs an argument: -%s", fs.Name(), name)
			}
			i++
			value = tail[i]
		}
		if err := fs.Set(name, value); err != nil {
			return a.flagUsageErr(fs, "%s: invalid value %q for flag -%s: %v", fs.Name(), value, name, err)
		}
	}
	return nil
}

// errFlagsValidated is the sentinel that a command returns, through its flag
// parse, when a.validateOnly is set and its flags parsed.
var errFlagsValidated = errors.New("flags validated")

// validateHelpCommand validates the flags of the command that follows the
// group in tail, the tokens that parseUntil left unparsed after the group when
// a help alias was seen at the root. The command parses its own flag set in
// validate-only mode, so an unknown flag or an invalid value in the command's
// flag region (`delino ownsand --help org list --bogus`) is a usage error and the
// command never runs. A tail without a subcommand, with an unknown
// subcommand or with a "--" in the subcommand position is left to the
// help, because the root help does not select a command there. The command
// reads its operands after the subcommand; sandbox exec stops after the
// sandbox ID and the first word of the guest command, so the guest flags stay
// unparsed.
//
// format is the state of the format flag before validateHelpTail read the
// tail. validateHelpTail does not know the flags of the command, so it can
// read the value of one as a format (`--name --output=yaml`). The command
// reads every format occurrence of the tail again, so it starts from format.
func (a *app) validateHelpCommand(positional, tail []string, format formatFlag) error {
	if len(positional) == 0 || len(tail) == 0 || strings.HasPrefix(tail[0], "-") {
		return nil
	}
	cmd, ok := commandTable[positional[0]][tail[0]]
	if !ok {
		return nil
	}
	a.g.format = format
	a.validateOnly = true
	defer func() { a.validateOnly = false }()
	// The command parses its flags before it uses the context or the
	// network, so the validation needs neither.
	err := cmd(a, context.Background(), positional[0]+" "+tail[0], tail[1:])
	if err == nil || errors.Is(err, errFlagsValidated) {
		return nil
	}
	return err
}

func (a *app) flagUsageErr(fs *flag.FlagSet, format string, args ...any) error {
	// Subcommand parsing can change the root color preference before it fails.
	if fs.Name() != rootFlagSetName {
		a.color = a.colorEnabled()
	}
	return usageErr(format, args...)
}

// endedWithTerminator reports whether the tokens fs.Parse consumed end with a
// "--" option terminator. A "--" that is the separate value of a non-boolean
// flag (`--org --`) is consumed too but is not a terminator, so the consumed
// tokens are walked the way flag.FlagSet does.
func endedWithTerminator(fs *flag.FlagSet, consumed []string) bool {
	for i := 0; i < len(consumed); i++ {
		tok := consumed[i]
		if tok == "--" {
			return true
		}
		name := strings.TrimPrefix(strings.TrimPrefix(tok, "-"), "-")
		if strings.Contains(name, "=") {
			continue
		}
		if f := fs.Lookup(name); f != nil {
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue
			}
		}
		i++ // the next token is this flag's value
	}
	return false
}

// printFlags writes the help of fs to standard output and returns the first
// write error.
func (a *app) printFlags(fs *flag.FlagSet) error {
	// The root flag set reads `delino ownsand --help` and `delino ownsand -h` before the
	// command switch sees them, so it prints the full usage instead of the
	// global flags only.
	if fs.Name() == rootFlagSetName {
		return a.usage(a.env.Stdout)
	}
	// flag.FlagSet.PrintDefaults has no error result, so a term.StickyWriter keeps
	// the first write error across the header and the flag lines.
	w := &term.StickyWriter{W: a.env.Stdout}
	fmt.Fprintf(w, "Usage: delino ownsand %s [flags]%s\n\nFlags:\n", fs.Name(), a.operands)
	printFlagDefaults(w, fs)
	return w.Err
}

// printFlagDefaults writes the flag list of fs to w. It shows the format flag
// as a string flag, which flag.PrintDefaults does not do for a custom
// flag.Value: it would print the type as "value" and leave the default
// unquoted.
func printFlagDefaults(w io.Writer, fs *flag.FlagSet) {
	shown := flag.NewFlagSet(fs.Name(), flag.ContinueOnError)
	shown.SetOutput(w)
	fs.VisitAll(func(f *flag.Flag) {
		if f.Name == formatFlagName {
			shown.String(f.Name, f.DefValue, f.Usage)
			return
		}
		shown.Var(f.Value, f.Name, f.Usage)
		shown.Lookup(f.Name).DefValue = f.DefValue
	})
	shown.PrintDefaults()
}

func (a *app) colorEnabled() bool {
	// NO_COLOR turns color off only when it is set to a non-empty value, as
	// the no-color.org convention says; an empty value counts as unset.
	return !bool(a.g.noColor) && a.getenv(EnvNoColor) == ""
}

func (a *app) applyGlobals(f Format) {
	a.fmt = f
	a.color = a.colorEnabled()
	if a.g.verbose {
		a.logger = slog.New(term.NewLogHandler(a.env.Stderr, a.color, slog.LevelDebug))
	} else {
		a.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
}

// optionTerminator is the standalone argument that ends flag parsing.
const optionTerminator = "--"

// rootFlagSetName names the flag set of the global flags before the command.
const rootFlagSetName = "ownsand"

func (a *app) run(ctx context.Context, args []string) error {
	a.ctx = ctx
	a.g = unsetGlobals()
	root := a.newFlags(rootFlagSetName)
	rest, terminated, err := a.parseUntil(root, args, 1)
	if err != nil {
		return err
	}
	a.rootFlagsTerminated = terminated
	if len(rest) == 0 {
		// The usage goes to standard error on a usage error; a failed write
		// there cannot be reported anywhere else, so it stays best-effort.
		_ = a.usage(a.env.Stderr)
		return &exitError{code: ExitUsage}
	}
	group := rest[0]
	switch group {
	case "help":
		flags := a.newFlags("help")
		// Accept the help aliases without stopping validation of the other flags.
		flags.Bool("h", false, "show help")
		flags.Bool("help", false, "show help")
		if _, err := a.parse(flags, rest[1:]); err != nil {
			return err
		}
		return a.usage(a.env.Stdout)
	case "login", "logout":
		return usageErr("the sign-in is shared by every service; run 'delino %s'", group)
	}
	subs, ok := commandTable[group]
	if !ok {
		return usageErr("unknown command %q", group)
	}
	if !terminated && len(rest) > 1 && rest[1] == optionTerminator {
		// parseUntil stops after the group, so a "--" between the group and
		// its subcommand is still unparsed. It ends flag parsing like a root
		// terminator does: consume it and select the subcommand after it.
		a.rootFlagsTerminated = true
		rest = append([]string{group}, rest[2:]...)
	}
	if len(rest) < 2 {
		return usageErr("delino ownsand %s needs a subcommand: %s", group, strings.Join(subNames(subs), ", "))
	}
	cmd, ok := subs[rest[1]]
	if !ok {
		return usageErr("unknown command %q %q; subcommands: %s", group, rest[1], strings.Join(subNames(subs), ", "))
	}
	return cmd(a, ctx, group+" "+rest[1], rest[2:])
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

// commandTable lists every command of the CLI contract.
var commandTable map[string]map[string]commandFunc

func init() {
	commandTable = map[string]map[string]commandFunc{
		"org": {
			"list": (*app).orgList, "create": (*app).orgCreate, "get": (*app).orgGet,
			"delete": (*app).orgDelete, "transfer": (*app).orgTransfer,
		},
		"member": {
			"list": (*app).memberList, "invite": (*app).memberInvite, "invitations": (*app).memberInvitations,
			"revoke-invitation": (*app).memberRevokeInvitation, "accept": (*app).memberAccept,
			"set-role": (*app).memberSetRole, "remove": (*app).memberRemove,
		},
		"device": {
			"list": (*app).deviceList, "get": (*app).deviceGet, "set-limits": (*app).deviceSetLimits, "remove": (*app).deviceRemove,
		},
		"enrollment-token": {
			"create": (*app).enrollmentCreate, "list": (*app).enrollmentList, "revoke": (*app).enrollmentRevoke,
		},
		"api-key": {
			"create": (*app).apiKeyCreate, "list": (*app).apiKeyList, "revoke": (*app).apiKeyRevoke,
		},
		"agent-version": {
			"get": (*app).agentVersionGet, "set": (*app).agentVersionSet,
		},
		"sandbox": {
			"create": (*app).sandboxCreate, "get": (*app).sandboxGet, "list": (*app).sandboxList,
			"delete": (*app).sandboxDelete, "pause": (*app).sandboxPause, "resume": (*app).sandboxResume,
			"exec": (*app).sandboxExec,
		},
		"file": {
			"read": (*app).fileRead, "write": (*app).fileWrite,
		},
		"snapshot": {
			"create": (*app).snapshotCreate, "get": (*app).snapshotGet, "list": (*app).snapshotList,
			"delete": (*app).snapshotDelete, "export": (*app).snapshotExport,
		},
		"template": {
			"create": (*app).templateCreate, "list": (*app).templateList, "delete": (*app).templateDelete,
		},
		"billing": {
			"status": (*app).billingStatus,
		},
	}
}

// usage writes the command usage to out and returns the first write error.
func (a *app) usage(out io.Writer) error {
	w := &term.StickyWriter{W: out}
	fmt.Fprint(w, `Usage: delino ownsand [global flags] <command> <subcommand> [flags] [arguments]

Commands:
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
  --api-url URL        API origin (env OWNSAND_API_URL, default https://ownsand.api.delino.io)
  --org ID             organization (env OWNSAND_ORG)
  --output text|json   output format (default text)
  --transport MODE     data path: auto, peer-to-peer or relay (env OWNSAND_TRANSPORT)
  --no-color           disable ANSI color (env NO_COLOR)
  --verbose            write structured logs to standard error

Authentication: the CLI uses the API key in OWNSAND_API_KEY. Without one, it
uses the sign-in from 'delino login'.
`)
	return w.Err
}

func (a *app) apiURL() string {
	if a.g.apiURL != "" {
		return a.g.apiURL
	}
	if v := a.getenv(EnvAPIURL); v != "" {
		return v
	}
	return ownsand.DefaultBaseURL
}

// orgID returns the organization from --org or OWNSAND_ORG.
func (a *app) orgID() string {
	if a.g.org != "" {
		return a.g.org
	}
	return a.getenv(ownsand.EnvOrganization)
}

// requireOrg fails before any request when no organization is set.
func (a *app) requireOrg() (string, error) {
	org := a.orgID()
	if org == "" {
		return "", usageErr("this command needs an organization: pass --org or set %s", ownsand.EnvOrganization)
	}
	if err := validate.UUIDv7("organization_id", org); err != nil {
		return "", usageErr("--org: %v", err)
	}
	return org, nil
}

// sdk returns the SDK client. OWNSAND_API_KEY takes precedence over stored
// Logto tokens.
func (a *app) sdk() (*ownsand.Client, error) {
	if a.client != nil {
		return a.client, nil
	}
	transportName := a.g.transport
	if transportName == "" {
		transportName = a.getenv(EnvTransport)
	}
	tr, err := ownsand.ParseTransport(transportName)
	if err != nil {
		return nil, usageErr("%v", err)
	}
	opts := ownsand.Options{
		BaseURL:        a.apiURL(),
		OrganizationID: a.orgID(),
		HTTPClient:     a.env.HTTPClient,
		Logger:         a.logger,
		Transport:      tr,
		LookupEnv:      a.env.LookupEnv,
	}
	if key := a.getenv(ownsand.EnvAPIKey); key != "" {
		opts.APIKey = key
		a.logger.Debug("ownsand credential selected", "kind", "api_key")
	} else {
		src, err := a.tokenSource()
		if err != nil {
			// A rejected API origin is a usage error with or without a
			// sign-in, so report it before the missing credential.
			if errors.Is(err, signin.ErrNotSignedIn) {
				if oerr := checkOrigin(opts); oerr != nil {
					return nil, oerr
				}
			}
			return nil, err
		}
		opts.TokenSource = markTokenSourceCancellation(src)
		a.logger.Debug("ownsand credential selected", "kind", "logto")
	}
	c, err := ownsand.New(opts)
	if err != nil {
		return nil, originError(err)
	}
	a.client = c
	return c, nil
}

// originError classifies a client construction error. An API origin that the
// user supplied with --api-url or OWNSAND_API_URL and that the SDK rejects is
// a usage error. Other construction errors keep the operational exit status.
func originError(err error) error {
	if errors.Is(err, ownsand.ErrInvalidBaseURL) {
		return usageErr("%v", err)
	}
	return err
}

// checkOrigin returns the usage error of an API origin that the SDK rejects,
// and nil otherwise. It sends no request.
//
// Workaround: the SDK validates the origin only when it builds a client, which
// needs a credential. A caller without one therefore builds a client with a
// placeholder key and discards it. Remove this when the SDK can validate an
// origin without a credential.
func checkOrigin(opts ownsand.Options) error {
	opts.APIKey = "origin-check"
	if _, err := ownsand.New(opts); errors.Is(err, ownsand.ErrInvalidBaseURL) {
		return originError(err)
	}
	return nil
}
