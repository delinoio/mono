// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sysinfo"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/version"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/protos/delino/ownsand/channelinventory"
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
	cancel           context.CancelFunc
	logger           *slog.Logger
	once             sync.Once
	mu               sync.Mutex
	acked            time.Time
	sentHB           uint64
	inventoryPending atomic.Bool
}

func (c *conn) Generation() uint64    { return c.gen }
func (c *conn) Done() <-chan struct{} { return c.done }

// Send queues env. It never blocks: a full queue closes the channel and
// cancels its stream, even when the writer is blocked in a send, so a stalled
// control plane leads to a reconnect and a full state report.
func (c *conn) Send(env *ownsandv1.AgentEnvelope) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	select {
	case c.queue <- env:
		return true
	default:
		c.logger.Warn("agent channel send queue full", "generation", c.gen, "queue_size", cap(c.queue))
		c.close()
		return false
	}
}

// close ends the connection once: it signals done and cancels the stream.
func (c *conn) close() {
	c.once.Do(func() {
		close(c.done)
		if c.cancel != nil {
			c.cancel()
		}
	})
}

// runChannel authenticates, opens one agent channel and serves it until it
// closes.
func (a *Agent) runChannel(ctx context.Context) error {
	st, err := a.st.LoadAgent()
	if err != nil {
		return err
	}
	res, err := a.cp.Authenticate(ctx, a.DeviceID(), a.key, st.StateEpoch)
	if errors.Is(err, cpclient.ErrUnknownDevice) {
		// The control plane keeps a tombstone for every removed device for
		// up to a year, so an unknown device without a recorded removal
		// notice keeps its data; an operator runs `ownsand-agent reset`.
		a.logger.Error("authentication failed: the control plane does not know this device; keeping local data")
		a.setConnected(ctx, false)
		return err
	}
	if err != nil {
		a.logger.Warn("authentication failed", "error", err)
		return err
	}
	if res.Removal != nil {
		a.logger.Info("authentication returned a removal notice")
		a.requestRemoval()
		return nil
	}
	a.logger.Info("authenticated", "device_id", a.DeviceID(), "credential_expires_in_s", int64(res.Session.ExpiresIn.Seconds()))

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream := a.cp.Agent.Channel(cctx)
	cpclient.SetBearer(stream.RequestHeader(), res.Session.Credential)
	guestclient.CloseOnDone(cctx, stream)

	a.mu.Lock()
	a.generation++
	a.reportSeq++
	seq := a.reportSeq
	c := &conn{gen: a.generation, queue: make(chan *ownsandv1.AgentEnvelope, sendQueue), done: make(chan struct{}), cancel: cancel, logger: a.logger, acked: time.Now()}
	a.mu.Unlock()
	defer func() {
		c.close()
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

	capability := a.capabilityReport(ctx)
	report := a.Sandboxes.StateReport(seq, capability.GetCapabilities().GetBuiltBaseImages())
	defer a.Sandboxes.DiscardStateReport(seq)
	expected := channelinventory.ReportAck(report)
	multipart := !channelinventory.LegacyFits(report, expected)
	ack := inventoryAck{expected: expected}
	var inventoryTimeout *time.Timer
	if multipart {
		c.inventoryPending.Store(true)
		inventoryTimeout = time.AfterFunc(channelinventory.TransferTimeout, func() {
			a.logger.Warn("inventory transfer timed out", "generation", c.gen)
			c.close()
		})
		defer inventoryTimeout.Stop()
	}

	initial := make(chan []*ownsandv1.AgentEnvelope, 1)
	writerErr := make(chan error, 1)
	go func() {
		send := func(env *ownsandv1.AgentEnvelope) bool {
			if err := stream.Send(&ownsandv1.ChannelRequest{Envelope: env}); err != nil {
				writerErr <- err
				c.close()
				return false
			}
			return true
		}
		// The first send starts the Connect request. The server can then
		// send configuration while the writer waits for the report plan.
		if !send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CapabilityReport{CapabilityReport: capability}}) {
			return
		}
		select {
		case parts := <-initial:
			for _, part := range parts {
				if !send(part) {
					return
				}
			}
		case <-c.done:
			return
		}
		// No incremental updates or command results can overtake the
		// complete initial report, even when the writer is backpressured.
		for {
			select {
			case <-c.done:
				return
			case env := <-c.queue:
				if !send(env) {
					return
				}
			}
		}
	}()

	start := func(parts []*ownsandv1.AgentEnvelope) {
		a.mu.Lock()
		a.conn = c
		a.mu.Unlock()
		initial <- parts
		a.dataPath.ChannelOpened(c)
		a.setConnected(ctx, true)
		a.logger.Info("agent channel connected", "generation", c.gen)
		go a.heartbeats(cctx, c, cancel)
	}

	waitingForConfig := multipart
	if !waitingForConfig {
		start([]*ownsandv1.AgentEnvelope{channelinventory.ReportEnvelope(report)})
		report = nil
	}
	for {
		resp, err := stream.Receive()
		if err != nil {
			select {
			case werr := <-writerErr:
				return werr
			default:
			}
			if cctx.Err() != nil && ctx.Err() == nil {
				return errors.New("agent channel lost")
			}
			return err
		}
		env := resp.GetEnvelope()
		if env == nil {
			continue
		}
		if cfg := env.GetConfiguration(); waitingForConfig && cfg != nil {
			if !cfg.GetMultipartInventorySupported() {
				return errors.New("the retained inventory requires a control plane with multipart inventory support")
			}
			parts, err := channelinventory.ReportParts(report)
			if err != nil {
				return err
			}
			a.dispatch(cctx, ctx, c, env)
			start(parts)
			report = nil
			waitingForConfig = false
			continue
		}
		switch {
		case env.GetInventoryAckPart() != nil:
			if !multipart || waitingForConfig || ack.expected == nil {
				return errors.New("unexpected multipart inventory acknowledgement")
			}
			complete, err := ack.add(env.GetInventoryAckPart())
			if err != nil {
				return err
			}
			if complete {
				inventoryTimeout.Stop()
				a.Sandboxes.AckStateReport(ack.expected)
				ack.expected = nil
				c.mu.Lock()
				c.acked = time.Now()
				c.inventoryPending.Store(false)
				c.mu.Unlock()
			}
		case env.GetStateAck().GetStateReport() != nil:
			if multipart {
				return errors.New("expected a multipart inventory acknowledgement")
			}
			legacy := env.GetStateAck().GetStateReport()
			if ack.expected != nil && legacy.GetReportSequence() == seq {
				a.Sandboxes.AckStateReport(legacy)
				ack.expected = nil
			}
		default:
			a.dispatch(cctx, ctx, c, env)
		}
	}
}

// heartbeats sends a heartbeat every interval, reports capabilities when
// the free disk needs it, and closes the channel when no acknowledgement
// arrived on it within the acknowledgement timeout.
func (a *Agent) heartbeats(ctx context.Context, c *conn, cancel context.CancelFunc) {
	t := time.NewTicker(a.opts.HeartbeatInterval)
	defer t.Stop()
	lastCap := time.Now()
	lastFree, _ := a.opts.FreeDisk()
	var seq uint64
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case <-t.C:
		}
		c.mu.Lock()
		expired := !c.inventoryPending.Load() && time.Since(c.acked) > a.opts.AckTimeout
		c.mu.Unlock()
		if expired {
			a.logger.Warn("no heartbeat acknowledgement; treating the agent channel as lost", "generation", c.gen)
			c.close()
			cancel()
			return
		}
		seq++
		state, target := a.updater.State()
		c.mu.Lock()
		c.sentHB = seq
		c.mu.Unlock()
		c.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{
			Sequence: seq, UpdateState: state, UpdateTargetVersion: target,
		}}})
		free, _ := a.opts.FreeDisk()
		if time.Since(lastCap) >= CapabilityInterval || abs(free-lastFree) > capabilityDiskDelta {
			lastCap, lastFree = time.Now(), free
			c.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CapabilityReport{CapabilityReport: a.capabilityReport(ctx)}})
		}
	}
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func (a *Agent) capabilityReport(ctx context.Context) *ownsandv1.CapabilityReport {
	caps := a.rt.Capabilities(ctx)
	caps.MacOSHardwareModels = a.macOSHardwareModels(caps.MacOSHardwareModels)
	free, _ := a.opts.FreeDisk()
	report := &ownsandv1.CapabilityReport{
		HostOs:               sysinfo.HostOS(),
		Arch:                 sysinfo.Arch(),
		AgentVersion:         version.Version,
		ResumeFenceSupported: true,
		Capabilities: &ownsandv1.DeviceCapabilities{
			LogicalCpuCount:      sysinfo.LogicalCPUs(),
			MemoryMib:            sysinfo.MemoryMiB(),
			FreeDiskBytes:        free,
			GuestOses:            caps.GuestOSes,
			BuiltBaseImages:      caps.BaseImages,
			MacosGuestsSupported: caps.MacOSGuestsSupported,
			MacosHardwareModels:  caps.MacOSHardwareModels,
			HypervisorChecks:     caps.Checks,
		},
	}
	a.setCapabilities(ctx, report.GetCapabilities())
	return report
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
		if m.HeartbeatAck.GetSequence() <= c.sentHB && m.HeartbeatAck.GetSequence() > 0 {
			c.acked = time.Now()
		}
		c.mu.Unlock()
	case *ownsandv1.AgentEnvelope_StateAck:
		switch ack := m.StateAck.GetAck().(type) {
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
		go a.handleReceivedCommand(chanCtx, agentCtx, m.Command, order, receipt)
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
