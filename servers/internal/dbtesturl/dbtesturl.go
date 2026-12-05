// SPDX-License-Identifier: FSL-1.1-ALv2

// Package dbtesturl retargets Postgres fixture URLs to generated databases.
package dbtesturl

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

var errInvalidURL = errors.New("invalid PostgreSQL test database URL")

// Child returns the admin URL retargeted to the generated database name.
// pgx lets the final dbname override the path and any earlier dbname or
// database setting. The error omits the URL and its credentials.
func Child(admin, name string) (string, error) {
	scheme, rest, ok := strings.Cut(admin, "://")
	if !ok || (scheme != "postgres" && scheme != "postgresql") {
		return "", errInvalidURL
	}
	// pgx follows libpq's URI grammar, not net/url's: it accepts host lists,
	// escaped ASCII hosts, escaped slashes and a raw '#' in query values, all
	// of which net/url rejects or reinterprets. Validate with pgx and edit the
	// raw string so the child URL keeps exactly the settings pgx reads.
	if _, err := pgconn.ParseConfig(admin); err != nil {
		return "", errInvalidURL
	}
	// Match pgx's userinfo boundary so an escaped slash in a password does
	// not count as the end of the authority.
	hostAndPath := rest
	if i := strings.IndexAny(rest, "@/"); i >= 0 && rest[i] == '@' {
		hostAndPath = rest[i+1:]
	}
	hostEnd := strings.IndexAny(hostAndPath, "/?")
	if hostEnd < 0 {
		hostEnd = len(hostAndPath)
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
// empty query or a trailing ampersand never yields an empty pair. The query
// starts after the userinfo boundary, so a literal '?' in a password is not
// mistaken for the query delimiter.
func AppendParams(rawURL, params string) string {
	// Match pgx's userinfo boundary, as Child does: an '@' before the first
	// '/' ends the userinfo, and a '?' before it belongs to the credentials.
	// A URL without a scheme separator has no userinfo to skip.
	start := 0
	if _, rest, ok := strings.Cut(rawURL, "://"); ok {
		if i := strings.IndexAny(rest, "@/"); i >= 0 && rest[i] == '@' {
			start = len(rawURL) - len(rest) + i + 1
		}
	}
	_, query, hasQuery := strings.Cut(rawURL[start:], "?")
	switch {
	case !hasQuery:
		return rawURL + "?" + params
	case query == "" || strings.HasSuffix(query, "&"):
		return rawURL + params
	default:
		return rawURL + "&" + params
	}
}
