// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sysinfo"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/version"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// sendQueue bounds the envelopes waiting for the channel writer.
const sendQueue = 1024

// conn is one agent channel connection.
type conn struct {
	gen   uint64
	queue chan *ownsandv1.AgentEnvelope
	done  chan struct{}
	// cancel cancels the stream context of the connection. close calls it so
	// that a closed connection also aborts a stream whose writer is blocked
	// in a send and whose receiver is blocked in a receive.
	cancel   context.CancelFunc
	logger   *slog.Logger
	once     sync.Once
	closedAt time.Time
	mu       sync.Mutex
	acked    time.Time
	sentHB   uint64
	load     sysinfo.LoadSampler
	// sendMu orders the admission of an envelope against the closure of
	// done, so that a closed connection accepts nothing. It guards no other
	// state and is never held while close cancels the stream.
	sendMu sync.Mutex
	// beforeAdmit, when set by a test, runs after Send saw an open
	// connection and before it admits the envelope.
	beforeAdmit func()
}

func (c *conn) Generation() uint64    { return c.gen }
func (c *conn) Done() <-chan struct{} { return c.done }

// ClosedAt reports when close ran. close writes it before it closes done, so
// a caller that observed Done reads it without a data race.
func (c *conn) ClosedAt() time.Time {
	select {
	case <-c.done:
		return c.closedAt
	default:
		return time.Time{}
	}
}

// Send queues env. It never blocks on the queue: a full queue closes the
// channel and cancels its stream, even when the writer is blocked in a send, so
// a stalled control plane leads to a reconnect and a full state report. It
// returns false, and does not queue env, when the channel closed.
func (c *conn) Send(env *ownsandv1.AgentEnvelope) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	if c.beforeAdmit != nil {
		c.beforeAdmit()
	}
	queued, full := c.admit(env)
	if full {
		c.logger.Warn("agent channel send queue full", "generation", c.gen, "queue_size", cap(c.queue))
		c.close()
	}
	return queued
}

// admit queues env unless the connection closed or its queue is full. It holds
// sendMu, so close cannot signal done between the check and the enqueue.
func (c *conn) admit(env *ownsandv1.AgentEnvelope) (queued, full bool) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	select {
	case <-c.done:
		return false, false
	default:
	}
	select {
	case c.queue <- env:
		return true, false
	default:
		return false, true
	}
}

// close ends the connection once: it signals done and cancels the stream.
func (c *conn) close() {
	c.once.Do(func() {
		c.sendMu.Lock()
		c.closedAt = time.Now()
		close(c.done)
		c.sendMu.Unlock()
		if c.cancel != nil {
			c.cancel()
		}
	})
}

// runChannel authenticates, opens one agent channel and serves it until it
// closes. It returns the uptime of the established channel.
func (a *Agent) runChannel(ctx context.Context) (uptime time.Duration, err error) {
	st, err := a.st.LoadAgent()
	if err != nil {
		return 0, err
	}
	res, err := a.cp.Authenticate(ctx, a.DeviceID(), a.key, st.StateEpoch)
	if errors.Is(err, cpclient.ErrUnknownDevice) {
		// The control plane keeps a tombstone for every removed device for
		// up to a year, so an unknown device without a recorded removal
		// notice keeps its data; an operator runs `ownsand-agent reset`.
		a.logger.Error("authentication failed: the control plane does not know this device; keeping local data")
		a.setConnected(ctx, false)
		return 0, err
	}
	if err != nil {
		a.logger.Warn("authentication failed", "error", err)
		return 0, err
	}
	if res.Removal != nil {
		a.logger.Info("authentication returned a removal notice")
		a.requestRemoval()
		return 0, nil
	}
	a.logger.Info("authenticated", "device_id", a.DeviceID(), "credential_expires_in_s", int64(res.Session.ExpiresIn.Seconds()))

	// One sample is the authoritative result of both initial reports. A
	// runtime that defers a probe (an image install holds its lock) has no
	// answer yet, and reporting that image as missing would make the
	// scheduler reject pinned creates on this device. Retry through the
	// reconnect back-off instead of opening a channel.
	initialCapabilities, deferred := a.sampleCapabilities(ctx)
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if len(deferred) > 0 {
		return 0, deferredProbeError(deferred)
	}

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream := a.cp.Agent.Channel(cctx)
	cpclient.SetBearer(stream.RequestHeader(), res.Session.Credential)
	guestclient.CloseOnDone(cctx, stream)

	a.mu.Lock()
	a.generation++
	c := &conn{gen: a.generation, queue: make(chan *ownsandv1.AgentEnvelope, sendQueue), done: make(chan struct{}), cancel: cancel, logger: a.logger, acked: time.Now()}
	a.conn = c
	a.mu.Unlock()
	var establishedAt time.Time
	defer func() {
		c.close()
		if !establishedAt.IsZero() && c.closedAt.After(establishedAt) {
			uptime = c.closedAt.Sub(establishedAt)
		}
		a.mu.Lock()
		if a.conn == c {
			a.conn = nil
		}
		a.mu.Unlock()
		a.dataPath.ChannelLost(c)
		// Publish the disconnect even when cancellation closed the channel.
		a.setConnected(context.WithoutCancel(ctx), false)
		a.logger.Info("agent channel disconnected", "generation", c.gen)
	}()

	initialCapabilities.HostLoad = c.load.Sample()
	initialCapabilities.NewWorkPaused = a.NewWorkPaused()
	a.setCapabilities(cctx, c, initialCapabilities.GetCapabilities())
	initialReportAt := time.Now()
	a.mu.Lock()
	a.reportSeq++
	seq := a.reportSeq
	a.mu.Unlock()
	report := stateReportRequest(a.Sandboxes.StateReport(seq, initialCapabilities.GetCapabilities().GetBuiltBaseImages()))
	var paging chan *ownsandv1.StateReportPaging
	if proto.Size(report) > legacyStateReportBytes {
		paging = make(chan *ownsandv1.StateReportPaging, 1)
	}

	// Write the initial report before draining the queue so a heartbeat or
	// update cannot appear between pages.
	writerErr := make(chan error, 1)
	go func(paging <-chan *ownsandv1.StateReportPaging) {
		capabilities := &ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{
			Message: &ownsandv1.AgentEnvelope_CapabilityReport{CapabilityReport: initialCapabilities},
		}}
		err := stream.Send(capabilities)
		if err == nil {
			err = sendInitialStateReport(cctx, stream.Send, report, paging)
		}
		if err != nil {
			writerErr <- err
			c.close()
			return
		}
		for {
			select {
			case <-c.done:
				writerErr <- errors.New("agent channel closed")
				cancel()
				return
			case env := <-c.queue:
				if err := stream.Send(&ownsandv1.ChannelRequest{Envelope: env}); err != nil {
					writerErr <- err
					c.close()
					cancel()
					return
				}
			}
		}
	}(paging)

	a.dataPath.ChannelOpened(c)

	go a.heartbeats(cctx, c, cancel, initialReportAt, initialCapabilities)

	for {
		resp, err := stream.Receive()
		if err != nil {
			select {
			case werr := <-writerErr:
				return 0, werr
			default:
			}
			if cctx.Err() != nil && ctx.Err() == nil {
				return 0, errors.New("agent channel lost")
			}
			return 0, err
		}
		// The first response confirms that the control plane accepted the stream.
		// Report the connection only now: a stream that is pending or fails
		// before this point keeps the status disconnected and leaves
		// LastConnected unchanged.
		if establishedAt.IsZero() {
			establishedAt = time.Now()
			a.setConnected(ctx, true)
			a.logger.Info("agent channel connected", "generation", c.gen)
		}
		if env := resp.GetEnvelope(); env != nil {
			if cfg := env.GetConfiguration(); cfg != nil && paging != nil {
				paging <- cfg.GetStateReportPaging()
				paging = nil
			}
			a.dispatch(cctx, ctx, c, env)
		}
	}
}

// heartbeats sends a heartbeat every interval. A separate watchdog closes the
// channel when no acknowledgement arrives within the acknowledgement timeout,
// so that the deadline does not depend on the send ticks.
func (a *Agent) heartbeats(ctx context.Context, c *conn, cancel context.CancelFunc, lastCap time.Time, lastReport *ownsandv1.CapabilityReport) {
	t := time.NewTicker(a.opts.HeartbeatInterval)
	defer t.Stop()
	// A slow probe cannot delay a heartbeat. Keep at most one request
	// pending while the worker probes or writes the local status.
	probe := make(chan struct{}, 1)
	go a.refreshCapabilities(ctx, c, probe, lastCap, lastReport)
	go a.ackWatchdog(ctx, c, cancel)
	var seq uint64
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case <-t.C:
		}
		seq++
		state, target := a.updater.State()
		c.mu.Lock()
		c.sentHB = seq
		c.mu.Unlock()
		if !c.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{
			Sequence: seq, UpdateState: state, UpdateTargetVersion: target,
			HostLoad: c.load.Sample(), NewWorkPaused: a.NewWorkPaused(),
		}}}) {
			return
		}
		select {
		case probe <- struct{}{}:
		default:
		}
	}
}

// ackWatchdog closes the channel at the acknowledgement deadline. It re-arms
// its timer for the time that remains after every acknowledgement, and it
// does not share a goroutine with the heartbeat sends or the capability probe.
func (a *Agent) ackWatchdog(ctx context.Context, c *conn, cancel context.CancelFunc) {
	c.mu.Lock()
	acked := c.acked
	c.mu.Unlock()
	t := time.NewTimer(a.opts.AckTimeout - time.Since(acked))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case <-t.C:
		}
		c.mu.Lock()
		acked = c.acked
		c.mu.Unlock()
		remaining := a.opts.AckTimeout - time.Since(acked)
		if remaining <= 0 {
			a.logger.Warn("no heartbeat acknowledgement; treating the agent channel as lost", "generation", c.gen)
			c.close()
			cancel()
			return
		}
		t.Reset(remaining)
	}
}

func (a *Agent) refreshCapabilities(ctx context.Context, c *conn, probe <-chan struct{}, lastCap time.Time, lastReport *ownsandv1.CapabilityReport) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case <-probe:
		}
		if ctx.Err() != nil {
			return
		}
		report, deferred := a.sampleCapabilities(ctx)
		if ctx.Err() != nil {
			return
		}
		if len(deferred) > 0 {
			// The probe could not sample the image; keep what the last
			// report said and probe again on the next heartbeat.
			a.logger.Debug("capability probe deferred; keeping the last reported result", "generation", c.gen, "deferred", deferredBaseImages(deferred))
			retainDeferred(report.GetCapabilities(), lastReport.GetCapabilities(), deferred)
		}
		current, last := report.GetCapabilities(), lastReport.GetCapabilities()
		if time.Since(lastCap) < CapabilityInterval &&
			abs(current.GetFreeDiskBytes()-last.GetFreeDiskBytes()) <= capabilityDiskDelta &&
			sameNonDiskCapabilities(current, last) &&
			!newDiskSetupComplete(current, last) {
			continue
		}
		// Disk can change between the threshold check and the report. Use
		// the value actually queued as the baseline for the next check, and
		// take the setup-complete list again together with it so that the
		// two stay paired.
		current.DiskSetupCompleteSandboxIds, current.FreeDiskBytes = a.sampleFreeDisk()
		if ctx.Err() != nil || !c.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CapabilityReport{CapabilityReport: report}}) {
			return
		}
		lastCap, lastReport = time.Now(), report
		a.setCapabilities(ctx, c, current)
	}
}

// newDiskSetupComplete reports whether current lists a sandbox whose disk
// setup last did not list. The control plane keeps deducting the disk of a
// CREATING sandbox until a sample lists it, so a newly listed sandbox is worth
// a report before the periodic one. A sandbox that dropped out of the list
// (it left CREATING) does not need a report.
func newDiskSetupComplete(current, last *ownsandv1.DeviceCapabilities) bool {
	return slices.ContainsFunc(current.GetDiskSetupCompleteSandboxIds(), func(id string) bool {
		return !slices.Contains(last.GetDiskSetupCompleteSandboxIds(), id)
	})
}

// sampleFreeDisk measures the free disk of the state directory together with
// the sandboxes whose disk setup had completed before the measurement. It
// captures the list first: a sandbox that completes setup between the two
// steps is then not listed, so the measurement is never credited with a setup
// that it may have missed. A failed measurement reports 0 free bytes, and no
// sandbox is listed with it.
func (a *Agent) sampleFreeDisk() ([]string, int64) {
	var ids []string
	if a.Sandboxes != nil {
		ids = a.Sandboxes.DiskSetupCompleteSandboxIDs()
	}
	free, err := a.opts.FreeDisk()
	if err != nil {
		return nil, free
	}
	return ids, free
}

func sameNonDiskCapabilities(current, last *ownsandv1.DeviceCapabilities) bool {
	return current.GetLogicalCpuCount() == last.GetLogicalCpuCount() &&
		current.GetMemoryMib() == last.GetMemoryMib() &&
		current.GetMacosGuestsSupported() == last.GetMacosGuestsSupported() &&
		sameCapabilityList(current.GetGuestOses(), last.GetGuestOses(), cmp.Compare) &&
		sameCapabilityList(current.GetBuiltBaseImages(), last.GetBuiltBaseImages(), cmp.Compare) &&
		sameCapabilityList(current.GetMacosHardwareModels(), last.GetMacosHardwareModels(), bytes.Compare) &&
		sameCapabilityList(current.GetHypervisorChecks(), last.GetHypervisorChecks(), compareHypervisorChecks)
}

// Compare list contents without changing the order in the report or local
// status. Snapshot hardware models can come from a map in a different order.
func sameCapabilityList[T any](current, last []T, compare func(T, T) int) bool {
	if len(current) != len(last) {
		return false
	}
	if slices.CompareFunc(current, last, compare) == 0 {
		return true
	}
	return slices.CompareFunc(slices.SortedFunc(slices.Values(current), compare), slices.SortedFunc(slices.Values(last), compare), compare) == 0
}

func compareHypervisorChecks(current, last *ownsandv1.HypervisorCheck) int {
	if current.GetPassed() != last.GetPassed() {
		if current.GetPassed() {
			return 1
		}
		return -1
	}
	return cmp.Or(cmp.Compare(current.GetCheckId(), last.GetCheckId()), cmp.Compare(current.GetDetail(), last.GetDetail()))
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// errCapabilityProbeDeferred reports that a runtime deferred a probe of the
// initial capability sample.
var errCapabilityProbeDeferred = errors.New("agent: a capability probe was deferred")

func deferredProbeError(deferred []vmruntime.DeferredBaseImage) error {
	errs := []error{errCapabilityProbeDeferred}
	for _, d := range deferred {
		if d.Cause != nil {
			errs = append(errs, d.Cause)
		}
	}
	return errors.Join(errs...)
}

func deferredBaseImages(deferred []vmruntime.DeferredBaseImage) []string {
	names := make([]string, 0, len(deferred))
	for _, d := range deferred {
		names = append(names, d.BaseImage.String())
	}
	return names
}

// retainDeferred replaces the answer of every deferred base image in current
// with the answer of last: the image and its hypervisor check stay as the last
// report said. A deferred probe knows nothing about the image, so the
// placeholder of the runtime must not replace a real sample.
func retainDeferred(current, last *ownsandv1.DeviceCapabilities, deferred []vmruntime.DeferredBaseImage) {
	for _, d := range deferred {
		current.BuiltBaseImages = slices.DeleteFunc(current.BuiltBaseImages, func(b ownsandv1.BaseImage) bool { return b == d.BaseImage })
		if slices.Contains(last.GetBuiltBaseImages(), d.BaseImage) {
			current.BuiltBaseImages = append(current.BuiltBaseImages, d.BaseImage)
			if d.BaseImage == ownsandv1.BaseImage_BASE_IMAGE_MACOS {
				retainMacOSHardwareModels(current, last)
			}
		}
		var previous *ownsandv1.HypervisorCheck
		for _, c := range last.GetHypervisorChecks() {
			if c.GetCheckId() == d.CheckID {
				previous = c
			}
		}
		if previous == nil {
			continue
		}
		for i, c := range current.GetHypervisorChecks() {
			if c.GetCheckId() == d.CheckID {
				current.HypervisorChecks[i] = proto.Clone(previous).(*ownsandv1.HypervisorCheck)
			}
		}
	}
}

// retainMacOSHardwareModels adds the hardware models of last that current does
// not list. The macOS base image supplies a hardware model that the scheduler
// matches against macOS snapshots, so a deferred probe of the image must not
// drop it while it keeps BASE_IMAGE_MACOS. The report lists the model of the
// image together with the models of local snapshots and does not tell them
// apart, so the model of a snapshot that was deleted since the last report can
// stay until the next probe is not deferred.
func retainMacOSHardwareModels(current, last *ownsandv1.DeviceCapabilities) {
	for _, model := range last.GetMacosHardwareModels() {
		if !slices.ContainsFunc(current.GetMacosHardwareModels(), func(m []byte) bool { return bytes.Equal(m, model) }) {
			current.MacosHardwareModels = append(current.MacosHardwareModels, slices.Clone(model))
		}
	}
}

// sampleCapabilities probes the runtime. The second result lists the base
// images that the runtime could not sample; the report holds no answer for
// them.
func (a *Agent) sampleCapabilities(ctx context.Context) (*ownsandv1.CapabilityReport, []vmruntime.DeferredBaseImage) {
	caps := a.rt.Capabilities(ctx)
	a.Sandboxes.SetHypervisorChecks(caps.Checks)
	caps.MacOSHardwareModels = a.macOSHardwareModels(caps.MacOSHardwareModels)
	setupComplete, free := a.sampleFreeDisk()
	return &ownsandv1.CapabilityReport{
		HostOs:               sysinfo.HostOS(),
		Arch:                 sysinfo.Arch(),
		AgentVersion:         version.Version,
		ResumeFenceSupported: true,
		PauseFenceSupported:  true,
		NewWorkPaused:        a.NewWorkPaused(),
		Capabilities: &ownsandv1.DeviceCapabilities{
			LogicalCpuCount:             sysinfo.LogicalCPUs(),
			MemoryMib:                   sysinfo.MemoryMiB(),
			FreeDiskBytes:               free,
			DiskSetupCompleteSandboxIds: setupComplete,
			GuestOses:                   caps.GuestOSes,
			BuiltBaseImages:             caps.BaseImages,
			MacosGuestsSupported:        caps.MacOSGuestsSupported,
			MacosHardwareModels:         caps.MacOSHardwareModels,
			HypervisorChecks:            caps.Checks,
			OptionalMaxTtlSupported:     true,
		},
	}, caps.Deferred
}

// macOSHardwareModels adds the hardware models of the local macOS
// snapshots that the runtime supports to the models of its built image, so
// that the scheduler can place sandboxes from those snapshots here.
func (a *Agent) macOSHardwareModels(models [][]byte) [][]byte {
	checker, ok := a.rt.(vmruntime.MacOSHardwareModelChecker)
	if !ok {
		return models
	}
	seen := map[string]bool{}
	for _, m := range models {
		seen[string(m)] = true
	}
	for _, m := range a.Sandboxes.MacOSHardwareModels() {
		if !seen[string(m)] && checker.MacOSHardwareModelSupported(m) {
			seen[string(m)] = true
			models = append(models, m)
		}
	}
	return models
}

// dispatch handles one envelope of the control plane. chanCtx ends with the
// channel connection that delivered env; agentCtx ends only when the agent
// stops, installs an update or removes the device.
func (a *Agent) dispatch(chanCtx, agentCtx context.Context, c *conn, env *ownsandv1.AgentEnvelope) {
	switch m := env.GetMessage().(type) {
	case *ownsandv1.AgentEnvelope_HeartbeatAck:
		c.mu.Lock()
		// An acknowledgement that the agent processes at or after the
		// deadline does not move it, so that the watchdog still closes the
		// channel when the acknowledgement runs before the watchdog reads.
		if m.HeartbeatAck.GetSequence() <= c.sentHB && m.HeartbeatAck.GetSequence() > 0 && time.Since(c.acked) < a.opts.AckTimeout {
			c.acked = time.Now()
		}
		c.mu.Unlock()
	case *ownsandv1.AgentEnvelope_StateAck:
		switch ack := m.StateAck.GetAck().(type) {
		case *ownsandv1.StateAck_StateReport:
			a.Sandboxes.AckStateReport(ack.StateReport)
		case *ownsandv1.StateAck_SandboxUpdate:
			a.Sandboxes.AckSandboxUpdate(ack.SandboxUpdate)
		}
	case *ownsandv1.AgentEnvelope_Command:
		if _, ok := m.Command.GetCommand().(*ownsandv1.AgentCommand_CleanUp); ok {
			// Signal removal before the channel can exit and Run decides
			// whether to restart. The clean-up command only queues a reply
			// and closes admission here.
			a.handleCommand(chanCtx, agentCtx, m.Command, 0)
			return
		}
		// An update or withdrawal command takes its order here, in receive
		// order, because the commands run in separate goroutines.
		var order uint64
		if isUpdateCommand(m.Command) {
			order = a.updater.NextOrder()
		}
		receipt := a.receiveCommand(m.Command)
		a.commandWorkers.Add(1)
		go func() {
			defer a.commandWorkers.Done()
			a.handleReceivedCommand(chanCtx, agentCtx, m.Command, order, receipt)
		}()
	case *ownsandv1.AgentEnvelope_Configuration:
		cfg := m.Configuration
		a.Sandboxes.SetLimits(cfg.GetLimits())
		a.dataPath.Configure(cfg.GetStunUrls())
		if _, err := a.st.UpdateAgent(func(s *store.AgentState) error { s.STUNURLs = cfg.GetStunUrls(); return nil }); err != nil {
			a.logger.Warn("persist configuration failed", "error", err)
		}
		a.logger.Info("configuration received", "stun_url_count", len(cfg.GetStunUrls()), "vcpu_limit", cfg.GetLimits().GetVcpuCount(), "memory_mib_limit", cfg.GetLimits().GetMemoryMib(), "disk_gib_limit", cfg.GetLimits().GetDiskGib())
	case *ownsandv1.AgentEnvelope_Signaling:
		if offer := m.Signaling.GetOffer(); offer != nil {
			go func() {
				answer := a.dataPath.Offer(chanCtx, c, offer)
				c.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Signaling{Signaling: &ownsandv1.SignalingMessage{
					Message: &ownsandv1.SignalingMessage_Answer{Answer: answer},
				}}})
			}()
		}
	case *ownsandv1.AgentEnvelope_SessionRevocation:
		a.dataPath.Revoke(c, m.SessionRevocation)
		// Acknowledged also when the session or grant already ended.
		c.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RevocationAck{RevocationAck: &ownsandv1.RevocationAck{RevocationId: m.SessionRevocation.GetRevocationId()}}})
	case *ownsandv1.AgentEnvelope_SignedUrlGrant:
		a.deliverURLs(m.SignedUrlGrant)
	case *ownsandv1.AgentEnvelope_RelayGrant:
		if ack := a.dataPath.Grant(c, m.RelayGrant); ack != nil {
			c.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RelayGrantAck{RelayGrantAck: ack}})
		}
	default:
		a.logger.Warn("ignoring an unexpected agent channel message")
	}
}
