// SPDX-License-Identifier: FSL-1.1-ALv2

// Package dbtesturl retargets Postgres fixture URLs to generated databases.
package dbtesturl

import (
	"errors"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

var errInvalidURL = errors.New("invalid PostgreSQL test database URL")

// Child returns the admin URL retargeted to the generated database name.
// pgx lets the final dbname override the path and any earlier dbname or
// database setting. The error omits the URL and its credentials.
func Child(admin, name string) (string, error) {
	u, err := url.Parse(admin)
	if err == nil {
		u.Path = "/" + name
		u.RawPath = ""
		u.RawQuery = appendDatabase(u.RawQuery, name)
		return u.String(), nil
	}

	scheme, rest, ok := strings.Cut(admin, "://")
	if !ok || (scheme != "postgres" && scheme != "postgresql") {
		return "", errInvalidURL
	}
	// Match pgx's userinfo boundary so an escaped slash in a password does
	// not count as an encoded socket host.
	hostAndPath := rest
	if i := strings.IndexAny(rest, "@/"); i >= 0 && rest[i] == '@' {
		hostAndPath = rest[i+1:]
	}
	hostEnd := strings.IndexAny(hostAndPath, "/?")
	if hostEnd < 0 {
		hostEnd = len(hostAndPath)
	}
	host := hostAndPath[:hostEnd]
	if !strings.ContainsRune(host, ',') && !strings.Contains(strings.ToLower(host), "%2f") {
		return "", errInvalidURL
	}
	// net/url can reject host lists with mixed ports and authorities with
	// escaped slashes. Validate with pgx before preserving the raw URL parts.
	if _, err := pgconn.ParseConfig(admin); err != nil {
		return "", errInvalidURL
	}
	authority := admin[:len(admin)-len(hostAndPath)+hostEnd]
	_, query, _ := strings.Cut(hostAndPath[hostEnd:], "?")
	return authority + "/" + name + "?" + appendDatabase(query, name), nil
}

func appendDatabase(query, name string) string {
	if query != "" && !strings.HasSuffix(query, "&") {
		query += "&"
	}
	return query + "dbname=" + name
}

// AppendParams appends raw query parameters to a PostgreSQL URL, preserving
// the existing bytes. It adds "?" when the URL has no query delimiter and "&"
// only when a non-empty query does not already end in a delimiter, so an
// empty query or a trailing ampersand never yields an empty pair.
func AppendParams(rawURL, params string) string {
	_, query, hasQuery := strings.Cut(rawURL, "?")
	switch {
	case !hasQuery:
		return rawURL + "?" + params
	case query == "" || strings.HasSuffix(query, "&"):
		return rawURL + params
	default:
		return rawURL + "&" + params
	}
}
