// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"log/slog"
	"net/netip"
	"time"

	"github.com/delinoio/mono/oss-servers/delidev/internal/ratelimit"
)

// Rate allows Burst actions at once and refills them evenly over Period.
type Rate = ratelimit.Rate

// Limits bound what a caller can use. The rates count in the memory of one relay
// process, so two processes together allow twice the rate.
type Limits struct {
	// Registrations of one source address. An IPv6 address counts as its /64
	// network.
	Registrations Rate
	// EndpointCreations of one device.
	EndpointCreations Rate
	// Events of one device. The relay drops the events above the rate and
	// rejects a webhook when every subscribed device is above it.
	Events Rate
	// Subscriptions is the maximum number of subscriptions of one device. A
	// check request names the connections of a device, so this limit also keeps
	// it below the 4 KiB of a push message.
	Subscriptions int
}

// DefaultLimits returns the limits of the hosted relay.
func DefaultLimits() Limits {
	return Limits{
		Registrations:     Rate{Burst: 20, Period: time.Hour},
		EndpointCreations: Rate{Burst: 60, Period: time.Hour},
		Events:            Rate{Burst: 120, Period: time.Hour},
		Subscriptions:     50,
	}
}

// Config configures a relay.
type Config struct {
	// DatabaseURL is the URL of a PostgreSQL database that only the relay uses.
	// The relay processes use LISTEN and NOTIFY, so it must not name a pooler in
	// transaction mode.
	DatabaseURL string
	// Logger receives the structured events. The default discards them.
	Logger *slog.Logger
	// TrustedProxies are the networks of the reverse proxies whose
	// X-Forwarded-For header names the source address. Without them, the source
	// address is the peer of the connection.
	TrustedProxies []netip.Prefix
	// APNs sends to iOS devices and FCM to Android devices. The relay drops the
	// pushes of a platform without a configuration.
	APNs *APNsConfig
	FCM  *FCMConfig
	// Limits defaults to DefaultLimits.
	Limits *Limits

	// now replaces the clock in tests.
	now func() time.Time
	// keepalive, streamTime and writeTime replace the times of a stream in tests.
	keepalive  time.Duration
	streamTime time.Duration
	writeTime  time.Duration
}
