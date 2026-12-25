// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// FakeAgent is an in-process device agent on the real agent channel. It
// keeps sandbox records with revisions, answers commands with a default
// behavior that tests can override, and records every envelope it
// receives.
type FakeAgent struct {
	T      testing.TB
	Env    *Env
	Device *Device
	// HostOS, Arch and Capabilities are reported at connect.
	HostOS       ownsandv1.HostOs
	Arch         ownsandv1.Arch
	Capabilities *ownsandv1.DeviceCapabilities
	// AgentVersion is the running agent version reported at connect.
	AgentVersion string
	// Fence support is reported when the next channel opens.
	ResumeFenceSupported bool
	PauseFenceSupported  bool
	// OnCommand, when set, answers a command instead of the default
	// behavior; returning nil sends no result.
	OnCommand func(a *FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult
	// OnGrant answers a relay grant; nil accepts it. Returning nil sends no
	// acknowledgement.
	OnGrant func(g *ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck
	// OnOffer answers a signaling offer; nil answers with a fixed SDP.
	OnOffer func(o *ownsandv1.SignalingOffer) *ownsandv1.SignalingAnswer

	// chanMu guards ctx, cancel, stream, closed and end, which OpenChannel
	// replaces when the agent reconnects while a late command result, Send,
	// Close or Closed call from an earlier stream is still running. Readers
	// take one consistent snapshot with channel; OpenChannel publishes a
	// fully built replacement under the write lock.
	chanMu sync.RWMutex
	ctx    context.Context
	cancel context.CancelFunc
	stream *connect.BidiStreamForClient[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]
	closed chan struct{}
	end    *streamEnd
	// sendMu serializes writes to the stream. Lock order: sendMu, then chanMu.
	sendMu sync.Mutex

	mu sync.Mutex
	// counter is the sandbox revision counter that setSandbox increments.
	counter uint64
	// reportSeq is the report sequence of this agent process. Every state
	// report increments it, independent of counter, as the protocol requires.
	reportSeq uint64
	sandboxes map[string]*ownsandv1.SandboxStateEntry
	snapshots map[string]*ownsandv1.SnapshotStateEntry
	// sandboxGuestOS records the guest OS of each sandbox that DefaultAnswer
	// created. A sandbox that SetSandbox seeded has no entry and is Linux.
	sandboxGuestOS map[string]ownsandv1.GuestOs
	// snapshotMacosHardwareModel and snapshotHasMemoryState override the
	// metadata of the snapshots that DefaultAnswer captures (see
	// SetSnapshotMetadata).
	snapshotMacosHardwareModel []byte
	snapshotHasMemoryState     *bool
	received                   []*ownsandv1.AgentEnvelope
	changed                    chan struct{}
	// openMark is the number of envelopes that the agent had received when
	// OpenChannel started its stream, and openSeq is the sequence of the
	// state report that OpenChannel sent first. Together they identify the
	// acknowledgement of this connection's own initial report: an
	// acknowledgement that an earlier stream of the same agent received
	// is before openMark.
	openMark int
	openSeq  uint64
	// noRevocationAck, when set, makes the read loop skip the revocation
	// acknowledgement (see SetAckRevocations).
	noRevocationAck bool
	// stalls holds the read stalls that are armed now, one per stream (see
	// readStall).
	stalls map[*readStall]struct{}
	// beforeReadiness, when set, runs in Connect after the acknowledgement of
	// the initial state report arrived and before Connect classifies its
	// channel. It is a test-only synchronization point that lets a test change
	// the device in that interval.
	beforeReadiness func()
	// stallAfter, when set, arms the read stall of the stream whose read loop
	// received an envelope that it matches (see StallReadsAfter).
	stallAfter func(*ownsandv1.AgentEnvelope) bool
	// authorization is the Authorization header of the stream that
	// OpenChannel opened last. The write observation (WriteInFlight,
	// HoldServerWrites) identifies the stream by it.
	authorization string
}

// readStall is the read stall of one stream. Only the read loop of that stream
// arms it, and only that read loop's exit or an explicit ResumeReads releases
// it. The gate is nil while the stream is not stalled; the agent lock guards it.
type readStall struct {
	gate chan struct{}
}

// DefaultLinuxCapabilities reports a Linux host that runs Linux guests.
func DefaultLinuxCapabilities() *ownsandv1.DeviceCapabilities {
	return &ownsandv1.DeviceCapabilities{
		LogicalCpuCount: 8, MemoryMib: 16384, FreeDiskBytes: 200 << 30,
		GuestOses:       []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX},
		BuiltBaseImages: []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX},

		OptionalMaxTtlSupported: true,
	}
}

// NewFakeAgent returns an agent for d that is not connected yet. It reports
// failures on the test handle of e.
func (e *Env) NewFakeAgent(d *Device) *FakeAgent {
	return e.NewFakeAgentT(e.T, d)
}

// NewFakeAgentT returns an agent for d that is not connected yet and that
// reports every failure, and registers its cleanup, on t. A subtest that
// builds an agent calls it with its own handle, because a failure that
// reaches the parent test from a subtest aborts the parent and skips the
// sibling subtests.
func (e *Env) NewFakeAgentT(t testing.TB, d *Device) *FakeAgent {
	return &FakeAgent{
		T: t, Env: e, Device: d,
		HostOS: ownsandv1.HostOs_HOST_OS_LINUX, Arch: ownsandv1.Arch_ARCH_AMD64, Capabilities: DefaultLinuxCapabilities(),
		AgentVersion: "1.0.0",
		sandboxes:    map[string]*ownsandv1.SandboxStateEntry{}, snapshots: map[string]*ownsandv1.SnapshotStateEntry{},
		sandboxGuestOS: map[string]ownsandv1.GuestOs{},
		changed:        make(chan struct{}),
	}
}

// Connect authenticates, opens the channel, sends the capability report
// and a full state report, and waits until the server applied it. It first
// waits for the lease and the control event baseline (see
// WaitForChannelAdmission).
//
// The wait is per connection, not per device: Connect returns only after
// the server acknowledged this agent's own initial state report on its own
// stream (matched by report sequence) and the channel that the hub registered
// for this stream is the reconciled channel of the device. Connect identifies
// that channel when the hub registers it, before the acknowledgement exists, so
// a replacement that registers later cannot take its place: the registration
// of the stream is the first channel of the device that the hub registers after
// Connect started to watch (see watchRegistrations), and the opens of fake
// agents of one device must not overlap. A device that already has a
// reconciled channel, as in a replacement, therefore does not count as ready
// until the replacement itself reconciled, and a different live channel that
// replaced this one never makes it ready, whenever it registered. The wait
// fails the test with "channel replaced before ready" when this agent's channel
// is replaced or closes first, and when the acknowledgement does not arrive
// within the bound of WaitFor.
func (a *FakeAgent) Connect() {
	a.T.Helper()
	// OpenChannel waits for the lease only, because tests also use it to
	// open a channel that the server must refuse before the baseline exists.
	// Connect expects an admitted channel, so it waits for the baseline too.
	a.Env.WaitForChannelAdmissionT(a.T)
	h := a.Env.App.Service.Hub
	// Watch before the stream opens, so the registration of this stream is
	// recorded whatever happens to the device afterwards.
	registered := watchRegistrations(h, a.Device.ID)
	defer registered.stop()
	a.OpenChannel()
	a.mu.Lock()
	from, seq := a.openMark, a.openSeq
	a.mu.Unlock()
	a.waitFrom(a.T, from, "the acknowledgement of the initial state report", func(e *ownsandv1.AgentEnvelope) bool {
		ack := e.GetStateAck().GetStateReport()
		return ack != nil && ack.GetReportSequence() == seq
	}, a.Closed())
	if a.beforeReadiness != nil {
		a.beforeReadiness()
	}
	// The acknowledgement came over this agent's own stream, so the hub
	// registered its channel before it. Readiness is a property of that
	// channel, not of whichever channel is live for the device later.
	pinned := registered.first()
	if pinned == nil {
		a.T.Fatalf("the hub registered no channel for device %s although the server acknowledged the state report of the fake agent", a.Device.ID)
	}
	a.Eventually("device online", func() bool {
		switch channelReadiness(h, a.Device.ID, pinned) {
		case channelReady:
			return true
		case channelReplaced:
			a.T.Fatalf("channel replaced before ready: generation %d is no longer the current channel of device %s", pinned.Generation, a.Device.ID)
		}
		if isClosed(a.Closed()) {
			a.T.Fatalf("channel replaced before ready: the fake agent's channel closed before it was ready")
		}
		return false
	})
}

// channelState is the readiness of one pinned agent channel.
type channelState int

const (
	// channelPending is a channel that is current but not reconciled yet.
	channelPending channelState = iota
	// channelReady is the pinned channel being the live channel of the device.
	channelReady
	// channelReplaced is the pinned channel having closed or lost the device
	// to another channel.
	channelReplaced
)

// registrations records the channels that the hub registers for one device
// from the moment of watchRegistrations.
type registrations struct {
	remove func()
	mu     sync.Mutex
	conns  []*hub.Conn
}

// watchRegistrations starts to record the channels that h registers for the
// device. Call stop when the record is no longer needed.
func watchRegistrations(h *hub.Hub, deviceID string) *registrations {
	r := &registrations{}
	r.remove = h.OnRegister(func(c *hub.Conn) {
		if c.DeviceID != deviceID {
			return
		}
		r.mu.Lock()
		r.conns = append(r.conns, c)
		r.mu.Unlock()
	})
	return r
}

// first returns the first channel that the hub registered for the device since
// the watch began, or nil. It stays the same channel when a replacement
// registers later.
func (r *registrations) first() *hub.Conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.conns) == 0 {
		return nil
	}
	return r.conns[0]
}

// stop ends the record.
func (r *registrations) stop() { r.remove() }

// channelReadiness classifies pinned. A different live channel never makes
// pinned ready: it replaces pinned.
func channelReadiness(h *hub.Hub, deviceID string, pinned *hub.Conn) channelState {
	if live := h.Live(deviceID); live == pinned {
		return channelReady
	}
	if cur := h.Get(deviceID); cur != pinned {
		return channelReplaced
	}
	select {
	case <-pinned.Done():
		return channelReplaced
	default:
		return channelPending
	}
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// LeaseWaitTimeout bounds how long test setup waits for the instance lease.
// It matches the bound of Eventually, so a lease that is never acquired
// fails the test instead of stalling it until the package timeout.
const LeaseWaitTimeout = 10 * time.Second

// WaitForLease waits until the instance holds the lease and fails the test
// with the lease error when it does not within LeaseWaitTimeout.
func (e *Env) WaitForLease() {
	e.T.Helper()
	e.WaitForLeaseT(e.T)
}

// WaitForLeaseT is WaitForLease that reports the failure on t, which a
// subtest passes as its own handle.
func (e *Env) WaitForLeaseT(t testing.TB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), LeaseWaitTimeout)
	defer cancel()
	join, err := WaitLease(ctx, e.App.Lease)
	if err != nil {
		// A wait that timed out can leave its goroutine blocked behind a
		// paused admission. Join it when the test cleans up, after the gate
		// released.
		e.leaseWaits.Add(1)
		go func() {
			defer e.leaseWaits.Done()
			join()
		}()
		t.Fatalf("instance lease not acquired: waiting up to %s for the instance lease: %v", LeaseWaitTimeout, err)
	}
}

// WaitForChannelAdmission waits until the instance holds the lease and has
// established the control event baseline of the lease period, which the
// server requires before it admits an agent channel. The lease is held
// before the baseline read of its acquisition callback runs, so a channel
// that opens right after WaitForLease can be refused as unavailable, which a
// fake agent reports as a closed channel. The wait is bounded by
// LeaseWaitTimeout, like WaitForLease.
func (e *Env) WaitForChannelAdmission() {
	e.T.Helper()
	e.WaitForChannelAdmissionT(e.T)
}

// WaitForChannelAdmissionT is WaitForChannelAdmission that reports the
// failure on t, which a subtest passes as its own handle.
func (e *Env) WaitForChannelAdmissionT(t testing.TB) {
	t.Helper()
	e.WaitForLeaseT(t)
	if e.baselineReady == nil {
		return
	}
	wait := LeaseWaitTimeout
	if e.admissionWait > 0 {
		wait = e.admissionWait
	}
	deadline := time.Now().Add(wait)
	for !e.baselineReady() {
		if time.Now().After(deadline) {
			t.Fatalf("the control event baseline was not established within %s", wait)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitForLease waits for l to be held for at most timeout. A timeout is
// reported as a wrapped context.DeadlineExceeded that names the wait. It
// joins the wait goroutine before it returns, so use WaitLease when the
// lease can be blocked behind a paused admission.
func waitForLease(l *lease.Lease, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	join, err := WaitLease(ctx, l)
	if err != nil {
		join()
		return fmt.Errorf("waiting up to %s for the instance lease: %w", timeout, err)
	}
	return nil
}

// WaitLease waits until l is held or ctx ends, and returns the lease error.
// Lease.Wait takes the ownership lock first, and a paused channel admission
// (see GateChannelAdmission) holds that lock, so a direct Lease.Wait call
// cannot observe ctx while the gate is armed. WaitLease runs Lease.Wait in a
// goroutine and returns when ctx ends even if that goroutine is still
// blocked.
//
// The returned join func is never nil and is safe to call more than once. It
// blocks until the goroutine ended. After a ctx error, call it only once the
// blocking condition ended (for example after AdmissionGate.Release),
// because the goroutine cannot end before.
func WaitLease(ctx context.Context, l *lease.Lease) (join func(), err error) {
	result := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		result <- l.Wait(ctx)
	}()
	join = func() { <-done }
	select {
	case err := <-result:
		return join, err
	case <-ctx.Done():
		return join, ctx.Err()
	}
}

// OpenChannel does what Connect does, but does not wait until the server
// applied the state report, for a test where the report is expected to fail.
func (a *FakeAgent) OpenChannel() {
	a.T.Helper()
	a.OpenChannelWithoutStateReport()
	seq := a.SendStateReport()
	a.mu.Lock()
	a.openSeq = seq
	a.mu.Unlock()
}

// OpenChannelWithoutStateReport opens the stream and sends the capability
// report. The caller sends the first state report when its fixture is ready.
func (a *FakeAgent) OpenChannelWithoutStateReport() {
	a.T.Helper()
	a.Env.WaitForLeaseT(a.T)
	cred := a.Env.SessionCredentialT(a.T, a.Device)
	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	a.authorization = "Bearer " + cred
	a.openMark = len(a.received)
	a.mu.Unlock()
	a.T.Cleanup(a.Close)
	// Build the replacement locally and publish it as one unit, so a late
	// Send or Close sees the old channel or the new one, never a mix. The
	// read loop gets its own snapshot and keeps using it for its lifetime.
	next := newAgentStream(ctx, cancel, a.Env.Clients(cred).Agent.Channel(ctx))
	a.publishChannel(next)
	go a.readChannel(next)
	a.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CapabilityReport{CapabilityReport: &ownsandv1.CapabilityReport{
		HostOs: a.HostOS, Arch: a.Arch, AgentVersion: a.AgentVersion, Capabilities: a.Capabilities,
		ResumeFenceSupported: a.ResumeFenceSupported, PauseFenceSupported: a.PauseFenceSupported,
	}}})
}

// agentStream is one consistent snapshot of the stream of an agent.
type agentStream struct {
	ctx    context.Context
	cancel context.CancelFunc
	stream *connect.BidiStreamForClient[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]
	closed chan struct{}
	// end holds the terminal receive error of this stream only, so a stream
	// that a replacement superseded cannot change what the replacement reports.
	end *streamEnd
}

// streamEnd is the terminal state of one stream. The read loop of the stream
// sets err once before it closes the closed channel of the stream, and readers
// look at err only after they observed that channel closed.
type streamEnd struct {
	err error
}

// newAgentStream returns an open stream snapshot with its own terminal state.
func newAgentStream(ctx context.Context, cancel context.CancelFunc, stream *connect.BidiStreamForClient[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) agentStream {
	return agentStream{ctx: ctx, cancel: cancel, stream: stream, closed: make(chan struct{}), end: &streamEnd{}}
}

// channel returns the current stream of the agent as one snapshot.
func (a *FakeAgent) channel() agentStream {
	a.chanMu.RLock()
	defer a.chanMu.RUnlock()
	return agentStream{ctx: a.ctx, cancel: a.cancel, stream: a.stream, closed: a.closed, end: a.end}
}

// publishChannel makes next the current channel of the agent.
func (a *FakeAgent) publishChannel(next agentStream) {
	a.chanMu.Lock()
	defer a.chanMu.Unlock()
	a.ctx, a.cancel, a.stream, a.closed, a.end = next.ctx, next.cancel, next.stream, next.closed, next.end
}

// Close closes the current channel.
func (a *FakeAgent) Close() {
	ch := a.channel()
	if ch.cancel != nil {
		closeStreamOrdered(a.T, "the fake agent channel", ch.cancel, func() {
			a.sendMu.Lock()
			_ = ch.stream.CloseRequest()
			a.sendMu.Unlock()
		}, ch.closed, func() { _ = ch.stream.CloseResponse() })
	}
}

// closeStreamOrdered ends a client stream of a fake. Connect requires that
// operations on the response side of a stream do not run concurrently, and
// the reader goroutine is still inside Receive until the cancellation reaches
// it. So it cancels, closes the request side, waits (bounded) until the
// reader ended, and only then calls closeResponse. When the reader does not
// end in time, it reports the failure and skips closeResponse, so no
// response operation runs concurrently with the reader.
func closeStreamOrdered(t testing.TB, what string, cancel context.CancelFunc, closeRequest func(), readerDone <-chan struct{}, closeResponse func()) {
	cancel()
	closeRequest()
	select {
	case <-readerDone:
		closeResponse()
	case <-time.After(5 * time.Second):
		t.Errorf("%s did not close", what)
	}
}

// Closed is closed when the server ends the channel.
func (a *FakeAgent) Closed() <-chan struct{} { return a.channel().closed }

// CloseErr returns the raw receive error that ended the current channel
// (io.EOF for a clean end), or nil while the current channel is open. The
// error belongs to the current stream: the end of an earlier stream that a
// replacement superseded does not change it. Read it after Closed is closed.
func (a *FakeAgent) CloseErr() error {
	ch := a.channel()
	if ch.closed == nil || ch.end == nil {
		return nil
	}
	select {
	case <-ch.closed:
		return ch.end.err
	default:
		return nil
	}
}

// Send sends one envelope on the current stream of the agent.
//
// A reply to an envelope that a stream received must not use Send: it would
// go out on whatever stream is current when the reply completes. The read loop
// binds each reply to its own stream with sendOn instead.
func (a *FakeAgent) Send(env *ownsandv1.AgentEnvelope) {
	// The stream is resolved after sendMu is held, so a replacement that was
	// published while this call waited for the lock carries the envelope.
	a.sendOnWith(a.channel, env)
}

// sendOn sends env on ch, the stream that received the envelope the caller
// answers, and drops env when ch is closed. A reply that completes after a
// reconnect therefore never appears on the replacement stream: the control
// plane that issued the command on the old stream has already lost it.
// It reports whether env was handed to the stream.
func (a *FakeAgent) sendOn(ch agentStream, env *ownsandv1.AgentEnvelope) bool {
	return a.sendOnWith(func() agentStream { return ch }, env)
}

// sendOnWith takes sendMu, resolves the stream under it and sends env there
// unless that stream is closed. Close cancels the stream before it takes
// sendMu to end the request side, so checking the cancellation under sendMu
// cannot miss a close that ran first.
func (a *FakeAgent) sendOnWith(stream func() agentStream, env *ownsandv1.AgentEnvelope) bool {
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	ch := stream()
	// A fixture can assign only the stream, with no context or reader; such a
	// stream has no close to observe, so it is open.
	if ch.stream == nil || (ch.ctx != nil && ch.ctx.Err() != nil) {
		return false
	}
	select {
	case <-ch.closed:
		return false
	default:
	}
	_ = ch.stream.Send(&ownsandv1.ChannelRequest{Envelope: env})
	return true
}

// Heartbeat sends one heartbeat.
func (a *FakeAgent) Heartbeat(seq uint64) {
	a.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{
		Sequence: seq, UpdateState: ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE,
	}}})
}

// AddSnapshot records a local snapshot for the next state report.
func (a *FakeAgent) AddSnapshot(e *ownsandv1.SnapshotStateEntry) {
	a.mu.Lock()
	a.snapshots[e.GetSnapshotId()] = proto.Clone(e).(*ownsandv1.SnapshotStateEntry)
	a.mu.Unlock()
}

// ForgetSnapshot removes a local snapshot, as after the agent lost the copy.
func (a *FakeAgent) ForgetSnapshot(id string) {
	a.mu.Lock()
	delete(a.snapshots, id)
	a.mu.Unlock()
}

// HasSnapshot reports whether the fake holds a local snapshot.
func (a *FakeAgent) HasSnapshot(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.snapshots[id]
	return ok
}

// SendStateReport sends the agent's records and returns the report sequence
// that the report carries, which the server's acknowledgement repeats.
func (a *FakeAgent) SendStateReport() uint64 {
	a.mu.Lock()
	a.reportSeq++
	seq := a.reportSeq
	report := &ownsandv1.StateReport{ReportSequence: seq, StateEpoch: a.Device.Epoch}
	for _, e := range a.sandboxes {
		report.Sandboxes = append(report.Sandboxes, proto.Clone(e).(*ownsandv1.SandboxStateEntry))
	}
	for _, s := range a.snapshots {
		report.Snapshots = append(report.Snapshots, proto.Clone(s).(*ownsandv1.SnapshotStateEntry))
	}
	report.BuiltBaseImages = a.Capabilities.GetBuiltBaseImages()
	a.mu.Unlock()
	a.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_StateReport{StateReport: report}})
	return seq
}

// StallReadsAfter stops the agent from reading its channel right after it
// received the first envelope that match accepts, until ResumeReads or until
// that stream closes. The stall belongs to the stream whose read loop received
// the envelope: the end of another stream of the agent does not release it.
// The read loop evaluates match under the agent lock and arms the stall before
// it publishes the envelope, so a WaitFor for that envelope returns only when
// the stall is in effect, however far the read loop was in processing earlier
// envelopes. match must not call agent methods.
func (a *FakeAgent) StallReadsAfter(match func(*ownsandv1.AgentEnvelope) bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stallAfter = match
}

// WriteInFlight returns the number of the response write that the server
// has started on the current channel of the agent and has not finished, or 0.
// The server writer is the only goroutine that writes the response, so while
// a write is in flight the writer cannot take another envelope from its
// queue. Over HTTP/2 a write that does not finish is blocked by the
// flow-control credit that a stalled agent withholds. The same number at two
// observations means that this one write stayed in flight in between.
func (a *FakeAgent) WriteInFlight() uint64 {
	a.mu.Lock()
	key := a.authorization
	a.mu.Unlock()
	return a.Env.writes.inFlight(key)
}

// HoldServerWrites delays every response write of the server on the channel
// of the agent until the returned function runs, which models a writer that
// the scheduler does not run. A held write is not in flight yet. The hold also
// ends with the channel's request and when the test ends, so a stream never
// stays held after cleanup.
func (a *FakeAgent) HoldServerWrites() (release func()) {
	a.T.Helper()
	a.mu.Lock()
	key := a.authorization
	a.mu.Unlock()
	if key == "" {
		a.T.Fatal("HoldServerWrites needs an opened channel")
	}
	release = a.Env.writes.hold(key)
	a.T.Cleanup(release)
	return release
}

// ResumeReads lets a stalled agent read its channel again. It releases the
// stall of every stream of the agent that is stalled, including a stream that
// a reconnect superseded, so that no stream stays wedged after the test
// resumed the agent. A stream that ends releases only its own stall, never the
// stall of another stream.
func (a *FakeAgent) ResumeReads() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for s := range a.stalls {
		a.releaseStallLocked(s)
	}
}

// armStallLocked stalls the read loop that owns s. The caller holds a.mu.
func (a *FakeAgent) armStallLocked(s *readStall) {
	if s.gate != nil {
		return
	}
	s.gate = make(chan struct{})
	if a.stalls == nil {
		a.stalls = map[*readStall]struct{}{}
	}
	a.stalls[s] = struct{}{}
}

// releaseStallLocked releases s and forgets it. The caller holds a.mu.
func (a *FakeAgent) releaseStallLocked(s *readStall) {
	if s.gate != nil {
		close(s.gate)
		s.gate = nil
	}
	delete(a.stalls, s)
}

// releaseStall releases s when the read loop that owns it ends.
func (a *FakeAgent) releaseStall(s *readStall) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.releaseStallLocked(s)
}

// read runs the read loop on the current channel.
func (a *FakeAgent) read() { a.readChannel(a.channel()) }

// readChannel runs the read loop on ch, whatever the agent replaces later.
func (a *FakeAgent) readChannel(ch agentStream) {
	defer close(ch.closed)
	// stall is the stall of this stream only. Release it, and nothing else,
	// before reporting that the channel has closed: a replacement stream that
	// the test stalled keeps its stall when this stream ends.
	stall := &readStall{}
	defer a.releaseStall(stall)
	for {
		a.mu.Lock()
		gate := stall.gate
		a.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-ch.ctx.Done():
			}
		}
		resp, err := ch.stream.Receive()
		if err != nil {
			// Publish the error before the deferred close of ch.closed.
			ch.end.err = err
			return
		}
		env := resp.GetEnvelope()
		a.mu.Lock()
		a.received = append(a.received, env)
		// Capture the hooks in the same critical section that publishes the
		// envelope, before the changed channel closes: a test that observes
		// the envelope and then replaces a hook must not change how this
		// envelope is answered.
		onCommand, onGrant, onOffer := a.OnCommand, a.OnGrant, a.OnOffer
		if a.stallAfter != nil && a.stallAfter(env) {
			a.stallAfter = nil
			a.armStallLocked(stall)
		}
		changed := a.changed
		a.changed = make(chan struct{})
		a.mu.Unlock()
		close(changed)
		// Every reply is bound to ch, the stream that received the envelope,
		// not to the stream that is current when the reply completes.
		if cmd := env.GetCommand(); cmd != nil {
			go a.answerOn(ch, cmd, onCommand)
		}
		if g := env.GetRelayGrant(); g != nil {
			go a.ackGrantOn(ch, g, onGrant)
		}
		if o := env.GetSignaling().GetOffer(); o != nil {
			go a.answerOfferOn(ch, o, onOffer)
		}
		if r := env.GetSessionRevocation(); r != nil && !a.skipsRevocationAck() {
			go a.sendOn(ch, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RevocationAck{RevocationAck: &ownsandv1.RevocationAck{RevocationId: r.GetRevocationId()}}})
		}
	}
}

// SetAckRevocations sets whether the agent acknowledges a session revocation
// (the default) or stays silent, like an agent that never answers.
func (a *FakeAgent) SetAckRevocations(ack bool) {
	a.mu.Lock()
	a.noRevocationAck = !ack
	a.mu.Unlock()
}

func (a *FakeAgent) skipsRevocationAck() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.noRevocationAck
}

// SetOnGrant replaces the relay grant hook while the agent runs.
func (a *FakeAgent) SetOnGrant(fn func(g *ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck) {
	a.mu.Lock()
	a.OnGrant = fn
	a.mu.Unlock()
}

// SetOnOffer replaces the signaling hook while the agent runs.
func (a *FakeAgent) SetOnOffer(fn func(o *ownsandv1.SignalingOffer) *ownsandv1.SignalingAnswer) {
	a.mu.Lock()
	a.OnOffer = fn
	a.mu.Unlock()
}

// SendCapabilityReport sends a capability report with a copy of the current
// Capabilities, as a later free-disk sample of the agent. A test sets
// Capabilities.FreeDiskBytes and DiskSetupCompleteSandboxIds before it calls
// this and waits for the server with a heartbeat acknowledgement.
func (a *FakeAgent) SendCapabilityReport() {
	a.mu.Lock()
	caps := proto.Clone(a.Capabilities).(*ownsandv1.DeviceCapabilities)
	a.mu.Unlock()
	a.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CapabilityReport{CapabilityReport: &ownsandv1.CapabilityReport{
		HostOs: a.HostOS, Arch: a.Arch, AgentVersion: a.AgentVersion, Capabilities: caps,
		ResumeFenceSupported: a.ResumeFenceSupported, PauseFenceSupported: a.PauseFenceSupported,
	}}})
}

// SetOnCommand replaces the command hook while the agent runs.
func (a *FakeAgent) SetOnCommand(fn func(a *FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult) {
	a.mu.Lock()
	a.OnCommand = fn
	a.mu.Unlock()
}

// ackGrantOn answers g on ch. The reply is dropped when ch closed first.
func (a *FakeAgent) ackGrantOn(ch agentStream, g *ownsandv1.RelayGrant, hook func(g *ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck) {
	ack := &ownsandv1.RelayGrantAck{GrantId: g.GetGrantId(), Result: ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED, ReplacedGrantId: g.GetReplacesGrantId()}
	if hook != nil {
		ack = hook(g)
	}
	if ack != nil {
		a.sendOn(ch, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RelayGrantAck{RelayGrantAck: ack}})
	}
}

// answerOfferOn answers o on ch. The reply is dropped when ch closed first.
func (a *FakeAgent) answerOfferOn(ch agentStream, o *ownsandv1.SignalingOffer, hook func(o *ownsandv1.SignalingOffer) *ownsandv1.SignalingAnswer) {
	ans := &ownsandv1.SignalingAnswer{SessionId: o.GetSessionId(), Sdp: "v=0 answer"}
	if hook != nil {
		ans = hook(o)
	}
	if ans != nil {
		a.sendOn(ch, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Signaling{Signaling: &ownsandv1.SignalingMessage{
			Message: &ownsandv1.SignalingMessage_Answer{Answer: ans},
		}}})
	}
}

// SetSandbox stores a sandbox record with the next revision and returns a clone.
// The record has no restore path, as a record that no create command made.
func (a *FakeAgent) SetSandbox(id string, state ownsandv1.SandboxState, reason ownsandv1.SandboxEndReason) *ownsandv1.SandboxStateEntry {
	return a.setSandbox(id, state, reason, ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_UNSPECIFIED)
}

// SetSandboxRestorePath is SetSandbox for a record with restorePath, as a
// record that a create command made. A test seeds a paused or running record
// with it to exercise a later pause or resume command.
func (a *FakeAgent) SetSandboxRestorePath(id string, state ownsandv1.SandboxState, reason ownsandv1.SandboxEndReason, restorePath ownsandv1.SandboxRestorePath) *ownsandv1.SandboxStateEntry {
	return a.setSandbox(id, state, reason, restorePath)
}

func (a *FakeAgent) setSandbox(id string, state ownsandv1.SandboxState, reason ownsandv1.SandboxEndReason, restorePath ownsandv1.SandboxRestorePath) *ownsandv1.SandboxStateEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.setSandboxLocked(id, state, reason, restorePath)
}

// keepSandbox stores the next revision of a record that stays on the device,
// with state and reason, and keeps the restore path of the stored record when
// there is one. The real agent keeps the restore path of a sandbox across a
// pause and a resume, because the path describes how the create booted the
// sandbox. A command for an unknown sandbox stores a record with no path.
func (a *FakeAgent) keepSandbox(id string, state ownsandv1.SandboxState, reason ownsandv1.SandboxEndReason) *ownsandv1.SandboxStateEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	restorePath := ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_UNSPECIFIED
	if e := a.sandboxes[id]; e != nil {
		restorePath = e.GetRestorePath()
	}
	return a.setSandboxLocked(id, state, reason, restorePath)
}

// setSandboxLocked replaces the record of a sandbox with the next revision
// and returns a clone. The caller holds a.mu.
func (a *FakeAgent) setSandboxLocked(id string, state ownsandv1.SandboxState, reason ownsandv1.SandboxEndReason, restorePath ownsandv1.SandboxRestorePath) *ownsandv1.SandboxStateEntry {
	a.counter++
	e := &ownsandv1.SandboxStateEntry{
		SandboxId: id, State: state, EndReason: reason,
		Revision:     &ownsandv1.SandboxRevision{Epoch: a.Device.Epoch, Counter: a.counter},
		IdleDeadline: timestamppb.New(time.Now().Add(time.Hour)),
		RestorePath:  restorePath,
	}
	a.sandboxes[id] = e
	return proto.Clone(e).(*ownsandv1.SandboxStateEntry)
}

// SetSnapshotMetadata sets the macOS hardware model and the memory-state flag
// of the snapshots that DefaultAnswer captures from now on. It stores a copy
// of hardwareModel. Without a call, snapshots report no hardware model and
// HasMemoryState true.
func (a *FakeAgent) SetSnapshotMetadata(hardwareModel []byte, hasMemoryState bool) {
	a.mu.Lock()
	a.snapshotMacosHardwareModel = append([]byte(nil), hardwareModel...)
	a.snapshotHasMemoryState = &hasMemoryState
	a.mu.Unlock()
}

// ForgetSandbox removes a sandbox record, as after a lost state directory.
func (a *FakeAgent) ForgetSandbox(id string) {
	a.mu.Lock()
	delete(a.sandboxes, id)
	a.mu.Unlock()
}

// Sandbox returns the agent's record of a sandbox.
func (a *FakeAgent) Sandbox(id string) *ownsandv1.SandboxStateEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e := a.sandboxes[id]; e != nil {
		return proto.Clone(e).(*ownsandv1.SandboxStateEntry)
	}
	return nil
}

// SendUpdate sends a sandbox update for the agent's current record.
func (a *FakeAgent) SendUpdate(e *ownsandv1.SandboxStateEntry) {
	a.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SandboxUpdate{SandboxUpdate: &ownsandv1.SandboxUpdate{Sandbox: e}}})
}

// commandHook returns the current command hook.
func (a *FakeAgent) commandHook() func(a *FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.OnCommand
}

// answerOn answers cmd on ch, the stream that received it, with hook, or with
// the default answer when hook is nil. The read loop passes the hook that was
// set when it received cmd. A hook can hold the answer across a reconnect: the
// result is dropped when ch is closed by then, so the replacement stream
// carries only the replies to its own commands. A hook that sends envelopes
// itself with Send, or calls DefaultAnswer, uses the current stream instead.
func (a *FakeAgent) answerOn(ch agentStream, cmd *ownsandv1.AgentCommand, hook func(a *FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult) {
	var res *ownsandv1.AgentCommandResult
	if hook != nil {
		res = hook(a, cmd)
	} else {
		res = a.defaultAnswerOn(ch, cmd)
	}
	if res != nil {
		res.CommandId = cmd.GetCommandId()
		a.sendOn(ch, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: res}})
	}
}

// DefaultAnswer runs a command on the fake records: creates run, pauses
// pause, resumes run, deletes delete, snapshots become ready, exports
// upload with signed URLs, imports succeed and snapshot deletes remove the
// local record.
func (a *FakeAgent) DefaultAnswer(cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
	return a.defaultAnswerOn(a.channel(), cmd)
}

// defaultAnswerOn is DefaultAnswer for a command that ch received: the signed
// URL request of an export goes out on ch, and is dropped once ch closed. The
// wait for the grant also ends when ch closes, because no grant can arrive on
// it any more.
func (a *FakeAgent) defaultAnswerOn(ch agentStream, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
	switch c := cmd.GetCommand().(type) {
	case *ownsandv1.AgentCommand_CreateSandbox:
		restorePath := ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE
		if c.CreateSandbox.GetSnapshotId() != "" {
			// The fake boots the snapshot disk cold even when memory restore is allowed.
			restorePath = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT
		}
		e := a.setSandbox(c.CreateSandbox.GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, 0, restorePath)
		a.mu.Lock()
		a.sandboxGuestOS[c.CreateSandbox.GetSandboxId()] = c.CreateSandbox.GetGuestOs()
		a.mu.Unlock()
		return &ownsandv1.AgentCommandResult{Result: &ownsandv1.AgentCommandResult_CreateSandbox{CreateSandbox: &ownsandv1.CreateSandboxResult{Sandbox: e}}}
	case *ownsandv1.AgentCommand_PauseSandbox:
		e := a.keepSandbox(c.PauseSandbox.GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0)
		return &ownsandv1.AgentCommandResult{Result: &ownsandv1.AgentCommandResult_Sandbox{Sandbox: &ownsandv1.SandboxCommandResult{Sandbox: e}}}
	case *ownsandv1.AgentCommand_ResumeSandbox:
		e := a.keepSandbox(c.ResumeSandbox.GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, 0)
		return &ownsandv1.AgentCommandResult{Result: &ownsandv1.AgentCommandResult_Sandbox{Sandbox: &ownsandv1.SandboxCommandResult{Sandbox: e}}}
	case *ownsandv1.AgentCommand_DeleteSandbox:
		e := a.SetSandbox(c.DeleteSandbox.GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_DELETED, c.DeleteSandbox.GetEndReason())
		return &ownsandv1.AgentCommandResult{Result: &ownsandv1.AgentCommandResult_Sandbox{Sandbox: &ownsandv1.SandboxCommandResult{Sandbox: e}}}
	case *ownsandv1.AgentCommand_CreateSnapshot:
		entry := &ownsandv1.SnapshotStateEntry{SnapshotId: c.CreateSnapshot.GetSnapshotId(), SourceSandboxId: c.CreateSnapshot.GetSandboxId(),
			State: ownsandv1.SnapshotState_SNAPSHOT_STATE_READY, HasMemoryState: true, SizeBytes: 3 << 20}
		a.mu.Lock()
		entry.GuestOs = ownsandv1.GuestOs_GUEST_OS_LINUX
		if os, ok := a.sandboxGuestOS[entry.SourceSandboxId]; ok && os != ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED {
			entry.GuestOs = os
		}
		entry.MacosHardwareModel = append([]byte(nil), a.snapshotMacosHardwareModel...)
		if a.snapshotHasMemoryState != nil {
			entry.HasMemoryState = *a.snapshotHasMemoryState
		}
		// Store one clone and return another so that a caller that edits the
		// result does not change the record that later state reports send.
		a.snapshots[entry.SnapshotId] = proto.Clone(entry).(*ownsandv1.SnapshotStateEntry)
		a.mu.Unlock()
		return &ownsandv1.AgentCommandResult{Result: &ownsandv1.AgentCommandResult_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotResult{Snapshot: entry}}}
	case *ownsandv1.AgentCommand_ExportSnapshot:
		reqID := cmd.GetCommandId()
		a.sendOn(ch, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SignedUrlRequest{SignedUrlRequest: &ownsandv1.SignedUrlRequest{
			RequestId: reqID, SnapshotId: c.ExportSnapshot.GetSnapshotId(), Operation: ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_UPLOAD, PartNumbers: []int32{1, 2},
		}}})
		env, err := a.waitForEnvelope(0, "signed URL grant", func(env *ownsandv1.AgentEnvelope) bool {
			grant := env.GetSignedUrlGrant()
			return grant != nil && grant.GetRequestId() == reqID
		}, ch.closed)
		if err != nil {
			return &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{
				Code: ownsandv1.ErrorCode_ERROR_CODE_DEADLINE_EXCEEDED, Message: "timed out waiting for signed URL grant",
			}}
		}
		grant := env.GetSignedUrlGrant()
		if grant.GetError() != nil {
			return &ownsandv1.AgentCommandResult{Error: grant.GetError()}
		}
		var parts []*ownsandv1.SnapshotPart
		for _, u := range grant.GetPartUrls() {
			if err := a.uploadPart(u.GetUrl(), ExportPartSize); err != nil {
				return &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{
					Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "failed to parse snapshot part upload URL",
				}}
			}
			// The digest covers the bytes that a fixture serves for the part, so
			// an import that downloads those bytes can verify them against the
			// manifest.
			parts = append(parts, &ownsandv1.SnapshotPart{PartNumber: u.GetPartNumber(), SizeBytes: ExportPartSize, Sha256: ExportPartDigest(u.GetPartNumber())})
		}
		return &ownsandv1.AgentCommandResult{Result: &ownsandv1.AgentCommandResult_ExportSnapshot{ExportSnapshot: &ownsandv1.ExportSnapshotResult{Parts: parts, SizeBytes: 2 << 20}}}
	case *ownsandv1.AgentCommand_ImportSnapshot:
		entry := proto.Clone(c.ImportSnapshot.GetSnapshot()).(*ownsandv1.SnapshotStateEntry)
		// AddSnapshot stores its own clone, so that an edit of the returned
		// result does not change the inventory that later state reports use.
		a.AddSnapshot(entry)
		return &ownsandv1.AgentCommandResult{Result: &ownsandv1.AgentCommandResult_ImportSnapshot{ImportSnapshot: &ownsandv1.ImportSnapshotResult{Snapshot: entry}}}
	case *ownsandv1.AgentCommand_DeleteSnapshot:
		a.mu.Lock()
		delete(a.snapshots, c.DeleteSnapshot.GetSnapshotId())
		a.mu.Unlock()
		return &ownsandv1.AgentCommandResult{}
	case *ownsandv1.AgentCommand_CleanUp, *ownsandv1.AgentCommand_UpdateAgent, *ownsandv1.AgentCommand_WithdrawAgentUpdate:
		return &ownsandv1.AgentCommandResult{}
	}
	return &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNIMPLEMENTED, Message: "unknown command"}}
}

// Received returns the envelopes received so far.
func (a *FakeAgent) Received() []*ownsandv1.AgentEnvelope {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*ownsandv1.AgentEnvelope(nil), a.received...)
}

// WaitFor waits up to 10 seconds for a received envelope that matches and
// returns it.
func (a *FakeAgent) WaitFor(what string, match func(*ownsandv1.AgentEnvelope) bool) *ownsandv1.AgentEnvelope {
	a.T.Helper()
	return a.waitFrom(a.T, 0, what, match, nil)
}

// WaitForT is WaitFor that reports a missing envelope on t, which a subtest
// passes as its own handle so that the failure does not abort the parent.
func (a *FakeAgent) WaitForT(t testing.TB, what string, match func(*ownsandv1.AgentEnvelope) bool) *ownsandv1.AgentEnvelope {
	t.Helper()
	return a.waitFrom(t, 0, what, match, nil)
}

func (a *FakeAgent) waitFrom(t testing.TB, from int, what string, match func(*ownsandv1.AgentEnvelope) bool, abort <-chan struct{}) *ownsandv1.AgentEnvelope {
	t.Helper()
	env, err := a.waitForEnvelope(from, what, match, abort)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return env
}

// waitForEnvelope scans from index from so a wait can ignore earlier streams.
// When abort closes, it scans once more before returning an error. The read
// loop records all envelopes from the stream before closing abort.
func (a *FakeAgent) waitForEnvelope(from int, what string, match func(*ownsandv1.AgentEnvelope) bool, abort <-chan struct{}) (*ownsandv1.AgentEnvelope, error) {
	deadline := time.After(10 * time.Second)
	seen := from
	aborted := false
	for {
		a.mu.Lock()
		envs := a.received[seen:]
		ch := a.changed
		a.mu.Unlock()
		for _, env := range envs {
			seen++
			if match(env) {
				return env, nil
			}
		}
		if aborted {
			return nil, fmt.Errorf("the channel closed while waiting for %s", what)
		}
		select {
		case <-ch:
		case <-abort:
			aborted = true
		case <-deadline:
			return nil, fmt.Errorf("timed out waiting for %s: %w", what, context.DeadlineExceeded)
		}
	}
}

// Commands returns the commands received so far.
func (a *FakeAgent) Commands() []*ownsandv1.AgentCommand {
	var out []*ownsandv1.AgentCommand
	for _, env := range a.Received() {
		if c := env.GetCommand(); c != nil {
			out = append(out, c)
		}
	}
	return out
}

// Eventually polls cond for up to 10 seconds.
func (a *FakeAgent) Eventually(what string, cond func() bool) {
	a.T.Helper()
	Eventually(a.T, what, cond)
}

// Eventually polls cond every 10 ms for up to 10 seconds.
func Eventually(t testing.TB, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ExportPartSize is the size in bytes of every part that the fake agent
// exports.
const ExportPartSize = 1 << 20

// ExportPartBody returns the bytes that a fixture serves for an exported part:
// ExportPartSize bytes of a repeated ASCII line that names the part. The body
// is deterministic and differs for every part number.
func ExportPartBody(partNumber int32) []byte {
	line := []byte(fmt.Sprintf("fake-export-part-%d\n", partNumber))
	return bytes.Repeat(line, ExportPartSize/len(line)+1)[:ExportPartSize]
}

// ExportPartDigest returns the SHA-256 digest of ExportPartBody(partNumber),
// the digest that the fake agent reports in the export manifest.
func ExportPartDigest(partNumber int32) []byte {
	sum := sha256.Sum256(ExportPartBody(partNumber))
	return sum[:]
}

// uploadPart stores an object of size bytes under the key of a signed
// in-memory upload URL (memory://PUT/<key>?expires=<unix>), as the real agent
// uploads the part, so the export verifier finds the reported part. A control
// plane whose object store is not an in-memory store gets no object.
func (a *FakeAgent) uploadPart(signedURL string, size int64) error {
	store, ok := a.Env.opts.Objects.(interface{ PutSized(key string, size int64) })
	if !ok {
		return nil
	}
	u, err := url.Parse(signedURL)
	if err != nil {
		return err
	}
	store.PutSized(strings.TrimPrefix(u.Path, "/"), size)
	return nil
}
