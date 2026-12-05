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
	scheme, _, ok := strings.Cut(admin, "://")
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
	authEnd, ok := authorityEnd(admin)
	if !ok {
		return "", errInvalidURL
	}
	authority := admin[:authEnd]
	_, query, _ := strings.Cut(admin[authEnd:], "?")
	child := authority + "/" + name + "?" + appendDatabase(query, name)
	// Fail closed: never hand back a URL that pgx no longer accepts.
	if _, err := pgconn.ParseConfig(child); err != nil {
		return "", errInvalidURL
	}
	return child, nil
}

// authorityEnd returns the byte offset in rawURL where the authority ends: the
// start of the path or query, or the end of the string. It follows pgx's URI
// grammar, which is libpq's. An '@' before the first '/' ends the userinfo.
// Each host in a comma-separated list is either a bracketed host, whose
// contents end only at the first ']' and may hold '/' or '?' (for example a
// Unix socket directory in '[/var/run/postgresql]'), or a name up to the next
// ':', '/', '?' or ','. A port runs up to the next '/', '?' or ','.
// It reports false when rawURL has no scheme separator or a bracket is not
// closed.
func authorityEnd(rawURL string) (int, bool) {
	_, rest, ok := strings.Cut(rawURL, "://")
	if !ok {
		return 0, false
	}
	base := len(rawURL) - len(rest)
	if i := strings.IndexAny(rest, "@/"); i >= 0 && rest[i] == '@' {
		base += i + 1
		rest = rest[i+1:]
	}
	pos := 0
	for {
		if strings.HasPrefix(rest[pos:], "[") {
			end := strings.IndexByte(rest[pos:], ']')
			if end < 0 {
				return 0, false
			}
			pos += end + 1
		} else if i := strings.IndexAny(rest[pos:], ":/?,"); i >= 0 {
			pos += i
		} else {
			pos = len(rest)
		}
		if strings.HasPrefix(rest[pos:], ":") {
			pos++
			if i := strings.IndexAny(rest[pos:], "/?,"); i >= 0 {
				pos += i
			} else {
				pos = len(rest)
			}
		}
		if !strings.HasPrefix(rest[pos:], ",") {
			return base + pos, true
		}
		pos++
	}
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
	// Start after the authority, as Child does: pgx ends the userinfo at the
	// first '@' before a '/', so a '?' in the credentials belongs to them, and
	// a bracketed host such as '[/var/run/postgresql]' may hold '/' or '?'. A
	// URL without a scheme separator or with an unclosed bracket falls back to
	// the whole string.
	start, _ := authorityEnd(rawURL)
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
