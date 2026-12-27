// SPDX-License-Identifier: FSL-1.1-ALv2

// Command ownsand-api serves the OwnSand control plane.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"sync"
	"syscall"
	"time"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/internal/telemetry"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/config"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
	"github.com/delinoio/mono/servers/ownsand-api/internal/stun"
)

// The end-to-end harness sets this at link time so its locally built
// agents cannot be replaced by a published version during a test.
var useTestReleaseCatalog string

// shutdownTimeout bounds the drain after a signal or listener failure. Long-lived
// streams (the agent channel and relay connections) end with the drain.
const shutdownTimeout = 10 * time.Second

// HTTP server timeouts. The server carries long-lived bidirectional streams
// (the agent channel and RelayAgentService.Connect) and relay server
// streams of up to 14 minutes, so it sets no ReadTimeout or WriteTimeout:
// each RPC bounds its own lifetime (Connect deadlines, the relay limits and
// the heartbeat timeout). readHeaderTimeout bounds the request head and
// idleTimeout an idle keep-alive connection. writeByteTimeout closes an
// HTTP/2 connection that accepts no byte for that long while data waits to
// be written: a relay connection whose writer is blocked on a peer that
// stopped draining its socket ends only through it, because a response write
// deadline cannot interrupt a socket write that the kernel buffers block.
const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
	writeByteTimeout  = 30 * time.Second
)

// usageFlushTimeout bounds the whole usage finish after the HTTP drain: the
// wait for the producers that can still record usage (at most
// usageDrainTimeout of it) and the last usage counter write, which gets the
// rest.
const usageFlushTimeout = 10 * time.Second

// usageDrainTimeout bounds the wait for producers that can still record usage
// after the HTTP drain. The service reports an incomplete drain if a producer
// is still running at the deadline.
const usageDrainTimeout = 5 * time.Second

// errUsageDrainIncomplete is returned by run when producers that can record
// usage were still running when the usage drain ended, so the final flush
// may miss their usage.
var errUsageDrainIncomplete = errors.New("usage drain incomplete")

// usageFinisher is the part of the application that finishes usage metering
// at shutdown.
type usageFinisher interface {
	DrainUsage(ctx context.Context) error
	FlushUsageFinal(ctx context.Context) error
}

// finishUsage runs after the HTTP server stopped. RPCs that ended during the
// HTTP drain recorded usage after the metering worker stopped, so it waits
// (bounded by drainTimeout) for the producers that can still record usage,
// then writes the counts and closes the recorder within the flush timeout.
// It returns errUsageDrainIncomplete when the drain ended before those
// producers finished: their usage may be lost and a count that arrives after
// the flush is logged by the recorder. It also returns the final flush error
// if the write fails or does not return in time.
func finishUsage(a usageFinisher, logger *slog.Logger, flushTimeout, drainTimeout time.Duration) error {
	flushCtx, cancel := context.WithTimeout(context.Background(), flushTimeout)
	defer cancel()
	var incomplete error
	drainCtx, cancelDrain := context.WithTimeout(flushCtx, drainTimeout)
	if derr := a.DrainUsage(drainCtx); derr != nil {
		logger.Error("usage_drain_incomplete", slog.Any("error", derr))
		incomplete = fmt.Errorf("%w: %w", errUsageDrainIncomplete, derr)
	}
	cancelDrain()
	if ferr := flushUsageFinal(flushCtx, a); ferr != nil {
		logger.Error("usage_final_flush_failed", slog.Any("error", ferr))
		return errors.Join(incomplete, ferr)
	}
	return incomplete
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		os.Exit(1)
	}
}

func run() (runErr error) {
	logger := slog.Default()
	var shutdownTelemetry func(context.Context) error
	// Log the final result after application cleanup, while OTLP can still
	// accept the record and flush it during shutdown.
	defer func() { finalizeRun(boundedRecordLogger(logger, shutdownRecordWait), runErr, shutdownTelemetry) }()

	cfg, err := config.Load(os.LookupEnv)
	if err != nil {
		return err
	}
	tel, err := telemetry.New(context.Background(), telemetry.Options{ServiceName: "ownsand-api", Level: cfg.LogLevel.SlogLevel()})
	if err != nil {
		return err
	}
	shutdownTelemetry = tel.Shutdown
	logger = tel.Logger
	slog.SetDefault(logger)

	shutdownSignals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if runtime.GOOS != "windows" {
		shutdownSignals = append(shutdownSignals, syscall.SIGQUIT)
	}
	ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals...)
	defer stop()

	database, err := db.OpenWithDirect(ctx, cfg.DatabaseURL, cfg.DirectDatabaseURL)
	if err != nil {
		return err
	}
	defer func() {
		closeDatabase(boundedRecordLogger(logger, shutdownRecordWait), database.Close, runErr)
	}()
	if cfg.RunMigrations {
		if err := database.Migrate(ctx, logger); err != nil {
			return err
		}
	}

	var usageClient accountsv1connect.UsageServiceClient
	if cfg.Accounts.Enabled {
		tokens := accounts.NewTokenSource(accounts.TokenConfig{
			Endpoint: cfg.Accounts.TokenEndpoint, ClientID: cfg.Accounts.ClientID, ClientSecret: cfg.Accounts.ClientSecret,
		})
		usageClient = accounts.NewUsageClient(nil, cfg.Accounts.APIOrigin, tokens)
	}

	var objects objectstore.Store
	if cfg.R2.Enabled {
		objects = &objectstore.R2{Endpoint: cfg.R2.Endpoint, Bucket: cfg.R2.Bucket, AccessKeyID: cfg.R2.AccessKeyID, SecretAccessKey: cfg.R2.SecretAccessKey}
	}
	// Post-commit unlinks may run through the public drain, after both
	// the signal context and the background workers have stopped.
	billingUnlinkCtx, stopBillingUnlinks := context.WithCancel(context.Background())
	defer stopBillingUnlinks()
	var directory api.Directory
	if cfg.SandRunClientID != "" {
		directory = productaccess.New(cfg.Accounts.APIOrigin, cfg.Accounts.TokenEndpoint, cfg.Accounts.ClientID, cfg.Accounts.ClientSecret, accountsv1.Product_PRODUCT_OWNSAND)
	}
	a, err := app.New(app.Options{
		Directory: directory, SandRunClientID: cfg.SandRunClientID,
		DB:                database,
		SyncAgentReleases: useTestReleaseCatalog != "1",
		Logger:            logger,
		Logto: auth.NewLogtoValidator(auth.LogtoConfig{
			Issuer:   cfg.LogtoIssuer,
			Audience: cfg.LogtoAudience,
			JWKSURL:  cfg.LogtoJWKSURL,
			JWKSFile: cfg.LogtoJWKSFile,
			Logger:   logger,
		}),
		NonceKey:              cfg.NonceKey,
		NonceKeyPrevious:      cfg.NonceKeyPrevious,
		CORSOrigins:           cfg.CORSOrigins,
		ClientAddressMode:     cfg.ClientAddressMode,
		STUNURLs:              cfg.STUNURLs,
		RelayOrigin:           cfg.RelayOrigin,
		Objects:               objects,
		SnapshotPartSizeBytes: cfg.SnapshotPartSizeBytes,
		UsageClient:           usageClient,
		BillingUnlinkContext:  billingUnlinkCtx,
		WriteOwnerUnlinks:     cfg.Accounts.WriteOwnerUnlinks,

		AllowTestRuntimePlacement: cfg.AllowTestRuntimePlacement,

		// The metrics are recorded whether or not the internal listener
		// runs.
		Metrics:        tel.MeterProvider,
		TracerProvider: tel.TracerProvider,
	})
	if err != nil {
		return err
	}

	return withStartupSockets(ctx, cfg, net.Listen, net.ListenPacket,
		func(listener net.Listener, udp net.PacketConn, metricsListener net.Listener) error {
			return serveBoundSockets(ctx, stop, cfg, tel, a, listener, udp, metricsListener, stopBillingUnlinks)
		})
}

// withStartupSockets owns each socket until it calls activate. From that
// point, the serving code owns the sockets and runs the normal shutdown.
func withStartupSockets(ctx context.Context, cfg config.Config,
	listen func(string, string) (net.Listener, error), listenPacket func(string, string) (net.PacketConn, error),
	activate func(net.Listener, net.PacketConn, net.Listener) error) (runErr error) {
	activated := false
	closeSocket := func(socket io.Closer, name string) {
		if !activated {
			if err := socket.Close(); err != nil {
				runErr = errors.Join(runErr, fmt.Errorf("close startup %s socket: %w", name, err))
			}
		}
	}

	if ctx.Err() != nil {
		return nil
	}
	// Only the HTTP and STUN bind errors carry a startup failure reason: they
	// are the addresses another process can take between the choice of a
	// free port and the bind, which a supervisor retries on new ports.
	listener, err := listen("tcp", cfg.Addr)
	if err != nil {
		return classifyBindError(err)
	}
	defer closeSocket(listener, "public HTTP")

	if ctx.Err() != nil {
		return nil
	}
	udp, err := listenPacket("udp", cfg.STUNAddr)
	if err != nil {
		return classifyBindError(err)
	}
	defer closeSocket(udp, "STUN")

	var metricsListener net.Listener
	if cfg.MetricsAddr != "" {
		if ctx.Err() != nil {
			return nil
		}
		metricsListener, err = listen("tcp", cfg.MetricsAddr)
		if err != nil {
			return err
		}
		defer closeSocket(metricsListener, "metrics")
	}

	if ctx.Err() != nil {
		return nil
	}
	activated = true
	return activate(listener, udp, metricsListener)
}

func serveBoundSockets(ctx context.Context, stop func(), cfg config.Config, tel *telemetry.Telemetry, a *app.App,
	listener net.Listener, udp net.PacketConn, metricsListener net.Listener, stopBillingUnlinks context.CancelFunc) error {
	logger := tel.Logger
	// The records of the server lifecycle must not hold shutdown when the log
	// output stalls; the workers and request handlers keep the plain logger.
	lifecycle := boundedRecordLogger(logger, shutdownRecordWait)
	stunServer := stun.New(logger, cfg.STUNRateBytesPerSecond, cfg.STUNRateBurstBytes)
	srv := newServer(a.Handler(), logger)

	workersCtx, stopWorkers := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		a.Run(workersCtx)
	}()
	go func() {
		defer workers.Done()
		if err := stunServer.Serve(workersCtx, udp); err != nil {
			logger.Error("stun_server_failed", slog.Any("error", err))
		}
	}()
	// stopAndWait releases the lease (which closes the agent channels) and
	// stops the workers within workerStopTimeout; it runs before the HTTP
	// drain and again on return.
	stopping := newWorkerStop(lifecycle, stopWorkers, &workers, workerStopTimeout)
	defer stopping.stopAndWait()

	var metricsSrv *http.Server
	metricsAddr := ""
	if metricsListener != nil {
		metricsSrv = newMetricsServer(tel, logger)
		metricsAddr = metricsListener.Addr().String()
	}

	lifecycle.Info("server_started", slog.String("addr", listener.Addr().String()), slog.String("stun_addr", udp.LocalAddr().String()), slog.String("relay_origin", cfg.RelayOrigin), slog.String("log_level", string(cfg.LogLevel)),
		slog.String("client_address_mode", string(cfg.ClientAddressMode)), slog.String("metrics_addr", metricsAddr), slog.Bool("usage_reporting", cfg.Accounts.Enabled),
		slog.Bool("test_runtime_placement", cfg.AllowTestRuntimePlacement),
		slog.Bool("otlp_metrics_export", tel.MetricsExport), slog.Bool("otlp_logs_export", tel.LogsExport), slog.Bool("otlp_traces_export", tel.TracesExport), slog.Bool("error_reports", tel.ErrorReports), slog.Bool("continuous_profiling", tel.Profiling))
	err := runServers(ctx, stop, srv, listener, lifecycle, shutdownTimeout, stopping.stopAndWait, stopBillingUnlinks, a, metricsSrv, metricsListener)
	return joinDistinct(err, stopping.err())
}

func finalizeRun(logger *slog.Logger, runErr error, shutdownTelemetry func(context.Context) error) {
	if runErr != nil {
		logServerExited(logger, runErr)
	}
	if shutdownTelemetry == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), telemetry.ShutdownTimeout)
	defer cancel()
	_ = shutdownTelemetry(ctx)
}

// runServers drains public HTTP and finishes usage before closing metrics.
// A metrics failure starts the same shutdown as a termination signal.
func runServers(ctx context.Context, stopSignal func(), srv *http.Server, listener net.Listener, logger *slog.Logger,
	timeout time.Duration, beforeDrain func(), afterDrain func(), usage usageFinisher, metricsSrv *http.Server, metricsListener net.Listener) error {
	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var metricsDone chan error
	var metrics *acceptErrorListener
	if metricsSrv != nil {
		metricsDone = make(chan error, 1)
		metrics = &acceptErrorListener{Listener: metricsListener}
		go func() {
			err := metricsSrv.Serve(metrics)
			// Close can make Serve hide the listener's pending Accept error.
			if errors.Is(err, http.ErrServerClosed) {
				err = metrics.terminalErr
			}
			if err != nil {
				logger.Error("metrics_server_failed", slog.Any("error", err))
				err = fmt.Errorf("serve metrics: %w", err)
				cancel()
			}
			metricsDone <- err
		}()
	}

	// stopSignal restores default signal handling, so the next termination
	// signal force-stops the process. The serve path and the watcher below can
	// both reach it, so it runs at most once.
	var stopSignalOnce sync.Once
	restoreSignals := func() { stopSignalOnce.Do(stopSignal) }
	stop := func() {
		// A listener failure can start the drain before any signal arrives.
		// Keep the handler installed so the first signal can be handled.
		if ctx.Err() != nil {
			restoreSignals()
		}
	}
	// A public or metrics listener failure starts the drain without a signal,
	// so serve never sees the signal context end. Restore default handling when
	// the first signal arrives during that drain, so a second signal force-stops
	// the process instead of waiting for the drain to finish.
	signalWatchDone := make(chan struct{})
	signalWatchExited := make(chan struct{})
	go func() {
		defer close(signalWatchExited)
		select {
		case <-ctx.Done():
			restoreSignals()
		case <-signalWatchDone:
		}
	}()
	defer func() {
		close(signalWatchDone)
		<-signalWatchExited
	}()
	err := serve(serveCtx, stop, srv, listener, logger, timeout, beforeDrain)
	afterDrain()
	usageErr := finishUsage(usage, logger, usageFlushTimeout, usageDrainTimeout)
	if metricsDone == nil {
		return errors.Join(err, usageErr)
	}
	closeErr := metricsSrv.Close()
	metricsErr := <-metricsDone
	// Serve closes the listener itself after a permanent Accept error, and
	// metricsSrv.Close then has nothing left to close. The listener keeps that
	// result, so a failed Close is reported exactly once on every path.
	return joinDistinct(err, usageErr, metricsErr, closeErr, metrics.Close())
}

// newMetricsServer returns the internal Prometheus listener. It serves only
// GET /metrics and is never mounted on the public handler.
func newMetricsServer(tel *telemetry.Telemetry, logger *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           tel.MetricsHandler(slog.NewLogLogger(logger.Handler(), slog.LevelError)),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}
}

// newServer returns the HTTP server. It serves HTTP/1.1 and HTTP/2 without
// TLS (h2c): Caddy terminates TLS and proxies h2c, and the bidirectional
// streams need HTTP/2 from end to end.
func newServer(handler http.Handler, logger *slog.Logger) *http.Server {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	return &http.Server{
		Handler:           handler,
		Protocols:         &protocols,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		HTTP2:             &http.HTTP2Config{WriteByteTimeout: writeByteTimeout},
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}
}

// serve runs srv until Serve fails or ctx ends, then drains it within
// timeout. beforeDrain runs first, so the background workers release the
// instance lease and close agent connections before the drain.
func serve(ctx context.Context, stop func(), srv *http.Server, listener net.Listener, logger *slog.Logger, timeout time.Duration, beforeDrain func()) error {
	public := &acceptErrorListener{Listener: listener}
	serveDone := make(chan error, 1)
	go func() {
		err := srv.Serve(public)
		// Shutdown can make Serve return ErrServerClosed before it classifies
		// the listener's pending Accept error.
		if err == http.ErrServerClosed {
			err = public.terminalErr
		}
		serveDone <- err
	}()
	var serveErr error
	select {
	case serveErr = <-serveDone:
		serveDone = nil
	case <-ctx.Done():
		stop()
	}
	logger.Info("server_shutdown_started")
	beforeDrain()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	drainErr := srv.Shutdown(shutdownCtx)
	if errors.Is(drainErr, context.DeadlineExceeded) {
		// Long-lived streams that did not end within the drain are closed.
		drainErr = srv.Close()
	}
	if serveDone != nil {
		serveErr = <-serveDone
	}
	if drainErr == nil {
		logger.Info("server_shutdown_completed")
	}
	// Serve closes the listener itself after a permanent Accept error, and
	// Shutdown then has nothing left to close. The listener keeps that result,
	// so a failed Close is reported exactly once on every path.
	return joinDistinct(serveErr, drainErr, public.Close())
}

// joinDistinct joins the non-nil errors and skips one that an earlier error
// already contains, so a failure that two paths both observed is reported once.
func joinDistinct(errs ...error) error {
	var kept []error
	for _, err := range errs {
		if err == nil || slices.ContainsFunc(kept, func(prev error) bool { return errors.Is(prev, err) }) {
			continue
		}
		kept = append(kept, err)
	}
	return errors.Join(kept...)
}

type acceptErrorListener struct {
	net.Listener
	// Serve calls Accept serially and stops on the first permanent error.
	// The serving goroutine reads terminalErr after Serve returns.
	terminalErr error

	closeOnce sync.Once
	closeErr  error
}

// Close closes the listener once and returns the same result to every caller.
// net/http closes a listener from Serve, Shutdown and Close and keeps only some
// of those results; the caller reads the stored result after Serve returns.
func (l *acceptErrorListener) Close() error {
	l.closeOnce.Do(func() { l.closeErr = l.Listener.Close() })
	return l.closeErr
}

func (l *acceptErrorListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil && !errors.Is(err, net.ErrClosed) {
		// Match net/http's retry rule for the error returned directly by Accept.
		if temporary, ok := err.(net.Error); !ok || !temporary.Temporary() {
			l.terminalErr = err
		}
	}
	return conn, err
}
