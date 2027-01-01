// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/service"
)

// The launcher starts the payload as an interactive child. A service
// registered directly with run has no recovery launcher for self-updates.
func runService(cfg config.Config) int {
	isService, err := svc.IsWindowsService()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ownsand-agent: detect Windows service:", err)
		return exitError
	}
	if !isService {
		return runInteractive(cfg)
	}
	const message = "the Windows service requires the recovery launcher"
	return runUnderServiceManager(cfg, &usageError{cause: errors.New(message), diagnostic: message}, svc.Run, writeStartupEvent, nil)
}

// runConfigError ends `run` when its configuration or command line does not
// parse (cfgErr can be a usageError). Under the
// service control manager the process still connects to the manager and
// reports the usage exit code as a service-specific error, like every other
// nonzero exit of run: a service process that exits before it connects is
// reported only as a start timeout (error 1053, event 7009), its error text
// is lost because a service has no standard error, and the failure actions
// do not apply.
func runConfigError(cfgErr error, explicitStateDir string, stderr io.Writer) int {
	isService, err := svc.IsWindowsService()
	if err != nil || !isService {
		printConfigError(stderr, cfgErr)
		return exitUsage
	}
	return runServiceConfigError(cfgErr, explicitStateDir, svc.Run, writeStartupEvent)
}

func runServiceConfigError(cfgErr error, explicitStateDir string, dispatch func(string, svc.Handler) error, reportStartupError func(string) error) int {
	stateDir := configErrorStateDir(explicitStateDir, os.LookupEnv)
	return runUnderServiceManager(config.Config{StateDir: stateDir}, cfgErr, dispatch, reportStartupError, nil)
}

// configErrorStateDir resolves the directory of the startup diagnostic with
// the rule of config.FromEnv: a value that is not blank is used as it is,
// without trimming, so that the diagnostic lands in the directory that a valid
// configuration would use.
func configErrorStateDir(explicitStateDir string, lookup config.Lookup) string {
	if strings.TrimSpace(explicitStateDir) != "" {
		return explicitStateDir
	}
	if v, ok := lookup(config.EnvStateDir); ok && strings.TrimSpace(v) != "" {
		return v
	}
	return config.DefaultStateDir()
}

// prepareServiceLog opens the service log in the state directory. Tests
// replace it to hold or fail the setup; nothing else changes it.
var prepareServiceLog = setupServiceLog

func runUnderServiceManager(cfg config.Config, cfgErr error, dispatch func(string, svc.Handler) error, reportStartupError func(string) error, runAgent func(context.Context, config.Config, *os.File) (int, bool)) int {
	return runUnderServiceManagerWithReadiness(cfg, cfgErr, dispatch, reportStartupError, runAgent, false)
}

type serviceReadyKey struct{}

// signalServiceReady tells handler.Execute that the run function is ready, so
// that the service reports Running. Calling it again, or with a context that
// has no handler, does nothing.
func signalServiceReady(ctx context.Context) {
	if ready, ok := ctx.Value(serviceReadyKey{}).(func()); ok {
		ready()
	}
}

// runUnderServiceManagerWithReadiness is runUnderServiceManager. When
// runAgentSignalsReady is true, runAgent calls signalServiceReady itself once
// it is ready (the launcher, after it created the job-bound payload process),
// and a failure before that ends the service without Running. Otherwise the
// service is ready as soon as the run function starts, before the log setup.
func runUnderServiceManagerWithReadiness(cfg config.Config, cfgErr error, dispatch func(string, svc.Handler) error, reportStartupError func(string) error, runAgent func(context.Context, config.Config, *os.File) (int, bool), runAgentSignalsReady bool) int {
	// A Windows service has no standard error; the agent writes its JSON
	// log to agent.log in the state directory. The file is opened with
	// delete sharing (see openServiceLog) so that a device removal can delete
	// it while the service runs. Preparing the directory and opening the file
	// can block, for example on a network path, so the setup runs in the run
	// function: the service control manager is connected first (svc.Run) and
	// the handler has reported StartPending, and a slow setup does not end in
	// a start timeout (error 1053). The log stays open until the dispatcher
	// returns, so that the handler logs the final exit status to it.
	var logFile *os.File
	prevStderr := os.Stderr
	defer func() {
		// Execute returns after run returns, so run no longer touches these.
		if logFile != nil {
			os.Stderr = prevStderr
			_ = logFile.Close()
		}
	}()
	run := func(ctx context.Context, cfg config.Config) (int, bool) {
		if cfgErr != nil || !runAgentSignalsReady {
			signalServiceReady(ctx)
		}
		file, logFailure := prepareServiceLog(cfg.StateDir)
		if file != nil {
			logFile = file
			os.Stderr = file
		}
		if logFailure != "" {
			message := logFailure
			if cfgErr != nil {
				message += ". " + redactedConfigError(cfgErr)
			}
			// Reporting is best effort. SCM still receives the agent's exit status.
			_ = reportStartupError(message)
		} else if cfgErr != nil {
			slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("component", "ownsand-agent").Error("invalid configuration", "error", redactedConfigError(cfgErr))
		}
		if cfgErr != nil {
			return exitUsage, false
		}
		return runAgent(ctx, cfg, logFile)
	}
	h := &handler{cfg: cfg, run: run}
	if err := dispatch(service.Name, h); err != nil {
		return exitError
	}
	return h.code
}

const (
	// startPendingInterval is how often a service that is not ready yet
	// advances its StartPending checkpoint; startPendingWaitHint is the time, in milliseconds,
	// that the service control manager waits for the next one. Tests shorten
	// the interval.
	startPendingWaitHint uint32 = 30000 // milliseconds
)

var startPendingInterval = 10 * time.Second

type handler struct {
	cfg config.Config
	// run runs the agent; tests replace it.
	run func(context.Context, config.Config) (int, bool)
	// code is the public exit code of `run`, unchanged by the status that
	// the handler reports to the service control manager.
	code int
}

// Execute runs the agent as a service. It reports the exit status that
// service.WindowsExitStatus derives from the outcome, so that the failure
// actions of the service restart the agent after an installed update or an
// error and not after a stop request, a missing enrollment or a removal. A
// stop or shutdown request that is already pending when the agent ends wins
// over its outcome: the service reports success, so that the failure actions
// do not restart a service that the operator or the system stopped.
func (h *handler) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	// The service stays StartPending, with an advancing checkpoint so that a
	// slow preparation does not end in a start timeout (error 1053), until the
	// run function signals readiness. A pending service accepts no controls
	// (the service control manager does not deliver them), but a request that
	// still arrives during preparation cancels the context, so that no payload
	// starts.
	status <- svc.Status{State: svc.StartPending, WaitHint: startPendingWaitHint}
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	var readyOnce sync.Once
	ctx = context.WithValue(ctx, serviceReadyKey{}, func() { readyOnce.Do(func() { close(ready) }) })
	type outcome struct {
		code    int
		updated bool
	}
	done := make(chan outcome, 1)
	go func() {
		code, updated := h.run(ctx, h.cfg)
		done <- outcome{code, updated}
	}()
	readyCh := ready
	tick := time.NewTicker(startPendingInterval)
	defer tick.Stop()
	checkpoint := uint32(0)
	for {
		select {
		case <-readyCh:
			readyCh = nil
			tick.Stop()
			status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
		case <-tick.C:
			checkpoint++
			status <- svc.Status{State: svc.StartPending, CheckPoint: checkpoint, WaitHint: startPendingWaitHint}
		case o := <-done:
			cancel()
			// Go picks a ready case at random, so a stop request that
			// arrived together with the agent outcome may not have been
			// received yet. Take it before mapping the outcome to the
			// service status, or a failure or an installed update would
			// report a restart status for an accepted stop.
			if takePendingStop(requests, status) {
				status <- svc.Status{State: svc.StopPending}
				return h.finish(o.code, o.updated, true)
			}
			return h.finish(o.code, o.updated, false)
		case r := <-requests:
			switch r.Cmd {
			case svc.Interrogate:
				status <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				cancel()
				o := <-done
				return h.finish(o.code, o.updated, true)
			}
		}
	}
}

// takePendingStop receives the control requests that are already queued,
// without blocking, and reports whether one of them is a stop or shutdown
// request. It echoes the status for an interrogate request, as the Execute
// loop does, and ignores other requests.
func takePendingStop(requests <-chan svc.ChangeRequest, status chan<- svc.Status) bool {
	for {
		select {
		case req := <-requests:
			switch req.Cmd {
			case svc.Interrogate:
				status <- req.CurrentStatus
			case svc.Stop, svc.Shutdown:
				return true
			}
		default:
			return false
		}
	}
}

// finish records the public exit code and returns the status for the service
// control manager.
func (h *handler) finish(code int, updated, stopRequested bool) (bool, uint32) {
	h.code = code
	serviceSpecific, exit := service.WindowsExitStatus(code, updated, stopRequested)
	slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("component", "ownsand-agent").Info("agent exits under the Windows service",
		"exit_code", code, "update_installed", updated, "stop_requested", stopRequested, "reported_exit_code", exit, "service_specific", serviceSpecific)
	return serviceSpecific, exit
}

func serviceDefinition(exe, stateDir string) (string, error) {
	dir, err := windowsLauncherDirectory()
	if err != nil {
		return "", err
	}
	return service.WindowsDefinition(exe, launcherPath(dir), serviceEnv(stateDir))
}

// setServiceEnvironment writes the REG_MULTI_SZ Environment value of the
// service key: the service control manager passes it to the service process
// as its environment.
func setServiceEnvironment(entries []string) error {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, service.WindowsServiceRegistryKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringsValue(service.WindowsEnvironmentValue, entries)
}

func serviceInstall(stateDir string, stdout, stderr io.Writer) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent:", err)
		return exitError
	}
	m, err := mgr.Connect()
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent: connect to the service manager (run as administrator):", err)
		return exitError
	}
	defer m.Disconnect()
	dir, unlock, err := lockWindowsLauncher()
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent: prepare the service launcher:", err)
		return exitError
	}
	defer unlock()
	if err := prepareNewWindowsService(m, dir, exe); err != nil {
		fmt.Fprintln(stderr, "ownsand-agent: prepare the service launcher:", err)
		return exitError
	}
	s, err := m.CreateService(service.Name, launcherPath(dir), mgr.Config{DisplayName: "OwnSand device agent", StartType: mgr.StartAutomatic}, "service", "launch", "run")
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent: create service:", err)
		return exitError
	}
	defer s.Close()
	// The failure actions make the service control manager restart the agent
	// after the service-specific exit statuses of service.WindowsExitStatus.
	if err := service.InstallWindowsRecovery(
		func() error {
			return s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: service.WindowsRestartDelayMillis * time.Millisecond}}, service.WindowsFailureResetSecs)
		},
		func() error { return s.SetRecoveryActionsOnNonCrashFailures(true) },
		s.Delete,
	); err != nil {
		slog.New(slog.NewJSONHandler(stderr, nil)).With("component", "ownsand-agent").Error("service failure actions failed", "service", service.Name, "error", err.Error())
		fmt.Fprintln(stderr, "ownsand-agent:", err)
		return exitError
	}
	// A Windows service does not inherit the installing shell environment,
	// so the OWNSAND_AGENT_* variables go into the service Environment value
	// before the service can start. Only names and the count are logged:
	// values can hold secrets such as release keys.
	env := serviceEnv(stateDir)
	if err := service.InstallWindowsEnvironment(env, setServiceEnvironment, s.Delete); err != nil {
		slog.New(slog.NewJSONHandler(stderr, nil)).With("component", "ownsand-agent").Error("service environment write failed", "service", service.Name, "variable_count", len(env), "variables", environmentNames(env), "error", err.Error())
		fmt.Fprintln(stderr, "ownsand-agent:", err)
		return exitError
	}
	if len(env) > 0 {
		slog.New(slog.NewJSONHandler(stderr, nil)).With("component", "ownsand-agent").Info("service environment written", "service", service.Name, "variable_count", len(env), "variables", environmentNames(env))
	}
	fmt.Fprintf(stdout, "Installed the %s service. Start it with:\n  sc.exe start %s\n", service.Name, service.Name)
	return exitOK
}
