// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// withUDPForwarderRequest holds a packet reference for the synchronous callback.
func withUDPForwarderRequest(s *stack.Stack, id stack.TransportEndpointID, pkt *stack.PacketBuffer, handle udp.ForwarderHandler) bool {
	// The pinned gVisor forwarder leaks its request clone. Remove this wrapper
	// when the pinned forwarder releases that clone after the callback.
	// CreateEndpoint queues its own clone before the callback returns.
	pkt.IncRef()
	defer pkt.DecRef()
	return handle(udp.NewForwarderRequest(s, id, pkt))
}

// forwardUDP opens the host flow of one guest UDP flow (by its source and
// destination) after the filter allowed its destination and a flow slot is
// free. The datagram of a new flow beyond the limit is dropped and the guest
// application retries; datagrams of existing flows reach their endpoints
// directly and are not affected. The slot is held until the relay ends.
func (n *Network) forwardUDP(r *udp.ForwarderRequest) bool {
	id := r.ID()
	dst := destination(id.LocalAddress)
	if !n.opts.Filter.Allows(dst) {
		n.logger.Debug("guest UDP flow blocked by the network policy", "destination", dst.String(), "port", id.LocalPort)
		return true
	}
	release, ok := n.limiter.acquire(TransportUDP)
	if !ok {
		return true
	}
	ctx, cancel := context.WithCancel(n.ctx)
	defer cancel()
	n.mu.Lock()
	var f *flow
	if !n.closed {
		f = n.trackFlowLocked(TransportUDP, dst, id.LocalPort, cancel)
	}
	n.mu.Unlock()
	if f == nil {
		release()
		return true
	}
	var wq waiter.Queue
	ep, terr := r.CreateEndpoint(&wq)
	if terr != nil {
		n.untrackFlow(f)
		release()
		return true
	}
	in := gonet.NewUDPConn(&wq, ep)
	out, err := n.dialGuest(ctx, "udp", dst, id.LocalPort)
	if err != nil {
		in.Close()
		n.untrackFlow(f)
		release()
		return true
	}
	idle := n.opts.limits.udpIdle
	if !n.startProxy(f, nil, func() {
		defer release()
		proxyUDP(in, out, idle)
	}, in, out) {
		n.untrackFlow(f)
		release()
	}
	return true
}

// idleTimer tracks the shared idle time of one UDP flow. It stores the
// elapsed time since the flow started, never a wall-clock timestamp, so a
// forward or backward step of the system clock cannot shorten or lengthen the
// idle lifetime. The elapsed source is injected so tests can drive it.
type idleTimer struct {
	elapsed func() time.Duration
	idle    time.Duration
	// last is the elapsed time of the latest datagram, in nanoseconds.
	last atomic.Int64
}

// newMonotonicElapsed returns an elapsed source based on the monotonic clock
// reading that time.Now carries; time.Since ignores wall-clock steps.
func newMonotonicElapsed() func() time.Duration {
	start := time.Now()
	return func() time.Duration { return time.Since(start) }
}

func newIdleTimer(idle time.Duration, elapsed func() time.Duration) *idleTimer {
	t := &idleTimer{elapsed: elapsed, idle: idle}
	t.last.Store(int64(elapsed()))
	return t
}

// touch records a datagram in either direction. The recorded time never moves
// backward, so a slower goroutine cannot undo a newer datagram.
func (t *idleTimer) touch() {
	now := int64(t.elapsed())
	for {
		old := t.last.Load()
		if now <= old || t.last.CompareAndSwap(old, now) {
			return
		}
	}
}

// remaining returns how long the flow may stay idle; zero or less means the
// flow is idle for at least the idle time.
func (t *idleTimer) remaining() time.Duration {
	return t.idle - (t.elapsed() - time.Duration(t.last.Load()))
}

// proxyUDP relays the datagrams of one flow until neither direction
// carried a datagram for idle, or a side fails. Both directions share one
// activity time, so a flow whose traffic goes mostly one way stays open
// while that direction is active. The idle time follows the monotonic clock,
// not the wall clock.
func proxyUDP(in, out net.Conn, idle time.Duration) {
	proxyUDPWithClock(in, out, idle, newMonotonicElapsed())
}

func proxyUDPWithClock(in, out net.Conn, idle time.Duration, elapsed func() time.Duration) {
	timer := newIdleTimer(idle, elapsed)
	done := make(chan struct{}, 2)
	relay := func(dst, src net.Conn) {
		buf := make([]byte, 65535)
		for {
			// The read waits until the flow has been idle for idle since its
			// last datagram in either direction.
			remaining := timer.remaining()
			if remaining <= 0 {
				break
			}
			// time.Now carries a monotonic reading, so the deadline does not
			// follow wall-clock steps either.
			_ = src.SetReadDeadline(time.Now().Add(remaining))
			k, err := src.Read(buf)
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					// The other direction may have moved the deadline.
					continue
				}
				break
			}
			timer.touch()
			if _, err := dst.Write(buf[:k]); err != nil {
				break
			}
		}
		done <- struct{}{}
	}
	go relay(out, in)
	go relay(in, out)
	<-done
	in.Close()
	out.Close()
	<-done
}
