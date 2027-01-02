// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	// shutdownWindow is how long requests in flight can continue after the
	// process is told to stop.
	shutdownWindow = 15 * time.Second
	// recordWindow bounds the wait for cancelled requests to store their
	// outcome before the database closes. It exceeds the settlement limit.
	recordWindow = 15 * time.Second
	// answerWindow is how long cancelled requests have to answer their clients
	// before the connections close.
	answerWindow = time.Second
)

type requestDrainKey struct{}

type requestDrain struct {
	requests context.Context
	active   sync.WaitGroup
}

// serve handles requests on listener until ctx ends, then drains them. It
// returns nil when every request finishes within window. Otherwise it cancels
// the remaining requests, which keep their holds as uncertain, and returns the
// deadline error after they recorded that outcome.
func (g *gateway) serve(ctx context.Context, listener net.Listener, handler http.Handler, window time.Duration) error {
	// Requests do not end with ctx. Cancelling them at the signal would turn
	// healthy work into unsettled work.
	requests, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	g.drain = ctx
	// http.Server.Shutdown does not wait for hijacked (Realtime) connections
	// or shadow mirrors, so track them alongside the handlers.
	drain := &requestDrain{requests: requests}
	base := context.WithValue(requests, requestDrainKey{}, drain)
	srv := http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			drain.active.Add(1)
			defer drain.active.Done()
			handler.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
		ReadTimeout:       2 * time.Minute,
		BaseContext:       func(net.Listener) context.Context { return base },
		// net/http reports recovered handler panics and other internal errors
		// through ErrorLog. Without it, net/http uses the standard log package,
		// which after slog.SetDefault records them through the default handler
		// at INFO instead of ERROR, so shared error reporting misses them.
		ErrorLog: slog.NewLogLogger(slog.Default().Handler(), slog.LevelError),
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	slog.Info("gateway draining", "window", window.String())
	deadline, stop := context.WithTimeout(context.Background(), window)
	defer stop()
	err := srv.Shutdown(deadline)
	<-done
	idle := make(chan struct{})
	go func() { drain.active.Wait(); close(idle) }()
	if err == nil {
		select {
		case <-idle:
			slog.Info("gateway drained")
			return nil
		case <-deadline.Done():
			err = deadline.Err()
		}
	}
	slog.Warn("gateway cancels unfinished requests", "window", window.String())
	cancel()
	record, stopRecord := context.WithTimeout(context.Background(), recordWindow)
	defer stopRecord()
	answer, stopAnswer := context.WithTimeout(record, answerWindow)
	defer stopAnswer()
	_ = srv.Shutdown(answer)
	// Close also releases handlers that are blocked on a slow client.
	_ = srv.Close()
	select {
	case <-idle:
	case <-record.Done():
		slog.Error("gateway stops before all requests recorded their outcome")
	}
	return err
}

// admissionContext ends when parent ends or when the server starts to drain.
// Work that has not reached a provider releases its hold and claim instead of
// starting during a shutdown.
func (g *gateway) admissionContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	if g.drain == nil {
		return ctx, cancel
	}
	stop := context.AfterFunc(g.drain, cancel)
	// AfterFunc cancels asynchronously when the drain already started.
	if g.drain.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}
