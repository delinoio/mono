// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/delinoio/mono/servers/internal/listenaddr"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	resource = "https://lino.api.delino.io"
	sandCrew = "https://sandcrew.api.delino.io"
)

type config struct {
	addr, database                     string
	issuer, jwks, tokenEndpoint        string
	clientID, clientSecret, crewOrigin string
	shareAppID, shareEndpoint          string
	migrate                            bool
}

func endpoint(s string, dev, origin bool) bool {
	u, err := url.Parse(s)
	if err != nil || !listenaddr.ValidHost(u.Hostname()) || u.User != nil || strings.ContainsAny(s, "?#") ||
		strings.HasSuffix(u.Host, ":") || (origin && u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return false
		}
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	return u.Scheme == "https" || (dev && u.Scheme == "http" && (ip.IsLoopback() || u.Hostname() == "localhost"))
}

func load(getenv func(string) string, dev bool) (config, error) {
	get := func(name string) string { return strings.TrimSpace(getenv(name)) }
	c := config{
		addr: get("ADDR"), database: get("DATABASE_URL"), migrate: true,
		issuer: get("LOGTO_ISSUER"), jwks: get("LOGTO_JWKS_URL"), tokenEndpoint: get("LOGTO_TOKEN_ENDPOINT"),
		clientID: get("SANDCREW_M2M_CLIENT_ID"), clientSecret: get("SANDCREW_M2M_CLIENT_SECRET"), crewOrigin: get("SANDCREW_API_ORIGIN"),
		shareAppID: get("SHARE_LOGTO_APP_ID"),
	}
	if c.addr == "" {
		c.addr = ":8080"
		if dev {
			c.addr = "127.0.0.1:18900"
		}
	}
	if listenaddr.Validate("ADDR", c.addr) != nil {
		return config{}, errors.New("invalid ADDR")
	}
	if v := get("RUN_MIGRATIONS"); v != "" {
		var err error
		c.migrate, err = strconv.ParseBool(v)
		if err != nil {
			return config{}, errors.New("invalid RUN_MIGRATIONS")
		}
	}
	if c.crewOrigin == "" {
		c.crewOrigin = sandCrew
	}
	for key, value := range map[string]string{
		"LOGTO_ISSUER": c.issuer, "LOGTO_JWKS_URL": c.jwks, "LOGTO_TOKEN_ENDPOINT": c.tokenEndpoint,
		"SANDCREW_API_ORIGIN": c.crewOrigin,
	} {
		if !endpoint(value, dev, key == "SANDCREW_API_ORIGIN") {
			return config{}, fmt.Errorf("missing or invalid %s", key)
		}
	}
	c.crewOrigin = strings.TrimSuffix(c.crewOrigin, "/")
	if c.shareAppID != "" {
		if c.shareAppID == c.clientID || c.shareAppID == c.clientSecret || len(c.shareAppID) > 256 ||
			strings.ContainsFunc(c.shareAppID, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
			return config{}, errors.New("invalid SHARE_LOGTO_APP_ID")
		}
		u, _ := url.Parse(c.issuer) // Already validated as a secure endpoint above.
		if u.EscapedPath() != "/oidc" {
			return config{}, errors.New("mobile sharing requires LOGTO_ISSUER at /oidc")
		}
		c.shareEndpoint = u.Scheme + "://" + u.Host
	}
	for key, value := range map[string]string{"SANDCREW_M2M_CLIENT_ID": c.clientID, "SANDCREW_M2M_CLIENT_SECRET": c.clientSecret} {
		if value == "" || strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
			return config{}, fmt.Errorf("missing or invalid %s", key)
		}
	}
	if !strings.HasPrefix(c.database, "postgres://") && !strings.HasPrefix(c.database, "postgresql://") {
		return config{}, errors.New("missing DATABASE_URL")
	}
	pool, err := pgxpool.ParseConfig(c.database)
	if err != nil || pool.HealthCheckPeriod <= 0 {
		return config{}, errors.New("invalid DATABASE_URL")
	}
	return c, nil
}
