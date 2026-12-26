// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/oss-servers/delidev/internal/push"
	"github.com/delinoio/mono/oss-servers/delidev/internal/store"
	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

const (
	// checkInterval is how often the relay looks for due check requests.
	checkInterval = time.Minute
	// checkLifetime ends when the next check request can follow.
	checkLifetime = time.Hour
	checkCollapse = "check"
)

// checkMessage makes the push of a check request. It has no title, so it starts
// the app in the background.
func checkMessage(check *delidevv1.CheckRequest, now time.Time) push.Message {
	return push.Message{Collapse: checkCollapse, Expires: now.Add(checkLifetime), Data: map[string]string{
		"kind": string(pushCheck), "check_id": check.GetCheckId(), "connection_ids": strings.Join(check.GetConnectionIds(), ","),
	}}
}

// requestChecks sends the due check requests.
func (r *Relay) requestChecks(ctx context.Context) {
	for ctx.Err() == nil {
		checks, err := r.store.ClaimChecks(ctx)
		if err != nil {
			if ctx.Err() == nil {
				r.log.LogAttrs(ctx, slog.LevelError, "relay_check_failed", errorAttr(err))
			}
			return
		}
		if len(checks) == 0 {
			return
		}
		for _, c := range checks {
			r.requestCheck(ctx, c)
		}
	}
}

func (r *Relay) requestCheck(ctx context.Context, c store.Check) {
	id, err := uuidv7.NewString()
	if err != nil {
		r.log.LogAttrs(ctx, slog.LevelError, "relay_check_failed", errorAttr(err))
		return
	}
	check := &delidevv1.CheckRequest{CheckId: id, ConnectionIds: c.ConnectionIDs}
	r.log.LogAttrs(ctx, slog.LevelInfo, "relay_check_requested", slog.String("device_id", c.Device.ID), slog.String("message_id", id), slog.Int("connections", len(c.ConnectionIDs)))
	if isDesktop(c.Device.Platform) {
		r.bus.send([]string{c.Device.ID}, id, &delidevv1.WatchEventsResponse{Message: &delidevv1.WatchEventsResponse_CheckRequest{CheckRequest: check}})
		return
	}
	r.push(ctx, c.Device, id, checkMessage(check, r.now()))
}
