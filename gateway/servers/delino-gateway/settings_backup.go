// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"slices"

	"github.com/delinoio/delino-gateway/servers/delino-gateway/config"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/identity"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/metering"
)

// The archive describes the grants at capture time. A restore never overrides
// the destination's live authorization records with these historical grants.
type workspaceGrants struct {
	Workspace identity.Workspace
	Bindings  []identity.Binding
	Versions  map[string]string
}

func snapshotSettings(s *state, ws string) (config.Snapshot, error) {
	sp := s.space(ws)
	current := config.Snapshot{Workspace: ws, ProviderKeys: map[string][]byte{}}
	grants := workspaceGrants{Workspace: s.Identity.Workspaces[ws], Versions: map[string]string{}}
	team := grants.Workspace.Team
	for _, user := range slices.Sorted(maps.Keys(s.Identity.Bindings)) {
		for _, scope := range []string{team, s.Identity.Teams[team].Organization} {
			if role := s.Identity.Bindings[user][scope]; role != "" {
				grants.Bindings = append(grants.Bindings, identity.Binding{User: user, Scope: scope, Role: role})
			}
		}
	}
	for name, c := range sp.Credentials {
		grants.Versions[name] = c.Revision
		current.ProviderKeys[c.Revision] = c.Value.Ciphertext
	}
	var err error
	current.Grants, err = json.Marshal(grants)
	if err != nil {
		return current, err
	}
	current.Config, err = json.Marshal(sp.Config)
	if err != nil {
		return current, err
	}
	usage := s.Usage.Records[ws]
	if usage == nil {
		usage = map[string]metering.Record{}
	}
	current.Usage, err = json.Marshal(usage)
	return current, err
}

func restoreSettings(s *state, ws, action string, raw json.RawMessage) (any, error) {
	var in struct {
		Password, Confirmation, SourceWorkspace string
		Archive                                 []byte
	}
	if decode(raw, &in) != nil || len(in.Password) < 12 || len(in.Password) > 1024 {
		return nil, errInvalid
	}
	live, err := snapshotSettings(s, ws)
	if err != nil {
		return nil, config.ErrBackup
	}
	const saltSize = 16
	salt := make([]byte, saltSize)
	if action == "backup.create" {
		rand.Read(salt)
	} else {
		if len(in.Archive) <= saltSize {
			return nil, config.ErrBackup
		}
		salt = in.Archive[:saltSize]
	}
	key, err := pbkdf2.Key(sha256.New, in.Password, salt, 600000, 32)
	if err != nil {
		return nil, config.ErrBackup
	}
	if action == "backup.create" {
		payload, err := config.Backup(key, live)
		if err != nil {
			return nil, err
		}
		return map[string][]byte{"Archive": append(salt, payload...)}, nil
	}
	source := ws
	if in.SourceWorkspace != "" {
		source = in.SourceWorkspace
	}
	sp := s.space(ws)
	// A different installation can import into an explicitly selected, empty
	// workspace. Never transplant old principal IDs as authority at the destination.
	if source != ws && (sp.Epoch != 0 || len(sp.Credentials) > 0 || len(s.Usage.Records[ws]) > 0 || len(sp.Config.Providers) > 0 || len(sp.Config.Aliases) > 0) {
		return nil, errInvalid
	}
	live.Workspace = source
	live.Grants = nil // Inspect archived version bindings without installing them.
	var cfg settings
	var records map[string]metering.Record
	check := func(snapshot config.Snapshot) error {
		var grants workspaceGrants
		if decode(snapshot.Config, &cfg) != nil || decode(snapshot.Grants, &grants) != nil || decode(snapshot.Usage, &records) != nil {
			return config.ErrBackup
		}
		for name, revision := range grants.Versions {
			if _, active := snapshot.ProviderKeys[revision]; !active || sp.Credentials[name].Revision != revision {
				revokeRoutes(&cfg, name)
			}
		}
		for id, r := range records {
			if r.Workspace != source || r.ID != id {
				return config.ErrBackup
			}
			r.Workspace = ws
			records[id] = r
		}
		return validateSettings(cfg, sp, ws)
	}
	preview, next, err := config.Restore(key, in.Archive[saltSize:], source, live, in.Confirmation, check)
	if err != nil || next == nil {
		return preview, err
	}
	// Commit after integrity, compatibility and confirmation checks. Never
	// replace active reservations, sessions, credentials or idempotency records.
	if s.Usage.Records == nil {
		s.Usage.Records = map[string]map[string]metering.Record{}
	}
	s.Usage.Records[ws] = records
	sp.Config = cfg
	sp.Epoch++
	s.Privacy.Invalidate(ws)
	return preview, nil
}
