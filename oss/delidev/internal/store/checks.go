// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

const (
	// checkGap is the shortest time between two check requests of one device.
	checkGap   = time.Hour
	checkBatch = 100
)

// checkIntervals has the services that support check requests.
var checkIntervals = map[delidevv1.Service]time.Duration{
	delidevv1.Service_SERVICE_SEARCH_CONSOLE: 24 * time.Hour,
	delidevv1.Service_SERVICE_SUPABASE:       time.Hour,
}

// CheckInterval returns how often the relay requests a check of a service. It is
// 0 for a service without check requests.
func CheckInterval(service delidevv1.Service) time.Duration { return checkIntervals[service] }

// firstCheck returns when the first check request of a new subscription is due.
// The app reads the service itself when the user adds the connection.
func (s *Store) firstCheck(e Endpoint) *time.Time {
	if e.Source != delidevv1.EventSource_EVENT_SOURCE_CHECK_REQUEST {
		return nil
	}
	at := s.now().Add(checkIntervals[e.Service])
	return &at
}

// Check is a check request for one device.
type Check struct {
	Device        Device
	ConnectionIDs []string
}

// ClaimChecks returns the due check requests, combined for each device, and
// schedules the next ones. Several relay processes can call it at the same time:
// only one of them gets each request. It returns at most checkBatch devices, so
// call it until it returns none.
func (s *Store) ClaimChecks(ctx context.Context) ([]Check, error) {
	var checks []Check
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		now := s.now()
		rows, err := tx.Query(ctx, `SELECT id::text, platform, COALESCE(push_token, '') FROM devices d
			WHERE (last_check_at IS NULL OR last_check_at <= $2)
				AND EXISTS (SELECT 1 FROM subscriptions WHERE device_id = d.id AND next_check_at <= $1)
			ORDER BY id LIMIT $3 FOR UPDATE SKIP LOCKED`, now, now.Add(-checkGap), checkBatch)
		if err != nil {
			return err
		}
		devices, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Device])
		if err != nil || len(devices) == 0 {
			return err
		}
		ids := make([]string, len(devices))
		byID := make(map[string]int, len(devices))
		checks = make([]Check, len(devices))
		for i, d := range devices {
			ids[i], byID[d.ID], checks[i].Device = d.ID, i, d
		}
		services := make([]int16, 0, len(checkIntervals))
		seconds := make([]float64, 0, len(checkIntervals))
		for service, interval := range checkIntervals {
			services, seconds = append(services, int16(service)), append(seconds, interval.Seconds())
		}
		// The next time keeps the phase of the schedule, also after a time without
		// a running relay.
		rows, err = tx.Query(ctx, `UPDATE subscriptions s
			SET next_check_at = s.next_check_at + make_interval(secs => i.seconds * (floor(extract(epoch FROM $1::timestamptz - s.next_check_at) / i.seconds) + 1))
			FROM endpoints e JOIN unnest($3::smallint[], $4::float8[]) AS i (service, seconds) ON i.service = e.service
			WHERE e.id = s.endpoint_id AND s.device_id = ANY($2::uuid[]) AND s.next_check_at <= $1
			RETURNING s.device_id::text, e.connection_id::text`, now, ids, services, seconds)
		if err != nil {
			return err
		}
		var device, connection string
		seen := map[[2]string]bool{}
		if _, err := pgx.ForEachRow(rows, []any{&device, &connection}, func() error {
			if key := [2]string{device, connection}; !seen[key] {
				seen[key] = true
				check := &checks[byID[device]]
				check.ConnectionIDs = append(check.ConnectionIDs, connection)
			}
			return nil
		}); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE devices SET last_check_at = $2 WHERE id = ANY($1::uuid[])", ids, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return checks, nil
}
