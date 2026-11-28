// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"context"
	"errors"
	"net"
	"time"
)

const dialTimeout = 10 * time.Second

type guestConnector func() (net.Conn, error)

func dialGuest(ctx context.Context, lookup func() guestConnector, exited <-chan struct{}) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	connect := lookup()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if connect == nil {
		return nil, errors.New("vzrt: the VM has no socket device")
	}

	type result struct {
		conn net.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		// The context can end between the lookup and this goroutine starting.
		if err := ctx.Err(); err != nil {
			ch <- result{err: err}
			return
		}
		conn, err := connect()
		ch <- result{conn: conn, err: err}
	}()
	timer := time.NewTimer(dialTimeout)
	defer timer.Stop()
	select {
	case res := <-ch:
		if err := ctx.Err(); err != nil {
			if res.conn != nil {
				res.conn.Close()
			}
			return nil, err
		}
		return res.conn, res.err
	case <-ctx.Done():
	case <-timer.C:
	case <-exited:
	}
	// Close a connection that completes after the caller gave up.
	go func() {
		if res := <-ch; res.conn != nil {
			res.conn.Close()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("vzrt: connect to the guest helper timed out")
}
