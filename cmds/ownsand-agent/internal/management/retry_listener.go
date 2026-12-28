// SPDX-License-Identifier: FSL-1.1-ALv2

package management

import (
	"log/slog"
	"net"
	"sync"
	"time"
)

// retryListener opens its listener when the name becomes free. Any local user
// can take a fixed name first; that must delay desktop management only, never
// stop the service.
type retryListener struct {
	name     string
	open     func() (net.Listener, error)
	logger   *slog.Logger
	first    time.Duration
	longest  time.Duration
	done     chan struct{}
	mu       sync.Mutex
	listener net.Listener
}

// newRetryListener tries to open once before it returns, so that the listener
// normally exists as soon as the service has started. Accept retries with a
// doubling delay from first to longest.
func newRetryListener(name string, open func() (net.Listener, error), logger *slog.Logger, first, longest time.Duration) *retryListener {
	r := &retryListener{name: name, open: open, logger: logger, first: first, longest: longest, done: make(chan struct{})}
	if l, err := open(); err != nil {
		logger.Error("desktop_listener_unavailable", "pipe", name, "error", err)
	} else {
		r.listener = l
	}
	return r
}

func (r *retryListener) Accept() (net.Conn, error) {
	for delay := r.first; ; delay = min(2*delay, r.longest) {
		l, err := r.acquire()
		if l != nil {
			return l.Accept()
		}
		select {
		case <-r.done:
			return nil, net.ErrClosed
		default:
		}
		r.logger.Debug("desktop_listener_retry", "pipe", r.name, "error", err, "retry_in", delay)
		select {
		case <-r.done:
			return nil, net.ErrClosed
		case <-time.After(delay):
		}
	}
}

func (r *retryListener) acquire() (net.Listener, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.done:
		return nil, net.ErrClosed
	default:
	}
	if r.listener == nil {
		l, err := r.open()
		if err != nil {
			return nil, err
		}
		r.listener = l
		r.logger.Info("desktop_listener_recovered", "pipe", r.name)
	}
	return r.listener, nil
}

func (r *retryListener) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.done:
		return nil
	default:
		close(r.done)
	}
	if r.listener == nil {
		return nil
	}
	return r.listener.Close()
}

func (r *retryListener) Addr() net.Addr { return retryAddr(r.name) }

type retryAddr string

func (retryAddr) Network() string  { return "pipe" }
func (a retryAddr) String() string { return string(a) }
