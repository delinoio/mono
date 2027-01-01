// SPDX-License-Identifier: FSL-1.1-ALv2

package management

import (
	"context"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/delinoio/mono/internal/backoff"
)

// desktopPipeListener binds on Accept so the agent can start or wait for
// enrollment while the desktop endpoint is unavailable.
type desktopPipeListener struct {
	ctx    context.Context
	cancel context.CancelFunc
	path   pipeAddr
	logger *slog.Logger
	open   func() (net.Listener, error)

	mu       sync.Mutex
	listener net.Listener
}

func newDesktopPipeListener(ctx context.Context, path string, logger *slog.Logger, open func() (net.Listener, error)) *desktopPipeListener {
	ctx, cancel := context.WithCancel(ctx)
	return &desktopPipeListener{ctx: ctx, cancel: cancel, path: pipeAddr(path), logger: logger, open: open}
}

func (l *desktopPipeListener) Accept() (net.Conn, error) {
	retry := backoff.Backoff{Min: time.Second, Max: 30 * time.Second}
	var retrying bool
	for l.ctx.Err() == nil {
		listener, err := l.bind()
		if l.ctx.Err() != nil {
			break
		}
		if err == nil {
			if retrying {
				l.logger.Info("desktop_listener_recovered", "pipe", l.path.String())
			}
			return listener.Accept()
		}
		retrying = true
		delay := retry.Next()
		l.logger.Warn("desktop_listener_unavailable", "pipe", l.path.String(), "error", err, "retry_after", delay)
		if backoff.Sleep(l.ctx, delay) != nil {
			break
		}
	}
	return nil, net.ErrClosed
}

func (l *desktopPipeListener) bind() (net.Listener, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ctx.Err() != nil {
		return nil, net.ErrClosed
	}
	if l.listener == nil {
		listener, err := l.open()
		if err != nil {
			return nil, err
		}
		l.listener = listener
	}
	return l.listener, nil
}

func (l *desktopPipeListener) Close() error {
	l.cancel()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.listener == nil {
		return nil
	}
	err := l.listener.Close()
	l.listener = nil
	return err
}

func (l *desktopPipeListener) Addr() net.Addr { return l.path }

type pipeAddr string

func (p pipeAddr) Network() string { return "pipe" }
func (p pipeAddr) String() string  { return string(p) }
