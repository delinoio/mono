// SPDX-License-Identifier: FSL-1.1-ALv2

// Package config loads and validates the ownsand-api configuration from
// environment variables. The owning contract is
// docs/servers-ownsand-api-foundation.md (Configuration).
package config

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	pionstun "github.com/pion/stun/v3"

	"github.com/delinoio/mono/servers/internal/listenaddr"
	"github.com/delinoio/mono/servers/internal/weborigin"
)

// Environment variable names read by the server.
const (
	EnvAddr                     = "ADDR"
	EnvLogLevel                 = "LOG_LEVEL"
	EnvDatabaseURL              = "DATABASE_URL"
	EnvDirectDatabaseURL        = "DIRECT_DATABASE_URL"
	EnvLogtoIssuer              = "LOGTO_ISSUER"
	EnvLogtoJWKSURL             = "LOGTO_JWKS_URL"
	EnvLogtoJWKSFile            = "LOGTO_JWKS_FILE"
	EnvLogtoAudience            = "LOGTO_AUDIENCE"
	EnvNonceKey                 = "NONCE_KEY"
	EnvNonceKeyPrevious         = "NONCE_KEY_PREVIOUS"
	EnvCORSOrigins              = "CORS_ORIGINS"
	EnvTrustProxyClientAddress  = "TRUST_PROXY_CLIENT_ADDRESS"
	EnvAllowDirectClientAddress = "ALLOW_DIRECT_CLIENT_ADDRESS"
	EnvRunMigrations            = "RUN_MIGRATIONS"
	EnvSTUNURLs                 = "STUN_URLS"
	EnvRelayOrigin              = "RELAY_ORIGIN"
	EnvR2Endpoint               = "R2_ENDPOINT"
	EnvR2Bucket                 = "R2_BUCKET"
	EnvR2AccessKeyID            = "R2_ACCESS_KEY_ID"
	EnvR2SecretAccessKey        = "R2_SECRET_ACCESS_KEY"
	EnvSnapshotPartSizeBytes    = "SNAPSHOT_PART_SIZE_BYTES"
	EnvSTUNAddr                 = "STUN_ADDR"
	EnvSTUNRateBytesPerSecond   = "STUN_RATE_LIMIT_BYTES_PER_SECOND"
	EnvSTUNRateBurstBytes       = "STUN_RATE_LIMIT_BURST_BYTES"
	EnvAccountsAPIOrigin        = "ACCOUNTS_API_ORIGIN"
	EnvLogtoTokenEndpoint       = "LOGTO_TOKEN_ENDPOINT"
	EnvAccountsM2MClientID      = "ACCOUNTS_M2M_CLIENT_ID"
	EnvAccountsM2MClientSecret  = "ACCOUNTS_M2M_CLIENT_SECRET"
	EnvWriteOwnerUnlinks        = "BILLING_WRITE_OWNER_UNLINKS"
	EnvMetricsAddr              = "METRICS_ADDR"
	EnvAllowTestRuntime         = "ALLOW_TEST_RUNTIME_PLACEMENT"
)

// Defaults.
const (
	// DefaultAddr is the development port of the control plane (h2c).
	DefaultAddr = "127.0.0.1:18300"
	// DefaultAudience is the Logto API resource indicator of OwnSand.
	DefaultAudience = "https://ownsand.api.delino.io"
	// DefaultCORSOrigin is the production console origin.
	DefaultCORSOrigin = "https://ownsand.delino.io"
	// DefaultSTUNURL is the production STUN URL that callers and agents get.
	// It names the relay host, because STUN needs the VPS address and the
	// API host can be behind an HTTP proxy.
	DefaultSTUNURL = "stun:ownsand-relay.api.delino.io:3478"
	// DefaultSTUNAddr is the UDP listen address of the STUN service.
	DefaultSTUNAddr = "127.0.0.1:13478"
	// DefaultSTUNRateBytesPerSecond and DefaultSTUNRateBurstBytes are the
	// response byte budget per source address: about 25 binding responses
	// per second sustained with a burst of about 100.
	DefaultSTUNRateBytesPerSecond = 1024
	DefaultSTUNRateBurstBytes     = 4096
	// MinSTUNRateBurstBytes is the smallest accepted STUN_RATE_LIMIT_BURST_BYTES.
	// The limiter cannot send a response larger than the burst. The largest
	// success response is 52 bytes. The largest 420 error response has a
	// 20-byte header, a 28-byte ERROR-CODE, a 744-byte UNKNOWN-ATTRIBUTES
	// attribute and an 8-byte FINGERPRINT. The 1500-byte maxDatagram limit
	// in package stun allows up to 370 distinct unknown required attributes.
	MinSTUNRateBurstBytes = 800
	// DefaultAccountsAPIOrigin is the production origin of the Delino Accounts
	// API.
	DefaultAccountsAPIOrigin = "https://accounts.api.delino.io"
	// DefaultSnapshotPartSizeBytes is the snapshot export part size (64 MiB).
	DefaultSnapshotPartSizeBytes = 64 << 20
	minSnapshotPartSizeBytes     = 5 << 20
	// Each export part uses one PUT. R2 limits a single upload to 5 GiB minus 5 MiB.
	maxSnapshotPartSizeBytes int64 = 5<<30 - 5<<20
	// minNonceKeySize is the smallest accepted nonce key.
	minNonceKeySize = 32
)

// ClientAddressMode selects where the client address of a request comes
// from. The address keys the per-client rate limits. The mode is resolved
// once at startup by Load.
type ClientAddressMode string

const (
	// ClientAddressNone gives requests no client address, so the per-client
	// rate limits do not apply. It is the default: behind a reverse proxy
	// that is not verified, the TCP peer is the proxy and would put every
	// caller in one bucket.
	ClientAddressNone ClientAddressMode = "none"
	// ClientAddressDirect uses the TCP peer address and ignores forwarded
	// headers. Use it only when callers connect to the server directly.
	ClientAddressDirect ClientAddressMode = "direct"
	// ClientAddressVerifiedProxy uses the last entry of the last
	// X-Forwarded-For header, which is the value that the verified Caddy
	// reverse proxy appends.
	ClientAddressVerifiedProxy ClientAddressMode = "verified_proxy"
)

// ResolveClientAddressMode returns the client address mode for the two
// settings. The verified proxy takes precedence over direct connections.
func ResolveClientAddressMode(trustProxy, allowDirect bool) ClientAddressMode {
	switch {
	case trustProxy:
		return ClientAddressVerifiedProxy
	case allowDirect:
		return ClientAddressDirect
	default:
		return ClientAddressNone
	}
}

// asciiLower returns value with only the ASCII letters A-Z converted to lower
// case. It deliberately does not use strings.ToLower, which applies Unicode
// case mapping: U+0130 (capital I with dot above) followed by "NFO" would
// lower-case to "info" and pass validation, although the value is not one of
// the documented level names.
func asciiLower(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	for i := 0; i < len(value); i++ {
		c := value[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// LogLevel is the accepted set of log level values.
type LogLevel string

const (
	LogLevelDebug LogLevel = "debug"
	LogLevelInfo  LogLevel = "info"
	LogLevelWarn  LogLevel = "warn"
	LogLevelError LogLevel = "error"
)

// SlogLevel converts the configured level to a slog level.
func (l LogLevel) SlogLevel() slog.Level {
	switch l {
	case LogLevelDebug:
		return slog.LevelDebug
	case LogLevelWarn:
		return slog.LevelWarn
	case LogLevelError:
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// R2 is the object storage configuration of snapshot exports. Enabled is
// false when no bucket is configured; exports then fail with
// failed_precondition.
type R2 struct {
	Enabled         bool
	Endpoint        string
	Bucket          string
	AccessKeyID     string
	SecretAccessKey string
}

// Accounts is the Delino Accounts client configuration of usage reporting.
// Enabled is false when the machine-to-machine credential is not configured
// (development and tests); usage is then still metered into the outbox,
// and the reporter stays idle.
type Accounts struct {
	WriteOwnerUnlinks bool
	Enabled           bool
	APIOrigin         string
	TokenEndpoint     string
	ClientID          string
	ClientSecret      string
}

// Config is the validated server configuration. It holds secrets; never log
// it as a whole.
type Config struct {
	Addr     string
	LogLevel LogLevel
	// DatabaseURL is the Postgres URL of the request pool. It can point to a
	// transaction pooler such as PgBouncer when DirectDatabaseURL is set.
	DatabaseURL string
	// DirectDatabaseURL is the session-preserving Postgres URL for session
	// advisory locks and migrations. Empty means DatabaseURL.
	DirectDatabaseURL string
	// RunMigrations applies the embedded migrations at startup.
	RunMigrations bool

	LogtoIssuer   string
	LogtoJWKSURL  string
	LogtoJWKSFile string
	LogtoAudience string

	// NonceKey is nil when unset: the server then uses a random key per
	// process, which is valid only for a single instance.
	NonceKey         []byte
	NonceKeyPrevious []byte

	CORSOrigins []string
	// TrustProxyClientAddress uses the last X-Forwarded-For entry (the one
	// that the Caddy reverse proxy appends) as the client address for rate
	// limits.
	TrustProxyClientAddress bool
	// AllowDirectClientAddress uses the TCP peer address as the client
	// address when TrustProxyClientAddress is false. Set it only for direct
	// connections, such as development and tests.
	AllowDirectClientAddress bool
	// ClientAddressMode is the mode that the two settings above resolve to.
	ClientAddressMode ClientAddressMode

	// AllowTestRuntimePlacement lets creates use devices that run the
	// nonisolating process test runtime. Only a test stack sets it.
	AllowTestRuntimePlacement bool

	// STUNURLs are the STUN server URLs for callers and agents.
	STUNURLs []string
	// RelayOrigin is the origin of the relay host (for example
	// https://ownsand-relay.api.delino.io) that AuthorizeRelay sends to
	// callers, in the form that weborigin.Canonical returns. Empty: callers
	// send relay requests to the origin that they call for AuthorizeRelay.
	RelayOrigin string

	R2                    R2
	SnapshotPartSizeBytes int64

	// STUNAddr is the UDP listen address of STUN; STUNRateBytesPerSecond
	// and STUNRateBurstBytes budget response bytes per source address.
	STUNAddr               string
	STUNRateBytesPerSecond int
	STUNRateBurstBytes     int

	// Accounts configures usage reporting to Delino Accounts.
	Accounts Accounts
	// MetricsAddr is the listen address of the internal Prometheus
	// listener; empty turns it off.
	MetricsAddr string
}

// Load reads the configuration through lookup, which has the signature of
// os.LookupEnv.
func Load(lookup func(string) (string, bool)) (Config, error) {
	cfg := Config{
		Addr:                  DefaultAddr,
		LogLevel:              LogLevelInfo,
		RunMigrations:         true,
		LogtoAudience:         DefaultAudience,
		CORSOrigins:           []string{DefaultCORSOrigin},
		STUNURLs:              []string{DefaultSTUNURL},
		SnapshotPartSizeBytes: DefaultSnapshotPartSizeBytes,
	}
	get := func(name string) string {
		value, _ := lookup(name)
		return strings.Trim(value, "\t\n\v\f\r ")
	}

	if v := get(EnvAddr); v != "" {
		if err := listenaddr.Validate(EnvAddr, v); err != nil {
			return Config{}, err
		}
		cfg.Addr = v
	}
	if v := get(EnvLogLevel); v != "" {
		switch level := LogLevel(asciiLower(v)); level {
		case LogLevelDebug, LogLevelInfo, LogLevelWarn, LogLevelError:
			cfg.LogLevel = level
		default:
			return Config{}, fmt.Errorf("%s must be one of debug, info, warn, error", EnvLogLevel)
		}
	}
	cfg.DatabaseURL = get(EnvDatabaseURL)
	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("%s is required", EnvDatabaseURL)
	}
	cfg.DirectDatabaseURL = get(EnvDirectDatabaseURL)
	if v := get(EnvRunMigrations); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("%s must be true or false", EnvRunMigrations)
		}
		cfg.RunMigrations = b
	}

	cfg.LogtoIssuer = get(EnvLogtoIssuer)
	if cfg.LogtoIssuer == "" {
		return Config{}, fmt.Errorf("%s is required", EnvLogtoIssuer)
	}
	if err := validateURL(EnvLogtoIssuer, cfg.LogtoIssuer); err != nil {
		return Config{}, err
	}
	// Check the original value because url.Parse drops an empty fragment.
	if strings.ContainsAny(cfg.LogtoIssuer, "?#") {
		return Config{}, fmt.Errorf("%s must not contain a query or fragment", EnvLogtoIssuer)
	}
	cfg.LogtoJWKSFile = get(EnvLogtoJWKSFile)
	cfg.LogtoJWKSURL = get(EnvLogtoJWKSURL)
	if cfg.LogtoJWKSURL == "" && cfg.LogtoJWKSFile == "" {
		cfg.LogtoJWKSURL = strings.TrimSuffix(cfg.LogtoIssuer, "/") + "/jwks"
	}
	if cfg.LogtoJWKSURL != "" {
		if err := validateURL(EnvLogtoJWKSURL, cfg.LogtoJWKSURL); err != nil {
			return Config{}, err
		}
	}
	if v := get(EnvLogtoAudience); v != "" {
		cfg.LogtoAudience = v
	}

	var err error
	if cfg.NonceKey, err = parseKey(EnvNonceKey, get(EnvNonceKey)); err != nil {
		return Config{}, err
	}
	if cfg.NonceKeyPrevious, err = parseKey(EnvNonceKeyPrevious, get(EnvNonceKeyPrevious)); err != nil {
		return Config{}, err
	}
	if cfg.NonceKeyPrevious != nil && cfg.NonceKey == nil {
		return Config{}, fmt.Errorf("%s needs %s", EnvNonceKeyPrevious, EnvNonceKey)
	}

	if v := get(EnvCORSOrigins); v != "" {
		cfg.CORSOrigins = nil
		for _, origin := range splitOriginList(v) {
			u, err := url.Parse(origin)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.Path != "" || u.RawQuery != "" ||
				// A bare "?" leaves u.RawQuery empty and only sets u.ForceQuery, and user information is not part of an origin.
				u.ForceQuery || u.User != nil ||
				// A bare "#" leaves u.Fragment empty, so check the raw value too. Browsers never send a fragment in Origin.
				u.Fragment != "" || strings.Contains(origin, "#") {
				return Config{}, fmt.Errorf("%s must list origins such as https://ownsand.delino.io", EnvCORSOrigins)
			}
			// Store the form that a browser sends in the Origin header (lower-case host, no
			// default port), because the CORS middleware matches the header exactly.
			canonical, ok := weborigin.Canonical(u)
			if !ok {
				return Config{}, fmt.Errorf("%s must list origins such as https://ownsand.delino.io", EnvCORSOrigins)
			}
			// A browser sends an internationalized host in Punycode, so an origin in its
			// Unicode spelling would never match the Origin header.
			if weborigin.HasNonASCIIHost(u) {
				return Config{}, fmt.Errorf("%s must list internationalized hostnames in Punycode, such as https://xn--bcher-kva.example", EnvCORSOrigins)
			}
			cfg.CORSOrigins = append(cfg.CORSOrigins, canonical)
		}
		if len(cfg.CORSOrigins) == 0 {
			return Config{}, fmt.Errorf("%s must list at least one origin", EnvCORSOrigins)
		}
	}
	if v := get(EnvTrustProxyClientAddress); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("%s must be true or false", EnvTrustProxyClientAddress)
		}
		cfg.TrustProxyClientAddress = b
	}
	if v := get(EnvAllowDirectClientAddress); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("%s must be true or false", EnvAllowDirectClientAddress)
		}
		cfg.AllowDirectClientAddress = b
	}
	cfg.ClientAddressMode = ResolveClientAddressMode(cfg.TrustProxyClientAddress, cfg.AllowDirectClientAddress)
	if v := get(EnvAllowTestRuntime); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("%s must be true or false", EnvAllowTestRuntime)
		}
		cfg.AllowTestRuntimePlacement = b
	}

	if v, ok := lookup(EnvSTUNURLs); ok {
		cfg.STUNURLs = nil
		for _, u := range splitList(v) {
			if !validSTUNURL(u) {
				return Config{}, fmt.Errorf("%s must list stun: URLs with a host and no path", EnvSTUNURLs)
			}
			cfg.STUNURLs = append(cfg.STUNURLs, u)
		}
		// An explicit list must contain at least one URL after trimming and splitting.
		if len(cfg.STUNURLs) == 0 {
			return Config{}, fmt.Errorf("%s must list stun: URLs with a host and no path", EnvSTUNURLs)
		}
	}
	if v := get(EnvRelayOrigin); v != "" {
		origin, ok := parseRelayOrigin(v)
		if !ok {
			return Config{}, fmt.Errorf("%s must be an origin such as https://ownsand-relay.api.delino.io", EnvRelayOrigin)
		}
		cfg.RelayOrigin = origin
	}
	cfg.R2 = R2{
		Endpoint:        get(EnvR2Endpoint),
		Bucket:          get(EnvR2Bucket),
		AccessKeyID:     get(EnvR2AccessKeyID),
		SecretAccessKey: get(EnvR2SecretAccessKey),
	}
	if cfg.R2.Bucket != "" || cfg.R2.Endpoint != "" || cfg.R2.AccessKeyID != "" || cfg.R2.SecretAccessKey != "" {
		if cfg.R2.Bucket == "" || cfg.R2.Endpoint == "" || cfg.R2.AccessKeyID == "" || cfg.R2.SecretAccessKey == "" {
			return Config{}, fmt.Errorf("%s, %s, %s and %s must be set together", EnvR2Endpoint, EnvR2Bucket, EnvR2AccessKeyID, EnvR2SecretAccessKey)
		}
		if err := validateR2Endpoint(cfg.R2.Endpoint); err != nil {
			return Config{}, err
		}
		cfg.R2.Enabled = true
	}
	if v := get(EnvSnapshotPartSizeBytes); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		// Each part is one R2 object. A snapshot may have at most 10,000
		// parts, so the largest snapshot is the part size times 10,000: about
		// 48.8 GiB at 5 MiB and 625 GiB at the 64 MiB default. The agent
		// rejects a larger snapshot before it uploads any part.
		if err != nil || n < minSnapshotPartSizeBytes || n > maxSnapshotPartSizeBytes {
			return Config{}, fmt.Errorf("%s must be %d to %d bytes", EnvSnapshotPartSizeBytes, minSnapshotPartSizeBytes, maxSnapshotPartSizeBytes)
		}
		cfg.SnapshotPartSizeBytes = n
	}
	cfg.STUNAddr = DefaultSTUNAddr
	if v := get(EnvSTUNAddr); v != "" {
		if err := listenaddr.Validate(EnvSTUNAddr, v); err != nil {
			return Config{}, err
		}
		cfg.STUNAddr = v
	}
	var err2 error
	if cfg.STUNRateBytesPerSecond, err2 = positiveInt(EnvSTUNRateBytesPerSecond, get(EnvSTUNRateBytesPerSecond), DefaultSTUNRateBytesPerSecond); err2 != nil {
		return Config{}, err2
	}
	if cfg.STUNRateBurstBytes, err2 = positiveInt(EnvSTUNRateBurstBytes, get(EnvSTUNRateBurstBytes), DefaultSTUNRateBurstBytes); err2 != nil {
		return Config{}, err2
	}
	if cfg.STUNRateBurstBytes < MinSTUNRateBurstBytes {
		return Config{}, fmt.Errorf("%s must be at least %d bytes", EnvSTUNRateBurstBytes, MinSTUNRateBurstBytes)
	}

	cfg.Accounts = Accounts{
		APIOrigin:     DefaultAccountsAPIOrigin,
		TokenEndpoint: get(EnvLogtoTokenEndpoint),
		ClientID:      get(EnvAccountsM2MClientID),
		ClientSecret:  get(EnvAccountsM2MClientSecret),
	}
	if v := get(EnvAccountsAPIOrigin); v != "" {
		u, err := url.Parse(v)
		if err != nil || !validHTTPURL(u) || (u.Path != "" && u.Path != "/") || u.RawQuery != "" ||
			// A bare "?" leaves u.RawQuery empty and only sets u.ForceQuery, so check it too. The origin has no query, empty or not.
			// User information (user, user:password or an empty "@") is not part of an origin,
			// and it would send credentials to the accounts API in every request URL.
			u.ForceQuery || u.User != nil || u.Fragment != "" || strings.Contains(v, "#") {
			return Config{}, fmt.Errorf("%s must be an origin such as https://accounts.api.delino.io", EnvAccountsAPIOrigin)
		}
		if hostHasWhitespaceOrControl(u) {
			return Config{}, errHostWhitespace(EnvAccountsAPIOrigin)
		}
		cfg.Accounts.APIOrigin = strings.TrimSuffix(v, "/")
	}
	if a := cfg.Accounts; a.TokenEndpoint != "" || a.ClientID != "" || a.ClientSecret != "" {
		if a.TokenEndpoint == "" || a.ClientID == "" || a.ClientSecret == "" {
			return Config{}, fmt.Errorf("%s, %s and %s must be set together", EnvLogtoTokenEndpoint, EnvAccountsM2MClientID, EnvAccountsM2MClientSecret)
		}
		if err := validateURL(EnvLogtoTokenEndpoint, a.TokenEndpoint); err != nil {
			return Config{}, err
		}
		cfg.Accounts.Enabled = true
	}
	if v := get(EnvWriteOwnerUnlinks); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("%s must be true or false", EnvWriteOwnerUnlinks)
		}
		cfg.Accounts.WriteOwnerUnlinks = b
	}

	if v := get(EnvMetricsAddr); v != "" {
		if err := listenaddr.Validate(EnvMetricsAddr, v); err != nil {
			return Config{}, err
		}
		cfg.MetricsAddr = v
	}
	return cfg, nil
}

func positiveInt(name, value string, def int) (int, error) {
	if value == "" {
		return def, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}
	return n, nil
}

func splitList(v string) []string {
	var out []string
	for _, item := range strings.Split(v, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// splitOriginList splits a comma-separated CORS_ORIGINS value. It trims only
// ASCII whitespace at each entry boundary, so Unicode whitespace such as U+00A0
// stays in the entry and fails origin validation instead of disappearing. An
// entry that holds nothing but whitespace, including Unicode whitespace, is
// empty and is dropped, so a value of only U+00A0 keeps reporting that the list
// has no origin.
func splitOriginList(v string) []string {
	var out []string
	for _, item := range strings.Split(v, ",") {
		if strings.TrimSpace(item) == "" {
			continue
		}
		out = append(out, strings.Trim(item, "\t\n\v\f\r "))
	}
	return out
}

func parseKey(name, value string) ([]byte, error) {
	if value == "" {
		return nil, nil
	}
	key, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(value, "="))
	if err != nil {
		key, err = base64.StdEncoding.DecodeString(value)
	}
	if err != nil || len(key) < minNonceKeySize {
		return nil, fmt.Errorf("%s must be at least %d bytes in base64", name, minNonceKeySize)
	}
	return key, nil
}

func validateURL(name, value string) error {
	u, err := url.Parse(value)
	if err != nil || !validHTTPURL(u) {
		return fmt.Errorf("%s must be an http or https URL", name)
	}
	if hostHasWhitespaceOrControl(u) {
		return errHostWhitespace(name)
	}
	return nil
}

// hostHasWhitespaceOrControl reports whether the decoded host name of u holds
// a Unicode whitespace or control character. url.Parse decodes percent-escapes
// in a host, so a value such as "svc%C2%A0.example.test" keeps a Unicode space
// in Hostname, and a literal U+3000 passes the parser as well. A request to
// such a host fails on every use, so callers reject the value at startup.
func hostHasWhitespaceOrControl(u *url.URL) bool {
	return strings.IndexFunc(u.Hostname(), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0
}

// errHostWhitespace names the setting and omits the value, because the value
// can carry the configured host.
func errHostWhitespace(name string) error {
	return fmt.Errorf("%s must have a host name without whitespace or control characters", name)
}

// parseRelayOrigin returns the canonical form of an http or https origin
// with a host, an optional port from 1 through 65535 and at most a single "/"
// path. It rejects user information, a query and a fragment, because callers
// append the RelayService paths to the origin and send their credential to it.
// It rejects port 0, because the SDKs refuse a relay origin with that port.
func parseRelayOrigin(v string) (string, bool) {
	u, err := url.Parse(v)
	if err != nil || !validHTTPURL(u) || (u.Path != "" && u.Path != "/") || u.RawPath != "" || u.RawQuery != "" ||
		// A bare "?" leaves u.RawQuery empty and only sets u.ForceQuery, and
		// a bare "#" leaves u.Fragment empty, so check both too.
		u.ForceQuery || u.User != nil || u.Fragment != "" || strings.ContainsAny(v, "?#") {
		return "", false
	}
	// validHTTPURL has already limited the port to a 16-bit number. It and
	// weborigin.Canonical accept port 0, which no outbound request can use.
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return "", false
		}
	}
	return weborigin.Canonical(u)
}

func validHTTPURL(u *url.URL) bool {
	if (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return false
	}
	port := u.Port()
	if port == "" {
		return true
	}
	// url.Parse checks the port syntax but accepts decimal values above 65535.
	_, err := strconv.ParseUint(port, 10, 16)
	return err == nil
}

// validateR2Endpoint requires a root HTTP or HTTPS account endpoint.
// The object store appends the bucket to the endpoint for list requests.
// A path, query or fragment can send those requests to the wrong location.
// The object store also copies the endpoint into the signed URLs that devices
// receive, so user information would send it to them. The signing keys have
// their own settings.
func validateR2Endpoint(value string) error {
	if err := validateURL(EnvR2Endpoint, value); err != nil {
		return err
	}
	// Check the original value because url.Parse drops an empty fragment.
	if strings.ContainsAny(value, "?#") {
		return fmt.Errorf("%s must be an account endpoint without a query or fragment", EnvR2Endpoint)
	}
	// validateURL has already parsed value, so Parse cannot fail here, and it
	// has rejected a host name with whitespace or control characters.
	u, _ := url.Parse(value)
	// u.User is also non-nil for empty user information ("https://@host").
	if u.User != nil {
		return fmt.Errorf("%s must be an account endpoint without user information", EnvR2Endpoint)
	}
	if u.Path != "" && u.Path != "/" {
		return fmt.Errorf("%s must be an account endpoint without a path such as https://<account>.r2.cloudflarestorage.com", EnvR2Endpoint)
	}
	return nil
}

// validSTUNURL reports whether u is a stun: URL that the same parser as Pion
// WebRTC accepts and that names a host. A hostless or otherwise malformed URL
// would be published to agents and make their peer connection setup fail.
func validSTUNURL(u string) bool {
	// Pion can treat a slash in an opaque STUN URL as part of the host. It also
	// drops a fragment and ignores an empty query, so a URL with a '?' or '#'
	// would pass parsing while the original string is still advertised to agents.
	if !strings.HasPrefix(u, "stun:") || strings.ContainsAny(u, "/?#") {
		return false
	}
	// Workaround: pion/stun v3.1.7 ParseURI recurses without end when a
	// bracket group is followed by anything other than ":port" or the end of
	// the URL, because it adds the default port and parses again while the
	// port still counts as missing. Reject such a URL before parsing. Remove
	// this check when the pinned Pion version returns an error for
	// "stun:[::1]x".
	if rest, bracketed := strings.CutPrefix(u, "stun:["); bracketed {
		if _, after, closed := strings.Cut(rest, "]"); closed && after != "" && !strings.HasPrefix(after, ":") {
			return false
		}
	}
	uri, err := pionstun.ParseURI(u)
	if err != nil || uri.Scheme != pionstun.SchemeTypeSTUN {
		return false
	}
	// Pion strips the brackets when it splits the host and port. RFC 7064
	// uses RFC 3986 host syntax, where brackets enclose an IPv6 literal and
	// the literal has no zone identifier.
	if strings.HasPrefix(u, "stun:[") != strings.ContainsRune(uri.Host, ':') || strings.ContainsRune(uri.Host, '%') {
		return false
	}
	// Pion parses the port with strconv.Atoi, so it also accepts -1, 0 and
	// 65536. None of them is a UDP port that a STUN server can listen on. A
	// URL without a port has already been rewritten to the default port.
	// Atoi also accepts a leading sign, so "+3478" gives 3478 while the
	// original string stays advertised. RFC 3986 allows only ASCII digits in
	// a port, so check the spelling that Pion has parsed. The split mirrors
	// Pion: it fails only when the port is missing, which needs no check.
	if _, rawPort, err := net.SplitHostPort(strings.TrimPrefix(u, "stun:")); err == nil {
		for _, c := range []byte(rawPort) {
			if c < '0' || c > '9' {
				return false
			}
		}
	}
	return listenaddr.ValidHost(uri.Host) && uri.Port >= 1 && uri.Port <= 65535
}
