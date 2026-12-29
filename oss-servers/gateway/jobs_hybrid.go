// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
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
			if len(cfg.Providers) == 0 && len(sp.Config.Providers) == 0 {
				cfg.Providers = sp.Config.Providers
			}
			if !reflect.DeepEqual(cfg.Providers, sp.Config.Providers) {
				return errInvalid
			}
			// Compare the stored representation. JSON omits empty optional
			// collections and keeps the distinction between null and empty access lists.
			before, err := json.Marshal(sp.Config)
			if err != nil {
				return err
			}
			after, err := json.Marshal(cfg)
			if err != nil {
				return err
			}
			if bytes.Equal(before, after) {
				delete(changes, ws)
			}
		}
		for ws, cfg := range changes {
			s.commitSettings(ws, s.Spaces[ws].Config, *cfg)
		}
		return nil
	})
}

// ValidateHybridConfiguration checks the policy before publication without
// asking for local secrets. The installation checks the inferred bindings
// against its own credential and provider registries during Apply.
func ValidateHybridConfiguration(raw []byte) error {
	var changes map[string]*settings
	if decode(raw, &changes) != nil || len(changes) == 0 {
		return errInvalid
	}
	for ws, cfg := range changes {
		if cfg == nil || !settingName(ws) {
			return errInvalid
		}
		sp := space{Config: *cfg, Credentials: map[string]credential{}}
		// The document names no provider for the accounts of a pool. Check here
		// that no two people claim one account. The installation checks the owner.
		for _, p := range cfg.Pools {
			for _, m := range p.Members {
				if previous, ok := sp.Credentials[m.Key]; ok && previous.Owner != p.Owner {
					return errInvalid
				}
				sp.Credentials[m.Key] = credential{Owner: p.Owner}
			}
		}
		for _, a := range cfg.Aliases {
			for _, r := range a.Routes {
				if r.Key == "" {
					continue
				}
				// One key can work at several providers of a vendor. Only the
				// installation knows for which of them it registered the key.
				c := sp.Credentials[r.Key]
				if c.Provider == "" {
					c.Provider = r.Provider
				} else if !c.serves(r.Provider) {
					c.Endpoints = append(c.Endpoints, r.Provider)
				}
				sp.Credentials[r.Key] = c
			}
		}
		for _, c := range sp.Credentials {
			// No installation can register one key for two vendors.
			if validEndpoints(*cfg, c) != nil {
				return errInvalid
			}
		}
		if validateSettings(*cfg, &sp, ws) != nil {
			return errInvalid
		}
	}
	return nil
}
