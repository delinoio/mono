// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/credwatch"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/install"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/normalize"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/vendor"
	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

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
	if b.start.GetPermissionMode() == sandcrewv1.PermissionMode_PERMISSION_MODE_READ_ONLY && (b.start.GetModeId() != "" || len(b.start.GetConfigOptions()) > 0) {
		return fail(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED, "a read-only session cannot apply agent options")
	}
	credential := vendor.Credential{Kind: b.start.GetCredentialKind(), Value: envValue(b.cfg.Environ, vendor.EnvVendorCredential, b.cfg.GuestOS)}
	// A directory or another special file at the credential path is no
	// credential. os.Stat follows a symlink, so a link to a regular file stays
	// valid.
	if info, err := os.Stat(vendor.CodexAuthFile(b.cfg.StateDir)); err == nil && info.Mode().IsRegular() {
		credential.CodexAuthFileExists = true
	}
	launch, err := spec.Prepare(b.cfg.Environ, credential, b.cfg.StateDir)
	if err != nil {
		return fail(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_MISSING, err.Error())
	}

	// The credential baseline is read before the agent starts, so a
	// refresh during initialize or session/new is a change. The watcher runs
	// only after a successful start, so the bridge holds it until then: a
	// start that ends earlier still checks the file once more. Report a
	// failed first read now, before any later step can end the start.
	var credWatcher *credwatch.Watcher
	if launch.CredentialFile != "" {
		credWatcher, err = credwatch.New(launch.CredentialFile, b.cfg.CredentialInterval)
		if err != nil {
			b.reportCredentialWatchFailed(err)
			if b.failed() {
				return ExitEventLogFailed, false
			}
		} else {
			b.holdCredential(credWatcher)
		}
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
		SessionMeta:  spec.SessionMeta(b.start.GetPermissionMode()),
		Handler:      b,
		Logger:       b.logger,
		ClientInfo:   acp.Implementation{Name: "sandcrew-bridge", Title: "SandCrew", Version: b.cfg.BridgeVersion},
		Stderr:       b.cfg.AgentStderr,
	})
	if err != nil {
		if stopCaused(ctx, err) {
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
	// failAgent fails the start of the launched agent. An adapter that ended
	// can have refreshed its credential file, so the final check runs before
	// the failure event. A live adapter gets no check.
	failAgent := func(message string) (ExitCode, bool) {
		if a.InputClosed() {
			b.flushCredential()
		}
		return fail(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED, message)
	}
	startCtx, cancel := context.WithTimeout(ctx, startTimeout)
	info, err := a.Start(startCtx, b.cfg.Workspace)
	cancel()
	if err != nil {
		if stopCaused(ctx, err) {
			return b.stopAndReportExit(), false
		}
		return failAgent(startErrorMessage(err))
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
	modes := info.Modes
	if modes != nil && !modes.HasRequiredFields() {
		// A partial state is not valid mode information: the start continues
		// as for a session without dedicated modes.
		b.ProtocolError(errors.New("agent: session/new returned modes without a required currentModeId or availableModes"))
		modes = nil
	}
	var availableModes []acp.Mode
	if modes != nil {
		var dropped int
		availableModes, dropped = modes.ValidModes()
		if dropped > 0 {
			// Only the malformed entries are dropped: the valid ones stay
			// usable choices. The message carries no agent content.
			b.ProtocolError(fmt.Errorf("agent: session/new returned %d advertised modes without a required id or name", dropped))
		}
	}
	permissionMode := b.start.GetPermissionMode()
	if permissionMode == sandcrewv1.PermissionMode_PERMISSION_MODE_UNSPECIFIED {
		permissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	}
	b.mu.Lock()
	if modes != nil {
		if b.modeUpdateSequence < info.Sequence {
			b.currentModeID = *modes.CurrentModeID
		}
		b.availableModes = availableModes
	}
	if err == nil && info.ConfigOptions != nil {
		b.replaceConfigOptionsLocked(options, info.Sequence, "", false)
	}
	b.permissionMode = permissionMode
	b.configReady = true
	if len(b.availableModes) == 0 {
		b.projectConfigOnlyModeLocked()
	}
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
	var outcomes []func() optionOutcome
	if permissionMode == sandcrewv1.PermissionMode_PERMISSION_MODE_READ_ONLY {
		if err := b.requireReadOnly(); err != nil {
			if ctx.Err() != nil {
				return b.stopAndReportExit(), false
			}
			return failAgent(err.Error())
		}
	} else {
		outcomes = append(outcomes, func() optionOutcome { return b.applyPermissionMode(permissionMode, "") })
	}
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
			return failAgent("the agent process ended while the start configuration was applied")
		}
	}
	if credWatcher != nil {
		b.watchCredential(ctx, credWatcher)
	}
	if b.failed() {
		return ExitEventLogFailed, false
	}
	// The adapter can end after its session/new reply when no later ACP call
	// of the start reports it. Check it last, before the first IDLE: an
	// adapter that has ended can run no session, so this is a start failure
	// and not an agent exit after readiness.
	if a.InputClosed() {
		if ctx.Err() != nil {
			return b.stopAndReportExit(), false
		}
		return failAgent("the agent process ended before the session was ready")
	}
	b.mu.Lock()
	askReady := permissionMode != sandcrewv1.PermissionMode_PERMISSION_MODE_ASK || b.effectiveModeAllowsAskLocked()
	b.approvalReady = askReady
	b.mu.Unlock()
	if !askReady {
		return failAgent(errModeConflictsWithAsk.Error())
	}
	return 0, true
}

func (b *Bridge) readStart() (*sandcrewv1.BridgeStartConfig, error) {
	data, err := os.ReadFile(filepath.Join(b.cfg.StateDir, StartFileName))
	if err != nil {
		return &sandcrewv1.BridgeStartConfig{}, fmt.Errorf("%s cannot be read", StartFileName)
	}
	if sandcrewv1.BridgeStartDigest(data) != envValue(b.cfg.Environ, sandcrewv1.BridgeStartDigestEnv, b.cfg.GuestOS) {
		return &sandcrewv1.BridgeStartConfig{}, fmt.Errorf("%s does not match the start configuration from the control plane", StartFileName)
	}
	if b.cfg.controlKey == nil {
		return &sandcrewv1.BridgeStartConfig{}, errors.New("the control plane did not provide a valid approval input key")
	}
	var start sandcrewv1.BridgeStartConfig
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, &start); err != nil {
		return &sandcrewv1.BridgeStartConfig{}, fmt.Errorf("%s does not parse", StartFileName)
	}
	return &start, nil
}

// startErrorMessage describes a failed agent start without any text of the
// agent. An error reply, and a reply that the bridge cannot use, can repeat the
// credential or a session secret that the adapter holds, and the message
// reaches the log, the event log and stdout.
func startErrorMessage(err error) string {
	var rpcErr *acp.RPCError
	if !errors.As(err, &rpcErr) && errors.Is(err, context.DeadlineExceeded) {
		return "the agent did not start its session in time"
	}
	return "the agent did not start its session: " + rpcSummary(err)
}
