// SPDX-License-Identifier: FSL-1.1-ALv2

// Package dbtesturl retargets Postgres fixture URLs to generated databases.
package dbtesturl

import (
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	errInvalidURL = errors.New("invalid PostgreSQL test database URL")
	// errPassfile never names the password, the user or the host.
	errPassfile = errors.New("cannot keep the test database authentication through a passfile")
)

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

// ChildWithPassfile is Child for a caller that connects with the child URL. It
// keeps the password that authenticates the admin URL.
//
// pgx can resolve the password from a passfile ("passfile" setting or
// PGPASSFILE) with the host, port, database and user of the connection. A
// passfile line scoped to the admin database does not match the generated
// database, so the child URL would resolve no password or the password of a
// wildcard line. When the child URL does not resolve the admin password,
// ChildWithPassfile writes a private (0600) passfile in dir whose only line
// names the admin password for the child database, and appends a "passfile"
// parameter, which overrides any earlier one, so the host, port, user, TLS and
// fallback settings of the admin URL stay unchanged and the password appears
// in neither the URL nor the process arguments. The file lives in dir; the
// caller removes it with dir, for example through testing.TB.TempDir. An
// explicit password in the URL, or PGPASSWORD, is already shared by the child
// URL, so no file is written. The errors omit the URL and the credentials.
func ChildWithPassfile(admin, name, dir string) (string, error) {
	child, err := Child(admin, name)
	if err != nil {
		return "", err
	}
	adminCfg, err := pgconn.ParseConfig(admin)
	if err != nil {
		return "", errInvalidURL
	}
	childCfg, err := pgconn.ParseConfig(child)
	if err != nil {
		return "", errInvalidURL
	}
	if childCfg.Password == adminCfg.Password {
		return child, nil
	}
	if strings.ContainsAny(adminCfg.Password, "\r\n") {
		return "", errPassfile
	}

	// pgx reads the passfile for the first host only; fallback hosts reuse
	// that password. A Unix socket matches the host name "localhost".
	host := adminCfg.Host
	if network, _ := pgconn.NetworkAddress(adminCfg.Host, adminCfg.Port); network == "unix" {
		host = "localhost"
	}
	line := strings.Join([]string{
		passfileField(host),
		strconv.Itoa(int(adminCfg.Port)),
		passfileField(name),
		passfileField(adminCfg.User),
		passfileField(adminCfg.Password),
	}, ":") + "\n"

	file, err := os.CreateTemp(dir, "pgpass-*")
	if err != nil {
		return "", errPassfile
	}
	path := file.Name()
	_, writeErr := file.WriteString(line)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil || os.Chmod(path, 0o600) != nil {
		_ = os.Remove(path)
		return "", errPassfile
	}

	withFile := AppendParams(child, "passfile="+escapeQueryValue(path))
	// Fail closed: the child URL must resolve the admin password now.
	cfg, err := pgconn.ParseConfig(withFile)
	if err != nil || cfg.Password != adminCfg.Password {
		_ = os.Remove(path)
		return "", errPassfile
	}
	return withFile, nil
}

// passfileField escapes a passfile field: the field separator and the escape
// character carry a backslash.
func passfileField(value string) string {
	return strings.NewReplacer(`\`, `\\`, ":", `\:`).Replace(value)
}

// escapeQueryValue percent-encodes every byte of a URI query value except the
// unreserved characters and '/'.
func escapeQueryValue(value string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '-', c == '.', c == '_', c == '~', c == '/':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0x0f])
		}
	}
	return b.String()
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

// SplitQuery splits a PostgreSQL URL at its query delimiter, without changing
// any byte: base is the text before the first '?' after the authority, and
// query is the text after it. As in AppendParams, a '?' in the userinfo or in a
// bracketed host does not start the query. hasQuery reports whether the URL has
// the delimiter.
func SplitQuery(rawURL string) (base, query string, hasQuery bool) {
	start, _ := authorityEnd(rawURL)
	path, query, hasQuery := strings.Cut(rawURL[start:], "?")
	return rawURL[:start] + path, query, hasQuery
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
