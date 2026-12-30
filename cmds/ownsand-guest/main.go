// SPDX-License-Identifier: FSL-1.1-ALv2

// Command ownsand-guest is the OwnSand guest helper. It runs inside every
// sandbox guest, listens on the hypervisor socket and serves the
// GuestService of the device agent. See
// docs/cmds-ownsand-agent-foundation.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/runtimelog"
	"github.com/delinoio/mono/cmds/ownsand-guest/guest"
	"github.com/delinoio/mono/cmds/ownsand-guest/guestlisten"
	"github.com/delinoio/mono/internal/loglevel"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// Environment variables. Each overrides the default of its flag.
const (
	envListen   = "OWNSAND_GUEST_LISTEN"
	envStateDir = "OWNSAND_GUEST_STATE_DIR"
	envClock    = "OWNSAND_GUEST_CLOCK"
	envLogLevel = "OWNSAND_GUEST_LOG_LEVEL"
	envGrowDisk = "OWNSAND_GUEST_GROW_DISK"
)

func envOr(name, fallback string) string {
	if v, ok := os.LookupEnv(name); ok && v != "" {
		return v
	}
	return fallback
}

// platformMain runs the entry points of a guest OS before the plain
// command line: on Windows guests, the service that the Service Control
// Manager starts and the helper subcommands (service_windows.go). It
// returns false when the plain command line applies.
var platformMain func(args []string) (code int, handled bool)

func main() {
	if isInit() {
		os.Exit(runInit(os.Args[1:]))
	}
	if platformMain != nil {
		if code, ok := platformMain(os.Args[1:]); ok {
			os.Exit(code)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := runWithHooks(ctx, os.Args[1:], nil, runHooks{stdout: processStdout(), initChild: takeInitChildConfig()})
	stop()
	os.Exit(code)
}

// growStopTimeout bounds the wait of run for the disk growth after the
// service ends. It is shorter than serviceStopTimeout (service_windows.go),
// which also covers the drain of the service, so a stuck growth cannot make
// the Service Control Manager give up on the stop.
const growStopTimeout = 5 * time.Second

// runHooks holds the optional seams of run. The zero value selects the
// production behavior.
type runHooks struct {
	initChild initChildConfig
	// ready is called once, after the listener and the state directory are
	// owned and before the service starts to serve. It is not called when
	// run returns earlier. The Windows service reports Running when it
	// fires (service_windows.go).
	ready func()
	// growDisk replaces growSystemDisk. It must return soon after its
	// context ends.
	growDisk func(ctx context.Context, logger *slog.Logger)
	// invalidLogLevel replaces the standard error line for an invalid log
	// level. The Windows service sets it, because a service has no standard
	// error and the level check runs before the log opens
	// (servicelog_windows.go). The message never contains the rejected value.
	invalidLogLevel func(message string)
	// invalidArguments replaces the standard error text of the flag parser
	// for a command line that does not parse (an unknown flag, a missing
	// or malformed value). The Windows service sets it, because a service
	// has no standard error and the parse runs before the log opens. The
	// message is fixed and never contains an argument or a path. When it
	// is set, the parser writes nothing to standard error.
	invalidArguments func(message string)
	// stdout replaces os.Stdout as the output of --version (main and
	// tests).
	stdout io.Writer
	// stderr replaces os.Stderr for the report of a failed --version write
	// (tests).
	stderr io.Writer
}

// initChildConfig describes the descriptors supplied by Linux PID 1.
type initChildConfig struct {
	started    bool
	tunnelPort uint32
}

// Fixed configuration diagnostics. They name the setting and its accepted
// values and omit the rejected value and the state path.
const (
	invalidArgumentsMessage = "invalid arguments: run ownsand-guest --help for the accepted flags"
	invalidLogLevelMessage  = "invalid log level: set --log-level or " + envLogLevel + " to debug, info, warn or error"
	invalidClockMessage     = "invalid clock mode: set --clock or " + envClock + " to set or ignore"
)

type guestOptions struct {
	listen, stateDir, clock, logLevel string
	growDisk, showVersion             bool
}

func guestFlags() (*flag.FlagSet, *guestOptions) {
	fs := flag.NewFlagSet("ownsand-guest", flag.ContinueOnError)
	opts := new(guestOptions)
	fs.StringVar(&opts.listen, "listen", envOr(envListen, guestlisten.DefaultSpec), "listener spec: vsock://:<port>, hvsock://<service GUID>, unix://<path> or tcp://<loopback IP>:<port> (tests only) (env "+envListen+")")
	fs.StringVar(&opts.stateDir, "state-dir", envOr(envStateDir, defaultStateDir()), "directory for read snapshots and write records on the guest disk (env "+envStateDir+")")
	fs.StringVar(&opts.clock, "clock", envOr(envClock, "set"), "set: SetClock sets the system clock; ignore: SetClock changes nothing (env "+envClock+")")
	fs.StringVar(&opts.logLevel, "log-level", envOr(envLogLevel, "info"), "debug, info, warn or error (env "+envLogLevel+")")
	fs.BoolVar(&opts.growDisk, "grow-disk", envOr(envGrowDisk, "") == "1", "at start, grow the guest's system volume to fill its disk; set only by guest images, never on a host (env "+envGrowDisk+"=1)")
	fs.BoolVar(&opts.showVersion, "version", false, "print the version and exit")
	return fs, opts
}

// run serves the GuestService until ctx ends. openLog returns the log
// output for the state directory; nil logs to standard error.
func run(ctx context.Context, args []string, openLog func(stateDir string) (logOutput, error), processors ...sdklog.Processor) int {
	return runWithHooks(ctx, args, openLog, runHooks{}, processors...)
}

// runWithHooks is run with the seams of hooks.
func runWithHooks(ctx context.Context, args []string, openLog func(stateDir string) (logOutput, error), hooks runHooks, processors ...sdklog.Processor) int {
	fs, opts := guestFlags()
	if hooks.invalidArguments != nil {
		// The hook reports the failure instead of the parser, whose text
		// can echo a rejected argument.
		fs.SetOutput(io.Discard)
	}
	if err := fs.Parse(args); err != nil {
		if hooks.invalidArguments != nil {
			hooks.invalidArguments(invalidArgumentsMessage)
		}
		return 2
	}
	if opts.showVersion {
		return printVersion(hooks.stdout, hooks.stderr)
	}
	level, err := loglevel.Parse(opts.logLevel)
	if err != nil {
		if hooks.invalidLogLevel != nil {
			hooks.invalidLogLevel(invalidLogLevelMessage)
		} else {
			fmt.Fprintf(os.Stderr, "ownsand-guest: invalid log level %q\n", opts.logLevel)
		}
		return 2
	}
	var logOut io.Writer = os.Stderr
	if openLog != nil {
		out, err := openLog(opts.stateDir)
		if err != nil {
			return 1
		}
		if out.Close != nil {
			// Registered first, so that it runs after every other deferred
			// call of run, which still log.
			defer out.Close()
		}
		logOut = out.W
		if len(out.Notes) > 0 {
			// Write setup warnings to the active log before applying the runtime level.
			handler := slog.NewJSONHandler(logOut, &slog.HandlerOptions{Level: slog.LevelWarn})
			startupLogger := slog.New(handler).With("component", string(runtimelog.Guest))
			for _, note := range out.Notes {
				note(startupLogger)
			}
		}
	}
	logger, shutdown := runtimelog.New(logOut, level, runtimelog.Guest, processors...)
	defer shutdown()
	var mode guest.ClockMode
	switch opts.clock {
	case "set":
		mode = guest.ClockModeSet
	case "ignore":
		mode = guest.ClockModeIgnore
	default:
		if openLog != nil {
			// A service-style log output replaces standard error, which the
			// service does not expose. Log a fixed message through it.
			logger.Error(invalidClockMessage)
		} else {
			fmt.Fprintf(os.Stderr, "ownsand-guest: invalid clock mode %q\n", opts.clock)
		}
		return 2
	}
	// Take the listener before the state directory: a helper that cannot
	// own its address must not touch the state of the one that does. The
	// state directory lock in guest.New then keeps a second helper on
	// another listener from cleaning the snapshots of a running one.
	l, err := listenGuest(opts.listen, hooks.initChild.started)
	if err != nil {
		logger.Error("listen failed", "error", err)
		return 1
	}
	reportRejectedPeers(l, logger)
	srv, err := guest.New(guest.Config{StateDir: opts.stateDir, Version: version, Clock: mode, Logger: logger})
	if err != nil {
		_ = l.Close()
		logger.Error("start failed", "error", err)
		return 1
	}
	// Release the state directory lock when the helper ends, so that a
	// replacement in the same process (tests) can start.
	defer srv.Close()
	// The network tunnel of the Hyper-V runtime lives in the helper that
	// the init process of a Linux guest restarts, so a failed relay comes
	// back with the helper: a terminal tunnel error ends the helper with
	// a failure status (see serve). If init could not prepare the tunnel,
	// the helper serves RPC without one.
	tunnelFatal, err := startTunnel(hooks.initChild.tunnelPort, logger)
	if err != nil {
		l.Close()
		logger.Error("network tunnel failed", "error", err)
		return 1
	}
	if opts.growDisk {
		grow := hooks.growDisk
		if grow == nil {
			grow = growSystemDisk
		}
		// The growth ends with ctx, so that stopping the helper also stops
		// the command that it runs, and run does not return (and the
		// Windows service does not report stopped) while that command
		// still runs. Registered after the deferred calls above, so that
		// it runs before the state lock and the logger are released.
		defer startDiskGrowth(ctx, logger, growStopTimeout, grow)()
	}
	if hooks.ready != nil {
		hooks.ready()
	}
	return serve(ctx, logger, tunnelFatal, func(ctx context.Context) error { return srv.Run(ctx, l) })
}

// reportRejectedPeers logs the connections that l rejects because they are
// not from the host. A guest process can retry without limit, so only the
// first rejection of a listener is a warning and the others are debug records.
func reportRejectedPeers(l net.Listener, logger *slog.Logger) {
	var warned atomic.Bool
	guestlisten.ReportRejectedPeers(l, func(peerCID uint32) {
		level := slog.LevelWarn
		if warned.Swap(true) {
			level = slog.LevelDebug
		}
		logger.Log(context.Background(), level, "rejected a connection that is not from the host", "peer_cid", peerCID)
	})
}

// printVersion writes the version to stdout (os.Stdout when nil) and returns
// the exit code of --version. A failed write, for example on a full disk or
// a closed pipe, returns 1 and reports the failure on stderr (os.Stderr when
// nil) without the path that the operating system error carries.
func printVersion(stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	if _, err := fmt.Fprintln(stdout, version); err != nil {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			// The helper never logs paths; keep the operation and the cause.
			err = fmt.Errorf("%s: %w", pathErr.Op, pathErr.Err)
		}
		// A failing standard error leaves nothing more to report.
		_, _ = fmt.Fprintf(stderr, "ownsand-guest: write version: %v\n", err)
		return 1
	}
	return 0
}

// startDiskGrowth runs grow in the background and returns the function that
// cancels it and waits, for at most stopTimeout, until it returns. The
// growth also ends when ctx ends.
func startDiskGrowth(ctx context.Context, logger *slog.Logger, stopTimeout time.Duration, grow func(context.Context, *slog.Logger)) (stop func()) {
	growCtx, cancel := context.WithCancel(ctx)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		grow(growCtx, logger)
	}()
	return func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(stopTimeout):
			logger.Warn("the system disk growth did not stop in time", "timeout_ms", stopTimeout.Milliseconds())
		}
	}
}

// serve runs the guest service until it ends and returns the exit code of
// the helper. A terminal tunnel error (a receive from tunnelFatal; a nil
// channel never fires) makes it stop the service and return 1 at once, so
// the init process restarts the helper and the host reconnects its tunnel.
func serve(ctx context.Context, logger *slog.Logger, tunnelFatal <-chan error, run func(context.Context) error) int {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(runCtx) }()
	select {
	case err := <-done:
		if err != nil {
			logger.Error("serve failed", "error", err)
			return 1
		}
		return 0
	case err := <-tunnelFatal:
		// Do not wait for the service to drain: the helper is about to
		// be replaced, and in-flight requests end with the process.
		logger.Error("network tunnel failed; exiting so that init restarts the helper", "error", err)
		return 1
	}
}

func defaultStateDir() string {
	if os.PathSeparator == '\\' {
		return `C:\ProgramData\ownsand-guest`
	}
	return "/var/lib/ownsand-guest"
}
