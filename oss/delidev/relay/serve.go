// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// shutdownTimeout limits how long running requests can take after the context is
// done.
const shutdownTimeout = 10 * time.Second

// Serve opens a relay and serves it on the address until the context is done.
// wrap can add a handler in front of the relay; nil adds none.
func Serve(ctx context.Context, addr string, cfg Config, wrap func(http.Handler) http.Handler) error {
	r, err := Open(ctx, cfg)
	if err != nil {
		return err
	}
	defer r.Close()
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	handler := r.Handler()
	if wrap != nil {
		handler = wrap(handler)
	}
	server := NewServer(handler)
	server.RegisterOnShutdown(r.CloseStreams)
	server.ErrorLog = slog.NewLogLogger(r.log.Handler(), slog.LevelWarn)

	workerCtx, stopWorker := context.WithCancel(ctx)
	defer stopWorker()
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); r.Run(workerCtx) }()
	defer func() { stopWorker(); <-workerDone }()

	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	r.log.Info("relay_started", "address", listener.Addr().String(), "apns", cfg.APNs != nil, "fcm", cfg.FCM != nil)
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		_ = server.Close()
	}
	r.log.Info("relay_stopped")
	return nil
}
