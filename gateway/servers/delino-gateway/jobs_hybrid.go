// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"reflect"
	"time"

	"github.com/delinoio/delino-gateway/servers/delino-gateway/hybrid"
)

func (g *gateway) fetchPolicy(ctx context.Context) error {
	rev, fetchErr := g.cloud.Fetch(ctx)
	var result error
	err := g.db.Update(ctx, func(s *state) error {
		now := time.Now().UTC()
		if fetchErr != nil {
			s.Hybrid.Failed(now)
			result = fetchErr
		} else {
			result = applyPolicy(s, rev, now)
		}
		// Commit failure metadata while preserving the last good revision.
		return nil
	})
	if err != nil {
		return err
	}
	return result
}

func applyPolicy(s *state, rev hybrid.Revision, now time.Time) error {
	return s.Hybrid.Apply(rev, now, func(raw []byte) error {
		var changes map[string]*settings
		if decode(raw, &changes) != nil || len(changes) == 0 {
			return errInvalid
		}
		// Lease validity is installation-wide. A partial update must never
		// renew a stale route in a workspace omitted by the peer.
		for ws, sp := range s.Spaces {
			if changes[ws] == nil && (len(sp.Config.Aliases) > 0 || len(sp.Config.Providers) > 0) {
				return errInvalid
			}
		}
		for ws, cfg := range changes {
			sp := s.Spaces[ws]
			if sp == nil || cfg == nil || validateSettings(*cfg, sp, ws) != nil {
				return errInvalid
			}
			// The customer, not Cloud, determines which endpoints may receive
			// local credentials. Cloud selects routes within this registry.
			if !reflect.DeepEqual(cfg.Providers, sp.Config.Providers) {
				return errInvalid
			}
		}
		for ws, cfg := range changes {
			sp := s.Spaces[ws]
			if reflect.DeepEqual(sp.Config, *cfg) {
				continue
			}
			sp.Config = *cfg
			sp.Epoch++
			s.Privacy.Invalidate(ws)
		}
		return nil
	})
}
