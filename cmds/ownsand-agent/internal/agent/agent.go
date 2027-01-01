// SPDX-License-Identifier: FSL-1.1-ALv2

// Package agent wires the device agent together: the agent channel with
// authentication, reconnect back-off, heartbeats, capability and state
// reports, the command handling through the sandbox manager, the update
// flow, snapshot transfers, device removal and the data path component.
package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/identity"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/snapxfer"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sysinfo"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/update"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/internal/backoff"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Timing rules of the agent channel contract.
const (
	DefaultHeartbeatInterval = 15 * time.Second
	DefaultAckTimeout        = 45 * time.Second
	// CapabilityInterval: the free disk is reported at least every 60
	// seconds, and when it changes by more than 1 GiB.
	CapabilityInterval  = 60 * time.Second
	capabilityDiskDelta = 1 << 30
)

// ErrRemoved reports a finished device removal: the identity is deleted
// and the agent is no longer enrolled.
var ErrRemoved = errors.New("agent: the device was removed and its local data deleted")

// ErrRestart reports that the agent installed an update and must restart.
var ErrRestart = errors.New("agent: restart to run the installed update")

// Options configure an Agent.
type Options struct {
	Store    *store.Store
	Identity *store.Identity
	Control  *cpclient.Client
	Runtime  vmruntime.Runtime
	Logger   *slog.Logger
	// FreeDisk returns the free bytes of the state directory. A nil value
	// uses the native filesystem probe.
	FreeDisk func() (int64, error)
	// DataPath defaults to NoDataPath. NewDataPath, when set, builds it
	// from the agent (the data path needs the dispatcher).
	NewDataPath func(a *Agent) DataPath
	// Update configures the update flow (manifest URL, keys, installer).
	Update update.Options
	// Heartbeat and acknowledgement timing; zero values use the contract
	// defaults.
	HeartbeatInterval time.Duration
	AckTimeout        time.Duration
	// BackoffMin and BackoffMax bound the reconnect delays.
	BackoffMin, BackoffMax time.Duration
	// Now is the clock of the exec dispatcher (record retention). A nil
	// value uses time.Now. Tests set it to cross a retention boundary
	// without waiting for real time to pass.
	Now func() time.Time
}

// Agent is the running device agent.
type Agent struct {
	opts      Options
	logger    *slog.Logger
	key       *identity.Key
	st        *store.Store
	cp        *cpclient.Client
	rt        vmruntime.Runtime
	Sandboxes *sandboxes.Manager
	Ops       *ops.Dispatcher
	updater   *update.Updater
	transfer  *snapxfer.Transfer
	dataPath  DataPath

	mu                  sync.Mutex
	conn                *conn
	generation          uint64
	reportSeq           uint64
	pauseResumeCommands map[string]chan struct{} // received pause and resume commands that can still change a sandbox
	urlWaiters          map[string]chan *ownsandv1.SignedUrlGrant
	// urlGrantTimeout overrides defaultURLGrantTimeout; tests set it.
	urlGrantTimeout time.Duration
	restart         chan struct{}
	removal         chan struct{}
	removalOnce     sync.Once
	status          Status
	newWorkPaused   atomic.Bool

	// statusMu serializes the status file writes and fences them during
	// the device removal (see stopStatusWriter). It is acquired before mu.
	statusMu      sync.Mutex
	statusStopped bool
	// statusInterval overrides statusRenewInterval; tests set it.
	statusInterval time.Duration
	// statusWriteHook, when set by a test, runs inside writeStatus after
	// statusMu is taken and before the file is written.
	statusWriteHook func()
	// statusDrainHook, when set by a test, runs in stopStatusWriter before
	// it takes statusMu, so a test knows that the removal reached the drain.
	statusDrainHook func()
	// installerDrainHook, when set by a test, runs in removeDevice right
	// before it waits for an admitted installation to finish.
	installerDrainHook func()
	// exports tracks the snapshot exports that the device removal drains
	// before the local wipe.
	exports exportTracker
	// commandWorkers counts the command goroutines that dispatch started. Run
	// waits for them before it returns, so no worker writes the state
	// directory after Run returned.
	commandWorkers sync.WaitGroup
	// beforeSnapshotPublishHook, when set by a test, runs in importSnapshot
	// after the content was written and before the ready entry is published.
	beforeSnapshotPublishHook func()
	// channelAttempt, when set by a test, replaces runChannel in channelLoop.
	channelAttempt func(context.Context) (time.Duration, error)
}

// New builds the agent and reconciles its local state.
func New(ctx context.Context, opts Options) (*Agent, error) {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.FreeDisk == nil {
		dir := opts.Store.Dir()
		opts.FreeDisk = func() (int64, error) { return sysinfo.FreeDiskBytes(dir) }
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if opts.AckTimeout <= 0 {
		opts.AckTimeout = DefaultAckTimeout
	}
	if opts.BackoffMin <= 0 {
		opts.BackoffMin = time.Second
	}
	if opts.BackoffMax <= 0 {
		opts.BackoffMax = 30 * time.Second
	}
	key, err := identity.FromSeed(opts.Identity.PrivateKeySeed)
	if err != nil {
		return nil, err
	}
	a := &Agent{
		opts: opts, logger: opts.Logger, key: key, st: opts.Store, cp: opts.Control, rt: opts.Runtime,
		urlWaiters: map[string]chan *ownsandv1.SignedUrlGrant{},
		restart:    make(chan struct{}, 1),
		removal:    make(chan struct{}),
	}
	a.status.LastConnected = a.loadLastConnected()
	a.Sandboxes, err = sandboxes.New(ctx, sandboxes.Options{
		Store: opts.Store, Runtime: opts.Runtime, Logger: opts.Logger, FreeDisk: opts.FreeDisk,
	})
	if err != nil {
		return nil, err
	}
	a.Ops, err = ops.New(a.Sandboxes, opts.Store, ops.Options{Logger: opts.Logger, Now: opts.Now})
	if err != nil {
		return nil, err
	}
	a.Sandboxes.SetExecTracker(a.Ops)
	a.Sandboxes.SetOutbox(a)
	uopts := opts.Update
	uopts.Store = opts.Store
	uopts.Logger = opts.Logger
	uopts.Busy = a.Sandboxes.Busy
	uopts.Restart = func() {
		select {
		case a.restart <- struct{}{}:
		default:
		}
	}
	a.updater, err = update.New(uopts)
	if err != nil {
		return nil, err
	}
	a.Sandboxes.SetCreateGate(updateGate{a.updater, &a.newWorkPaused})
	httpClient := snapxfer.NewHTTPClient(30 * time.Minute)
	a.transfer = &snapxfer.Transfer{
		HTTP: httpClient, URLs: a, Logger: opts.Logger,
		TempDir: opts.Store.Path(store.SnapshotsDir), FreeDisk: opts.FreeDisk,
	}
	if opts.NewDataPath != nil {
		a.dataPath = opts.NewDataPath(a)
	} else {
		a.dataPath = NoDataPath{}
	}
	st, err := opts.Store.LoadAgent()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if st != nil {
		a.newWorkPaused.Store(st.NewWorkPaused)
		if len(st.STUNURLs) > 0 {
			a.dataPath.Configure(st.STUNURLs)
		}
	}
	return a, nil
}

// loadLastConnected returns the last_connected time of the status file that
// the previous run of this device left, so that the first status write after
// a restart keeps it (connected stays false until the first channel
// response). It returns the zero time, and the agent starts normally, when
// the file is absent, cannot be decoded or belongs to another device: a
// snapshot without a device ID (a legacy file) counts as another device. Only
// the time is taken over; every other field is rebuilt by this process.
func (a *Agent) loadLastConnected() time.Time {
	var prev Status
	if err := a.st.LoadStatus(&prev); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			a.logger.Warn("ignoring the previous status file", "error", err)
		}
		return time.Time{}
	}
	if prev.DeviceID == "" || prev.DeviceID != a.DeviceID() {
		return time.Time{}
	}
	return prev.LastConnected
}

// updateGate maps update errors to command errors.
type updateGate struct {
	u      *update.Updater
	paused *atomic.Bool
}

func (g updateGate) BeginCreate() (func(), error) {
	if g.paused.Load() {
		return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: "new work is paused on this device"}
	}
	release, err := g.u.BeginCreate()
	if err != nil {
		return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: err.Error()}
	}
	return release, nil
}

func (g updateGate) BeginStateTransfer() (func(), error) {
	// Like a snapshot transfer, a restore or a capture of a saved memory state
	// only has to exclude the installation.
	release, err := g.u.BeginTransfer()
	if err != nil {
		return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: err.Error()}
	}
	return release, nil
}

// Identity returns the device ID.
func (a *Agent) DeviceID() string { return a.opts.Identity.DeviceID }

// Key returns the device key.
func (a *Agent) Key() *identity.Key { return a.key }

// Control returns the control plane client.
func (a *Agent) Control() *cpclient.Client { return a.cp }

// NewDeviceSession gets a new device session credential with
// CreateChallenge and Authenticate, for one relay connection. Secret: the
// caller must not log it.
func (a *Agent) NewDeviceSession(ctx context.Context) (string, error) {
	st, err := a.st.LoadAgent()
	if err != nil {
		return "", err
	}
	res, err := a.cp.Authenticate(ctx, a.DeviceID(), a.key, st.StateEpoch)
	if err != nil {
		return "", err
	}
	if res.Removal != nil {
		a.requestRemoval()
		return "", errors.New("agent: the device was removed")
	}
	return res.Session.Credential, nil
}

// Logger returns the agent logger.
func (a *Agent) Logger() *slog.Logger { return a.logger }

// Run runs the agent until ctx ends, the device is removed (ErrRemoved) or
// an update was installed (ErrRestart).
func (a *Agent) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer a.shutdown()
	if st, err := a.st.LoadAgent(); err == nil && st.Removal.NoticeReceived {
		a.logger.Info("continuing an interrupted device removal")
		return a.removeDevice(ctx)
	}
	var wg sync.WaitGroup
	for _, f := range []func(context.Context){a.Sandboxes.Run, a.Ops.Run, a.updater.Run, a.statusLoop} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f(ctx)
		}()
	}
	defer func() {
		cancel()
		// dispatch runs only in channelLoop, which has returned or returns
		// before this defer runs, so every Add precedes this Wait. Every
		// worker ends with ctx, which was canceled above.
		a.commandWorkers.Wait()
		wg.Wait()
	}()
	chCtx, chCancel := context.WithCancel(ctx)
	defer chCancel()
	channelDone := make(chan struct{})
	go func() {
		defer close(channelDone)
		a.channelLoop(chCtx)
	}()
	var err error
	select {
	case <-a.restart:
		err = ErrRestart
	case <-a.removal:
	case <-ctx.Done():
	}
	chCancel()
	<-channelDone
	// Check again after the channel stops in case it requested removal while
	// the restart or context cancellation was also ready.
	select {
	case <-a.removal:
		return a.removeDevice(ctx)
	default:
		return err
	}
}

func (a *Agent) shutdown() {
	a.Sandboxes.Close()
	a.dataPath.Close()
	a.Ops.Close()
	if err := a.rt.Close(); err != nil {
		a.logger.Warn("runtime close failed", "error", err)
	}
}

// channelLoop keeps one agent channel open, with back-off between
// attempts.
func (a *Agent) channelLoop(ctx context.Context) {
	b := backoff.Backoff{Min: a.opts.BackoffMin, Max: a.opts.BackoffMax}
	attempt := a.channelAttempt
	if attempt == nil {
		attempt = a.runChannel
	}
	for {
		// Check before every attempt: backoff.Sleep picks randomly between a
		// ready timer and a canceled context, so it can return nil after
		// cancellation, and an attempt starts with a state read that
		// shutdown would then wait for.
		select {
		case <-a.removal:
			return
		case <-ctx.Done():
			return
		default:
		}
		uptime, err := attempt(ctx)
		select {
		case <-a.removal:
			return
		case <-ctx.Done():
			return
		default:
		}
		if uptime > time.Minute {
			b.Reset()
		}
		delay := b.Next()
		a.logger.Warn("agent channel closed; reconnecting", "error", errString(err), "retry_in_ms", delay.Milliseconds())
		if backoff.Sleep(ctx, delay) != nil {
			return
		}
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// SendSandboxUpdate implements sandboxes.Outbox.
func (a *Agent) SendSandboxUpdate(e *ownsandv1.SandboxStateEntry) bool {
	return a.send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SandboxUpdate{SandboxUpdate: &ownsandv1.SandboxUpdate{Sandbox: e}}})
}

// send queues an envelope on the current channel.
func (a *Agent) send(env *ownsandv1.AgentEnvelope) bool {
	a.mu.Lock()
	c := a.conn
	a.mu.Unlock()
	if c == nil {
		return false
	}
	return c.Send(env)
}

// defaultURLGrantTimeout is how long RequestURLs waits for a signed URL grant.
const defaultURLGrantTimeout = time.Minute

// errURLGrantTimeout reports that the control plane sent no grant within the
// grant wait. RequestURLs returns it only while the caller's context is live;
// it is distinct from the caller's own cancellation or deadline.
var errURLGrantTimeout = errors.New("agent: no signed URL grant within a minute")

// exportAttemptKey carries the command ID through the transfer to its URL requests.
type exportAttemptKey struct{}

// RequestURLs implements snapxfer.URLSource over the agent channel.
func (a *Agent) RequestURLs(ctx context.Context, snapshotID string, op ownsandv1.SignedUrlOperation, parts []int32) ([]*ownsandv1.SignedPartUrl, error) {
	if err := signedURLContextError(ctx); err != nil {
		return nil, err
	}
	requestID := fmt.Sprintf("%s-%d-%d", snapshotID, time.Now().UnixNano(), len(parts))
	ch := make(chan *ownsandv1.SignedUrlGrant, 1)
	a.mu.Lock()
	a.urlWaiters[requestID] = ch
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.urlWaiters, requestID)
		a.mu.Unlock()
	}()
	attemptID, _ := ctx.Value(exportAttemptKey{}).(string)
	if !a.send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SignedUrlRequest{SignedUrlRequest: &ownsandv1.SignedUrlRequest{
		RequestId: requestID, SnapshotId: snapshotID, Operation: op, PartNumbers: parts, ExportAttemptId: attemptID,
	}}}) {
		// A full queue closes the channel and can end the caller's context.
		if err := signedURLContextError(ctx); err != nil {
			return nil, err
		}
		return nil, errors.New("agent: no agent channel for signed URLs")
	}
	timeout := a.urlGrantTimeout
	if timeout <= 0 {
		timeout = defaultURLGrantTimeout
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var grant *ownsandv1.SignedUrlGrant
	select {
	case <-waitCtx.Done():
	case grant = <-ch:
	}
	return signedURLGrantResult(ctx, waitCtx, grant)
}

func signedURLGrantResult(ctx, waitCtx context.Context, grant *ownsandv1.SignedUrlGrant) ([]*ownsandv1.SignedPartUrl, error) {
	// The select can receive a grant even when the wait has ended. Read the
	// wait status first so any caller interruption that ended it is visible.
	waitErr := waitCtx.Err()
	if err := signedURLContextError(ctx); err != nil {
		return nil, err
	}
	if waitErr != nil {
		return nil, errURLGrantTimeout
	}
	if rejection := grant.GetError(); rejection != nil {
		return nil, fmt.Errorf("agent: signed URL request rejected: %s", rejection.GetMessage())
	}
	return grant.GetPartUrls(), nil
}

func signedURLContextError(ctx context.Context) error {
	err := ctx.Err()
	if err == nil {
		return nil
	}
	cause := context.Cause(ctx)
	if cause == err {
		return fmt.Errorf("agent: signed URL request ended: %w", err)
	}
	return fmt.Errorf("agent: signed URL request ended: %w: %w", err, cause)
}

func (a *Agent) deliverURLs(g *ownsandv1.SignedUrlGrant) {
	a.mu.Lock()
	ch := a.urlWaiters[g.GetRequestId()]
	a.mu.Unlock()
	if ch != nil {
		select {
		case ch <- g:
		default:
		}
	}
}
