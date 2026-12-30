// SPDX-License-Identifier: FSL-1.1-ALv2

package weborigin

import (
	"net/url"
	"strconv"
	"strings"
)

// SameOrigin reports whether a and b have the same scheme, host name and
// effective port, so a redirect policy can keep credentials on the configured
// origin. It compares the scheme and the host name without case and does not
// rewrite the host name as Canonical does, so two spellings of one address are
// different origins. Both URLs must not be nil.
func SameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectivePort(a) == effectivePort(b)
}

// effectivePort returns the explicit port of u, or the default port of its
// scheme. It writes a TCP port without leading zeros, because 0443 and 443
// name the same port. A value that is not a TCP port stays as written.
func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		if number, err := strconv.ParseUint(port, 10, 16); err == nil {
			return strconv.FormatUint(number, 10)
		}
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	}
	return ""
}
