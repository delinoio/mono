// SPDX-License-Identifier: FSL-1.1-ALv2

// Command sandrun-api serves the SandRun control plane. The owning contract is
// docs/servers-sandrun-api-foundation.md.
package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pressly/goose/v3"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/internal/flyproxy"
	"github.com/delinoio/mono/servers/internal/logtomachine"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/internal/telemetry"
	"github.com/delinoio/mono/servers/internal/usage"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/config"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/github"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/link"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

// shutdownTimeout bounds the public HTTP drain. Server streams (dev session
// exec, WatchQueue) end with the drain. Clients resume them.
const shutdownTimeout = 10 * time.Second

const migrateQuiescedV9Command = "migrate-quiesced-v9"

// HTTP server timeouts. Server streams run for up to 14 minutes, so the
// server sets no ReadTimeout or WriteTimeout: each RPC bounds its own
// lifetime. readHeaderTimeout bounds the request head, idleTimeout an idle
// keep-alive connection and writeByteTimeout an HTTP/2 connection whose peer
// stopped reading.
const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
	writeByteTimeout  = 30 * time.Second
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == ownsandRollbackCommand {
		os.Exit(runOwnSandRollback(os.Args[2:]))
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	quiescedV9Upgrade := len(os.Args) > 1 && os.Args[1] == migrateQuiescedV9Command
	if quiescedV9Upgrade && len(os.Args) != 2 {
		slog.Error("invalid_arguments", slog.String("usage", "sandrun-api "+migrateQuiescedV9Command))
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, stop, quiescedV9Upgrade); err != nil {
		os.Exit(1)
	}
}

func run(ctx context.Context, stop context.CancelFunc, quiescedV9Upgrade bool) (err error) {
	logger := slog.Default()
	var tel *telemetry.Telemetry
	// Run after worker and database cleanup. Log the exit error before
	// telemetry shutdown so the collector can receive it.
	defer func() {
		if err != nil {
			logger.Error("server_exited", slog.Any("error", err))
		}
		if tel != nil {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), telemetry.ShutdownTimeout)
			defer cancel()
			_ = tel.Shutdown(shutdownCtx)
		}
	}()

	cfg, err := config.Load(os.LookupEnv)
	if err != nil {
		return err
	}
	tel, err = telemetry.New(context.Background(), telemetry.Options{ServiceName: "sandrun-api", Level: cfg.LogLevel.SlogLevel()})
	if err != nil {
		return err
	}
	logger = tel.Logger
	slog.SetDefault(logger)

	database, err := db.OpenWithDirect(ctx, cfg.DatabaseURL, cfg.DirectDatabaseURL)
	if err != nil {
		if !quiescedV9Upgrade && databaseStartupCanceled(ctx, err) {
			stop()
			return nil
		}
		return err
	}
	defer database.Close()
	if quiescedV9Upgrade {
		err = database.MigrateQuiescedV9(ctx, logger)
		return err
	}
	if cfg.RunMigrations {
		if err = database.Migrate(ctx, logger); err != nil {
			if databaseStartupCanceled(ctx, err) {
				stop()
				return nil
			}
			return err
		}
	}
	if ctx.Err() != nil {
		stop()
		return nil
	}

	var gh github.Options
	if g := cfg.GitHub; g != nil {
		gh = github.Options{
			Client: githubapi.New(githubapi.Config{AppID: g.AppID, ClientID: g.ClientID, ClientSecret: g.ClientSecret, PrivateKey: g.PrivateKey, Slug: g.Slug,
				APIOrigin: g.APIOrigin, WebOrigin: g.WebOrigin}, nil, logger, nil),
			WebhookSecret: g.WebhookSecret,
		}
	}

	ownSand := ownsandclient.SDKFactory{BaseURL: cfg.OwnSandAPIOrigin, Logger: logger}
	var directory api.Directory
	var jobs *usage.Client
	if cfg.AccountsURL != "" {
		ownSand.TokenSource = logtomachine.New(cfg.TokenEndpoint, cfg.MachineClientID, cfg.MachineSecret, config.DefaultOwnSandAPIOrigin, productaccess.ManagedScope).Token
		jobs = usage.New(cfg.AccountsURL, cfg.TokenEndpoint, cfg.MachineClientID, cfg.MachineSecret, accounts.ServiceId_SERVICE_ID_SANDRUN, accounts.Meter_METER_SANDRUN_CI_JOB)
		directory = productaccess.New(cfg.AccountsURL, cfg.TokenEndpoint, cfg.MachineClientID, cfg.MachineSecret, accounts.Product_PRODUCT_SANDRUN)
	}
	a, err := app.New(app.Options{
		Billing: jobs, Directory: directory, SandCrewClientID: cfg.SandCrewClientID,
		DB:     database,
		Logger: logger,
		Logto: auth.NewLogtoValidator(auth.LogtoConfig{
			Issuer:   cfg.LogtoIssuer,
			Audience: cfg.LogtoAudience,
			JWKSURL:  cfg.LogtoJWKSURL,
			JWKSFile: cfg.LogtoJWKSFile,
			Logger:   logger,
		}),
		Secrets:           cfg.SecretKeys,
		CORSOrigins:       cfg.CORSOrigins,
		ClientAddressMode: cfg.ClientAddressMode,
		Metrics:           tel.MeterProvider,
		TracerProvider:    tel.TracerProvider,
		Extensions: layers.Extensions(layers.Options{
			OwnSand:        ownSand,
			OwnSandRemoval: link.RemovalOptions{ReclaimLegacy: cfg.ReclaimLegacyOwnSandRemovals},
			GitHub:         gh,
		}, &layers.Layers{}),
	})
	if err != nil {
		return err
	}

	err = startAndServe(ctx, stop, cfg, tel, a.Handler(), listenTCP, a.RunAfterStartup)
	return err
}

// databaseStartupCanceled reports whether a stop canceled database startup.
func databaseStartupCanceled(ctx context.Context, err error) bool {
	if ctx.Err() != context.Canceled {
		return false
	}
	// Goose's lock retry can return the signal cause instead of context.Canceled.
	cause := context.Cause(ctx)
	if errors.Is(err, context.Canceled) || errors.Is(err, cause) {
		return onlyDatabaseCancellationErrors(err, cause)
	}
	return canceledMigrationRollback(err, cause)
}

// canceledMigrationRollback reports whether err is the Goose failure left by a
// stop that canceled the context after the migration transaction had already
// been rolled back. database/sql rolls the transaction back on cancellation,
// so Goose's commit and its follow-up rollback return sql.ErrTxDone without
// context.Canceled in the error tree. Goose wraps that failure in a
// *goose.PartialError. Require that wrapper, at least one sql.ErrTxDone and
// only expected cleanup errors, so a bare cleanup error or an independent
// failure joined into the tree is still reported.
func canceledMigrationRollback(err, cause error) bool {
	var partial *goose.PartialError
	return errors.As(err, &partial) && errors.Is(err, sql.ErrTxDone) && onlyDatabaseCancellationErrors(err, cause)
}

func onlyDatabaseCancellationErrors(err, cause error) bool {
	switch wrapped := err.(type) {
	case interface{ Unwrap() []error }:
		for _, child := range wrapped.Unwrap() {
			if !onlyDatabaseCancellationErrors(child, cause) {
				return false
			}
		}
		return true
	case interface{ Unwrap() error }:
		if child := wrapped.Unwrap(); child != nil {
			return onlyDatabaseCancellationErrors(child, cause)
		}
	}
	// When pgx cancels an in-flight statement it can close the connection.
	// Goose then appends errors from rollback, advisory unlock and close.
	// These cleanup errors are expected only alongside a cancellation.
	return errors.Is(err, context.Canceled) || errors.Is(err, cause) ||
		errors.Is(err, sql.ErrTxDone) || errors.Is(err, pgconn.ErrConnClosed) || errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone)
}

// listenFunc binds a listener. The context bounds address resolution, so a
// cancellation interrupts a bind that waits for a hostname lookup.
type listenFunc func(ctx context.Context, network, address string) (net.Listener, error)

// listenTCP is the production listenFunc. net.Listen resolves a hostname with
// a context that no stop can cancel; ListenConfig.Listen takes the startup
// context, so a stop during a slow lookup does not wait for the resolver.
func listenTCP(ctx context.Context, network, address string) (net.Listener, error) {
	var lc net.ListenConfig
	return lc.Listen(ctx, network, address)
}

// listenCanceled reports whether a listener failure is the startup stop
// itself. Only a failure that wraps context.Canceled counts, and only while the
// startup context is canceled; any other bind failure keeps its diagnostics,
// even when a stop overlaps it.
func listenCanceled(ctx context.Context, err error) bool {
	return errors.Is(ctx.Err(), context.Canceled) && errors.Is(err, context.Canceled)
}

func startAndServe(ctx context.Context, stop func(), cfg config.Config, tel *telemetry.Telemetry, handler http.Handler,
	listen listenFunc, runWorkers func(startupCtx, workersCtx context.Context)) error {
	logger := tel.Logger
	if ctx.Err() != nil {
		stop()
		return nil
	}
	listener, err := listen(ctx, "tcp", cfg.Addr)
	if err != nil {
		if listenCanceled(ctx, err) {
			stop()
			return nil
		}
		return err
	}
	if ctx.Err() != nil {
		_ = listener.Close()
		stop()
		return nil
	}
	var metricsListener net.Listener
	if cfg.MetricsAddr != "" {
		metricsListener, err = listen(ctx, "tcp", cfg.MetricsAddr)
		// A bind failure is reported even when startup is canceling at the same
		// time, unless the failure is the cancellation itself; only a successful
		// bind falls through to the cancellation check below.
		if err != nil {
			_ = listener.Close()
			if listenCanceled(ctx, err) {
				stop()
				return nil
			}
			return err
		}
		if ctx.Err() != nil {
			_ = metricsListener.Close()
			_ = listener.Close()
			stop()
			return nil
		}
	}
	// Worker admission gate, first check: a cancellation that arrived after
	// the last listener check must not admit the lease worker, because its
	// first lease acquisition would run with a live worker context.
	if ctx.Err() != nil {
		if metricsListener != nil {
			_ = metricsListener.Close()
		}
		_ = listener.Close()
		stop()
		return nil
	}
	srv := newServer(flyproxy.Wrap(handler), logger)

	workersCtx, stopWorkers := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	workers.Add(1)
	go func() {
		defer workers.Done()
		runAdmittedWorkers(ctx, workersCtx, runWorkers)
	}()
	// stopAndWait releases the lease, which stops the lease components; it
	// runs before the HTTP drain and again on return.
	stopAndWait := func() {
		stopWorkers()
		workers.Wait()
	}
	defer stopAndWait()

	var metricsSrv *http.Server
	metricsAddr := ""
	if metricsListener != nil {
		metricsSrv = newMetricsServer(tel, logger)
		metricsAddr = metricsListener.Addr().String()
	}

	logger.Info("server_started", slog.String("addr", listener.Addr().String()), slog.String("log_level", string(cfg.LogLevel)),
		slog.String("client_address_mode", string(cfg.ClientAddressMode)), slog.String("metrics_addr", metricsAddr),
		slog.String("secret_primary_key_id", cfg.SecretKeys.PrimaryKeyID()), slog.Bool("github_app", cfg.GitHub != nil),
		slog.Bool("otlp_metrics_export", tel.MetricsExport), slog.Bool("otlp_logs_export", tel.LogsExport), slog.Bool("otlp_traces_export", tel.TracesExport), slog.Bool("error_reports", tel.ErrorReports), slog.Bool("continuous_profiling", tel.Profiling))
	return runServers(ctx, stop, srv, listener, logger, shutdownTimeout, stopAndWait, metricsSrv, metricsListener)
}

// runAdmittedWorkers is the second worker admission check. The worker context
// is detached from the startup context on purpose: the lease keeps renewing
// while the HTTP server drains, and only stopAndWait ends it. So the worker
// context does not show a startup cancellation. This check runs in the worker
// goroutine and skips the workers when startup is already canceled. The
// workers also get the startup context, because a cancellation can arrive
// after this check: they check it again immediately before the first lease
// acquisition. runServers closes the listeners on its own cancellation path.
func runAdmittedWorkers(startupCtx, workersCtx context.Context, runWorkers func(startupCtx, workersCtx context.Context)) {
	if startupCtx.Err() != nil {
		return
	}
	runWorkers(startupCtx, workersCtx)
}

// runServers shuts down public HTTP when the configured metrics listener
// fails. It waits for the metrics Serve result even if a signal starts the
// shutdown, so an overlapping metrics failure is returned to main.
func runServers(ctx context.Context, stop func(), srv *http.Server, listener net.Listener, logger *slog.Logger,
	timeout time.Duration, beforeDrain func(), metricsSrv *http.Server, metricsListener net.Listener) error {
	if ctx.Err() != nil {
		stop()
		beforeDrain()
		// Serve has not registered either listener with its server yet.
		_ = listener.Close()
		if metricsListener != nil {
			_ = metricsListener.Close()
		}
		return nil
	}
	if metricsSrv == nil {
		return serve(ctx, stop, srv, listener, logger, timeout, beforeDrain)
	}

	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	metricsDone := make(chan error, 1)
	go func() {
		err := serveListener(metricsSrv, metricsListener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		if err != nil {
			logger.Error("metrics_server_failed", slog.Any("error", err))
			cancel()
		}
		metricsDone <- err
	}()

	stopSignal := func() {
		// Keep the handler installed after a metrics failure so a concurrent
		// first signal cannot interrupt the drain or the exit log.
		if ctx.Err() != nil {
			stop()
		}
	}
	drained, err := serveAndDrain(serveCtx, stopSignal, srv, listener, logger, timeout, beforeDrain)
	_ = metricsSrv.Close()
	// Log the completion record only after both listener results are known,
	// so a metrics failure that starts the drain cannot produce it.
	err = errors.Join(err, <-metricsDone)
	if err == nil && drained {
		logger.Info("server_shutdown_completed")
	}
	return err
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
// TLS (h2c): Caddy terminates TLS and proxies h2c (the `deploy` field sets
// upstreamProtocol h2c), so gRPC clients of the server streams get HTTP/2
// from end to end.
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

type acceptErrorListener struct {
	net.Listener
	mu       sync.Mutex
	firstErr error
}

func (l *acceptErrorListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err == nil || errors.Is(err, net.ErrClosed) {
		return conn, err
	}
	// Match the temporary errors that net/http retries in its Accept loop.
	if ne, ok := err.(net.Error); ok && ne.Temporary() {
		return conn, err
	}
	l.mu.Lock()
	if l.firstErr == nil {
		l.firstErr = err
	}
	l.mu.Unlock()
	return conn, err
}

// serveListener preserves a permanent Accept error when net/http reports
// ErrServerClosed because Shutdown or Close started before Accept returned.
func serveListener(srv *http.Server, listener net.Listener) error {
	l := &acceptErrorListener{Listener: listener}
	err := srv.Serve(l)
	if errors.Is(err, http.ErrServerClosed) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.firstErr != nil {
			return l.firstErr
		}
	}
	return err
}

// serve runs srv until Serve fails or ctx ends, then drains it within
// timeout. beforeDrain runs first, so the instance releases the lease and
// stops the lease components before the drain. It logs
// server_shutdown_completed after a drain that ended without an error.
func serve(ctx context.Context, stop func(), srv *http.Server, listener net.Listener, logger *slog.Logger, timeout time.Duration, beforeDrain func()) error {
	drained, err := serveAndDrain(ctx, stop, srv, listener, logger, timeout, beforeDrain)
	if err == nil && drained {
		logger.Info("server_shutdown_completed")
	}
	return err
}

// serveAndDrain is serve without the completion record. It reports whether
// the drain ran and ended without an error, so a caller with another result
// to check, such as the metrics listener in runServers, logs
// server_shutdown_completed only after the combined result is known.
func serveAndDrain(ctx context.Context, stop func(), srv *http.Server, listener net.Listener, logger *slog.Logger, timeout time.Duration, beforeDrain func()) (drained bool, err error) {
	if ctx.Err() != nil {
		stop()
		beforeDrain()
		_ = listener.Close()
		return false, nil
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- serveListener(srv, listener) }()
	var serveErr error
	select {
	case serveErr = <-serveDone:
		if errors.Is(serveErr, http.ErrServerClosed) {
			return false, nil
		}
	case <-ctx.Done():
		stop()
	}
	logger.Info("server_shutdown_started")
	beforeDrain()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	drainErr := srv.Shutdown(shutdownCtx)
	if errors.Is(drainErr, context.DeadlineExceeded) {
		// Streams that did not end within the drain are closed.
		drainErr = srv.Close()
	}
	if serveErr == nil {
		serveErr = <-serveDone
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	if err := errors.Join(serveErr, drainErr); err != nil {
		return false, err
	}
	return true, nil
}
