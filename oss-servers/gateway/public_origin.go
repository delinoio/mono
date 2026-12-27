// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"errors"
	"net"
	"net/url"
)

var errPublicOrigin = errors.New("invalid PUBLIC_ORIGIN")

// publicOrigin validates the configured origin that clients use to reach this
// gateway. The origin is never derived from the Host header of a request,
// because a caller controls that header. An empty value keeps the links of a
// managed resource relative to the origin that served them. The value must be
// an origin without user information, path, query or fragment. Plain HTTP is
// valid only for localhost or a loopback address.
func publicOrigin(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	u, err := url.Parse(value)
	if err != nil || u.Opaque != "" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errPublicOrigin
	}
	host := u.Hostname()
	loopback := host == "localhost" || net.ParseIP(host).IsLoopback()
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback) {
		return "", errPublicOrigin
	}
	return u.Scheme + "://" + u.Host, nil
}

func (g *gateway) configurePublicOrigin(value string) (err error) {
	g.publicOrigin, err = publicOrigin(value)
	return err
}
