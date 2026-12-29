// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
)

const (
	invalidHybridDocument    hybrid.Rejection = "invalid_document"
	missingHybridWorkspace   hybrid.Rejection = "missing_workspace"
	unknownHybridWorkspace   hybrid.Rejection = "unknown_workspace"
	missingHybridSettings    hybrid.Rejection = "missing_workspace_settings"
	invalidHybridSettings    hybrid.Rejection = "invalid_workspace_settings"
	hybridProviderRegistry   hybrid.Rejection = "provider_registry"
	hybridSettingsEncoding   hybrid.Rejection = "settings_encoding"
	hybridLogDigestPrefixLen                  = 6
)

type hybridPolicyUpdate struct {
	reason                            hybrid.Rejection
	workspaceID, workspaceFingerprint string
	workspaceIDs                      []string
	digestPrefix                      string
}

func (g *gateway) fetchPolicy(ctx context.Context) error {
	rev, fetchErr := g.cloud.Fetch(ctx)
	var result error
	var update hybridPolicyUpdate
	err := g.db.Update(ctx, func(s *state) error {
		now := time.Now().UTC()
		if fetchErr != nil {
			s.Hybrid.Failed(now)
			result = fetchErr
		} else {
			update, result = applyPolicy(s, rev, now)
		}
		// Commit failure metadata while preserving the last good revision.
		return nil
	})
	if update.reason != "" {
		attrs := []slog.Attr{slog.String("installation_id", rev.InstallationID), slog.String("reason", string(update.reason))}
		if update.workspaceID != "" {
			attrs = append(attrs, slog.String("workspace_id", update.workspaceID))
		}
		if update.workspaceFingerprint != "" {
			attrs = append(attrs, slog.String("workspace_fingerprint", update.workspaceFingerprint))
		}
		slog.LogAttrs(ctx, slog.LevelWarn, "hybrid policy rejected", attrs...)
	}
	if err != nil {
		return err
	}
	if len(update.workspaceIDs) > 0 {
		slog.InfoContext(ctx, "hybrid policy applied", "installation_id", rev.InstallationID, "version", rev.Version,
			"digest_prefix", update.digestPrefix, "workspace_ids", update.workspaceIDs)
	}
	return result
}

func applyPolicy(s *state, rev hybrid.Revision, now time.Time) (hybridPolicyUpdate, error) {
	var update hybridPolicyUpdate
	reject := func(reason hybrid.Rejection, workspaceID string) error {
		update.reason = reason
		update.workspaceID = workspaceID
		return errInvalid
	}
	reason, err := s.Hybrid.ApplyWithReason(rev, now, func(raw []byte) error {
		var changes map[string]*settings
		if decode(raw, &changes) != nil || len(changes) == 0 {
			return reject(invalidHybridDocument, "")
		}
		// Lease validity is installation-wide. A partial update must never
		// renew a stale route in a workspace omitted by the peer.
		for ws, sp := range s.Spaces {
			if changes[ws] == nil && (len(sp.Config.Aliases) > 0 || len(sp.Config.Providers) > 0) {
				return reject(missingHybridWorkspace, ws)
			}
		}
		for ws, cfg := range changes {
			sp := s.Spaces[ws]
			switch {
			case sp == nil:
				// Only registered workspace IDs can be logged verbatim.
				digest := sha256.Sum256([]byte(ws))
				update.workspaceFingerprint = hex.EncodeToString(digest[:hybridLogDigestPrefixLen])
				return reject(unknownHybridWorkspace, "")
			case cfg == nil:
				return reject(missingHybridSettings, ws)
			case validateSettings(*cfg, sp, ws) != nil:
				return reject(invalidHybridSettings, ws)
			}
			// The customer, not Cloud, determines which endpoints may receive
			// local credentials. Cloud selects routes within this registry.
			if len(cfg.Providers) == 0 && len(sp.Config.Providers) == 0 {
				cfg.Providers = sp.Config.Providers
			}
			if !reflect.DeepEqual(cfg.Providers, sp.Config.Providers) {
				return reject(hybridProviderRegistry, ws)
			}
			// Compare the stored representation. JSON omits empty optional
			// collections and keeps the distinction between null and empty access lists.
			before, err := json.Marshal(sp.Config)
			if err != nil {
				return reject(hybridSettingsEncoding, ws)
			}
			after, err := json.Marshal(cfg)
			if err != nil {
				return reject(hybridSettingsEncoding, ws)
			}
			if bytes.Equal(before, after) {
				delete(changes, ws)
			}
		}
		update.workspaceIDs = slices.Sorted(maps.Keys(changes))
		for _, ws := range update.workspaceIDs {
			s.commitSettings(ws, s.Spaces[ws].Config, *changes[ws])
		}
		return nil
	})
	if reason != "" {
		update.reason = reason
	}
	if len(update.workspaceIDs) > 0 {
		update.digestPrefix = hex.EncodeToString(s.Hybrid.Digest[:hybridLogDigestPrefixLen])
	}
	return update, err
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
