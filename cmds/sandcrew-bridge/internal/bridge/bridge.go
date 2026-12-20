// SPDX-License-Identifier: Apache-2.0

// Package bridge runs one SandCrew session in the guest: it starts the
// pinned vendor agent, speaks ACP with it, applies the inputs of the inbox
// directory and writes normalized events to the guest event log and stdout.
// The owning contract is docs/cmds-sandcrew-bridge-foundation.md.
package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/acp"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/credwatch"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/inbox"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/install"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/normalize"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/pins"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/vendor"
	"github.com/delinoio/mono/go/uuidv7"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// Protocol version of the bridge event and input schema. The protos
// contract owns the major and minor rules.
const (
	ProtocolMajor = 1
	ProtocolMinor = 0
)

// ExitCode is the exit code of the bridge process.
type ExitCode int

// Exit codes.
const (
	// ExitAgentExited: the agent ended or the bridge stopped before launch.
	ExitAgentExited ExitCode = 0
	// ExitUsage: invalid arguments or an unusable state directory.
	ExitUsage ExitCode = 1
	// ExitStartFailed: the start failed before the first IDLE.
	ExitStartFailed ExitCode = 2
	// ExitEventLogFailed: the event log could not be appended.
	ExitEventLogFailed ExitCode = 3
)

// File names in the state directory.
const (
	StartFileName  = "start.json"
	InboxDirName   = "inbox"
	EventsFileName = "events.jsonl"
	AgentsDirName  = "agents"
)

// Timeouts of agent calls.
const (
	startTimeout = 5 * time.Minute
	callTimeout  = time.Minute
	stopTimeout  = 15 * time.Second
	// credentialFlushTimeout bounds the stop of the credential watcher and
	// its final check before agent_exited.
	credentialFlushTimeout = 2 * time.Second
)

// Launch describes the agent process to start.
type Launch struct {
	Name         string
	Args         []string
	Dir          string
	Env          []string
	AuthMethodID string
	Handler      agent.Handler
	Logger       *slog.Logger
	ClientInfo   acp.Implementation
	Stderr       io.Writer
}

// Config configures Run.
type Config struct {
	// StateDir is `<workspace>/.sandcrew`.
	StateDir string
	// Workspace is the working directory of the agent. Defaults to the
	// parent of StateDir.
	Workspace string
	// Environ is the bridge environment. Defaults to os.Environ.
	Environ []string
	Stdout  io.Writer
	// AgentStderr receives the stderr of the agent process. Defaults to
	// io.Discard, because it can contain agent output.
	AgentStderr io.Writer
	Logger      *slog.Logger
	// BridgeVersion is the version of this bridge build.
	BridgeVersion string
	GuestOS       sandcrewv1.GuestOs
	Target        pins.Target
	Pins          *pins.Pins
	// Install installs the agent components. Defaults to an
	// install.Installer in `<state>/agents`.
	Install func(ctx context.Context, vendor sandcrewv1.AgentVendor) (install.Result, error)
	// StartAgent starts the agent process. Defaults to a child process
	// with the ACP implementation.
	StartAgent func(ctx context.Context, launch Launch) (agent.Agent, error)
	// PollInterval is the inbox poll interval when file system
	// notifications are not available. Defaults to inbox.PollInterval.
	PollInterval time.Duration
	// FallbackPollInterval is the inbox poll interval while file system
	// notifications work. Defaults to inbox.FallbackPollInterval.
	FallbackPollInterval time.Duration
	// NotifyInbox starts the inbox file system notifications. Defaults to
	// the Notify method of the inbox. Tests replace it to run the bridge
	// without notifications.
	NotifyInbox func(*inbox.Inbox) (*inbox.Notifier, error)
	// CredentialInterval is the credential file check interval. Defaults
	// to credwatch.Interval.
	CredentialInterval time.Duration
	// Now returns the event time. Defaults to time.Now.
	Now func() time.Time
	// NewID returns a new UUID v7 for permission requests. Defaults to
	// uuidv7.NewString.
	NewID func() string
	// StopTimer starts the timer that bounds the wait for the adapter exit
	// after a stop request. Defaults to time.After. Tests replace it to run
	// the wait on virtual time.
	StopTimer func(d time.Duration) <-chan time.Time
	// OpenEventLog opens the event log file for appending. Defaults to the
	// eventlog default (tests inject failures).
	OpenEventLog func(path string) (eventlog.File, error)
}

func (c *Config) defaults() error {
	if c.Logger == nil {
		c.Logger = slog.New(slog.DiscardHandler)
	}
	if c.StateDir == "" {
		return errors.New("bridge: no state directory")
	}
	if c.Workspace == "" {
		c.Workspace = filepath.Dir(c.StateDir)
	}
	if c.Environ == nil {
		c.Environ = os.Environ()
	}
	if c.Stdout == nil {
		c.Stdout = os.Stdout
	}
	if c.AgentStderr == nil {
		c.AgentStderr = io.Discard
	}
	if c.Pins == nil {
		p, err := pins.Load()
		if err != nil {
			return err
		}
		c.Pins = p
	}
	if c.Install == nil {
		environ := c.Environ
		installer := &install.Installer{
			AgentsDir: filepath.Join(c.StateDir, AgentsDirName),
			Target:    c.Target,
			Pins:      c.Pins,
			Logger:    c.Logger,
			Environ:   func() []string { return vendor.FilterEnv(environ) },
		}
		c.Install = installer.Install
	}
	if c.StartAgent == nil {
		c.StartAgent = startProcessAgent
	}
	if c.PollInterval == 0 {
		c.PollInterval = inbox.PollInterval
	}
	if c.FallbackPollInterval == 0 {
		c.FallbackPollInterval = inbox.FallbackPollInterval
	}
	if c.CredentialInterval == 0 {
		c.CredentialInterval = credwatch.Interval
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.StopTimer == nil {
		c.StopTimer = time.After
	}
	if c.NewID == nil {
		c.NewID = func() string {
			id, err := uuidv7.NewString()
			if err != nil {
				panic(err)
			}
			return id
		}
	}
	return nil
}

func startProcessAgent(ctx context.Context, launch Launch) (agent.Agent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	process, err := agent.ExecProcess(launch.Name, launch.Args, launch.Dir, launch.Env, launch.Stderr)
	if err != nil {
		return nil, err
	}
	return agent.NewACPAgent(process, agent.ACPOptions{
		Handler:      launch.Handler,
		Logger:       launch.Logger,
		ClientInfo:   launch.ClientInfo,
		AuthMethodID: launch.AuthMethodID,
	}), nil
}

// pendingPermission is an ASK-mode permission request that waits for an
// answer.
type pendingPermission struct {
	options []acp.PermissionOption
	answer  chan acp.PermissionOutcome
}

type turnResult struct {
	stopReason string
	err        error
}

// Bridge is the state of one bridge process.
type Bridge struct {
	cfg    Config
	logger *slog.Logger
	log    *eventlog.Log
	inbox  *inbox.Inbox
	spec   vendor.Spec
	start  *sandcrewv1.BridgeStartConfig
	// agent is published once by startAgent. agentMu guards it together with
	// the fatal-close snapshot in emit, so a stop request is never lost
	// between adapter construction and publication. Adapter calls stay
	// outside the lock.
	agentMu sync.Mutex
	agent   agent.Agent
	// stopOnce makes the Stop call to the adapter happen exactly once across
	// the fatal path, the start path and the shutdown path.
	stopOnce sync.Once
	// stopWaitOnce and stopWaited memoize the first stop-and-wait of the
	// run, so the stop budget (stopTimeout) is spent once: a later
	// stopAndWait reuses the result instead of waiting again.
	stopWaitOnce sync.Once
	stopWaited   bool

	// credMu guards the credential watch that watchCredential started, so
	// the exit path can stop it and run a final check.
	credMu      sync.Mutex
	credWatch   *credwatch.Watcher
	credStop    context.CancelFunc
	credStopped chan struct{}

	ctx      context.Context
	turnDone chan turnResult
	fatal    chan struct{}
	failOnce sync.Once
	inputMu  sync.Mutex // orders input acceptance and protocol errors

	mu         sync.Mutex
	activity   sandcrewv1.AgentActivity
	turnActive bool
	// turnSeq numbers the turns. It is the value of the active turn while
	// turnActive is true and stays at the last turn after it ended.
	turnSeq uint64
	// canceledTurn is the turn that cancel_turn canceled. The turn stays
	// active until the session/prompt response arrives, so a permission request
	// that the agent sent before the cancel but whose handler runs after it must
	// settle as cancelled. It is zero until a cancel, and no turn has number zero.
	canceledTurn uint64
	// promptSent is closed when the session/prompt of the active turn is
	// written, so cancel_turn sends session/cancel after it.
	promptSent        chan struct{}
	queue             []string
	pending           map[string]*pendingPermission
	permissionMode    sandcrewv1.PermissionMode
	currentModeID     string
	availableModes    []acp.SessionMode
	sessionModeUpdate acp.Sequence
	modeFromConfig    bool
	configOptions     []normalize.ConfigOption
	configSequence    acp.Sequence
	configReady       bool
}

// Run runs the bridge until the agent ends, the start fails or the event
// log fails, and returns the exit code. Canceling ctx stops the agent.
func Run(ctx context.Context, cfg Config) ExitCode {
	if err := cfg.defaults(); err != nil {
		cfg.Logger.Error("bridge configuration failed", "error", err)
		return ExitUsage
	}
	b := &Bridge{
		cfg:      cfg,
		logger:   cfg.Logger,
		turnDone: make(chan turnResult, 1),
		fatal:    make(chan struct{}),
		pending:  make(map[string]*pendingPermission),
	}
	return b.run(ctx)
}

func (b *Bridge) run(ctx context.Context) ExitCode {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b.ctx = ctx

	log, err := eventlog.Open(filepath.Join(b.cfg.StateDir, EventsFileName), eventlog.Options{
		Stdout:   b.cfg.Stdout,
		Context:  ctx,
		Logger:   b.logger,
		Now:      b.cfg.Now,
		OpenFile: b.cfg.OpenEventLog,
	})
	if err != nil {
		b.logger.Error("event log open failed", "error", err)
		return ExitEventLogFailed
	}
	b.log = log
	defer log.Close()
	go log.RunSyncer(ctx)

	start, startErr := b.readStart()
	b.start = start
	pinned, _ := b.cfg.Pins.Vendor(start.GetVendor())
	b.logger = b.logger.With("session_id", start.GetSessionId(), "vendor", start.GetVendor().String(), "agent_version", pinned.Agent.Version)
	if !b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_Hello{Hello: &sandcrewv1.BridgeHello{
		BridgeVersion:   b.cfg.BridgeVersion,
		ProtocolVersion: &sandcrewv1.ProtocolVersion{Major: ProtocolMajor, Minor: ProtocolMinor},
		Vendor:          start.GetVendor(),
		AgentVersion:    pinned.Agent.Version,
		AdapterVersion:  pinned.Adapter.Version,
		GuestOs:         b.cfg.GuestOS,
	}}}) {
		return ExitEventLogFailed
	}
	b.mu.Lock()
	b.setActivityLocked(sandcrewv1.AgentActivity_AGENT_ACTIVITY_STARTING)
	b.mu.Unlock()
	if b.failed() {
		return ExitEventLogFailed
	}

	code, ok := b.startAgent(ctx, startErr)
	// Every return after the agent started, also with a start failure or
	// an event log failure, waits for the stop of the agent process group:
	// main exits right after Run, which would end the SIGKILL escalation.
	defer b.stopAndWait()
	if !ok {
		return code
	}

	if b.inbox, err = inbox.New(filepath.Join(b.cfg.StateDir, InboxDirName)); err != nil {
		b.logger.Error("inbox unusable", "error", err)
		if !b.emitError(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED, "the inbox directory cannot be created") {
			return ExitEventLogFailed
		}
		return ExitStartFailed
	}
	b.mu.Lock()
	b.setActivityLocked(sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	b.mu.Unlock()
	b.logger.Info("agent session ready")
	return b.loop(ctx)
}

// startAgent runs the start sequence up to the first IDLE. It writes the
// failure or agent exit event when applicable and returns false with the exit code.
func (b *Bridge) startAgent(ctx context.Context, startErr error) (ExitCode, bool) {
	fail := func(kind sandcrewv1.BridgeErrorKind, message string) (ExitCode, bool) {
		b.logger.Error("start failed", "error_kind", kind.String(), "error", message)
		if !b.emitError(kind, message) {
			return ExitEventLogFailed, false
		}
		return ExitStartFailed, false
	}
	if startErr != nil {
		return fail(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED, startErr.Error())
	}
	spec, ok := vendor.Lookup(b.start.GetVendor())
	if !ok {
		return fail(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED, fmt.Sprintf("vendor %s is not supported", b.start.GetVendor()))
	}
	b.spec = spec
	credential := vendor.Credential{Kind: b.start.GetCredentialKind(), Value: envValue(b.cfg.Environ, vendor.EnvVendorCredential)}
	if _, err := os.Stat(vendor.CodexAuthFile(b.cfg.StateDir)); err == nil {
		credential.CodexAuthFileExists = true
	}
	launch, err := spec.Prepare(b.cfg.Environ, credential, b.cfg.StateDir)
	if err != nil {
		return fail(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_MISSING, err.Error())
	}

	// The credential baseline is read before the agent starts, so a
	// refresh during initialize or session/new is a change.
	var credWatcher *credwatch.Watcher
	var credWatchErr error
	if launch.CredentialFile != "" {
		credWatcher, credWatchErr = credwatch.New(launch.CredentialFile, b.cfg.CredentialInterval)
	}

	installed, err := b.cfg.Install(ctx, b.start.GetVendor())
	if ctx.Err() != nil {
		return b.stopAndReportExit(), false
	}
	if err != nil {
		kind := sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED
		if installErr, ok := install.IsError(err); ok {
			kind = installErr.Kind
		}
		return fail(kind, err.Error())
	}

	a, err := b.cfg.StartAgent(ctx, Launch{
		Name:         installed.RuntimePath,
		Args:         []string{installed.AdapterEntry},
		Dir:          b.cfg.Workspace,
		Env:          launch.Env,
		AuthMethodID: launch.AuthMethodID,
		Handler:      b,
		Logger:       b.logger,
		ClientInfo:   acp.Implementation{Name: "sandcrew-bridge", Title: "SandCrew", Version: b.cfg.BridgeVersion},
		Stderr:       b.cfg.AgentStderr,
	})
	if err != nil {
		if stopErr := ctx.Err(); stopErr != nil && errors.Is(err, stopErr) {
			return b.stopAndReportExit(), false
		}
		return fail(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED, fmt.Sprintf("the agent process did not start: %v", err))
	}
	// Publish the adapter and snapshot the fatal state under one lock: when
	// the event log failed while the adapter was being constructed, emit saw
	// no agent to stop, so this path stops it and never calls Start.
	b.agentMu.Lock()
	b.agent = a
	fatal := b.failed()
	b.agentMu.Unlock()
	if fatal {
		// The deferred stopAndWait of run reuses this wait.
		b.stopAndWait()
		return ExitEventLogFailed, false
	}
	startCtx, cancel := context.WithTimeout(ctx, startTimeout)
	info, err := a.Start(startCtx, b.cfg.Workspace)
	cancel()
	if err != nil {
		if errors.Is(err, context.Canceled) && ctx.Err() == context.Canceled {
			return b.stopAndReportExit(), false
		}
		return fail(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED, startErrorMessage(err))
	}
	if !b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_AgentReady{AgentReady: &sandcrewv1.AgentReady{
		AgentCapabilities:    &sandcrewv1.AgentCapabilities{LoadSession: info.LoadSession, ResumeSession: info.ResumeSession},
		AgentSessionId:       info.SessionID,
		AgentName:            info.AgentName,
		AgentReportedVersion: info.AgentVersion,
	}}}) {
		return ExitEventLogFailed, false
	}
	b.logger.Info("agent started", "runtime_preinstalled", installed.RuntimePreinstalled, "adapter_preinstalled", installed.AdapterPreinstalled, "load_session", info.LoadSession, "resume_session", info.ResumeSession)

	options, err := normalize.ConfigOptions(info.ConfigOptions)
	if err != nil {
		b.ProtocolError(err)
	}
	permissionMode := b.start.GetPermissionMode()
	if permissionMode == sandcrewv1.PermissionMode_PERMISSION_MODE_UNSPECIFIED {
		permissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	}
	b.mu.Lock()
	if info.Modes != nil {
		if b.sessionModeUpdate < info.Sequence {
			b.currentModeID = info.Modes.CurrentModeID
		}
		b.availableModes = info.Modes.AvailableModes
	}
	if err == nil && info.ConfigOptions != nil {
		b.replaceConfigOptionsLocked(options, info.Sequence, false)
	}
	b.permissionMode = permissionMode
	b.configReady = true
	b.projectConfigModeLocked()
	if b.configSequence != 0 {
		b.emitConfigOptionsLocked()
	}
	b.mu.Unlock()

	// Apply the start configuration: the permission mode first, then the
	// requested agent mode and the configuration options.
	// A bridge stop that cancels one of these calls takes the normal stop
	// path, as a stop during initialize or session/new does: it is no
	// rejection by the agent and no IDLE follows it. An adapter that ends
	// during one of these calls is a start failure, as one that ends during
	// session/new is: no IDLE follows it either.
	outcomes := []func() optionOutcome{func() optionOutcome { return b.applyPermissionMode(permissionMode, false) }}
	if modeID := b.start.GetModeId(); modeID != "" {
		outcomes = append(outcomes, func() optionOutcome { return b.applyModeID(modeID, true) })
	}
	for _, option := range b.start.GetConfigOptions() {
		outcomes = append(outcomes, func() optionOutcome {
			return b.applyConfigOption(option.GetConfigOptionId(), option.GetValueId(), true)
		})
	}
	for _, apply := range outcomes {
		switch apply() {
		case optionStopped:
			return b.stopAndReportExit(), false
		case optionAdapterLost:
			// A stop can end the adapter before its own cancellation
			// reaches the call: that stays a stop, not a start failure.
			if ctx.Err() != nil {
				return b.stopAndReportExit(), false
			}
			return fail(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED, "the agent process ended while the start configuration was applied")
		}
	}
	if launch.CredentialFile != "" {
		b.watchCredential(ctx, credWatcher, credWatchErr)
	}
	if b.failed() {
		return ExitEventLogFailed, false
	}
	return 0, true
}

func (b *Bridge) readStart() (*sandcrewv1.BridgeStartConfig, error) {
	data, err := os.ReadFile(filepath.Join(b.cfg.StateDir, StartFileName))
	if err != nil {
		return &sandcrewv1.BridgeStartConfig{}, fmt.Errorf("%s cannot be read", StartFileName)
	}
	var start sandcrewv1.BridgeStartConfig
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, &start); err != nil {
		return &sandcrewv1.BridgeStartConfig{}, fmt.Errorf("%s does not parse", StartFileName)
	}
	return &start, nil
}

func (b *Bridge) notifyInbox() (*inbox.Notifier, error) {
	if b.cfg.NotifyInbox != nil {
		return b.cfg.NotifyInbox(b.inbox)
	}
	return b.inbox.Notify()
}

func (b *Bridge) loop(ctx context.Context) ExitCode {
	// Notifications start before the first read of the inbox, so a file
	// that arrives between them is not missed.
	var notifier *inbox.Notifier
	var notified, lost <-chan struct{}
	ticker := time.NewTicker(b.cfg.PollInterval)
	defer ticker.Stop()
	defer func() {
		if notifier != nil {
			notifier.Close()
		}
	}()
	// attachFailed is true after a failed attach and until the next one
	// succeeds, so a failure that repeats on every poll logs once.
	attachFailed := false
	// attach creates the inbox directory when it is missing and starts the
	// notifications, then sets the poll interval to match: the fallback
	// interval while notifications work, the poll interval while they do
	// not. It runs only while no notifier is active, so one watcher is
	// active at most, and it runs again on each poll tick after a failure,
	// so a transient error does not end the notifications for good.
	attach := func() {
		if err := b.inbox.Ensure(); err != nil {
			if !attachFailed {
				b.logger.Error("inbox directory cannot be created; polling and retrying", "error", err, "poll_interval", b.cfg.PollInterval.String())
			}
			attachFailed = true
			ticker.Reset(b.cfg.PollInterval)
			return
		}
		n, err := b.notifyInbox()
		if err != nil {
			if !attachFailed {
				b.logger.Warn("inbox notifications are not available; polling and retrying", "error", err, "poll_interval", b.cfg.PollInterval.String())
			}
			attachFailed = true
			ticker.Reset(b.cfg.PollInterval)
			return
		}
		if attachFailed {
			b.logger.Info("inbox notifications are running again", "poll_interval", b.cfg.FallbackPollInterval.String())
		}
		attachFailed = false
		notifier, notified, lost = n, n.C(), n.Lost()
		ticker.Reset(b.cfg.FallbackPollInterval)
	}
	attach()
	b.processInbox()
	for {
		select {
		case <-b.fatal:
			return ExitEventLogFailed
		case <-ctx.Done():
			return b.stopAndReportExit()
		case <-b.currentAgent().Done():
			return b.agentExited()
		case result := <-b.turnDone:
			b.finishTurn(result, true)
		case <-notified:
			b.processInbox()
		case <-lost:
			// The platform dropped the watch (the inbox directory was
			// removed or renamed), so no notification follows. Poll at the
			// short interval until a new watch runs, and read the
			// directory now for files that arrived before the loss.
			b.logger.Warn("inbox notifications were lost; polling and restarting them", "poll_interval", b.cfg.PollInterval.String())
			notifier.Close()
			notifier, notified, lost = nil, nil, nil
			// Watch before the read, as at the start. A failure here
			// repeats on the next poll tick.
			attach()
			b.processInbox()
		case <-ticker.C:
			// Without a notifier, the last attach failed: try again before
			// the read, so a file that arrives after the watch starts is
			// not missed.
			if notifier == nil {
				attach()
			}
			b.processInbox()
		}
		if b.failed() {
			return ExitEventLogFailed
		}
	}
}

func (b *Bridge) stopAndReportExit() ExitCode {
	b.logger.Info("stopping the agent")
	if b.stopAndWait() {
		return b.agentExited()
	}
	return ExitAgentExited
}

func (b *Bridge) agentExited() ExitCode {
	// Done normally follows prompt completion. Take the result here when
	// the exit case won the select, without waiting past the drain deadline.
	select {
	case result := <-b.turnDone:
		b.finishTurn(result, false)
	default:
	}
	// A credential refresh that finished before the exit can still wait in the
	// watcher's quiet period. Report it before the log is sealed.
	b.flushCredential()
	exit := b.currentAgent().Exit()
	event := agentExitedEvent(exit)
	b.logger.Info("agent exited", "exit_code", exit.Code, "signal", exit.Signal)
	if !b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_AgentExited{AgentExited: event}}) {
		return ExitEventLogFailed
	}
	return ExitAgentExited
}

// agentExitedEvent builds the agent_exited event for an agent exit. A signal
// sets only the signal. Otherwise the event carries the exit code twice: the
// signed legacy exit_code, which wraps a code above math.MaxInt32 (the
// Windows exit code 0xC0000005 reads as -1073741819), and the unsigned
// exit_code_unsigned, which holds the full code. exit_code_unsigned stays
// unset for a negative code (the agent has no code then) and for a value that
// does not fit 32 bits.
func agentExitedEvent(exit agent.Exit) *sandcrewv1.AgentExited {
	event := &sandcrewv1.AgentExited{}
	if exit.Signal != "" {
		event.Result = &sandcrewv1.AgentExited_Signal{Signal: exit.Signal}
		return event
	}
	// The wrap of a code above math.MaxInt32 is the documented legacy value.
	event.Result = &sandcrewv1.AgentExited_ExitCode{ExitCode: int32(exit.Code)}
	if exit.Code >= 0 && uint64(exit.Code) <= math.MaxUint32 {
		unsigned := uint32(exit.Code)
		event.ExitCodeUnsigned = &unsigned
	}
	return event
}

// currentAgent returns the published adapter, or nil before publication.
func (b *Bridge) currentAgent() agent.Agent {
	b.agentMu.Lock()
	defer b.agentMu.Unlock()
	return b.agent
}

// stopAdapter stops a once, however many paths request it.
func (b *Bridge) stopAdapter(a agent.Agent) {
	b.stopOnce.Do(a.Stop)
}

func (b *Bridge) stopAgent() {
	if a := b.currentAgent(); a != nil {
		b.stopAdapter(a)
	}
}

// waitAgentDone waits until a's process ended, at most stopTimeout. It
// reports whether the agent ended. Callers go through stopAndWait, which
// runs it once.
func (b *Bridge) waitAgentDone(a agent.Agent) bool {
	select {
	case <-a.Done():
		return true
	case <-b.cfg.StopTimer(stopTimeout):
		b.logger.Warn("the agent did not stop in time")
		return false
	}
}

// stopAndWait stops the agent and waits until its process ended, at most
// stopTimeout. It reports whether the stopped agent's exit is available.
//
// The wait runs once per Run: the explicit stop of the loop or the start
// path and the deferred cleanup of run share one stopTimeout budget, so a
// hung adapter costs 15 seconds, not 30. Later calls return the first
// result, also a timeout, without a new wait. A call before the adapter is
// published does nothing and does not use up the budget.
func (b *Bridge) stopAndWait() bool {
	a := b.currentAgent()
	if a == nil {
		return false
	}
	b.stopWaitOnce.Do(func() {
		b.stopAdapter(a)
		b.stopWaited = b.waitAgentDone(a)
	})
	return b.stopWaited
}

// emit appends event to the log and stdout. It returns false and stops the
// bridge when the log failed.
func (b *Bridge) emit(event *sandcrewv1.BridgeEvent) bool {
	err := b.log.Append(event)
	if errors.Is(err, eventlog.ErrEncode) {
		// Only this event is lost; the log is intact. Record one protocol
		// error with a fixed message (the event content is agent data and is
		// never logged) and keep the session alive.
		b.logger.Warn("event could not be encoded; dropping it", "event_kind", eventKind(event))
		err = b.log.Append(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_BridgeError{BridgeError: &sandcrewv1.BridgeError{
			Kind:    sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR,
			Message: "agent event could not be encoded",
		}}})
		if err == nil {
			return true
		}
	}
	if err != nil {
		b.failOnce.Do(func() {
			b.logger.Error("event log failed; stopping", "error", err)
			// The fatal close and the agent snapshot share one lock with the
			// publication in startAgent, so exactly one of them stops the
			// adapter.
			b.agentMu.Lock()
			close(b.fatal)
			a := b.agent
			b.agentMu.Unlock()
			if a != nil {
				b.stopAdapter(a)
			}
		})
		return false
	}
	b.logger.Debug("event", "event_kind", eventKind(event), "sequence", event.GetSequence())
	return true
}

func (b *Bridge) failed() bool {
	select {
	case <-b.fatal:
		return true
	default:
		return false
	}
}

func (b *Bridge) emitError(kind sandcrewv1.BridgeErrorKind, message string) bool {
	return b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_BridgeError{BridgeError: &sandcrewv1.BridgeError{Kind: kind, Message: message}}})
}

func (b *Bridge) setActivityLocked(activity sandcrewv1.AgentActivity) {
	if b.activity == activity {
		return
	}
	b.activity = activity
	b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_SessionState{SessionState: &sandcrewv1.AgentSessionState{State: activity}}})
}

func (b *Bridge) emitModeChangedLocked() {
	b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_ModeChanged{ModeChanged: &sandcrewv1.ModeChanged{
		CurrentModeId:  b.currentModeID,
		AvailableModes: normalize.Modes(b.availableModes),
		PermissionMode: b.permissionMode,
	}}})
}

func (b *Bridge) emitConfigOptionsLocked() {
	options := make([]*sandcrewv1.ConfigOption, 0, len(b.configOptions))
	for _, option := range b.configOptions {
		options = append(options, option.Option)
	}
	b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_ConfigOptions{ConfigOptions: &sandcrewv1.ConfigOptions{Options: options}}})
}

func (b *Bridge) inputAdmissionClosed() bool {
	return b.failed() || b.currentAgent().InputClosed() || b.ctx.Err() != nil
}

// processInbox applies pending inbox files in input_id order.
func (b *Bridge) processInbox() {
	if b.inputAdmissionClosed() {
		return
	}
	items, err := b.inbox.List()
	if err != nil {
		b.logger.Warn("inbox list failed", "error", err)
		return
	}
	for _, item := range items {
		if b.inputAdmissionClosed() {
			return
		}
		if b.log.HasInput(item.InputID) {
			// A repeated write of an input that the log already holds.
			b.logger.Info("deleting a repeated input", "input_id", item.InputID)
			b.remove(item)
			continue
		}
		input, err := inbox.Read(item)
		switch {
		case err == nil:
			b.apply(input)
		case errors.Is(err, inbox.ErrMalformed):
			b.logger.Warn("malformed input", "input_id", item.InputID, "error", err)
			b.reject(item.InputID, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
		default:
			b.logger.Warn("inbox read failed; will retry", "input_id", item.InputID, "error", err)
			// Keep later files pending to preserve input_id order.
			return
		}
		if b.failed() {
			// The acceptance or rejection may be missing from the log. The
			// file stays, so the next bridge process handles the input; one
			// that the log holds is deleted there without a new effect.
			b.logger.Warn("keeping the inbox file after an event log failure", "input_id", item.InputID)
			return
		}
		// Shutdown or transport failure can prevent admission after the read.
		if !b.log.HasInput(item.InputID) {
			return
		}
		b.remove(item)
	}
}

func (b *Bridge) remove(item inbox.Item) {
	if err := inbox.Remove(item); err != nil {
		b.logger.Warn("inbox file removal failed", "input_id", item.InputID, "error", err)
	}
}

func (b *Bridge) accept(id string) bool {
	b.inputMu.Lock()
	defer b.inputMu.Unlock()
	if b.inputAdmissionClosed() {
		return false
	}
	if !b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_InputAccepted{InputAccepted: &sandcrewv1.InputAccepted{InputId: id}}}) {
		return false
	}
	b.logger.Info("input accepted", "input_id", id)
	return true
}

func (b *Bridge) reject(id string, reason sandcrewv1.InputRejectionReason) {
	b.inputMu.Lock()
	defer b.inputMu.Unlock()
	if b.inputAdmissionClosed() {
		return
	}
	if b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_InputRejected{InputRejected: &sandcrewv1.InputRejected{InputId: id, Reason: reason}}}) {
		b.logger.Info("input rejected", "input_id", id, "reason", reason.String())
	}
}

// apply validates one input, writes input_accepted or input_rejected and
// then applies the accepted input. The acceptance is logged before the
// effect, so a restarted bridge never applies an input twice.
func (b *Bridge) apply(input *sandcrewv1.BridgeInput) {
	id := input.GetInputId()
	malformed := sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED
	switch in := input.GetInput().(type) {
	case *sandcrewv1.BridgeInput_Prompt:
		if in.Prompt.GetText() == "" {
			b.reject(id, malformed)
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if !b.accept(id) {
			return
		}
		if b.turnActive {
			b.queue = append(b.queue, in.Prompt.GetText())
			return
		}
		b.startTurnLocked(in.Prompt.GetText())
	case *sandcrewv1.BridgeInput_PermissionAnswer:
		answer := in.PermissionAnswer
		if answer.GetPermissionRequestId() == "" || answer.GetOptionId() == "" {
			b.reject(id, malformed)
			return
		}
		b.answerPermission(id, answer)
	case *sandcrewv1.BridgeInput_CancelTurn:
		b.cancelTurn(id)
	case *sandcrewv1.BridgeInput_SetMode:
		switch target := in.SetMode.GetTarget().(type) {
		case *sandcrewv1.SetModeInput_ModeId:
			if target.ModeId == "" {
				b.reject(id, malformed)
				return
			}
			if b.accept(id) {
				b.applyModeID(target.ModeId, false)
			}
		case *sandcrewv1.SetModeInput_PermissionMode:
			if target.PermissionMode != sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE && target.PermissionMode != sandcrewv1.PermissionMode_PERMISSION_MODE_ASK {
				b.reject(id, malformed)
				return
			}
			if b.accept(id) {
				b.applyPermissionMode(target.PermissionMode, true)
			}
		default:
			b.reject(id, malformed)
		}
	case *sandcrewv1.BridgeInput_SetConfigOption:
		option := in.SetConfigOption
		if option.GetConfigOptionId() == "" || option.GetValueId() == "" {
			b.reject(id, malformed)
			return
		}
		if b.accept(id) {
			b.applyConfigOption(option.GetConfigOptionId(), option.GetValueId(), false)
		}
	default:
		// An input case of a later protocol version.
		b.reject(id, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNSUPPORTED)
	}
}

func (b *Bridge) startTurnLocked(text string) {
	b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_UserMessageChunk{UserMessageChunk: &sandcrewv1.ContentChunk{
		Content: &sandcrewv1.ContentBlock{Block: &sandcrewv1.ContentBlock_Text{Text: text}},
	}}})
	b.turnActive = true
	b.turnSeq++
	sent := make(chan struct{})
	b.promptSent = sent
	b.setActivityLocked(sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	// Stopping the agent closes the ACP connection after it drains stdout.
	// Keep the prompt alive through that drain when the bridge is canceled.
	b.currentAgent().Prompt(context.WithoutCancel(b.ctx), text, func() { close(sent) }, func(stopReason string, err error) {
		b.turnDone <- turnResult{stopReason: stopReason, err: err}
	})
}

func (b *Bridge) finishTurn(result turnResult, allowFollowUp bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	stopReason := normalize.StopReason(result.stopReason)
	if result.err != nil && !errors.Is(result.err, acp.ErrClosed) && !errors.Is(result.err, context.Canceled) {
		b.logger.Warn("session/prompt failed", "error_kind", "ACP_PROTOCOL_ERROR", "error", rpcSummary(result.err))
		b.emitError(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR, "session/prompt failed: "+rpcSummary(result.err))
	}
	// A request that is still pending belongs to the ending turn.
	b.cancelPendingLocked()
	b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_TurnEnded{TurnEnded: &sandcrewv1.TurnEnded{StopReason: stopReason}}})
	b.logger.Info("turn ended", "stop_reason", stopReason.String())
	b.turnActive = false
	if !allowFollowUp || b.ctx.Err() != nil || b.currentAgent().InputClosed() {
		return
	}
	if len(b.queue) > 0 {
		next := b.queue[0]
		b.queue = b.queue[1:]
		b.startTurnLocked(next)
		return
	}
	b.setActivityLocked(sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
}

func (b *Bridge) answerPermission(id string, answer *sandcrewv1.PermissionAnswerInput) {
	b.mu.Lock()
	defer b.mu.Unlock()
	pending, ok := b.pending[answer.GetPermissionRequestId()]
	if !ok {
		b.reject(id, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNKNOWN_PERMISSION_REQUEST)
		return
	}
	if !slices.ContainsFunc(pending.options, func(o acp.PermissionOption) bool { return o.OptionID == answer.GetOptionId() }) {
		b.reject(id, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNKNOWN_OPTION)
		return
	}
	if !b.accept(id) {
		return
	}
	b.resolveLocked(answer.GetPermissionRequestId(), acp.PermissionOutcome{Outcome: acp.OutcomeSelected, OptionID: answer.GetOptionId()}, false)
}

func (b *Bridge) cancelTurn(id string) {
	b.mu.Lock()
	if !b.turnActive {
		b.mu.Unlock()
		b.reject(id, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_NO_ACTIVE_TURN)
		return
	}
	if !b.accept(id) {
		b.mu.Unlock()
		return
	}
	b.queue = nil
	b.canceledTurn = b.turnSeq
	b.cancelPendingLocked()
	sent := b.promptSent
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(b.ctx, callTimeout)
	defer cancel()
	// The prompt of this turn may still wait for its goroutine; the agent
	// must see session/cancel after session/prompt.
	select {
	case <-sent:
	case <-ctx.Done():
		b.logger.Warn("session/prompt was not sent before the cancel", "error", ctx.Err())
		return
	}
	if err := b.currentAgent().Cancel(ctx); err != nil {
		b.logger.Warn("session/cancel failed", "error", err)
	}
}

// cancelPendingLocked answers every pending permission request with the
// outcome cancelled.
func (b *Bridge) cancelPendingLocked() {
	ids := make([]string, 0, len(b.pending))
	for requestID := range b.pending {
		ids = append(ids, requestID)
	}
	slices.Sort(ids)
	for _, requestID := range ids {
		b.resolveLocked(requestID, acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}, false)
	}
}

// resolveLocked answers a pending permission request and writes its
// permission_response.
func (b *Bridge) resolveLocked(requestID string, outcome acp.PermissionOutcome, autoApproved bool) {
	pending, ok := b.pending[requestID]
	if !ok {
		return
	}
	delete(b.pending, requestID)
	b.emit(permissionResponse(requestID, outcome, autoApproved))
	pending.answer <- outcome
	if len(b.pending) == 0 && b.activity == sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION {
		b.setActivityLocked(sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	}
}

func permissionResponse(requestID string, outcome acp.PermissionOutcome, autoApproved bool) *sandcrewv1.BridgeEvent {
	response := &sandcrewv1.PermissionResponse{PermissionRequestId: requestID, AutoApproved: autoApproved}
	if outcome.Outcome == acp.OutcomeSelected {
		response.Outcome = sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_SELECTED
		response.OptionId = outcome.OptionID
	} else {
		response.Outcome = sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_CANCELLED
	}
	return &sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_PermissionResponse{PermissionResponse: response}}
}

// allowOption returns the first ALLOW_ONCE option, otherwise the first
// ALLOW_ALWAYS option.
func allowOption(options []acp.PermissionOption) (string, bool) {
	for _, kind := range []string{acp.PermissionAllowOnce, acp.PermissionAllowAlways} {
		for _, option := range options {
			if option.Kind == kind {
				return option.OptionID, true
			}
		}
	}
	return "", false
}

// modeOffered reports whether the agent offers mode id, as a session mode
// or as a value of a configuration option of category MODE.
func (b *Bridge) modeOfferedLocked(id string) bool {
	if slices.ContainsFunc(b.availableModes, func(m acp.SessionMode) bool { return m.ID == id }) {
		return true
	}
	if option, ok := b.modeConfigOptionLocked(); ok {
		return slices.ContainsFunc(option.Option.GetValues(), func(v *sandcrewv1.ConfigOptionValue) bool { return v.GetValueId() == id })
	}
	return false
}

func (b *Bridge) modeConfigOptionLocked() (normalize.ConfigOption, bool) {
	for _, option := range b.configOptions {
		if option.Option.GetCategory() == sandcrewv1.ConfigOptionCategory_CONFIG_OPTION_CATEGORY_MODE {
			return option, true
		}
	}
	return normalize.ConfigOption{}, false
}

// setAgentMode switches the agent mode with session/set_mode, or with the
// configuration option of category MODE when the agent has no session
// modes or advertises id only as a value of that option. A dedicated mode id
// always uses session/set_mode. An id that neither list advertises goes to
// the dedicated path when the agent has session modes, so the agent rejects
// it there. Without emitMode, the caller publishes mode and permission together.
func (b *Bridge) setAgentMode(id string, emitMode bool) error {
	b.mu.Lock()
	modeOption, hasModeOption := b.modeConfigOptionLocked()
	dedicated := slices.ContainsFunc(b.availableModes, func(m acp.SessionMode) bool { return m.ID == id })
	configOnly := hasModeOption && !dedicated && slices.ContainsFunc(modeOption.Option.GetValues(), func(v *sandcrewv1.ConfigOptionValue) bool { return v.GetValueId() == id })
	useModes := len(b.availableModes) > 0 && !configOnly
	lastModeUpdate := b.sessionModeUpdate
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(b.ctx, callTimeout)
	defer cancel()
	switch {
	case useModes:
		if err := b.currentAgent().SetMode(ctx, id); err != nil {
			return err
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		// An update during the request can report a different effective mode.
		if b.sessionModeUpdate == lastModeUpdate {
			b.currentModeID = id
			if emitMode {
				b.emitModeChangedLocked()
			}
		}
		return nil
	case hasModeOption:
		return b.setConfigOption(ctx, modeOption.Option.GetConfigOptionId(), configValue(modeOption, id), emitMode)
	default:
		return errors.New("the agent offers no modes")
	}
}

// applyModeID switches the agent mode. See optionOutcome for the result;
// atStart is true for the start configuration.
func (b *Bridge) applyModeID(id string, atStart bool) optionOutcome {
	if err := b.setAgentMode(id, true); err != nil {
		return b.optionChangeError(err, fmt.Sprintf("the agent rejected mode %q: %s", id, rpcSummary(err)), atStart)
	}
	return optionContinue
}

// applyPermissionMode switches between AUTO_APPROVE and ASK: it switches
// the agent to the vendor's auto-approve or asking mode when the agent
// offers it, and in AUTO_APPROVE it answers the pending requests.
//
// When the agent rejects the vendor mode and keepOnReject is true, the
// session keeps its permission mode: after a rejected switch to ASK the
// agent can still run in its auto-approve mode, where it asks nothing. At
// start (keepOnReject false) there is no previous mode; the agent then
// stays in its initial mode, and the bridge answers the requests that the
// agent sends according to the requested mode.
//
// It reports a stop or a lost adapter, before it changes or publishes the
// permission mode, when the vendor mode call ended that way (see
// optionOutcome). keepOnReject is false only for the start configuration.
func (b *Bridge) applyPermissionMode(mode sandcrewv1.PermissionMode, keepOnReject bool) optionOutcome {
	target := b.spec.AskModeID
	if mode == sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE {
		target = b.spec.AutoApproveModeID
	}
	b.mu.Lock()
	offered := target != "" && b.modeOfferedLocked(target)
	switchMode := offered && b.currentModeID != target
	if switchMode && !keepOnReject {
		// Publish the advertised mode, from a dedicated session mode or from
		// the configuration option projection, before the startup switch.
		b.emitModeChangedLocked()
	}
	b.mu.Unlock()
	if target != "" && !offered {
		b.logger.Info("the agent does not offer the vendor mode; the bridge answers permission requests", "mode_id", target, "permission_mode", mode.String())
	}
	if switchMode {
		if err := b.setAgentMode(target, false); err != nil {
			if outcome := b.optionChangeError(err, fmt.Sprintf("the agent rejected mode %q: %s", target, rpcSummary(err)), !keepOnReject); outcome != optionContinue {
				return outcome
			}
			if keepOnReject {
				return optionContinue
			}
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.permissionMode = mode
	if mode == sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE {
		ids := make([]string, 0, len(b.pending))
		for requestID := range b.pending {
			ids = append(ids, requestID)
		}
		slices.Sort(ids)
		for _, requestID := range ids {
			if optionID, ok := allowOption(b.pending[requestID].options); ok {
				b.resolveLocked(requestID, acp.PermissionOutcome{Outcome: acp.OutcomeSelected, OptionID: optionID}, true)
			}
		}
	}
	b.emitModeChangedLocked()
	return optionContinue
}

// applyConfigOption sets a configuration option. See optionOutcome for the
// result; atStart is true for the start configuration.
func (b *Bridge) applyConfigOption(configID, valueID string, atStart bool) optionOutcome {
	b.mu.Lock()
	var value any = valueID
	for _, option := range b.configOptions {
		if option.Option.GetConfigOptionId() == configID {
			value = configValue(option, valueID)
		}
	}
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(b.ctx, callTimeout)
	defer cancel()
	if err := b.setConfigOption(ctx, configID, value, true); err != nil {
		return b.optionChangeError(err, fmt.Sprintf("the agent rejected value %q of option %q: %s", valueID, configID, rpcSummary(err)), atStart)
	}
	return optionContinue
}

// configValue returns the ACP value of a configuration choice: a JSON boolean
// for the choices of a boolean option, otherwise the value ID.
func configValue(option normalize.ConfigOption, valueID string) any {
	if option.Boolean {
		switch valueID {
		case normalize.BooleanTrue:
			return true
		case normalize.BooleanFalse:
			return false
		}
	}
	return valueID
}

func (b *Bridge) setConfigOption(ctx context.Context, configID string, value any, emitMode bool) error {
	raws, sequence, err := b.currentAgent().SetConfigOption(ctx, configID, value)
	if err != nil {
		return err
	}
	options, err := normalize.ConfigOptions(raws)
	if err != nil {
		return agent.ErrMalformedConfigOptionsReply
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.replaceConfigOptionsLocked(options, sequence, emitMode)
	return nil
}

// replaceConfigOptionsLocked accepts snapshots in wire order. A notification
// can reach the bridge while a caller is still waiting to apply an earlier reply.
func (b *Bridge) replaceConfigOptionsLocked(options []normalize.ConfigOption, sequence acp.Sequence, emitMode bool) {
	if sequence <= b.configSequence {
		return
	}
	b.configSequence = sequence
	b.configOptions = options
	if b.configReady {
		modeChanged := b.projectConfigModeLocked()
		b.emitConfigOptionsLocked()
		if modeChanged && emitMode {
			b.emitModeChangedLocked()
		}
	}
}

// projectConfigModeLocked uses the MODE option when the agent offers no
// dedicated session modes. Removing the option clears the mode it supplied.
func (b *Bridge) projectConfigModeLocked() bool {
	if len(b.availableModes) > 0 {
		return false
	}
	previous := b.currentModeID
	if option, ok := b.modeConfigOptionLocked(); ok {
		b.currentModeID = option.Option.GetCurrentValueId()
		b.modeFromConfig = true
	} else if b.modeFromConfig {
		b.currentModeID = ""
		b.modeFromConfig = false
	}
	return b.currentModeID != previous
}

// optionOutcome is the result of an option change call.
type optionOutcome int

const (
	// optionContinue: the agent applied the change, or rejected it and the
	// rejection was reported; the caller goes on.
	optionContinue optionOutcome = iota
	// optionStopped: a bridge stop canceled the call. It is no rejection by
	// the agent, and no event is written.
	optionStopped
	// optionAdapterLost: the adapter connection closed during a start
	// configuration call. The adapter did not reject the change, so no
	// OPTION_REJECTED is written; the caller fails the start.
	optionAdapterLost
)

// optionChangeError reports a failed option change. A call that the bridge
// stop canceled is the bridge's own cancellation, not a rejection by the
// agent: it writes no event and reports optionStopped. A closed adapter
// connection during the start configuration (atStart) writes no event and
// reports optionAdapterLost, because no IDLE can follow an adapter that ended.
// A deadline error of the call (callTimeout), every other adapter error and a
// closed connection after the start stay reported as OPTION_REJECTED.
func (b *Bridge) optionChangeError(err error, rejection string, atStart bool) optionOutcome {
	if b.canceledByStop(err) {
		b.logger.Info("option change canceled by the stop", "error", err)
		return optionStopped
	}
	if atStart && errors.Is(err, acp.ErrClosed) {
		b.logger.Error("the agent ended during the start configuration", "error", err)
		return optionAdapterLost
	}
	if errors.Is(err, agent.ErrMalformedConfigOptionsReply) {
		b.ProtocolError(err)
		return optionContinue
	}
	b.logger.Warn("option rejected", "error_kind", "OPTION_REJECTED", "error", rejection)
	b.emitError(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED, rejection)
	return optionContinue
}

// canceledByStop reports whether err is the cancellation of a call that a
// bridge stop (the cancellation of the Run context) caused.
func (b *Bridge) canceledByStop(err error) bool {
	return errors.Is(err, context.Canceled) && b.ctx.Err() == context.Canceled
}

// watchCredential runs watcher, which was created with err before the
// agent started.
func (b *Bridge) watchCredential(ctx context.Context, watcher *credwatch.Watcher, err error) {
	watchFailed := func(err error) {
		b.logger.Warn("credential watch failed", "error_kind", "CREDENTIAL_WATCH_FAILED", "error", err)
		b.emitError(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_WATCH_FAILED, "the credential file cannot be watched")
	}
	if err != nil {
		watchFailed(err)
		return
	}
	watchCtx, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})
	b.credMu.Lock()
	b.credWatch, b.credStop, b.credStopped = watcher, stop, stopped
	b.credMu.Unlock()
	go func() {
		defer close(stopped)
		watcher.Run(watchCtx, credwatch.Handlers{
			Change: b.emitCredentialUpdate,
			Error:  watchFailed,
			PollingOnly: func(err error) {
				b.logger.Warn("credential file notifications are not available; polling only", "error", err, "check_interval", b.cfg.CredentialInterval.String())
			},
		})
	}()
}

// emitCredentialUpdate writes a credential_update with revision to stdout
// only. The event carries no credential content.
func (b *Bridge) emitCredentialUpdate(revision uint64) {
	b.logger.Info("credential file changed", "revision", revision)
	if err := b.log.WriteStdoutOnly(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_CredentialUpdate{CredentialUpdate: &sandcrewv1.CredentialUpdate{
		Kind:     sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON,
		Revision: revision,
	}}}); err != nil {
		b.logger.Warn("credential update write failed", "error", err)
	}
}

// flushCredential stops the credential watcher and checks the file once more,
// so a completed change that the watcher still held in its quiet period (or
// had not seen yet) reaches stdout before agent_exited seals the log. It
// publishes at most one credential_update, with the next revision, and none
// when the content is unchanged or already announced. The whole step is
// bounded by credentialFlushTimeout; on a timeout it skips the update, because
// a watcher that did not stop could publish a later revision out of order.
func (b *Bridge) flushCredential() {
	b.credMu.Lock()
	watcher, stop, stopped := b.credWatch, b.credStop, b.credStopped
	b.credWatch, b.credStop, b.credStopped = nil, nil, nil
	b.credMu.Unlock()
	if watcher == nil {
		return
	}
	stop()
	timeout := time.NewTimer(credentialFlushTimeout)
	defer timeout.Stop()
	select {
	case <-stopped:
	case <-timeout.C:
		b.logger.Warn("the credential watcher did not stop in time; skipping the final credential check")
		return
	}
	type checkResult struct {
		changed  bool
		revision uint64
		err      error
	}
	result := make(chan checkResult, 1)
	go func() {
		changed, revision, err := watcher.Check()
		result <- checkResult{changed, revision, err}
	}()
	select {
	case r := <-result:
		if r.err != nil {
			// The watcher reported the first failure with CREDENTIAL_WATCH_FAILED.
			b.logger.Warn("the final credential check failed", "error", r.err)
			return
		}
		if r.changed {
			b.emitCredentialUpdate(r.revision)
		}
	case <-timeout.C:
		b.logger.Warn("the final credential check did not finish in time")
	}
}

// SessionUpdate implements agent.Handler.
func (b *Bridge) SessionUpdate(raw json.RawMessage, sequence acp.Sequence) {
	update, err := normalize.SessionUpdate(raw)
	if err != nil {
		b.ProtocolError(err)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case update.Event != nil:
		b.emit(update.Event)
	case update.CurrentModeID != nil:
		b.currentModeID = *update.CurrentModeID
		b.sessionModeUpdate = sequence
		b.modeFromConfig = false
		// Before startup completes, the advertised modes and the permission
		// mode are not set, and agent_ready is not written yet. The startup
		// sequence publishes the newer mode, like replaceConfigOptionsLocked
		// defers its snapshot.
		if b.configReady {
			b.emitModeChangedLocked()
		}
	case update.ConfigOptions != nil:
		b.replaceConfigOptionsLocked(update.ConfigOptions, sequence, true)
	}
}

// permissionTurnKey is the context key of the turn that was active when the
// agent sent a permission request.
type permissionTurnKey struct{}

// AdmitPermissionRequest implements agent.Handler. It binds the request to
// the active turn on the ACP reader goroutine. The turn cannot end before this
// returns, because the reader handles the session/prompt response after it.
// The handler goroutine of RequestPermission may run after the turn ended, and
// the binding tells it so. A request that the agent sends while no turn is
// active binds to turn zero, which never is active, so it settles without
// events too. That case happens when a failed write ended the turn before
// the reader read the request.
func (b *Bridge) AdmitPermissionRequest(ctx context.Context) context.Context {
	b.mu.Lock()
	defer b.mu.Unlock()
	turn := uint64(0)
	if b.turnActive {
		turn = b.turnSeq
	}
	return context.WithValue(ctx, permissionTurnKey{}, turn)
}

// RequestPermission implements agent.Handler. In AUTO_APPROVE it allows
// the request at once and records both events. Otherwise it waits for a
// permission_answer, a cancel or a switch to AUTO_APPROVE. A request whose
// turn already ended or was canceled by cancel_turn is answered cancelled
// without any event, because the events of that turn are complete.
func (b *Bridge) RequestPermission(ctx context.Context, request acp.RequestPermissionRequest) (acp.PermissionOutcome, error) {
	requestID := b.cfg.NewID()
	toolCall, err := normalize.ToolCallUpdate(request.ToolCall)
	if err != nil {
		b.ProtocolError(err)
	}
	event := &sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_PermissionRequest{PermissionRequest: &sandcrewv1.PermissionRequest{
		PermissionRequestId: requestID,
		ToolCallId:          toolCall.GetToolCallId(),
		Options:             normalize.PermissionOptions(request.Options),
		ToolCall:            toolCall,
	}}}
	b.mu.Lock()
	if turn, bound := ctx.Value(permissionTurnKey{}).(uint64); bound && (!b.turnActive || b.turnSeq != turn) {
		b.mu.Unlock()
		b.logger.Info("permission request of an ended turn was settled without events", "permission_request_id", requestID, "turn", turn)
		return acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}, nil
	}
	if b.turnActive && b.turnSeq == b.canceledTurn {
		// cancel_turn already answered every pending request of this turn, and
		// the agent ends the turn with its session/prompt response. Registering
		// this request would publish a permission_request and a waiting state
		// for a turn that no longer accepts answers.
		turn := b.turnSeq
		b.mu.Unlock()
		b.logger.Info("permission request of a canceled turn was settled without events", "permission_request_id", requestID, "turn", turn)
		return acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}, nil
	}
	if b.permissionMode == sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE {
		if optionID, ok := allowOption(request.Options); ok {
			outcome := acp.PermissionOutcome{Outcome: acp.OutcomeSelected, OptionID: optionID}
			b.emit(event)
			b.emit(permissionResponse(requestID, outcome, true))
			b.mu.Unlock()
			b.logger.Info("permission auto-approved", "permission_request_id", requestID)
			return outcome, nil
		}
	}
	pending := &pendingPermission{options: request.Options, answer: make(chan acp.PermissionOutcome, 1)}
	b.pending[requestID] = pending
	b.emit(event)
	b.setActivityLocked(sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
	b.mu.Unlock()
	b.logger.Info("permission request waits for an answer", "permission_request_id", requestID)
	select {
	case outcome := <-pending.answer:
		return outcome, nil
	case <-ctx.Done():
		b.mu.Lock()
		b.resolveLocked(requestID, acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}, false)
		b.mu.Unlock()
		// The resolver keeps any outcome already queued by another path.
		return <-pending.answer, nil
	}
}

// ProtocolError implements agent.Handler.
func (b *Bridge) ProtocolError(err error) {
	b.inputMu.Lock()
	defer b.inputMu.Unlock()
	b.logger.Warn("ACP protocol error", "error_kind", "ACP_PROTOCOL_ERROR", "error", err)
	b.emitError(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR, err.Error())
}

// envValue returns the last value of name in environ, like os/exec.
func envValue(environ []string, name string) string {
	value := ""
	for _, entry := range environ {
		if key, v, ok := strings.Cut(entry, "="); ok && key == name {
			value = v
		}
	}
	return value
}

// rpcSummary describes an agent error without its message, which can repeat
// prompt or tool content: a JSON-RPC error code, a timeout or a closed
// connection.
func rpcSummary(err error) string {
	var rpcErr *acp.RPCError
	switch {
	case errors.As(err, &rpcErr):
		return fmt.Sprintf("JSON-RPC error %d", rpcErr.Code)
	case errors.Is(err, context.DeadlineExceeded):
		return "the agent did not answer in time"
	case errors.Is(err, acp.ErrClosed):
		return "the agent connection closed"
	default:
		return "the request failed"
	}
}

// startErrorMessage describes a failed agent start. Before the first prompt
// the agent has seen no user content, so its JSON-RPC error message (for
// example an authentication failure) is included, shortened.
func startErrorMessage(err error) string {
	var rpcErr *acp.RPCError
	if errors.As(err, &rpcErr) {
		message := rpcErr.Message
		remaining := 200
		for end := range message {
			if remaining == 0 {
				message = message[:end]
				break
			}
			remaining--
		}
		return fmt.Sprintf("the agent did not start its session: JSON-RPC error %d: %s", rpcErr.Code, message)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "the agent did not start its session in time"
	}
	return "the agent did not start its session: " + err.Error()
}

func eventKind(event *sandcrewv1.BridgeEvent) string {
	message := event.ProtoReflect()
	field := message.WhichOneof(message.Descriptor().Oneofs().ByName("event"))
	if field == nil {
		return "unknown"
	}
	return string(field.Name())
}
