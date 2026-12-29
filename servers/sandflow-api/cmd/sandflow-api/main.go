// SPDX-License-Identifier: FSL-1.1-ALv2

// Command sandflow-api serves workflows and supervises the Rust worker.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/delinoio/mono/go/sandrun"
	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/internal/consolehttp"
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

type executionSettings struct {
	tokenURL string
	clientID string
	secret   string
	origin   string
}

func readExecutionSettings() (executionSettings, error) {
	settings := executionSettings{
		tokenURL: setting("LOGTO_TOKEN_ENDPOINT", ""),
		clientID: setting("LOGTO_M2M_CLIENT_ID", ""),
		secret:   strings.Trim(os.Getenv("LOGTO_M2M_CLIENT_SECRET"), " \t\n\v\f\r"),
		origin:   setting("SANDRUN_API_URL", sandrun.DefaultBaseURL),
	}
	target, err := url.Parse(settings.origin)
	if err != nil || !validURL(settings.origin) || target.Path != "" && target.Path != "/" || !validURL(settings.tokenURL) || settings.clientID == "" || settings.secret == "" {
		return executionSettings{}, errors.New("invalid execution service settings")
	}
	return settings, nil
}

func (settings executionSettings) configure(service *api.Service) (*usage.Client, error) {
	tokens := logtomachine.New(settings.tokenURL, settings.clientID, settings.secret, sandrun.DefaultBaseURL, "sandrun:act-for-user")
	service.Profiles = api.NewProfiles(settings.origin, tokens)
	directory := setting("ACCOUNTS_API_URL", "")
	if directory == "" {
		return nil, nil
	}
	if !validURL(directory) {
		return nil, errors.New("invalid Accounts URL")
	}
	storage := usage.New(directory, settings.tokenURL, settings.clientID, settings.secret, accounts.ServiceId_SERVICE_ID_SANDFLOW, accounts.Meter_METER_SANDFLOW_R2_STORAGE)
	service.Billing = usage.New(directory, settings.tokenURL, settings.clientID, settings.secret, accounts.ServiceId_SERVICE_ID_SANDFLOW, accounts.Meter_METER_SANDFLOW_STEP)
	service.Access = productaccess.New(directory, settings.tokenURL, settings.clientID, settings.secret, accounts.Product_PRODUCT_SANDFLOW)
	return storage, nil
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
	issuer := setting("LOGTO_ISSUER", "")
	jwks := setting("LOGTO_JWKS_URL", issuer+"/jwks")
	databaseURL := setting("DATABASE_URL", "")
	if !validURL(issuer) || !validURL(jwks) || databaseURL == "" {
		return errors.New("invalid identity or database settings")
	}
	execution, err := readExecutionSettings()
	if err != nil {
		return err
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
	defer cancel()
	database, err := db.Open(startup, databaseURL)
	if err != nil {
		return errors.New("database connection failed")
	}
	defer database.Close()
	if err = database.Migrate(startup); err != nil {
		return errors.New("database migration failed")
	}
	s := &api.Service{DB: database, Archive: archive}
	storage, err := execution.configure(s)
	if err != nil {
		return err
	}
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
	if s.Access != nil {
		go s.ActivateProducts(service)
		go s.Billing.Run(service, database.Pool)
		go storage.Run(service, database.Pool)
		go s.MeterArchives(service)
	}
	err = consolehttp.Run(service, setting("ADDR", "127.0.0.1:8095"), setting("METRICS_ADDR", ""), consolehttp.NewHandler(origins, s.Handler(auth)), newMetricsHandler(tel))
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
