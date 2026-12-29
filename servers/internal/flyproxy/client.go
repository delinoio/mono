// SPDX-License-Identifier: FSL-1.1-ALv2

// Package flyproxy adapts Fly Proxy's client address for hosted servers.
package flyproxy

import (
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
)

// PublicNetwork keeps Fly's public listener off the private IPv6 network.
// Elsewhere it uses Go's default TCP address family selection.
func PublicNetwork() string {
	if os.Getenv("FLY_APP_NAME") != "" {
		return "tcp4"
	}
	return "tcp"
}

// Wrap preserves local and VPS behavior. On Fly, the public listener binds
// only IPv4 so other Machines cannot reach it through the private IPv6 network.
// Fly's X-Forwarded-For can end in a proxy address. Never forward that chain.
func Wrap(next http.Handler) http.Handler {
	if os.Getenv("FLY_APP_NAME") == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("X-Forwarded-For")
		if client := clientAddr(r); client.IsValid() {
			r.Header.Set("X-Forwarded-For", client.Addr().String())
		}
		next.ServeHTTP(w, r)
	})
}

// WrapRemoteAddr uses the verified client IP with the TCP peer port for
// handlers that read RemoteAddr. Off Fly or without a verified client IP, it
// passes through the original address.
func WrapRemoteAddr(next http.Handler) http.Handler {
	if os.Getenv("FLY_APP_NAME") == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if client := clientAddr(r); client.IsValid() {
			forwarded := *r
			forwarded.RemoteAddr = net.JoinHostPort(client.Addr().String(), strconv.Itoa(int(client.Port())))
			r = &forwarded
		}
		next.ServeHTTP(w, r)
	})
}

func clientAddr(r *http.Request) netip.AddrPort {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !peer.Addr().Unmap().Is4() || !peer.Addr().Unmap().IsPrivate() {
		return netip.AddrPort{}
	}
	values := r.Header.Values("Fly-Client-IP")
	if len(values) != 1 {
		return netip.AddrPort{}
	}
	ip, err := netip.ParseAddr(values[0])
	if err != nil || ip.Zone() != "" {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(ip.Unmap(), peer.Port())
}
