// SPDX-License-Identifier: FSL-1.1-ALv2

// Command ownsand-agent is the OwnSand device agent. See
// docs/cmds-ownsand-agent-foundation.md.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/agent"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/management"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/runtimes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/service"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sysinfo"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/update"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/version"
	"github.com/delinoio/mono/cmds/ownsand-agent/runtimelog"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

// Exit codes.
const (
	exitOK          = 0
	exitError       = 1
	exitUsage       = 2
	exitNotEnrolled = service.ExitNotEnrolled
)

const usage = `Usage: ownsand-agent <command> [flags]

Commands:
  enroll         Add this device. Approve the printed link in a browser; without
                 a terminal, pass --browser. To use a one-time token, pipe it on
                 standard input or pass --token-stdin or --token-file.
  run            Run the agent service.
  impact         List live sandboxes and local data affected by removal as JSON.
  status         Print the enrollment, connection, sandbox and update state.
  image install  Download the signed Linux image or reuse a local one.
  image build    Build the macOS or Windows base image locally (needs root
                 or Administrator rights): --os macos|windows (default: the host
                 OS), --ipsw <file> (macOS; default: the latest supported
                 restore image), --iso <file> and --edition <index|name>
                 (Windows), --disk-gib, --cpus, --memory-mib, --guest-binary.
  reset --yes    Delete all local sandboxes, snapshots, images and the device key.
  service print  Print the service definition for this host OS.
  service install
                 Install the service definition for this host OS.
  version        Print the agent version.

Flags common to every command:
  --state-dir    State directory (env OWNSAND_AGENT_STATE_DIR).
  --no-color     Turn off ANSI color (also NO_COLOR).
`

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdin))
}

// colors prints ANSI colors unless --no-color or NO_COLOR is set.
type colors struct{ on bool }

func (c colors) wrap(code, s string) string {
	if !c.on {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}
func (c colors) ok(s string) string   { return c.wrap("32", s) }
func (c colors) bad(s string) string  { return c.wrap("31", s) }
func (c colors) bold(s string) string { return c.wrap("1", s) }

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runWithConfigErrorHandler(args, stdin, stdout, stderr, runConfigError)
}

// usageError is a `run` command-line error (a flag that does not parse or an
// unknown service manager). It goes through the same handler as a
// configuration error, so that a Windows service reports it to the service
// control manager. It carries the text for an interactive terminal and a
// diagnostic that holds no argument value.
type usageError struct {
	cause      error
	output     string
	diagnostic string
}

func (e *usageError) Error() string { return e.cause.Error() }

// flagDiagnostic describes a flag parse error without argument values: the
// text of a flag error can echo a value or an unknown flag that the caller
// typed. The name in "flag needs an argument" is a defined flag.
func flagDiagnostic(err error) string {
	switch msg := err.Error(); {
	case errors.Is(err, flag.ErrHelp):
		return "invalid run arguments: help requested"
	case strings.HasPrefix(msg, "flag needs an argument: -"):
		return "invalid run arguments: " + msg
	case strings.HasPrefix(msg, "flag provided but not defined:"):
		return "invalid run arguments: unknown flag"
	default:
		return "invalid run arguments: invalid flag value"
	}
}

// redactedConfigError describes a configuration or usage error without
// environment or argument values.
func redactedConfigError(err error) string {
	var usage *usageError
	if errors.As(err, &usage) {
		return usage.diagnostic
	}
	return config.RedactedError(err)
}

// printConfigError writes the error of an interactive `run` to stderr.
func printConfigError(stderr io.Writer, err error) {
	var usage *usageError
	if errors.As(err, &usage) {
		fmt.Fprint(stderr, usage.output)
		return
	}
	fmt.Fprintln(stderr, "ownsand-agent:", err)
}

func runWithConfigErrorHandler(args []string, stdin io.Reader, stdout, stderr io.Writer, reportConfigError func(error, string, io.Writer) int) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	cmd, rest := args[0], args[1:]
	if cmd == "image" || cmd == "service" {
		if len(rest) == 0 {
			fmt.Fprint(stderr, usage)
			return exitUsage
		}
		cmd, rest = cmd+" "+rest[0], rest[1:]
	}
	launch := cmd == "service launch" && len(rest) != 0 && rest[0] == "run"
	if launch {
		cmd, rest = "run", rest[1:]
	}
	var cfg config.Config
	var cfgErr error
	if cmd != "version" {
		// version only prints the embedded build version and reads no
		// configuration. It skips the environment, so neither an invalid value
		// blocks it nor a valid one (the state directory) leaks into the usage
		// text that the shared flag set prints.
		cfg, cfgErr = config.FromEnv(os.LookupEnv)
	}
	if cfgErr != nil && cmd != "run" {
		fmt.Fprintln(stderr, "ownsand-agent:", cfgErr)
		return exitUsage
	}
	fs := flag.NewFlagSet("ownsand-agent "+cmd, flag.ContinueOnError)
	// The flag package prints a parse error and the usage to its output. `run`
	// keeps the text, so that a Windows service can report the error to the
	// service control manager instead of printing it.
	var flagOutput bytes.Buffer
	switch {
	case cfgErr != nil:
		// Resolve the service log directory without replacing the configuration error.
		fs.SetOutput(io.Discard)
	case cmd == "run":
		fs.SetOutput(&flagOutput)
	default:
		fs.SetOutput(stderr)
	}
	fs.StringVar(&cfg.StateDir, "state-dir", cfg.StateDir, "state directory")
	noColor := fs.Bool("no-color", false, "turn off ANSI color")
	apiURL := fs.String("api-url", "", "control plane origin (enroll; env "+config.EnvAPIURL+")")
	browser := fs.Bool("browser", false, "show an approval link even without an interactive terminal")
	tokenStdin := fs.Bool("token-stdin", false, "read an enrollment token from standard input")
	tokenFile := fs.String("token-file", "", "file that holds the enrollment token (enroll)")
	name := fs.String("name", "", "device name (enroll; default: host name)")
	yes := fs.Bool("yes", false, "confirm the reset")
	var ib imageBuildFlags
	fs.StringVar(&ib.os, "os", "", "guest OS of the image (image build: macos or windows)")
	fs.StringVar(&ib.ipsw, "ipsw", "", "macOS restore image (image build)")
	fs.StringVar(&ib.iso, "iso", "", "Windows installation ISO (image build)")
	fs.StringVar(&ib.edition, "edition", "", "Windows image index or name in the ISO (image build)")
	fs.Int64Var(&ib.diskGiB, "disk-gib", 0, "image disk size in GiB (image build)")
	fs.IntVar(&ib.cpus, "cpus", 0, "vCPUs of the build VM (image build)")
	fs.Int64Var(&ib.memoryMiB, "memory-mib", 0, "memory of the build VM in MiB (image build)")
	fs.StringVar(&ib.guestBinary, "guest-binary", "", "guest helper executable for the guest OS (image build)")
	// Hidden flag (not in the usage text): the launchd daemon definition
	// passes it so that `run` maps its exit codes to the launchd KeepAlive
	// predicate. See service.LaunchdExitCode.
	managerFlag := strings.TrimPrefix(service.ManagerFlag, "--")
	manager := fs.String(managerFlag, "", "service manager that starts run (launchd)")
	hideFlagFromUsage(fs, managerFlag)
	parseErr := fs.Parse(rest)
	var explicitStateDir string
	if parseErr == nil {
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "state-dir" {
				explicitStateDir = cfg.StateDir
			}
		})
	}
	if cfgErr != nil {
		return reportConfigError(cfgErr, explicitStateDir, stderr)
	}
	if parseErr != nil {
		if cmd == "run" {
			return reportConfigError(&usageError{cause: parseErr, output: flagOutput.String(), diagnostic: flagDiagnostic(parseErr)}, explicitStateDir, stderr)
		}
		return exitUsage
	}
	// These commands take flags only. Go's flag package stops at the first
	// operand, so a stray operand would silently hide the flags after it.
	if flagsOnlyCommand(cmd) && fs.NArg() > 0 {
		text := fmt.Sprintf("ownsand-agent: %s: unexpected argument %q\n", cmd, fs.Arg(0))
		if cmd == "run" {
			// Like the other `run` usage errors, this one goes through the
			// handler, so that a Windows service reports it to the service
			// control manager. The diagnostic names no operand.
			return reportConfigError(&usageError{cause: errors.New(strings.TrimSpace(strings.TrimPrefix(text, "ownsand-agent: "))), output: text, diagnostic: "invalid run arguments: unexpected argument"}, explicitStateDir, stderr)
		}
		fmt.Fprint(stderr, text)
		return exitUsage
	}
	switch service.Manager(*manager) {
	case "", service.ManagerLaunchd:
	default:
		text := fmt.Sprintf("ownsand-agent: unknown service manager %q\n", *manager)
		if cmd == "run" {
			return reportConfigError(&usageError{cause: errors.New(strings.TrimSpace(strings.TrimPrefix(text, "ownsand-agent: "))), output: text, diagnostic: "invalid run arguments: unknown service manager"}, explicitStateDir, stderr)
		}
		fmt.Fprint(stderr, text)
		return exitUsage
	}
	// The service definition carries the state directory only when the flag
	// is set: a directory that comes from the environment or the host default
	// keeps the behavior of the environment-only service definition. The
	// service runs in another working directory, so the path is made absolute
	// without cleaning it (see serviceStateDirPath).
	if explicitStateDir != "" && (cmd == "service print" || cmd == "service install") {
		abs, err := serviceStateDirPath(explicitStateDir)
		if err != nil {
			fmt.Fprintln(stderr, "ownsand-agent:", err)
			return exitUsage
		}
		explicitStateDir = abs
	}
	c := colors{on: !*noColor && os.Getenv("NO_COLOR") == ""}
	switch cmd {
	case "version":
		if _, err := fmt.Fprintln(stdout, version.Version); err != nil {
			fmt.Fprintln(stderr, "ownsand-agent: write version:", err)
			return exitError
		}
		return exitOK
	case "enroll":
		if (*browser && (*tokenStdin || *tokenFile != "")) || (*tokenStdin && *tokenFile != "") {
			fmt.Fprintln(stderr, "ownsand-agent: choose only one of --browser, --token-stdin and --token-file")
			return exitUsage
		}
		input, ok := stdin.(*os.File)
		interactive := *browser || (!*tokenStdin && *tokenFile == "" && ok && term.IsTerminal(int(input.Fd())))
		return enroll(cfg, *apiURL, *tokenFile, *name, interactive, stdin, stdout, stderr, c)
	case "run":
		if launch {
			return runServiceLauncher(cfg, rest, stderr)
		}
		if service.Manager(*manager) == service.ManagerLaunchd {
			return runLaunchd(cfg)
		}
		return runService(cfg)
	case "impact":
		return printImpact(cfg, stdout, stderr)
	case "status":
		return status(cfg, stdout, stderr, c)
	case "reset":
		return reset(cfg, *yes, stdout, stderr)
	case "image install":
		return installLinuxImage(cfg, stdout, stderr, c)
	case "image build":
		return imageBuild(cfg, ib, stdout, stderr, c)
	case "service print":
		return servicePrint(explicitStateDir, stdout, stderr)
	case "service install":
		return serviceInstall(explicitStateDir, stdout, stderr)
	case "service prepare":
		return serviceLauncherSetup(stdout, stderr)
	}
	fmt.Fprint(stderr, usage)
	return exitUsage
}

// hideFlagFromUsage replaces the usage of fs with the default usage of the
// flag package without the flag called hidden, which fs still parses. The flag
// package has no hidden flags of its own.
func hideFlagFromUsage(fs *flag.FlagSet, hidden string) {
	fs.Usage = func() {
		visible := flag.NewFlagSet(fs.Name(), flag.ContinueOnError)
		visible.SetOutput(fs.Output())
		fs.VisitAll(func(f *flag.Flag) {
			if f.Name == hidden {
				return
			}
			visible.Var(f.Value, f.Name, f.Usage)
			// Var takes the current value as the default. A parse error
			// prints the usage after earlier flags already set their values.
			visible.Lookup(f.Name).DefValue = f.DefValue
		})
		fmt.Fprintf(visible.Output(), "Usage of %s:\n", visible.Name())
		visible.PrintDefaults()
	}
}

func newLogger(cfg config.Config) *slog.Logger {
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel})).With("component", "ownsand-agent")
}

func enroll(cfg config.Config, apiURL, tokenFile, name string, interactive bool, stdin io.Reader, stdout, stderr io.Writer, c colors) int {
	if apiURL == "" {
		apiURL = cfg.APIURLOverride
	}
	if apiURL == "" {
		apiURL = config.DefaultAPIURL
	}
	var raw []byte
	var err error
	if tokenFile != "" {
		raw, err = os.ReadFile(tokenFile)
	} else if !interactive {
		raw, err = bufio.NewReader(stdin).ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			err = nil
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent: read enrollment token:", err)
		return exitError
	}
	token := strings.TrimSpace(string(raw))
	if !interactive && token == "" {
		fmt.Fprintln(stderr, "ownsand-agent: the enrollment token is empty; pass it on standard input or with --token-file")
		return exitUsage
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	st, err := store.Open(cfg.StateDir)
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent:", err)
		return exitError
	}
	cp, err := cpclient.New(apiURL, nil)
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent:", err)
		return exitError
	}
	var id *store.Identity
	if interactive {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		id, err = agent.EnrollInBrowser(ctx, st, cp, name, stdout, newLogger(cfg))
	} else {
		id, err = agent.Enroll(context.Background(), st, cp, token, name, newLogger(cfg))
	}
	if err != nil {
		fmt.Fprintln(stderr, c.bad("enrollment failed:"), err)
		return exitError
	}
	fmt.Fprintf(stdout, "%s device %s in organization %s\n", c.ok("Enrolled"), id.DeviceID, id.OrganizationID)
	return exitOK
}

// confirmedRemovalLockWait bounds the wait for the enrollment lock at the start
// of a confirmed removal cleanup.
const confirmedRemovalLockWait = 45 * time.Second

// runAgent runs the agent until ctx ends and returns the exit code.
func runAgent(ctx context.Context, cfg config.Config) int {
	code, _ := runAgentOutcome(ctx, cfg)
	return code
}

// runAgentOutcome runs the agent until ctx ends and returns the exit code
// and whether the agent installed an update and stops so that the service
// manager starts the new executable.
func runAgentOutcome(ctx context.Context, cfg config.Config, processors ...sdklog.Processor) (code int, updated bool) {
	logger, shutdown := runtimelog.New(os.Stderr, cfg.LogLevel, runtimelog.Agent, processors...)
	defer shutdown()
	if cfg.Runtime != config.RuntimeKindProcess && cfg.Runtime != config.RuntimeKindUnspecified {
		claim, err := management.Claim()
		if err != nil {
			logger.Error("cannot claim the system agent instance", "error", err)
			return exitError, false
		}
		if claim != nil {
			defer claim.Close()
		}
	}
	st, err := store.Open(cfg.StateDir)
	if err != nil {
		var rejection *store.StatePathError
		if errors.As(err, &rejection) {
			logger = logger.With("path", rejection.Path, "reason", string(rejection.Reason))
			if rejection.OwnerSID != "" {
				logger = logger.With("owner_sid", rejection.OwnerSID)
			}
		}
		logger.Error("open state directory failed", "error", err)
		return exitError, false
	}
	// A confirmed removal needs only local work: finish it before ordinary
	// initialization, also when the identity is already gone, and never start
	// the runtime or contact the control plane for it.
	lockCtx, lockCancel := context.WithTimeout(ctx, confirmedRemovalLockWait)
	finished, err := st.FinishConfirmedRemoval(lockCtx)
	lockCancel()
	switch {
	case err != nil:
		logger.Error("finish confirmed device removal failed", "error", err)
		return exitError, false
	case finished:
		logger.Info("finished a confirmed device removal; the device is not enrolled")
		return exitNotEnrolled, false
	}
	local, err := management.Start(ctx, cfg, st, logger)
	if err != nil {
		logger.Error("local management startup failed", "error", err)
		return exitError, false
	}
	defer local.Close()
	id, err := local.Identity(ctx)
	if ctx.Err() != nil {
		return exitOK, false
	}
	switch {
	case errors.Is(err, store.ErrNotFound) || (err == nil && id.DeviceID == ""):
		logger.Error("the device is not enrolled; run `ownsand-agent enroll`")
		return exitNotEnrolled, false
	case err != nil:
		// An unreadable or undecodable identity file is an error, not a
		// missing enrollment: exit code 3 would stop the service manager
		// from restarting the agent.
		logger.Error("read device identity failed", "error", err)
		return exitError, false
	}
	agentState, err := st.LoadAgent()
	if err != nil {
		logger.Error("read agent state failed", "error", err)
		return exitError, false
	}
	apiURL := cfg.RunAPIURL(agentState.APIURL)
	cp, err := cpclient.New(apiURL, nil)
	if err != nil {
		if cfg.APIURLOverride != "" {
			logger = logger.With("setting", config.EnvAPIURL)
		}
		logger.Error("control plane client failed", "error", err)
		return exitError, false
	}
	rt, err := runtimes.New(cfg, st, logger)
	if err != nil {
		logger.Error("sandbox runtime unavailable", "runtime", cfg.Runtime.String(), "error", err)
		return exitError, false
	}
	exe, _ := os.Executable()
	a, err := agent.New(ctx, agent.Options{
		Store: st, Identity: id, Control: cp, Runtime: rt, Logger: logger,
		NewDataPath: newDataPath,
		Update: update.Options{
			ManifestURL: cfg.ReleaseManifestURL,
			Keys:        cfg.ReleasePublicKeys,
			Platform:    sysinfo.Platform(),
			Running:     version.Version,
			Installer:   update.ExecutableInstaller{Path: exe},
		},
	})
	if err != nil {
		rt.Close()
		logger.Error("agent start failed", "error", err)
		return exitError, false
	}
	local.Attach(a)
	logger.Info("agent starting", "agent_version", version.Version, "device_id", id.DeviceID, "runtime", cfg.Runtime.String())
	switch err := a.Run(ctx); {
	case errors.Is(err, agent.ErrRemoved):
		return exitNotEnrolled, false
	case errors.Is(err, agent.ErrRestart):
		return exitOK, true
	case err == nil:
		return exitOK, false
	default:
		logger.Error("agent stopped", "error", err)
		return exitError, false
	}
}

func runInteractive(cfg config.Config) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runAgent(ctx, cfg)
}

// runLaunchd runs the agent under the launchd daemon definition and maps the
// exit code to the launchd KeepAlive predicate (SuccessfulExit=false): an
// installed update exits nonzero so that launchd starts the new executable,
// and a missing enrollment or a finished removal exits 0 so that launchd does
// not restart the agent.
func runLaunchd(cfg config.Config) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	code, updated := runAgentOutcome(ctx, cfg)
	mapped := service.LaunchdExitCode(code, updated)
	newLogger(cfg).Info("agent exits under launchd", "exit_code", code, "update_installed", updated, "launchd_exit_code", mapped)
	return mapped
}

// controlPlaneDisplayURL returns rawURL without its user information, for
// operator output. It reports false when rawURL does not parse, so that the
// caller never prints the raw value.
func controlPlaneDisplayURL(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}
	u.User = nil
	return u.String(), true
}

func printImpact(cfg config.Config, stdout, stderr io.Writer) int {
	st, err := store.OpenForRead(cfg.StateDir)
	if err == nil {
		var inv management.Inventory
		inv, err = management.Impact(st)
		if err == nil {
			err = json.NewEncoder(stdout).Encode(inv)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent: inspect removal impact:", err)
		return exitError
	}
	return exitOK
}

func status(cfg config.Config, stdout, stderr io.Writer, c colors) int {
	st, err := store.OpenForRead(cfg.StateDir)
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent:", err)
		return exitError
	}
	id, err := st.LoadIdentity()
	switch {
	case errors.Is(err, store.ErrNotFound) || (err == nil && id.DeviceID == ""):
		fmt.Fprintf(stdout, "%s %s\n", c.bold("Enrollment:"), c.bad("not enrolled"))
		return exitNotEnrolled
	case err != nil:
		fmt.Fprintln(stderr, "ownsand-agent:", err)
		return exitError
	}
	report := &statusOutput{writer: stdout}
	fmt.Fprintf(report, "%s %s (device %s, organization %s)\n", c.bold("Enrollment:"), c.ok("enrolled"), id.DeviceID, id.OrganizationID)
	a, agentErr := st.LoadAgent()
	var s *agent.Status
	statusErr := st.LoadStatus(&s)
	if statusErr == nil && s == nil {
		statusErr = errors.New("expected a status object, got null")
	}
	// The stored value can predate this check and hold user information, so
	// the status output redacts it at display time. A non-empty value that
	// does not parse prints no line and logs a warning without the value.
	rawURL := ""
	switch {
	case statusErr == nil:
		rawURL = s.APIURL
	case agentErr == nil && a.APIURL != "":
		rawURL = a.APIURL
	}
	if rawURL != "" {
		if shown, ok := controlPlaneDisplayURL(rawURL); ok {
			fmt.Fprintf(report, "%s %s\n", c.bold("Control plane:"), shown)
		} else {
			slog.New(slog.NewJSONHandler(stderr, nil)).With("component", "ownsand-agent").Warn("stored control plane URL is not displayed because it does not parse")
		}
	}
	if agentErr == nil && a.Removal.NoticeReceived {
		fmt.Fprintf(report, "%s %s\n", c.bold("Removal:"), c.bad("in progress"))
	}
	// Only an absent status.json means the agent has not run. A file that
	// cannot be read or decoded is an error: the report is skipped, the other
	// sections still print, and the command exits with exitError.
	code := exitOK
	switch {
	case errors.Is(statusErr, store.ErrNotFound):
		fmt.Fprintf(report, "%s unknown (the agent has not run)\n", c.bold("Connection:"))
		printCapabilities(report, agent.Status{}, c)
	case statusErr != nil:
		fmt.Fprintln(stderr, "ownsand-agent: read status.json:", statusErr)
		code = exitError
	default:
		conn := c.bad("disconnected")
		if s.Connected {
			conn = c.ok("connected")
		}
		fmt.Fprintf(report, "%s %s (as of %s)\n", c.bold("Connection:"), conn, s.UpdatedAt.Format("2006-01-02 15:04:05"))
		fmt.Fprintf(report, "%s %s, runtime %s\n", c.bold("Agent:"), s.AgentVersion, s.Runtime)
		fmt.Fprintf(report, "%s %s %s\n", c.bold("Update:"), enumText(s.UpdateState, "AGENT_UPDATE_STATE_"), s.UpdateTarget)
		printCapabilities(report, *s, c)
	}
	// Only an absent agent.json is expected (an enrollment that has saved no
	// control plane URL yet). A file that cannot be read or decoded hides the
	// saved URL and the removal state above, so it is an error.
	if agentErr != nil && !errors.Is(agentErr, store.ErrNotFound) {
		fmt.Fprintln(stderr, "ownsand-agent: read agent.json:", agentErr)
		code = exitError
	}
	// A failed inventory read is an error, never a smaller count: the partial
	// result is discarded, the line shows the count as unavailable, the
	// diagnostic names the inventory on standard error, and the command exits
	// with exitError after both inventory lines have printed.
	var sandboxCount int
	if err := st.LoadSandboxes(func(b []byte) error {
		var record *sandboxes.Record
		if err := json.Unmarshal(b, &record); err != nil {
			return err
		}
		if record == nil {
			return errors.New("expected a sandbox record object, got null")
		}
		sandboxCount++
		return nil
	}); err != nil {
		fmt.Fprintf(report, "%s %s\n", c.bold("Sandboxes:"), c.bad(fmt.Sprintf("unavailable (%v)", err)))
		fmt.Fprintln(stderr, "ownsand-agent: read sandbox records:", err)
		code = exitError
	} else {
		fmt.Fprintf(report, "%s %d records\n", c.bold("Sandboxes:"), sandboxCount)
	}
	entries, err := os.ReadDir(st.Path(store.SnapshotsDir))
	if err != nil {
		fmt.Fprintf(report, "%s %s\n", c.bold("Snapshots:"), c.bad("unavailable"))
		fmt.Fprintln(stderr, "ownsand-agent: read snapshots:", err)
		code = exitError
	} else {
		var snaps []string
		for _, e := range entries {
			if e.IsDir() {
				snaps = append(snaps, e.Name())
			}
		}
		sort.Strings(snaps)
		fmt.Fprintf(report, "%s %d\n", c.bold("Snapshots:"), len(snaps))
	}
	if report.err != nil {
		fmt.Fprintln(stderr, "ownsand-agent: write status:", report.err)
		code = exitError
	}
	return code
}

// statusOutput stops writing after the first error so the status command can
// finish checking local state without emitting later sections of a broken report.
type statusOutput struct {
	writer io.Writer
	err    error
}

func (w *statusOutput) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n, err := w.writer.Write(p)
	w.err = err
	return n, err
}

// enumText returns a protobuf enum name, as status.json stores it, in the form
// that the status report shows: "AGENT_UPDATE_STATE_UP_TO_DATE" is "up to
// date". A value without the prefix is shown unchanged.
func enumText(name, prefix string) string {
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return name
	}
	return strings.ToLower(strings.ReplaceAll(rest, "_", " "))
}

func enumTexts(names []string, prefix string) []string {
	texts := make([]string, len(names))
	for i, name := range names {
		texts[i] = enumText(name, prefix)
	}
	return texts
}

// printCapabilities prints the capabilities of the last capability report
// in the status file: the guest OSes, the built base images and every
// hypervisor check with its result and detail.
func printCapabilities(stdout io.Writer, s agent.Status, c colors) {
	if s.CapabilitiesAt.IsZero() {
		fmt.Fprintf(stdout, "%s unknown (no capability report yet)\n", c.bold("Capabilities:"))
		return
	}
	none := func(v []string) string {
		if len(v) == 0 {
			return "none"
		}
		return strings.Join(v, ", ")
	}
	fmt.Fprintf(stdout, "%s guest OSes %s; base images %s (reported %s)\n", c.bold("Capabilities:"),
		none(enumTexts(s.GuestOSes, "GUEST_OS_")), none(enumTexts(s.BaseImages, "BASE_IMAGE_")), s.CapabilitiesAt.Format("2006-01-02 15:04:05"))
	for _, ch := range s.Checks {
		result := c.ok("passed")
		if !ch.Passed {
			result = c.bad("failed")
		}
		fmt.Fprintf(stdout, "  %s: %s", ch.ID, result)
		if ch.Detail != "" {
			fmt.Fprintf(stdout, " (%s)", ch.Detail)
		}
		fmt.Fprintln(stdout)
	}
}

func reset(cfg config.Config, yes bool, stdout, stderr io.Writer) int {
	if !yes {
		fmt.Fprintln(stderr, "ownsand-agent: reset deletes every local sandbox, snapshot, image and the device key; stop the service and pass --yes")
		return exitUsage
	}
	// ResetDir, not store.Open: reset must work on a damaged state directory
	// (for example a regular file where a runtime subdirectory belongs), and
	// Open would fail on it before it deleted anything.
	// Resolve the root before the reset, as the reset does, so that the
	// confirmation names the physical directory that was locked and wiped. A
	// lexical clean can name another directory when a symlinked parent is
	// followed by "..". An absent or unresolvable root falls back to the
	// cleaned configured path. ResolveStateDir also succeeds for a missing
	// root and returns its would-be path, so check that the root exists.
	reportedDir := filepath.Clean(cfg.StateDir)
	if resolved, err := store.ResolveStateDir(cfg.StateDir); err == nil {
		if _, err := os.Lstat(resolved); err == nil {
			reportedDir = resolved
		}
	}
	stateErr := resetState(cfg)
	// The host clean-up runs after the local reset, and not when the reset
	// kept the local data because a Firecracker stop was not confirmed or
	// never ran: a VM that may still run needs its tap device and firewall
	// rules. That covers an unconfirmed stop and every failure before the
	// launch records were checked, such as an enrollment lock that cannot be
	// opened or taken. An absent state directory, a state path that is a file
	// and a damaged layout without launch records have no VM to confirm, so
	// the clean-up still runs. A failed host clean-up does not undo the local
	// deletion; it makes the reset fail, and running reset again deletes the
	// remaining host resources.
	code := exitOK
	var stopErr *resetStopError
	var unverifiedErr *resetUnverifiedError
	unverified := errors.As(stateErr, &unverifiedErr)
	busy := errors.Is(stateErr, store.ErrEnrollmentBusy)
	if !errors.As(stateErr, &stopErr) && !unverified && !busy {
		if err := resetHost(cfg); err != nil {
			fmt.Fprintln(stderr, "ownsand-agent: reset host resources:", err)
			fmt.Fprintln(stderr, "ownsand-agent: run reset again, as an operator with CAP_NET_ADMIN, to delete the remaining host resources")
			code = exitError
		}
	}
	if stateErr != nil {
		fmt.Fprintln(stderr, "ownsand-agent:", stateErr)
		switch {
		case busy:
			fmt.Fprintln(stderr, "ownsand-agent: run reset again after enrollment, image builds or other cleanup ends")
		case unverified:
			fmt.Fprintln(stderr, "ownsand-agent: local data and host network resources kept; resolve the failure and run reset again")
		}
		return exitError
	}
	fmt.Fprintln(stdout, "Local agent data deleted from", reportedDir)
	return code
}

func servicePrint(stateDir string, stdout, stderr io.Writer) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent:", err)
		return exitError
	}
	def, err := serviceDefinition(exe, stateDir)
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent: render service definition:", err)
		return exitError
	}
	if _, err := fmt.Fprint(stdout, def); err != nil {
		fmt.Fprintln(stderr, "ownsand-agent: write service definition:", err)
		return exitError
	}
	return exitOK
}

// flagsOnlyCommand reports whether the command accepts flags and no operands.
func flagsOnlyCommand(cmd string) bool {
	switch cmd {
	case "enroll", "run", "reset", "image build", "image install", "status", "impact", "service print", "service install", "service prepare", "version":
		return true
	}
	return false
}
