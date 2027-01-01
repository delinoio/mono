// SPDX-License-Identifier: FSL-1.1-ALv2

// Command sandflow-api serves workflows and supervises the Rust worker.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/delinoio/mono/go/sandrun"
	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/internal/consolehttp"
	"github.com/delinoio/mono/servers/internal/listenaddr"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/logtomachine"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/internal/telemetry"
	"github.com/delinoio/mono/servers/internal/usage"
	"github.com/delinoio/mono/servers/internal/weborigin"
	"github.com/delinoio/mono/servers/sandflow-api/internal/api"
	"github.com/delinoio/mono/servers/sandflow-api/internal/db"
)

func main() {
	worker := flag.String("worker", "", "Path to the SandFlow worker executable")
	apiOnly := flag.Bool("api-only", false, "Serve the API with separately managed workers")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, *worker, *apiOnly)
	stop()
	if err != nil {
		slog.Error("sandflow_api_failed", "reason", err)
		os.Exit(1)
	}
}

func setting(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func validURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || strings.ContainsAny(raw, "?#") || u.Hostname() == "" {
		return false
	}
	if u.Port() != "" || strings.HasSuffix(u.Host, ":") {
		if _, err := strconv.ParseUint(u.Port(), 10, 16); err != nil {
			return false
		}
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

func allowedOrigins(raw string) ([]string, error) {
	var origins []string
	for value := range strings.SplitSeq(raw, ",") {
		value = strings.TrimSpace(value)
		u, err := url.Parse(value)
		if err != nil || u.User != nil || strings.ContainsAny(value, "?#") || u.Path != "" {
			return nil, errors.New("invalid browser origin")
		}
		origin, ok := weborigin.Canonical(u)
		if !ok {
			return nil, errors.New("invalid browser origin")
		}
		origins = append(origins, origin)
	}
	return origins, nil
}

func listenSettings() (addr, metricsAddr string, err error) {
	addr = setting("ADDR", "127.0.0.1:8095")
	if err := listenaddr.Validate("ADDR", addr); err != nil {
		return "", "", err
	}
	metricsAddr = setting("METRICS_ADDR", "")
	if metricsAddr != "" {
		if err := listenaddr.Validate("METRICS_ADDR", metricsAddr); err != nil {
			return "", "", err
		}
	}
	return addr, metricsAddr, nil
}

func run(ctx context.Context, worker string, apiOnly bool) error {
	archive, err := runArchive()
	if err != nil {
		return err
	}
	origins, err := allowedOrigins(setting("CORS_ORIGINS", "https://console.delino.io"))
	if err != nil {
		return err
	}
	addr, metricsAddr, err := listenSettings()
	if err != nil {
		return err
	}
	issuer := setting("LOGTO_ISSUER", "")
	jwks := setting("LOGTO_JWKS_URL", issuer+"/jwks")
	databaseURL := setting("DATABASE_URL", "")
	if !validURL(issuer) {
		return errors.New("invalid LOGTO_ISSUER")
	}
	if !validURL(jwks) {
		return errors.New("invalid LOGTO_JWKS_URL")
	}
	if databaseURL == "" {
		return errors.New("missing DATABASE_URL")
	}
	tokenURL := setting("LOGTO_TOKEN_ENDPOINT", "")
	clientID := setting("LOGTO_M2M_CLIENT_ID", "")
	secret := strings.Trim(os.Getenv("LOGTO_M2M_CLIENT_SECRET"), " \t\n\v\f\r")
	if !validURL(tokenURL) {
		return errors.New("invalid LOGTO_TOKEN_ENDPOINT")
	}
	if clientID == "" || strings.ContainsFunc(clientID, unicode.IsSpace) || strings.ContainsFunc(clientID, unicode.IsControl) {
		return errors.New("invalid LOGTO_M2M_CLIENT_ID")
	}
	if secret == "" || strings.ContainsFunc(secret, unicode.IsControl) {
		return errors.New("missing or invalid LOGTO_M2M_CLIENT_SECRET")
	}
	directory := setting("ACCOUNTS_API_URL", "")
	origin := setting("SANDRUN_API_URL", sandrun.DefaultBaseURL)
	for key, value := range map[string]string{"OWNSAND_API_URL": setting("OWNSAND_API_URL", "https://ownsand.api.delino.io"), "ACCOUNTS_API_URL": directory, "SANDRUN_API_URL": origin, "SANDCREW_API_URL": setting("SANDCREW_API_URL", "https://sandcrew.api.delino.io")} {
		target, err := url.Parse(value)
		if err != nil || !validURL(value) || target.EscapedPath() != "" && target.EscapedPath() != "/" {
			return fmt.Errorf("invalid %s", key)
		}
	}
	tel, err := telemetry.New(ctx, telemetry.Options{ServiceName: "sandflow-api"})
	if err != nil {
		return errors.New("telemetry initialization failed")
	}
	slog.SetDefault(tel.Logger)
	defer func() {
		end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tel.Shutdown(end)
	}()
	startup, cancel := context.WithTimeout(ctx, 45*time.Second)
	database, err := db.Open(startup, databaseURL)
	cancel()
	if err != nil {
		return errors.New("database connection failed")
	}
	defer database.Close()
	// The historical run backfill can outlast the connection startup budget.
	if err = database.Migrate(ctx); err != nil {
		return errors.New("database migration failed")
	}
	if err = database.ReconcileFinishedRuns(ctx); err != nil {
		return errors.New("run completion reconciliation failed")
	}
	tokens := logtomachine.New(tokenURL, clientID, secret, sandrun.DefaultBaseURL, "sandrun:act-for-user")
	s := &api.Service{DB: database, Archive: archive, Profiles: api.NewProfiles(origin, tokens)}
	storage := usage.New(directory, tokenURL, clientID, secret, accounts.ServiceId_SERVICE_ID_SANDFLOW, accounts.Meter_METER_SANDFLOW_R2_STORAGE)
	billing := usage.New(directory, tokenURL, clientID, secret, accounts.ServiceId_SERVICE_ID_SANDFLOW, accounts.Meter_METER_SANDFLOW_STEP)
	s.Billing = billing
	s.Access = productaccess.New(directory, tokenURL, clientID, secret, accounts.Product_PRODUCT_SANDFLOW)
	auth := logtojwt.NewValidator(logtojwt.Config{Issuer: issuer, JWKSURL: jwks, Audience: api.Audience})
	service, stop := context.WithCancel(ctx)
	defer stop()
	var done <-chan error
	if !apiOnly {
		if worker == "" {
			self, err := os.Executable()
			if err != nil {
				return errors.New("cannot locate worker")
			}
			worker = filepath.Join(filepath.Dir(self), "sandflow-worker")
			if runtime.GOOS == "windows" {
				worker += ".exe"
			}
		}
		done, err = supervise(service, worker, stop)
		if err != nil {
			return err
		}
	}
	if s.Archive != nil {
		go s.ArchiveRuns(service)
	} else {
		slog.WarnContext(service, "sandflow_archive_unconfigured")
	}
	go s.ActivateProducts(service)
	go database.RunFinishedRunReconciliation(service)
	go billing.Run(service, database.Pool)
	go storage.Run(service, database.Pool)
	go s.MeterArchives(service)
	err = consolehttp.Run(service, addr, metricsAddr, consolehttp.NewHandler(origins, s.Handler(auth)), newMetricsHandler(tel))
	stop()
	if done != nil {
		if workerErr := <-done; workerErr != nil {
			return workerErr
		}
	}
	if err != nil {
		return errors.New("HTTP listener failed")
	}
	return nil
}

func newMetricsHandler(tel *telemetry.Telemetry) http.Handler {
	return tel.MetricsHandler(slog.NewLogLogger(tel.Logger.Handler(), slog.LevelError))
}
