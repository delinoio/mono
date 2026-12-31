// SPDX-License-Identifier: Apache-2.0

// Package bridge runs one SandCrew session in the guest: it starts the
// pinned vendor agent, speaks ACP with it, applies the inputs of the inbox
// directory and writes normalized events to the guest event log and stdout.
// The owning contract is docs/cmds-sandcrew-bridge-foundation.md.
package bridge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/credwatch"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/inbox"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/normalize"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/vendor"
	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// Protocol version of the bridge event and input schema. The protos
// contract owns the major and minor rules.
const (
	ProtocolMajor = 1
	ProtocolMinor = sandcrewv1.BridgePromptCorrelationMinor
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
	// ExitEventLogFailed: the event log could not be appended or synced as required.
	ExitEventLogFailed ExitCode = 3
)

// File names in the state directory.
const (
	StartFileName  = "start.json"
	InboxDirName   = "inbox"
	EventsFileName = "events.jsonl"
	// ConsumedFileName lists the IDs of the accepted prompts that no longer
	// need delivery.
	ConsumedFileName = "consumed.log"
	AgentsDirName    = "agents"
)

// Timeouts of agent calls.
const (
	startTimeout = 5 * time.Minute
	callTimeout  = time.Minute
	stopTimeout  = 15 * time.Second
	// credentialFlushTimeout bounds the stop of the credential watcher and
	// its final check before agent_exited or a start failure.
	credentialFlushTimeout = 2 * time.Second
)

// Bridge is the state of one bridge process.
type Bridge struct {
	cfg    Config
	logger *slog.Logger
	log    *eventlog.Log
	inbox  *inbox.Inbox
	// prompts tracks the accepted prompts that were not delivered yet.
	prompts *promptLedger
	spec    vendor.Spec
	start   *sandcrewv1.BridgeStartConfig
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

	// credMu guards the credential watch that holdCredential recorded and
	// watchCredential started, so an exit or a start failure can stop it and
	// run a final check. credStop and credStopped are nil until it runs.
	credMu      sync.Mutex
	credWatch   *credwatch.Watcher
	credStop    context.CancelFunc
	credStopped chan struct{}

	ctx      context.Context
	cancel   context.CancelFunc
	turnDone chan turnResult
	fatal    chan struct{}
	failOnce sync.Once
	inputMu  sync.Mutex // orders input acceptance and protocol errors

	mu             sync.Mutex
	activity       sandcrewv1.AgentActivity
	turnActive     bool
	activePromptID string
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
	promptSent     chan struct{}
	queue          []queuedPrompt
	pending        map[string]*pendingPermission
	permissionMode sandcrewv1.PermissionMode
	// askPending is true while a switch to ASK waits for the agent.
	// Permission requests then follow ASK, although permissionMode, which the
	// bridge publishes, is still the previous mode.
	askPending         bool
	permissionSwitch   bool
	approvalReady      bool
	currentModeID      string
	availableModes     []acp.Mode
	modeUpdateSequence acp.Sequence
	modeConfigSequence acp.Sequence
	modeConfigOptionID string
	modeConfigValueID  string
	modeConfigPending  int
	modeReplayBaseline modeReplayState
	modeObservations   []modeObservation
	modeFromConfig     bool
	configOptions      []normalize.ConfigOption
	configSequence     acp.Sequence
	configReady        bool
	readOnlyReady      bool
}

// modeReplayState is the effective mode and MODE snapshot before the first
// outstanding config request. Retaining it lets delayed replies be replayed
// with notifications in ACP wire order.
type modeReplayState struct {
	sequence       acp.Sequence
	modeID         string
	modeSequence   acp.Sequence
	modeFromConfig bool
	optionID       string
	optionValueID  string
	hasOption      bool
}

// modeObservation retains config snapshots and dedicated updates while any
// set_config_option reply is outstanding. A reply may arrive after later ACP
// messages, so the bounded history is replayed in wire order.
type modeObservation struct {
	sequence        acp.Sequence
	modeID          string
	optionID        string
	optionValueID   string
	changedOptionID string
	hasOption       bool
	dedicated       bool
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
	b.ctx, b.cancel = ctx, cancel

	log, err := eventlog.Open(filepath.Join(b.cfg.StateDir, EventsFileName), eventlog.Options{
		Stdout:     b.cfg.Stdout,
		Context:    ctx,
		Logger:     b.logger,
		Now:        b.cfg.Now,
		OpenFile:   b.cfg.OpenEventLog,
		SyncParent: b.cfg.syncLogParent,
	})
	if err != nil {
		b.logger.Error("event log open failed", "error", err)
		return ExitEventLogFailed
	}
	b.log = log
	defer log.Close()
	b.prompts = openPromptLedger(filepath.Join(b.cfg.StateDir, ConsumedFileName), b.logger)
	if b.cfg.syncLogParent != nil {
		b.prompts.syncParent = b.cfg.syncLogParent
	}
	b.prompts.ApplyDrops(log.HasAcceptedInput)
	defer b.prompts.Close()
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
