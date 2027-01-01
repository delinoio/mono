// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netstack"
)

// attachNetwork starts the userspace network stack of v and connects it to
// the guest's network tunnel. The first connection must succeed; later
// connection losses redial while the VM runs.
func (r *Runtime) attachNetwork(ctx context.Context, v *vm) error {
	mac, err := netstack.RandomMAC()
	if err != nil {
		return err
	}
	if v.gatewayMAC == nil {
		if v.gatewayMAC, err = netstack.RandomMAC(); err != nil {
			return err
		}
	}
	stack, err := netstack.New(netstack.Options{SandboxID: v.id, Link: guestLink, GuestMAC: mac, GatewayMAC: v.gatewayMAC, Filter: r.filter, Logger: r.logger})
	if err != nil {
		return err
	}
	v.mu.Lock()
	// done is owned by this call and the tunnel worker. stopVM clears
	// v.netDone, so the worker must never read it.
	done := make(chan struct{})
	v.net = stack
	v.netDone = done
	v.mu.Unlock()
	tctx, cancel := context.WithTimeout(ctx, tunnelTimeout)
	defer cancel()
	var conn net.Conn
	for {
		conn, err = v.dialTunnel(tctx)
		if err == nil {
			break
		}
		select {
		case <-tctx.Done():
			close(done)
			return fmt.Errorf("hcsrt: connect the network tunnel: %w", err)
		case <-v.exited:
			close(done)
			return errors.New("hcsrt: the VM stopped before the network tunnel connected")
		case <-time.After(100 * time.Millisecond):
		}
	}
	go r.runTunnel(v, stack, conn, done)
	return nil
}

// runTunnel serves the tunnel connections of v until the VM stops and then
// closes done. done is a parameter, not read from v, because stopVM clears
// v.netDone and may run before this goroutine starts.
func (r *Runtime) runTunnel(v *vm, stack *netstack.Network, conn net.Conn, done chan struct{}) {
	defer close(done)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-v.stopping:
		case <-v.exited:
		}
		cancel()
	}()
	for {
		if conn != nil {
			r.logger.Info("network tunnel connected", "sandbox_id", v.id)
			err := stack.Serve(ctx, conn, netstack.FramingLengthPrefixed)
			conn.Close()
			if ctx.Err() != nil {
				return
			}
			r.logger.Warn("network tunnel ended; reconnecting", "sandbox_id", v.id, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
		c, err := v.dialTunnel(ctx)
		if err != nil {
			r.logger.Warn("network tunnel reconnect failed", "sandbox_id", v.id, "error", err)
			conn = nil
			continue
		}
		conn = c
	}
}
