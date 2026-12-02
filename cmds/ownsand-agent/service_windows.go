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
	"time"

	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/service"
)

// runService runs under the Windows service control manager when started
// as a service, and interactively otherwise.
func runService(cfg config.Config) int {
	isService, err := svc.IsWindowsService()
	if err != nil || !isService {
		return runInteractive(cfg)
	}
	return runUnderServiceManager(cfg, nil, svc.Run, writeStartupEvent, runUnmigratedService)
}

type unmigratedServiceInstaller struct{}

func (unmigratedServiceInstaller) Install(string) error {
	return errors.New("stop the service and run ownsand-agent service migrate before installing updates")
}

func runUnmigratedService(ctx context.Context, cfg config.Config, _ *os.File) (int, bool) {
	return runAgentWithInstaller(ctx, cfg, unmigratedServiceInstaller{})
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
// error and not after a stop request, a missing enrollment or a removal.
func (h *handler) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	type outcome struct {
		code    int
		updated bool
	}
	done := make(chan outcome, 1)
	go func() {
		code, updated := h.run(ctx, h.cfg)
		done <- outcome{code, updated}
	}()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case o := <-done:
			cancel()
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
