// SPDX-License-Identifier: FSL-1.1-ALv2

// Command gateway-api hosts Delino Gateway Cloud.
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/internal/listenaddr"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/internal/telemetry"
	"github.com/delinoio/mono/servers/internal/usage"
	"github.com/delinoio/mono/servers/internal/weborigin"
)

const resource = "https://gateway.api.delino.io"

// shutdownWindow is how long requests in flight can continue after the process
// receives SIGINT or SIGTERM. The deployment waits longer before it kills the
// process.
const shutdownWindow = 15 * time.Second

// defaultCORSOrigin is the production console origin.
const defaultCORSOrigin = "https://console.delino.io"

// defaultMaxInstallations bounds the installations of one owner when
// MAX_INSTALLATIONS_PER_USER is unset.
const defaultMaxInstallations = 100

// defaultMaxReceipts bounds the event receipts of one installation when
// MAX_RECEIPTS_PER_INSTALLATION is unset. One status report each minute fills
// it in about 3.8 years.
const defaultMaxReceipts = 2_000_000

// limits bounds the Hybrid state that a user can make the service keep.
type limits struct {
	// installations is the number of installations of one owner. Revoked
	// installations count, because their rows stay in the database.
	installations int64
	// receipts is the number of event IDs that one installation can store.
	receipts int64
}

type config struct {
	billing interface {
		Allow(context.Context, string) error
		Record(context.Context, usage.Writer, string, int64, int64) error
		Run(context.Context, *pgxpool.Pool) error
	}
	directory              accessDirectory
	addr, database, issuer string
	key                    []byte
	providers              map[string]bool
	corsOrigins            []string
	modelsDev              string
	publicOrigin           string
	limits                 limits
}

// positiveLimit reads an optional positive integer setting.
func positiveLimit(value string, fallback int64) (int64, error) {
	if value == "" {
		return fallback, nil
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 1 {
		return 0, errors.New("limit must be a positive integer")
	}
	return n, nil
}

func validOrigin(value string) bool {
	return strings.HasPrefix(value, "https://") && canonicalOrigin(value)
}

// canonicalOrigin reports whether value is written exactly as a browser sends
// it in the Origin header.
func canonicalOrigin(value string) bool {
	u, err := url.Parse(value)
	if err != nil {
		return false
	}
	origin, ok := weborigin.Canonical(u)
	return ok && origin == value
}

// approves reports whether a provider base URL belongs to an approved origin.
// A base URL can have a path, because vendors serve several APIs from one host.
// The origin must match exactly as written. This rejects user information, an
// explicit port that the list does not name and any other spelling of a host.
func (c config) approves(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return false
	}
	origin := "https://" + u.Host
	if rest, ok := strings.CutPrefix(baseURL, origin); !ok || rest != u.Path || strings.ContainsAny(rest, "\\") {
		return false
	}
	// A dot segment could leave the documented path of the vendor.
	if p := strings.TrimSuffix(u.Path, "/"); p != "" && path.Clean(p) != p {
		return false
	}
	return c.providers[origin]
}

func load(get func(string) string, dev bool) (config, error) {
	c := config{addr: get("ADDR"), database: get("DATABASE_URL"), issuer: get("LOGTO_ISSUER"), modelsDev: get("MODELS_DEV_URL"), providers: map[string]bool{}}
	if dev {
		c.addr = "127.0.0.1:18800"
	}
	if listenaddr.Validate("ADDR", c.addr) != nil || c.database == "" {
		return config{}, errors.New("invalid listener or database configuration")
	}
	key, err := base64.StdEncoding.DecodeString(get("MASTER_KEY"))
	if err != nil || len(key) != 32 {
		return config{}, errors.New("invalid master key")
	}
	c.key = key
	if c.limits.installations, err = positiveLimit(get("MAX_INSTALLATIONS_PER_USER"), defaultMaxInstallations); err != nil {
		return config{}, errors.New("invalid installation limit")
	}
	if c.limits.receipts, err = positiveLimit(get("MAX_RECEIPTS_PER_INSTALLATION"), defaultMaxReceipts); err != nil {
		return config{}, errors.New("invalid receipt limit")
	}
	tenant, ok := strings.CutSuffix(c.issuer, "/oidc")
	if !ok || !validOrigin(tenant) {
		return config{}, errors.New("invalid LOGTO_ISSUER")
	}
	origin := get("ACCOUNTS_API_URL")
	if !validOrigin(origin) {
		return config{}, errors.New("invalid ACCOUNTS_API_URL")
	}
	client, secret := get("LOGTO_M2M_CLIENT_ID"), get("LOGTO_M2M_CLIENT_SECRET")
	if client == "" || strings.ContainsFunc(client, unicode.IsSpace) || strings.ContainsFunc(client, unicode.IsControl) {
		return config{}, errors.New("invalid LOGTO_M2M_CLIENT_ID")
	}
	if strings.TrimSpace(secret) == "" || strings.ContainsFunc(secret, unicode.IsControl) {
		return config{}, errors.New("invalid LOGTO_M2M_CLIENT_SECRET")
	}
	c.billing = usage.New(origin, c.issuer+"/token", client, secret, accounts.ServiceId_SERVICE_ID_GATEWAY, accounts.Meter_METER_GATEWAY_INFERENCE)
	c.directory = productaccess.New(origin, c.issuer+"/token", client, secret, accounts.Product_PRODUCT_GATEWAY)
	origins := get("PROVIDER_ORIGINS")
	if origins == "" {
		origins = strings.Join(catalog.Origins(), ",")
	}
	for origin := range strings.SplitSeq(origins, ",") {
		origin = strings.TrimSpace(origin)
		if !validOrigin(origin) {
			return config{}, errors.New("invalid provider origin")
		}
		c.providers[origin] = true
	}
	// The hosted API answers at its Logto resource origin. The development
	// listener has no public origin unless one is set.
	c.publicOrigin = get("PUBLIC_ORIGIN")
	if c.publicOrigin == "" && !dev {
		c.publicOrigin = resource
	}
	if c.publicOrigin != "" && !validOrigin(c.publicOrigin) && !(dev && canonicalOrigin(c.publicOrigin)) {
		return config{}, errors.New("invalid public origin")
	}
	cors := get("CORS_ORIGINS")
	if cors == "" {
		cors = defaultCORSOrigin
		if dev {
			cors += ",https://console.delino.localhost,http://127.0.0.1:14100"
		}
	}
	for origin := range strings.SplitSeq(cors, ",") {
		origin = strings.TrimSpace(origin)
		// A browser sends an internationalized host in Punycode.
		if !canonicalOrigin(origin) || strings.ContainsFunc(origin, func(r rune) bool { return r > unicode.MaxASCII }) {
			return config{}, errors.New("invalid CORS origin")
		}
		c.corsOrigins = append(c.corsOrigins, origin)
	}
	return c, nil
}

func main() {
	dev := flag.Bool("dev", false, "use the workspace development listener")
	flag.Parse()
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if *dev && (os.Getenv("DATABASE_URL") == "" || os.Getenv("MASTER_KEY") == "" || os.Getenv("LOGTO_ISSUER") == "") {
		slog.Info("gateway_api_dev_skipped")
		return
	}
	cfg, err := load(os.Getenv, *dev)
	if err != nil {
		slog.Error("gateway_config_failed", "reason", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg); err != nil {
		os.Exit(1)
	}
}

func (c config) recordInference(ctx context.Context, tx pgx.Tx, org string) error {
	err := c.billing.Record(ctx, tx, org, 1, 100)
	if errors.Is(err, usage.ErrWindowSealed) {
		// A sealed window changed no rows. Re-read the database clock once
		// within this settlement, without repeating the provider call.
		return c.billing.Record(ctx, tx, org, 1, 100)
	}
	return err
}

func listenAPI(ctx context.Context, addr string) (net.Listener, error) {
	network := "tcp"
	if os.Getenv("FLY_APP_NAME") != "" {
		// Fly Proxy connects over IPv4. Force that family so a wildcard
		// address cannot also accept direct connections over Fly's private IPv6 network.
		network = "tcp4"
	}
	return (&net.ListenConfig{}).Listen(ctx, network, addr)
}

func run(ctx context.Context, c config) (runErr error) {
	var tel *telemetry.Telemetry
	// Log the final failure before telemetry shuts down. After telemetry
	// setup, shutdown stops the OTLP log provider and the error reporter, so
	// a record written later reaches only stdout.
	defer func() {
		if runErr != nil {
			slog.Error("gateway_server_failed", "stage", runErr)
		}
		if tel == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), telemetry.ShutdownTimeout)
		defer cancel()
		_ = tel.Shutdown(ctx)
	}()
	var err error
	tel, err = telemetry.New(ctx, telemetry.Options{ServiceName: "gateway-api", Level: slog.LevelInfo})
	if err != nil {
		return errors.New("telemetry")
	}
	slog.SetDefault(tel.Logger)
	shutdown, err := monitor.Init(ctx)
	if err != nil {
		return errors.New("tracing")
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), telemetry.ShutdownTimeout)
		defer cancel()
		_ = shutdown(ctx)
	}()
	engine, err := gateway.OpenManaged(ctx, c.database, c.key, c.approves)
	if err != nil {
		return errors.New("database")
	}
	defer engine.Close()
	if err := engine.UseModelsDev(c.modelsDev); err != nil {
		return errors.New("MODELS_DEV_URL")
	}
	if err := engine.UsePublicOrigin(c.publicOrigin); err != nil {
		return errors.New("PUBLIC_ORIGIN")
	}
	control, err := openControl(ctx, c.database, c.key, c.limits)
	if err != nil {
		return errors.New("hybrid database")
	}
	defer control.pool.Close()
	api := &server{control: control, corsOrigins: c.corsOrigins, engine: engine, validator: logtojwt.NewValidator(logtojwt.Config{Issuer: c.issuer, Audience: resource, JWKSURL: c.issuer + "/jwks"})}
	api.directory = c.directory
	listener, err := listenAPI(ctx, c.addr)
	if err != nil {
		return errors.New("listen")
	}
	workerCtx, cancel := context.WithCancel(ctx)
	api.allowUsage = c.billing.Allow
	engine.SetHostedInference(api.infer, api.canStartInference, c.recordInference)
	var workers sync.WaitGroup
	workers.Go(func() { _ = c.billing.Run(workerCtx, control.pool) })
	workers.Go(func() { api.activations(workerCtx) })
	defer func() { cancel(); workers.Wait() }()
	stopped := make(chan struct{})
	go func() { defer close(stopped); engine.RunWorkers(workerCtx) }()
	defer func() { cancel(); <-stopped }()
	slog.Info("gateway_server_started")
	// The engine keeps request contexts alive at the signal and cancels only the
	// requests that do not finish within the window.
	if err := engine.Serve(ctx, listener, api.handler(), shutdownWindow); err != nil {
		if ctx.Err() == nil {
			return errors.New("serve")
		}
		return errors.New("shutdown")
	}
	return nil
}
