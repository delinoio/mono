// SPDX-License-Identifier: Apache-2.0

// Command sandcrew-bridge is the SandCrew guest bridge. SandCrew copies it
// into the sandbox of each session and runs
//
//	sandcrew-bridge run --state-dir <workspace>/.sandcrew
//
// as one long-running dev session exec. The bridge installs and starts the
// pinned vendor agent, speaks ACP with it over stdio, reads input files from
// `<state>/inbox/` and writes normalized events to stdout and to
// `<state>/events.jsonl`. The owning contract is
// docs/cmds-sandcrew-bridge-foundation.md.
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
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/bridge"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/gitexclude"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/logfile"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/logging"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/pins"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/version"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

const usage = `usage:
  sandcrew-bridge run --state-dir <dir>
  sandcrew-bridge version
`

func main() {
	os.Exit(int(execute(nil)))
}

// execute runs the command line of the process and returns the exit code.
// afterRun, when set, runs after run returned and before execute does; the
// tests use it to hold the process inside the exit window.
func execute(afterRun func(ctx context.Context)) bridge.ExitCode {
	// The stop signals stay handled until the process ends. A signal that
	// arrives after run decided its exit code, for example while the log sinks
	// flush and close, would otherwise find the default action again and end
	// the process by the signal instead of with the documented exit code.
	// There is nothing to release: the process exits right after, and this is
	// the only owner of the registration. Do not call stop here.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	_ = stop
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	if afterRun != nil {
		afterRun(ctx)
	}
	return code
}

// run executes one command. ctx carries the stop signals of the process; the
// caller owns their registration and keeps it until the process exits. The
// tests use configure to replace the agent of the run command.
func run(ctx context.Context, args []string, stdout, stderr io.Writer, configure ...func(*bridge.Config)) bridge.ExitCode {
	// Every diagnostic goes through one queue, so a stderr reader that stops
	// reading cannot delay a log record, the shutdown or the return. The
	// deferred Close runs last, after the other deferred calls queued their
	// records, and flushes within a bound.
	diagnostics := newStderrQueue(stderr, stderrQueueSize)
	defer diagnostics.Close(stderrFlushTimeout)
	stderr = diagnostics

	if len(args) == 0 {
		return usageError(stderr)
	}
	switch args[0] {
	case "version":
		if len(args) != 1 {
			return usageError(stderr)
		}
		fmt.Fprintf(stdout, "sandcrew-bridge %s (protocol %d.%d)\n", version.String(), bridge.ProtocolMajor, bridge.ProtocolMinor)
		return bridge.ExitAgentExited
	case "run":
	default:
		return usageError(stderr)
	}
	// With the signal ignored, the stdout event writer and the log sinks
	// tolerate a closed reader, so bridge.log and events.jsonl stay active
	// until an explicit shutdown. This runs before the first stderr write of
	// run (including the bridge.log open failure message).
	ignoreBrokenPipe()
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	stateDir := flags.String("state-dir", "", "the bridge state directory, <workspace>/.sandcrew")
	if err := flags.Parse(args[1:]); err != nil || *stateDir == "" || flags.NArg() != 0 {
		return usageError(stderr)
	}
	dir, err := filepath.Abs(*stateDir)
	if err != nil {
		fmt.Fprintf(stderr, "sandcrew-bridge: state directory: %v\n", err)
		return bridge.ExitUsage
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		fmt.Fprintf(stderr, "sandcrew-bridge: state directory %s does not exist\n", dir)
		return bridge.ExitUsage
	}

	// The exclusion comes before the first file that the bridge writes, so no
	// bridge file is ever eligible for staging in an enclosing Git worktree.
	exclusion, err := gitexclude.Ensure(dir)
	if err != nil {
		fmt.Fprintf(stderr, "sandcrew-bridge: state directory Git exclusion: %v\n", err)
		return bridge.ExitUsage
	}

	// bridge.log and stderr carry the same structured JSON records without
	// ANSI color: they are machine-read. The records also go through the
	// OpenTelemetry log bridge (internal/logging).
	logWriter := stderr
	if file, err := logfile.Open(filepath.Join(dir, "bridge.log"), logfile.MaxSize); err != nil {
		fmt.Fprintf(stderr, "sandcrew-bridge: bridge.log: %v\n", err)
	} else {
		defer file.Close()
		logWriter = logWriters{stderr: stderr, file: file}
	}
	logger, shutdownLogs := logging.New(logWriter, slog.LevelInfo)
	defer shutdownLogs()
	logger = logger.With(
		"bridge_version", version.String(),
		"protocol_version", fmt.Sprintf("%d.%d", bridge.ProtocolMajor, bridge.ProtocolMinor),
	)
	logger.Info("state directory is excluded from Git", "git_exclusion", string(exclusion))

	target, ok := pins.TargetFor(runtime.GOOS, runtime.GOARCH)
	if !ok {
		logger.Error("unsupported release target", "goos", runtime.GOOS, "goarch", runtime.GOARCH)
	}

	config := bridge.Config{
		StateDir:      dir,
		Stdout:        stdout,
		Logger:        logger,
		BridgeVersion: version.String(),
		GuestOS:       guestOS(runtime.GOOS),
		Target:        target,
	}
	for _, apply := range configure {
		apply(&config)
	}
	code := bridge.Run(ctx, config)
	logger.Info("bridge exiting", "exit_code", int(code))
	return code
}

// ignoreBrokenPipe keeps a closed stdout or stderr reader from killing the
// process: Go raises SIGPIPE, which ends it, when a write to fd 1 or 2 hits a
// closed pipe. With the signal ignored, such a write returns EPIPE instead.
// syscall.SIGPIPE exists on Windows too, where the call has no effect.
func ignoreBrokenPipe() {
	signal.Ignore(syscall.SIGPIPE)
}

// usageError writes the usage text for invalid arguments and returns their
// exit code. A closed stderr reader must not change that code, so SIGPIPE is
// ignored before the write.
func usageError(stderr io.Writer) bridge.ExitCode {
	ignoreBrokenPipe()
	fmt.Fprint(stderr, usage)
	return bridge.ExitUsage
}

// logWriters attempts both writes so a failure in one sink cannot skip the other.
type logWriters struct {
	stderr io.Writer
	file   io.Writer
}

func (w logWriters) Write(p []byte) (int, error) {
	stderrN, stderrErr := w.stderr.Write(p)
	fileN, fileErr := w.file.Write(p)
	n := min(stderrN, fileN)
	err := errors.Join(stderrErr, fileErr)
	if n < len(p) && err == nil {
		err = io.ErrShortWrite
	}
	return n, err
}

func guestOS(goos string) sandcrewv1.GuestOs {
	switch goos {
	case "linux":
		return sandcrewv1.GuestOs_GUEST_OS_LINUX
	case "darwin":
		return sandcrewv1.GuestOs_GUEST_OS_MACOS
	case "windows":
		return sandcrewv1.GuestOs_GUEST_OS_WINDOWS
	default:
		return sandcrewv1.GuestOs_GUEST_OS_UNSPECIFIED
	}
}
