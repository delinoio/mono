// SPDX-License-Identifier: FSL-1.1-ALv2

// Package hub keeps the agent channels of the lease holder in memory: one
// current channel per device with its generation, the outbound queue of
// each channel and the waiters for agent answers (command results and,
// later, signaling answers and relay grant acknowledgements). The owning
// contract is the Agent channel section of
// docs/servers-ownsand-api-foundation.md.
package hub

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// outboundQueue is the number of envelopes that may wait for the writer of
// one channel. A full queue means the agent does not read.
const outboundQueue = 256

// DefaultQueueFullWait is how long Send waits for room in a full outbound
// queue before it declares the channel saturated and closes it. A caller
// can legitimately queue more than outboundQueue envelopes in a burst (for
// example the delete commands after a state report), so the wait gives the
// writer time to drain; a stalled agent does not drain and is cut off
// after the wait instead of blocking the caller for ever.
const DefaultQueueFullWait = 5 * time.Second

// ErrQueueFull is the close cause of a channel whose outbound queue stayed
// full for the queue-full wait: the agent does not read its channel.
var ErrQueueFull = errors.New("the agent channel closed because its outbound queue stayed full")

// ErrChannelClosed reports a channel that closed while a caller used it.
var ErrChannelClosed = errors.New("the agent channel closed")

// ErrSendRefused reports a SendIf whose guard refused the envelope at the
// moment of publication. The envelope is not queued, and the channel stays
// open.
var ErrSendRefused = errors.New("the send guard refused the envelope")

// UpdateEvaluationReason identifies the work covered by a pending request.
type UpdateEvaluationReason uint32

const (
	UpdateEvaluationRequired UpdateEvaluationReason = 1 << iota
	UpdateEvaluationHeartbeat
	UpdateEvaluationPendingHeartbeat
)

// Conn is one agent channel.
type Conn struct {
	DeviceID       string
	OrganizationID string
	// Generation increases with every channel the hub registers. It is a
	// process-local counter that restarts with the process; use ID to
	// identify a channel across restarts.
	Generation uint64
	// ID is a UUID v7 that is unique to this channel across control plane
	// restarts. Durable records (for example the owner of a snapshot
	// export) store it to tell later channels from the one they belong to.
	ID string

	out chan *ownsandv1.AgentEnvelope
	// Each token represents a reserved or queued envelope. A writer frees
	// its slot when it takes the envelope from out.
	occupied chan struct{}
	ctx      context.Context
	cancel   context.CancelCauseFunc
	// queueFullWait is the bounded wait of Send on a full queue.
	queueFullWait time.Duration
	// reconciled is set when the server applied the reconnection state
	// report; only then is the device online and eligible.
	reconciled atomic.Bool

	mu sync.Mutex
	// values holds per-channel state of higher layers (for example the
	// last update target sent).
	values map[any]any

	// updateLock serializes the update decisions of the channel, from reading
	// the policy to queueing the command; see LockUpdates.
	updateLock chan struct{}
	// updateRequests holds one wake-up for the reasons in updateReasons.
	updateRequests chan struct{}
	updateReasons  atomic.Uint32
	// configLock serializes the configuration sends of the channel, from
	// reading the device limits to queueing the message; see LockConfig.
	configLock chan struct{}
	// configWaiters counts the senders that are blocked in LockConfig; see
	// ConfigLockWaiters.
	configWaiters atomic.Int32
	// queueFullWaitHook is the optional observer of SetQueueFullWaitHook.
	queueFullWaitHook atomic.Pointer[func()]
	// configSettled is closed once the handler finished the first
	// configuration send, whether it succeeded or failed; see
	// SettleInitialConfiguration.
	configSettled     chan struct{}
	configSettledOnce sync.Once
}

// SetQueueFullWaitHook makes the channel call fn each time a send finds the
// outbound queue full and starts its bounded wait for room, before that wait
// blocks. Tests use it to act only after a send has reached the wait. fn
// runs on the goroutine of the sender, so it must not block. Pass nil to
// remove the hook. An unset hook costs one atomic load per full-queue wait.
func (c *Conn) SetQueueFullWaitHook(fn func()) {
	if fn == nil {
		c.queueFullWaitHook.Store(nil)
		return
	}
	c.queueFullWaitHook.Store(&fn)
}

// Context ends when the channel closes.
func (c *Conn) Context() context.Context { return c.ctx }

// Done is closed when the channel closes.
func (c *Conn) Done() <-chan struct{} { return c.ctx.Done() }

// Close closes the channel with cause.
func (c *Conn) Close(cause error) { c.cancel(cause) }

// ReceiveOutbound waits for the next envelope or returns false when the
// connection closes. A nil envelope is valid and tells the writer to close.
func (c *Conn) ReceiveOutbound() (*ownsandv1.AgentEnvelope, bool) {
	// Prefer closure if it is already visible, even when envelopes remain.
	if c.ctx.Err() != nil {
		return nil, false
	}
	select {
	case env := <-c.out:
		<-c.occupied
		return env, true
	case <-c.Done():
		return nil, false
	}
}

// PendingOutbound returns the number of queued envelopes.
func (c *Conn) PendingOutbound() int { return len(c.out) }

// Reconciled reports whether the state report was applied.
func (c *Conn) Reconciled() bool { return c.reconciled.Load() }

// SetReconciled marks the state report as applied.
func (c *Conn) SetReconciled() { c.reconciled.Store(true) }

// Send queues env for the agent. It fails when the channel closed or ctx
// ended first. When the outbound queue is full, Send waits for the queue
// full wait for room; if the writer frees none, the agent does not read, so
// Send closes the channel with ErrQueueFull and returns that error. The
// close takes the normal disconnect path of the channel handler, so the
// caller (the channel handler or the shared control event worker) is never
// blocked by a stalled agent beyond that wait.
func (c *Conn) Send(ctx context.Context, env *ownsandv1.AgentEnvelope) error {
	return c.SendIf(ctx, env, nil)
}

// SendIf is Send whose guard decides at the moment of publication. The guard
// runs after the send reserved its queue slot, which can take the whole
// queue-full wait, immediately before it queues env. When the guard returns
// false, SendIf queues nothing, returns the slot to the channel and returns
// ErrSendRefused. A caller whose authorization can end while the send waits
// for room uses it to check the authorization again at that moment. The guard
// must be short, in-memory work and must not call the channel. A nil guard
// checks nothing.
func (c *Conn) SendIf(ctx context.Context, env *ownsandv1.AgentEnvelope, guard func() bool) error {
	return c.send(ctx, func() error {
		if err := c.sendError(ctx); err != nil {
			return err
		}
		if guard != nil && !guard() {
			return ErrSendRefused
		}
		c.out <- env
		return nil
	})
}

// send reserves queue capacity before running publish. A successful publish
// transfers the slot to the writer, which releases it when it reads the envelope.
func (c *Conn) send(ctx context.Context, publish func() error) error {
	if err := c.sendError(ctx); err != nil {
		return err
	}
	select {
	case c.occupied <- struct{}{}:
	default:
		timer := time.NewTimer(c.queueFullWait)
		defer timer.Stop()
		if hook := c.queueFullWaitHook.Load(); hook != nil {
			(*hook)()
		}
		select {
		case c.occupied <- struct{}{}:
		case <-c.Done():
			return ErrChannelClosed
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			if err := c.reserveAfterTimeout(ctx); err != nil {
				return err
			}
		}
	}

	if err := publish(); err != nil {
		<-c.occupied
		return err
	}
	return nil
}

// reserveAfterTimeout decides a send whose queue-full wait ended. Go picks
// at random among ready select cases, so the writer may have freed a slot at
// the same moment the timer fired. It returns nil after one non-blocking
// reservation of that slot. Otherwise it returns the closed or canceled error
// without taking a slot, or closes the channel with ErrQueueFull and returns
// that error when the queue is still full.
func (c *Conn) reserveAfterTimeout(ctx context.Context) error {
	if err := c.sendError(ctx); err != nil {
		return err
	}
	select {
	case c.occupied <- struct{}{}:
		return nil
	default:
	}
	// Close keeps the first cause, so an earlier close reason wins.
	c.Close(ErrQueueFull)
	return ErrQueueFull
}

func (c *Conn) sendError(ctx context.Context) error {
	if c.ctx.Err() != nil {
		return ErrChannelClosed
	}
	return ctx.Err()
}

// trySend queues env only when there is room. The caller checks whether
// the channel is closed.
func (c *Conn) trySend(env *ownsandv1.AgentEnvelope) bool {
	select {
	case c.occupied <- struct{}{}:
		c.out <- env
		return true
	default:
		return false
	}
}

// Value returns a per-channel value.
func (c *Conn) Value(key any) any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.values[key]
}

// SetValue stores a per-channel value.
func (c *Conn) SetValue(key, value any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.values == nil {
		c.values = map[any]any{}
	}
	c.values[key] = value
}

// ClaimValue stores a true marker under key and reports whether this call
// stored it. It returns false when an earlier call already claimed key, so
// that exactly one caller performs a once-per-channel action.
func (c *Conn) ClaimValue(key any) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.values == nil {
		c.values = map[any]any{}
	}
	if _, ok := c.values[key]; ok {
		return false
	}
	c.values[key] = true
	return true
}

// RequestUpdateEvaluation records another reason to evaluate the current
// policy and releases. One wake-up covers all pending reasons.
func (c *Conn) RequestUpdateEvaluation(reason UpdateEvaluationReason) {
	c.updateReasons.Or(uint32(reason))
	select {
	case c.updateRequests <- struct{}{}:
	default:
	}
}

// UpdateEvaluationRequests wakes the channel's update worker.
func (c *Conn) UpdateEvaluationRequests() <-chan struct{} { return c.updateRequests }

// TakeUpdateEvaluationReasons removes the pending reasons after a wake-up.
// A producer can signal after this method already took its reason, so a
// wake-up can have no remaining work.
func (c *Conn) TakeUpdateEvaluationReasons() UpdateEvaluationReason {
	return UpdateEvaluationReason(c.updateReasons.Swap(0))
}

// LockUpdates takes the per-channel update lock and returns its release
// function. Hold the lock from reading the policy until the command is queued
// to keep older decisions from overtaking newer ones.
func (c *Conn) LockUpdates(ctx context.Context) (unlock func(), err error) {
	return c.lock(ctx, c.updateLock)
}

// LockConfig takes the per-channel configuration lock and returns its release
// function. The channel handler (when the channel opens) and the control event
// processor (after a change of device limits) both read the limits and queue
// a configuration message for the same channel. Without one lock, a send that
// read older limits can queue its message after the message of a newer
// send, and the agent then keeps the older limits. Hold the lock from reading
// the limits until the message is queued, so the sender that runs later also
// reads the newer committed limits.
func (c *Conn) LockConfig(ctx context.Context) (unlock func(), err error) {
	c.configWaiters.Add(1)
	defer c.configWaiters.Add(-1)
	return c.lock(ctx, c.configLock)
}

func (c *Conn) lock(ctx context.Context, gate chan struct{}) (func(), error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.Done():
		return nil, ErrChannelClosed
	case gate <- struct{}{}:
	}
	unlock := func() { <-gate }
	// The select above picks at random among ready cases, so the gate can win
	// when the channel is already closed or the caller context is done. Check
	// both again and release the gate before any error return.
	if c.ctx.Err() != nil {
		unlock()
		return nil, ErrChannelClosed
	}
	if err := ctx.Err(); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// SettleInitialConfiguration records that the first configuration send of the
// channel ended, with success or with a failure. The channel handler calls it
// once after the send returns. A failed send has already closed the channel,
// so a caller that waits in WaitInitialConfiguration then sees the close. A
// repeat call does nothing.
func (c *Conn) SettleInitialConfiguration() {
	c.configSettledOnce.Do(func() { close(c.configSettled) })
}

// WaitInitialConfiguration blocks until the first configuration send of the
// channel ended, the channel closed or ctx ended. It returns nil only when the
// first send ended before the channel closed, so the configuration envelope is
// queued ahead of anything the caller queues next. It returns
// ErrChannelClosed for a closed channel and the context error for an ended
// ctx. Take no configuration or update lock while waiting: the first
// configuration send holds the configuration lock.
func (c *Conn) WaitInitialConfiguration(ctx context.Context) error {
	select {
	case <-c.configSettled:
	case <-c.Done():
		return ErrChannelClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	// A settled send that failed closed the channel before it settled.
	if c.ctx.Err() != nil {
		return ErrChannelClosed
	}
	return nil
}

// ConfigLockWaiters reports the number of senders that wait in LockConfig for
// the holder to release the lock. A test uses this count to observe that a
// second sender reached the lock. Production code does not read it.
func (c *Conn) ConfigLockWaiters() int { return int(c.configWaiters.Load()) }

// Hub is the registry of agent channels.
type Hub struct {
	mu    sync.Mutex
	conns map[string]*Conn
	gen   uint64
	// listeners run when a channel closes (for example to end the relay
	// connections and grants bound to it).
	closeListeners []func(*Conn)
	// registerListeners run when a channel registers; see OnRegister. The
	// map key is the removal handle of the listener.
	registerListeners map[uint64]func(*Conn)
	nextListener      uint64
	// QueueFullWait is the bounded wait of Send on a full outbound queue
	// for channels registered later; tests shorten it. Set it before the
	// first Register.
	QueueFullWait time.Duration
	// fences holds the per-device fences that are in use (see lockDevice).
	fences map[string]*deviceFence

	// Commands holds the waiters for command results by command ID.
	Commands *Waiters[string, *ownsandv1.AgentCommandResult]
}

// New returns an empty hub.
func New() *Hub {
	return &Hub{conns: map[string]*Conn{}, fences: map[string]*deviceFence{}, QueueFullWait: DefaultQueueFullWait, Commands: NewWaiters[string, *ownsandv1.AgentCommandResult]()}
}

// deviceFence serializes the registration of a new channel of one device
// with the offline write of a closing channel of the same device. refs
// counts the goroutines that hold or wait for mu, so that the hub drops the
// fence of an idle device. registering counts the part of refs that holds or
// waits for mu to register a channel; HoldDevices uses it to see a
// registration that waits behind its fence. h.mu guards both counters.
type deviceFence struct {
	mu          sync.Mutex
	refs        int
	registering int
}

// lockDevice takes the fence of the device and returns its release
// function. The fence is an in-process lock: it never spans an instance, and
// the lease holder is the only instance that has channels.
//
// Lock order: a caller that also locks the device row in Postgres locks the
// row first and the fence second. Register holds no row lock while it waits
// for the fence, so a holder of the row lock that waits for the fence waits
// only for a Register call that needs no further lock.
func (h *Hub) lockDevice(deviceID string) (unlock func()) {
	return h.lockFence(deviceID, false)
}

// lockFence is lockDevice. registering marks the caller as a registration
// for as long as it holds or waits for the fence.
func (h *Hub) lockFence(deviceID string, registering bool) (unlock func()) {
	h.mu.Lock()
	f := h.fences[deviceID]
	if f == nil {
		f = &deviceFence{}
		h.fences[deviceID] = f
	}
	f.refs++
	if registering {
		f.registering++
	}
	h.mu.Unlock()
	f.mu.Lock()
	return func() {
		f.mu.Unlock()
		h.mu.Lock()
		f.refs--
		if registering {
			f.registering--
		}
		if f.refs == 0 {
			delete(h.fences, deviceID)
		}
		h.mu.Unlock()
	}
}

// HoldDevices holds the fences of all deviceIDs while it runs fn, so that no
// channel of any of these devices registers meanwhile; a Register call waits
// until fn returns. It takes the fences in device ID order, so that two
// calls with overlapping sets cannot wait for each other, and it releases
// them when fn returns. fn gets connected, which reports for a device ID
// whether the device has a registered channel or a registration that waits
// for its fence, and it returns the error of fn.
//
// The offline sweep uses it to write the offline state of many devices only
// while none of them has a channel, and to see a channel that wanted to
// register during the write. Lock order is the one of lockDevice: the caller
// locks the device rows first. fn must not call Register, RegisterAdmitted,
// IfNoChannel or HoldDevices.
func (h *Hub) HoldDevices(deviceIDs []string, fn func(connected func(deviceID string) bool) error) error {
	ids := append([]string(nil), deviceIDs...)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	unlocks := make([]func(), 0, len(ids))
	defer func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}()
	for _, id := range ids {
		unlocks = append(unlocks, h.lockDevice(id))
	}
	return fn(h.connectedOrRegistering)
}

// connectedOrRegistering reports whether the device has a registered channel
// or a registration that holds or waits for its fence.
func (h *Hub) connectedOrRegistering(deviceID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns[deviceID] != nil {
		return true
	}
	f := h.fences[deviceID]
	return f != nil && f.registering > 0
}

// RegisteringCount returns the number of Register and RegisterAdmitted calls
// of the device that hold or wait for its fence. A test uses it to observe
// that a registration reached the fence. Production code does not read it.
func (h *Hub) RegisteringCount(deviceID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if f := h.fences[deviceID]; f != nil {
		return f.registering
	}
	return 0
}

// OnClose adds a listener that runs after a channel closed and was removed.
func (h *Hub) OnClose(fn func(*Conn)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeListeners = append(h.closeListeners, fn)
}

// OnRegister adds a listener that runs for every channel the hub registers
// from now on and returns the function that removes it. A test uses it to tie
// a connection to the channel that the hub registered for it. Production code
// does not read it.
//
// The listener runs synchronously inside the registration, after the channel
// is current and before the server handles anything from the channel, and with
// the device's fence held (RegisterAdmitted also holds the lock of its admit
// callback). Registrations of one device therefore reach it in generation
// order. It must return quickly and must not call into the hub or the lease.
func (h *Hub) OnRegister(fn func(*Conn)) (remove func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.registerListeners == nil {
		h.registerListeners = map[uint64]func(*Conn){}
	}
	h.nextListener++
	id := h.nextListener
	h.registerListeners[id] = fn
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.registerListeners, id)
	}
}

// Register adds a new current channel for the device. It closes the
// previous channel of the device, whose later events no longer change the
// device state. Register waits for an IfNoChannel call of the same device
// that is running, so a new channel is never registered between the check
// and the write of that call. It returns nil if the parent context ends
// before registration.
func (h *Hub) Register(parent context.Context, deviceID, orgID string) *Conn {
	unlock := h.lockFence(deviceID, true)
	defer unlock()
	c, _ := h.register(parent, deviceID, orgID)
	return c
}

// RegisterAdmitted registers a new current channel like Register, but only
// when admit runs its argument. It takes the device fence first and calls
// admit with the fence held; admit decides whether to run the registration
// (it returns false when it refuses) and RegisterAdmitted returns nil, nil
// then. If the parent context ends before registration, it returns the
// context error and leaves the current channel open.
// The registration runs inside admit, so admit can make the ownership
// check and the registration one step under its own lock (the lease's
// ownership lock). Because the fence is taken before admit, that lock is
// never held while the call waits for the fence: the fence is held across
// database I/O by IfNoChannel (the offline write of a closing channel), and
// a wait for it under the ownership lock would stall every admission, the
// lease renewal and the loss transition behind that I/O.
//
// Lock order: the device fence, then the lock of admit, then the hub lock.
// admit and the function it runs must not take a fence.
func (h *Hub) RegisterAdmitted(parent context.Context, deviceID, orgID string, admit func(register func()) bool) (*Conn, error) {
	unlock := h.lockFence(deviceID, true)
	defer unlock()
	if err := parent.Err(); err != nil {
		return nil, err
	}
	var c *Conn
	var err error
	if !admit(func() { c, err = h.register(parent, deviceID, orgID) }) {
		return nil, parent.Err()
	}
	return c, err
}

// register adds the channel. The caller holds the device fence.
func (h *Hub) register(parent context.Context, deviceID, orgID string) (*Conn, error) {
	ctx, cancel := context.WithCancelCause(parent)
	// crypto/rand does not fail on supported platforms.
	id, err := uuidv7.NewString()
	if err != nil {
		panic(err)
	}
	c := &Conn{
		DeviceID: deviceID, OrganizationID: orgID, ID: id,
		out: make(chan *ownsandv1.AgentEnvelope, outboundQueue), occupied: make(chan struct{}, outboundQueue),
		ctx: ctx, cancel: cancel,
		queueFullWait: h.QueueFullWait, updateLock: make(chan struct{}, 1), configLock: make(chan struct{}, 1),
		updateRequests: make(chan struct{}, 1), configSettled: make(chan struct{}),
	}
	h.mu.Lock()
	if err := parent.Err(); err != nil {
		h.mu.Unlock()
		cancel(err)
		return nil, err
	}
	h.gen++
	c.Generation = h.gen
	old := h.conns[deviceID]
	h.conns[deviceID] = c
	listeners := make([]func(*Conn), 0, len(h.registerListeners))
	for _, fn := range h.registerListeners {
		listeners = append(listeners, fn)
	}
	h.mu.Unlock()
	if old != nil {
		old.Close(errors.New("replaced by a newer agent channel"))
	}
	for _, fn := range listeners {
		fn(c)
	}
	return c, nil
}

// Unregister removes c and reports whether it was the current channel of
// its device. Only the current channel's close changes the device state.
func (h *Hub) Unregister(c *Conn) bool {
	c.Close(ErrChannelClosed)
	h.mu.Lock()
	current := h.conns[c.DeviceID] == c
	if current {
		delete(h.conns, c.DeviceID)
	}
	listeners := append([]func(*Conn){}, h.closeListeners...)
	h.mu.Unlock()
	for _, fn := range listeners {
		fn(c)
	}
	return current
}

// IfNoChannel runs fn when the device has no registered channel, and
// reports whether it ran. fn runs under the device fence: Register of the
// same device waits until fn returns, and no channel of the device is
// registered while fn runs. A channel that closed and was unregistered uses
// it for the offline write, so that the write cannot take a device offline
// that a replacement channel registered after the unregistration (the
// replacement's state report then sets it online after the write, not
// before). It runs outside the close listeners, which run in Unregister
// without a lock. fn must not call Register of the same device.
func (h *Hub) IfNoChannel(deviceID string, fn func()) bool {
	unlock := h.lockDevice(deviceID)
	defer unlock()
	h.mu.Lock()
	registered := h.conns[deviceID] != nil
	h.mu.Unlock()
	if registered {
		return false
	}
	fn()
	return true
}

// Get returns the current channel of the device, or nil.
func (h *Hub) Get(deviceID string) *Conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.conns[deviceID]
	if c == nil {
		return nil
	}
	select {
	case <-c.Done():
		return nil
	default:
		return c
	}
}

// CloseIfCurrent closes c only while it is the current open channel.
func (h *Hub) CloseIfCurrent(c *Conn, cause error) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns[c.DeviceID] != c || c.ctx.Err() != nil {
		return false
	}
	c.Close(cause)
	return true
}

// SendWithAdmission waits for a queue slot before calling admit. The callback
// calls publish once, under its own state guard, and returns publish's result.
// Publish queues without waiting and checks that c is still the current channel.
func (h *Hub) SendWithAdmission(ctx context.Context, c *Conn, env *ownsandv1.AgentEnvelope, admit func(publish func() error) error) error {
	return h.SendWithGuardedAdmission(ctx, c, env, func(publish func(guard func() error) error) error {
		return admit(func() error { return publish(nil) })
	})
}

// SendWithGuardedAdmission is SendWithAdmission whose publish takes a guard.
// Publish runs the guard after it took the hub lock and checked the channel
// and the send context, immediately before it queues env. A guard error
// rejects the send, and the reserved queue slot returns to the channel. A
// state guard of admit that can change while publish waits for the hub lock
// uses it to decide at the moment of publication. The guard runs under the hub
// lock: it must be short, in-memory work and must not call the hub. A nil
// guard checks nothing.
func (h *Hub) SendWithGuardedAdmission(ctx context.Context, c *Conn, env *ownsandv1.AgentEnvelope, admit func(publish func(guard func() error) error) error) error {
	return c.send(ctx, func() error {
		if err := c.sendError(ctx); err != nil {
			return err
		}
		return admit(func(guard func() error) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.conns[c.DeviceID] != c {
				return ErrChannelClosed
			}
			if err := c.sendError(ctx); err != nil {
				return err
			}
			if guard != nil {
				if err := guard(); err != nil {
					return err
				}
			}
			c.out <- env
			return nil
		})
	})
}

// TrySend queues env immediately on the current channel of the given
// generation. A full queue returns false without waiting or closing the
// channel. A closed or superseded generation returns ErrChannelClosed.
func (h *Hub) TrySend(deviceID string, generation uint64, env *ownsandv1.AgentEnvelope) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.conns[deviceID]
	if c == nil || c.Generation != generation || c.ctx.Err() != nil {
		return false, ErrChannelClosed
	}
	return c.trySend(env), nil
}

// Live returns the current channel when the device's state report was
// applied, or nil.
func (h *Hub) Live(deviceID string) *Conn {
	c := h.Get(deviceID)
	if c == nil || !c.Reconciled() {
		return nil
	}
	return c
}

// LastGeneration returns the highest channel generation assigned so far.
func (h *Hub) LastGeneration() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.gen
}

// All returns every current channel.
func (h *Hub) All() []*Conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*Conn, 0, len(h.conns))
	for _, c := range h.conns {
		out = append(out, c)
	}
	return out
}

// CloseAll closes every channel, for example when the instance loses or
// releases the lease.
func (h *Hub) CloseAll(cause error) {
	for _, c := range h.All() {
		c.Close(cause)
	}
}

// Waiters delivers one value per key to the goroutine that waits for it.
type Waiters[K comparable, V any] struct {
	mu sync.Mutex
	m  map[K]*waiter[V]
}

type waiter[V any] struct {
	ch chan V
	// expired is the optional delivery limit of LimitDelivery.
	expired func() bool
}

// NewWaiters returns an empty waiter set.
func NewWaiters[K comparable, V any]() *Waiters[K, V] {
	return &Waiters[K, V]{m: map[K]*waiter[V]{}}
}

// Register returns the channel that receives the value of key. Call Cancel
// when the waiter gives up.
func (w *Waiters[K, V]) Register(key K) <-chan V {
	ch := make(chan V, 1)
	w.mu.Lock()
	w.m[key] = &waiter[V]{ch: ch}
	w.mu.Unlock()
	return ch
}

// LimitDelivery makes Deliver refuse the value of key once expired reports
// true, so that a waiter with a deadline can tell a value that arrived in
// time from a late one however late it looks at its channel. A value that
// Deliver already accepted stays accepted, and a key without a waiter is
// ignored. expired runs under the lock of w: it must be short, in-memory work
// and must not call w.
func (w *Waiters[K, V]) LimitDelivery(key K, expired func() bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if entry, ok := w.m[key]; ok {
		entry.expired = expired
	}
}

// Deliver hands v to the waiter of key and reports whether it did. It reports
// false when no waiter exists or the delivery limit of the waiter expired.
// Either way, the waiter of key receives no later value.
func (w *Waiters[K, V]) Deliver(key K, v V) bool {
	// The check and the send share one critical section, so that Cancel
	// returns only before or after both.
	w.mu.Lock()
	defer w.mu.Unlock()
	entry, ok := w.m[key]
	if !ok {
		return false
	}
	delete(w.m, key)
	if entry.expired != nil && entry.expired() {
		return false
	}
	// The channel has room for the only value that it receives.
	entry.ch <- v
	return true
}

// Cancel removes the waiter of key. After it returns, no value is delivered to
// that waiter, and a value that Deliver accepted earlier is in its channel.
func (w *Waiters[K, V]) Cancel(key K) {
	w.mu.Lock()
	delete(w.m, key)
	w.mu.Unlock()
}
