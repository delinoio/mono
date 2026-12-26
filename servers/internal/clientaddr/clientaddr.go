// SPDX-License-Identifier: FSL-1.1-ALv2

// Package clientaddr selects the client address of a request. Servers key
// their per-client rate limits on this address.
package clientaddr

import (
	"net"
	"net/http"
	"strings"
)

// Mode selects where the client address of a request comes from. A server
// resolves it once at startup.
type Mode string

const (
	// ModeNone gives requests no client address, so the per-client rate
	// limits do not apply. It is the default: behind a reverse proxy that is
	// not verified, the TCP peer is the proxy and would put every caller in
	// one bucket.
	ModeNone Mode = "none"
	// ModeDirect uses the TCP peer address and ignores forwarded headers.
	// Use it only when callers connect to the server directly.
	ModeDirect Mode = "direct"
	// ModeVerifiedProxy uses the last entry of the last X-Forwarded-For
	// header, which is the value that the verified reverse proxy appends.
	ModeVerifiedProxy Mode = "verified_proxy"
)

// Resolve returns the mode for the two settings. The verified proxy takes
// precedence over direct connections.
func Resolve(trustProxy, allowDirect bool) Mode {
	switch {
	case trustProxy:
		return ModeVerifiedProxy
	case allowDirect:
		return ModeDirect
	default:
		return ModeNone
	}
}

// Address returns the client address of a request, or "" when the request has
// none, in which case the per-client rate limits do not apply. Verified proxy
// mode uses only the last entry of the last X-Forwarded-For header, and never
// falls back to the TCP peer (the proxy itself). Direct mode uses the TCP peer
// and ignores forwarded headers. Any other mode, including the zero value,
// gives no address.
func (m Mode) Address(peerAddr string, header http.Header) string {
	switch m {
	case ModeVerifiedProxy:
		values := header.Values("X-Forwarded-For")
		if len(values) == 0 {
			return ""
		}
		parts := strings.Split(values[len(values)-1], ",")
		if last := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(last) != nil {
			return last
		}
		return ""
	case ModeDirect:
		host, _, err := net.SplitHostPort(peerAddr)
		if err != nil {
			return ""
		}
		return host
	default:
		return ""
	}
}
