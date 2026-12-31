// SPDX-License-Identifier: FSL-1.1-ALv2

// Package config validates startup settings without echoing environment values.
package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/delinoio/mono/internal/loglevel"
	"github.com/delinoio/mono/servers/internal/listenaddr"
	"github.com/delinoio/mono/servers/internal/weborigin"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	DefaultAudience = "https://sandcrew.api.delino.io"
	OwnSandResource = "https://ownsand.api.delino.io"
	SandRunResource = "https://sandrun.api.delino.io"
	white           = "\t\n\v\f\r "
)

type Config struct {
	Addr                   string
	MetricsAddr            string
	LogLevel               slog.Level
	DatabaseURL            string
	RunMigrations          bool
	LogtoIssuer            string
	LogtoJWKSURL           string
	LogtoAudience          string
	LogtoTokenEndpoint     string
	SandRunM2MClientID     string
	SandRunM2MClientSecret string
	SandRunAPIOrigin       string
	OwnSandAPIURL          string
	EnableOwnSandSessions  bool
	AccountsAPIURL         string
	CORSOrigins            []string
	Keys                   *secrets.Keyring
	R2Endpoint             string
	R2Bucket               string
	R2AccessKeyID          string
	R2SecretAccessKey      string
	VAPID                  *VAPID
	PostHogAPIKey          string
	PostHogHost            string
}

type VAPID struct {
	PublicKey, Subject string
	PrivateKey         *ecdsa.PrivateKey
}

func invalid(name string) error { return fmt.Errorf("missing or invalid %s", name) }
func unsafeChar(r rune) bool    { return unicode.IsSpace(r) || unicode.IsControl(r) }
func httpURL(value string) (*url.URL, bool) {
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || u.User != nil ||
		(u.Scheme != "https" && u.Scheme != "http") || strings.Contains(value, "#") ||
		strings.ContainsFunc(value, unsafeChar) || strings.ContainsFunc(u.Host, unsafeChar) || strings.HasSuffix(u.Host, ":") {
		return nil, false
	}
	if u.Port() != "" {
		if n, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || n == 0 {
			return nil, false
		}
	}
	return u, true
}
func origin(value string, allowSlash bool) (string, bool) {
	u, ok := httpURL(value)
	if !ok || u.RawQuery != "" || u.ForceQuery ||
		(u.EscapedPath() != "" && (!allowSlash || u.EscapedPath() != "/")) || weborigin.HasNonASCIIHost(u) {
		return "", false
	}
	return weborigin.Canonical(u)
}

func parseVAPID(public, private, subject string) (*VAPID, error) {
	if public == "" && private == "" && subject == "" {
		return nil, nil
	}
	bad := errors.New("set valid VAPID_PUBLIC_KEY, VAPID_PRIVATE_KEY and VAPID_SUBJECT together")
	if strings.ContainsFunc(public+private+subject, unsafeChar) {
		return nil, bad
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(private)
	if err != nil {
		return nil, bad
	}
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	clear(raw)
	if err != nil {
		return nil, bad
	}
	pub, err := key.PublicKey.Bytes()
	if err != nil || base64.RawURLEncoding.EncodeToString(pub) != public {
		return nil, bad
	}
	if address, ok := strings.CutPrefix(subject, "mailto:"); ok {
		if a, err := mail.ParseAddress(address); err != nil || a.Address != address {
			return nil, bad
		}
	} else if u, ok := httpURL(subject); !ok || u.Scheme != "https" {
		return nil, bad
	}
	return &VAPID{public, subject, key}, nil
}

// Load leaves standard OTEL_* variables to servers/internal/telemetry.
func Load(lookup func(string) (string, bool)) (Config, error) {
	get := func(name string) string { v, _ := lookup(name); return strings.Trim(v, white) }
	c := Config{
		Addr:                   get("ADDR"),
		MetricsAddr:            get("METRICS_ADDR"),
		DatabaseURL:            get("DATABASE_URL"),
		RunMigrations:          true,
		LogtoIssuer:            get("LOGTO_ISSUER"),
		LogtoJWKSURL:           get("LOGTO_JWKS_URL"),
		LogtoAudience:          get("LOGTO_AUDIENCE"),
		LogtoTokenEndpoint:     get("LOGTO_TOKEN_ENDPOINT"),
		SandRunM2MClientID:     get("SANDRUN_M2M_CLIENT_ID"),
		SandRunM2MClientSecret: get("SANDRUN_M2M_CLIENT_SECRET"),
		OwnSandAPIURL:          get("OWNSAND_API_URL"),
		SandRunAPIOrigin:       get("SANDRUN_API_ORIGIN"),
		R2Bucket:               get("R2_BUCKET"),
		R2AccessKeyID:          get("R2_ACCESS_KEY_ID"),
		R2SecretAccessKey:      get("R2_SECRET_ACCESS_KEY"),
		PostHogAPIKey:          get("POSTHOG_API_KEY"),
		PostHogHost:            get("POSTHOG_HOST"),
	}
	c.R2Endpoint, _ = lookup("R2_ENDPOINT")
	if c.Addr == "" {
		c.Addr = "127.0.0.1:18700"
	}
	if c.LogtoAudience == "" {
		c.LogtoAudience = DefaultAudience
	}
	if _, ok := httpURL(c.LogtoIssuer); !ok || strings.Contains(c.LogtoIssuer, "?") {
		return Config{}, invalid("LOGTO_ISSUER")
	}
	if c.LogtoJWKSURL == "" {
		c.LogtoJWKSURL = strings.TrimSuffix(c.LogtoIssuer, "/") + "/jwks"
	}
	if c.OwnSandAPIURL == "" {
		c.OwnSandAPIURL = OwnSandResource
	}
	if c.SandRunAPIOrigin == "" {
		c.SandRunAPIOrigin = SandRunResource
	}
	if c.PostHogHost == "" {
		c.PostHogHost = "https://us.i.posthog.com"
	}
	for _, name := range []string{"SANDRUN_M2M_CLIENT_ID", "SANDRUN_M2M_CLIENT_SECRET", "R2_BUCKET", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "LOGTO_AUDIENCE"} {
		v := get(name)
		if name == "LOGTO_AUDIENCE" {
			v = c.LogtoAudience
		}
		if v == "" || strings.ContainsFunc(v, unsafeChar) {
			return Config{}, invalid(name)
		}
	}
	if strings.ContainsAny(c.R2Bucket, "/?#\\") || c.R2Bucket == "." || c.R2Bucket == ".." {
		return Config{}, invalid("R2_BUCKET")
	}
	if listenaddr.Validate("ADDR", c.Addr) != nil {
		return Config{}, invalid("ADDR")
	}
	if c.MetricsAddr != "" && listenaddr.Validate("METRICS_ADDR", c.MetricsAddr) != nil {
		return Config{}, invalid("METRICS_ADDR")
	}
	c.LogLevel = slog.LevelInfo
	if v := get("LOG_LEVEL"); v != "" {
		level, err := loglevel.Parse(v)
		if err != nil {
			return Config{}, invalid("LOG_LEVEL")
		}
		c.LogLevel = level
	}
	var err error
	if v := get("RUN_MIGRATIONS"); v != "" {
		c.RunMigrations, err = strconv.ParseBool(v)
		if err != nil {
			return Config{}, invalid("RUN_MIGRATIONS")
		}
	}
	if v := get("ENABLE_OWNSAND_SESSIONS"); v != "" {
		c.EnableOwnSandSessions, err = strconv.ParseBool(v)
		if err != nil {
			return Config{}, invalid("ENABLE_OWNSAND_SESSIONS")
		}
	}
	u, err := url.Parse(c.DatabaseURL)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Opaque != "" || strings.Contains(c.DatabaseURL, "#") {
		return Config{}, invalid("DATABASE_URL")
	}
	pool, err := pgxpool.ParseConfig(c.DatabaseURL)
	if err != nil || pool.HealthCheckPeriod <= 0 {
		return Config{}, invalid("DATABASE_URL")
	}
	for name, v := range map[string]string{"LOGTO_JWKS_URL": c.LogtoJWKSURL, "LOGTO_TOKEN_ENDPOINT": c.LogtoTokenEndpoint} {
		if _, ok := httpURL(v); !ok {
			return Config{}, invalid(name)
		}
	}
	for name, p := range map[string]*string{"OWNSAND_API_URL": &c.OwnSandAPIURL, "SANDRUN_API_ORIGIN": &c.SandRunAPIOrigin, "R2_ENDPOINT": &c.R2Endpoint, "POSTHOG_HOST": &c.PostHogHost} {
		o, ok := origin(*p, true)
		if !ok {
			return Config{}, invalid(name)
		}
		*p = o
	}
	var ok bool
	if c.AccountsAPIURL, ok = origin(get("ACCOUNTS_API_URL"), true); !ok {
		return Config{}, invalid("ACCOUNTS_API_URL")
	}
	for name, raw := range map[string]string{"ACCOUNTS_API_URL": c.AccountsAPIURL, "LOGTO_TOKEN_ENDPOINT": c.LogtoTokenEndpoint, "OWNSAND_API_URL": c.OwnSandAPIURL, "SANDRUN_API_ORIGIN": c.SandRunAPIOrigin} {
		target, _ := url.Parse(raw)
		if target.ForceQuery || target.RawQuery != "" || target.Scheme == "http" && target.Hostname() != "localhost" && !net.ParseIP(target.Hostname()).IsLoopback() {
			return Config{}, invalid(name)
		}
	}
	cors := get("CORS_ORIGINS")
	if cors == "" {
		cors = "https://console.delino.io"
	}
	for _, v := range strings.Split(cors, ",") {
		v = strings.Trim(v, white)
		if v == "" {
			continue
		}
		o, ok := origin(v, false)
		if !ok {
			return Config{}, invalid("CORS_ORIGINS")
		}
		c.CORSOrigins = append(c.CORSOrigins, o)
	}
	if len(c.CORSOrigins) == 0 {
		return Config{}, invalid("CORS_ORIGINS")
	}
	c.Keys, err = secrets.ParseKeys(get("SANDCREW_SECRET_KEYS"))
	if err != nil {
		return Config{}, err
	}
	c.VAPID, err = parseVAPID(get("VAPID_PUBLIC_KEY"), get("VAPID_PRIVATE_KEY"), get("VAPID_SUBJECT"))
	if err != nil {
		return Config{}, err
	}
	return c, nil
}
