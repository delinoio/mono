// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/config"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

// The archive describes the grants at capture time. A restore never overrides
// the destination's live authorization records with these historical grants.
type workspaceGrants struct {
	Workspace identity.Workspace
	Bindings  []identity.Binding
	Versions  map[string]string
	Accounts  map[string]*ledger.Account
	Pending   bool
}

func snapshotSettings(s *state, ws string) (config.Snapshot, error) {
	sp := s.space(ws)
	current := config.Snapshot{Workspace: ws, ProviderKeys: map[string][]byte{}}
	grants := workspaceGrants{Workspace: s.Identity.Workspaces[ws], Versions: map[string]string{}}
	grants.Accounts = map[string]*ledger.Account{}
	for id, account := range s.Ledger.Accounts {
		if suffix, ok := strings.CutPrefix(id, ws+"/"); ok {
			grants.Accounts[suffix] = account
		}
	}
	for _, hold := range s.Ledger.Active {
		if hold.Workspace == ws {
			grants.Pending = true
			break
		}
	}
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

// An explicit mapping is a new grant under the destination owner's authority.
// Only a team with one fresh workspace can receive grants from a backup.
type grantMapping struct {
	SourceUser, SourceScope, User string
	Role                          identity.Role
}

func restoreGrants(s *state, actor, ws string, grants workspaceGrants, mappings []grantMapping, now time.Time) (identity.State, []audit, error) {
	dst := s.Identity
	if len(mappings) == 0 {
		return dst, nil, nil
	}
	team := dst.Workspaces[ws].Team
	for id, w := range dst.Workspaces {
		if w.Team == team && id != ws {
			return identity.State{}, nil, errDenied
		}
	}
	for _, k := range s.Keys.Keys {
		if k.Workspace == ws {
			return identity.State{}, nil, errDenied
		}
	}
	// Validate against an isolated copy. The identity service enforces delegation
	// and the caller installs the new bindings only after preview confirmation.
	dst.Bindings = maps.Clone(dst.Bindings)
	var log []audit
	for _, m := range mappings {
		binding := identity.Binding{User: m.SourceUser, Scope: m.SourceScope, Role: m.Role}
		if !slices.Contains(grants.Bindings, binding) || dst.Authorize(m.User, ws, identity.View) || m.User == "" || m.SourceUser == "" || m.SourceScope == "" {
			return identity.State{}, nil, errDenied
		}
		dst.Bindings[m.User] = maps.Clone(dst.Bindings[m.User])
		if _, err := dst.BindForRestore(actor, m.User, team, m.Role); err != nil {
			return identity.State{}, nil, err
		}
		log = append(log, audit{ID: newID(), Workspace: ws, At: now, Actor: actor, Action: "role.bind", Target: m.User, Outcome: "success"})
	}
	return dst, log, nil
}

func transferredAccounts(source, ws string, grants workspaceGrants) (map[string]*ledger.Account, error) {
	// Active holds need the source request and idempotency state for settlement.
	// A portable workspace archive cannot transfer that execution state.
	if grants.Pending || grants.Accounts == nil {
		return nil, config.ErrBackup
	}
	out := map[string]*ledger.Account{}
	for scope, a := range grants.Accounts {
		if a == nil || a.Running != 0 || a.PendingTokens != 0 || a.Reserved != 0 || min(a.Requests, a.Used, a.Tokens) < 0 || a.Windows == nil || a.Rates == nil {
			return nil, config.ErrBackup
		}
		for _, b := range a.Windows {
			if b.Pending != 0 || b.Reserved != 0 || b.Used < 0 {
				return nil, config.ErrBackup
			}
		}
		if scope == "workspace/"+source {
			scope = "workspace/" + ws
		} else if strings.HasPrefix(scope, "workspace/") {
			return nil, config.ErrBackup
		}
		out[ws+"/"+scope] = a
	}
	return out, nil
}

type backupInput struct {
	Password, Confirmation, SourceWorkspace string
	Archive                                 []byte
	GrantMappings                           []grantMapping
}

// saltSize is the length of the random salt that starts every archive.
const saltSize = 16

// archiveKey is the key of one backup.create or backup.restore call. Its
// derivation is slow, so it happens outside the installation lock.
type archiveKey struct {
	password  string
	salt, key []byte
	err       error
}

// prepareArchiveKey takes the salt of a restore from its archive and draws a
// new one for a backup. It returns nil when restoreSettings refuses the input,
// and that call then reports the reason.
func prepareArchiveKey(action string, raw json.RawMessage) *archiveKey {
	var in backupInput
	if decode(raw, &in) != nil || !validArchivePassword(in.Password) {
		return nil
	}
	if action == "backup.create" {
		salt := make([]byte, saltSize)
		rand.Read(salt)
		return &archiveKey{password: in.Password, salt: salt}
	}
	if len(in.Archive) <= saltSize {
		return nil
	}
	return &archiveKey{password: in.Password, salt: in.Archive[:saltSize]}
}

func validArchivePassword(password string) bool {
	return len(password) >= 12 && len(password) <= 1024
}

func (k *archiveKey) derive() {
	k.key, k.err = pbkdf2.Key(sha256.New, k.password, k.salt, 600000, 32)
}

var errOccupied = invalid("/SourceWorkspace", "Only an empty workspace accepts an archive of a different workspace.", "Create a workspace with workspace.create, and restore into it before you configure it.")

// restoreSettings runs backup.create and backup.restore with the key that
// prepareArchiveKey and derive made from the same input.
func restoreSettings(s *state, actor, ws, action string, raw json.RawMessage, derived *archiveKey, now time.Time) (any, error) {
	var in backupInput
	if err := decode(raw, &in); err != nil {
		return nil, err
	}
	if !validArchivePassword(in.Password) {
		return nil, invalid("/Password", "The archive password must have 12 to 1024 bytes.", "")
	}
	live, err := snapshotSettings(s, ws)
	if err != nil {
		return nil, config.ErrBackup
	}
	if action == "backup.create" {
		if len(in.GrantMappings) > 0 {
			return nil, invalid("/GrantMappings", "Only backup.restore accepts grant mappings.", "")
		}
	} else if len(in.Archive) <= saltSize {
		return nil, config.ErrBackup
	}
	if derived == nil || derived.err != nil {
		return nil, config.ErrBackup
	}
	key := derived.key
	if action == "backup.create" {
		payload, err := config.Backup(key, live)
		if err != nil {
			return nil, err
		}
		archive := append(slices.Clone(derived.salt), payload...)
		if base64.StdEncoding.EncodedLen(len(archive)) > archiveTextLimit {
			return nil, schema.New(errArchiveTooLarge, "", "The archive is larger than "+mebibytes(archiveTextLimit)+" of Base64 text, the most that fits the "+mebibytes(restoreReadLimit)+" response limit of backup.create and request limit of backup.restore.", "Back up the PostgreSQL database of the installation instead.")
		}
		return map[string][]byte{"Archive": archive}, nil
	}
	source := ws
	if in.SourceWorkspace != "" {
		source = in.SourceWorkspace
	}
	sp := s.space(ws)
	// A different installation can import into an explicitly selected, empty
	// workspace. Never transplant old principal IDs as authority at the destination.
	if source != ws && (sp.Epoch != 0 || len(sp.Credentials) > 0 || len(s.Usage.Records[ws]) > 0 || len(sp.Config.Providers) > 0 || len(sp.Config.Aliases) > 0) {
		return nil, errOccupied
	}
	if source == ws && len(in.GrantMappings) > 0 {
		return nil, invalid("/GrantMappings", "Grant mappings need the SourceWorkspace of a different workspace.", "")
	}
	if source != ws {
		for id := range s.Ledger.Accounts {
			if strings.HasPrefix(id, ws+"/") {
				return nil, errOccupied
			}
		}
	}
	destination := live.Grants
	live.Workspace = source
	live.Grants = nil // Inspect archived version bindings without installing them.
	var cfg settings
	var records map[string]metering.Record
	var accounts map[string]*ledger.Account
	var directory identity.State
	var entries []audit
	check := func(snapshot config.Snapshot) error {
		var grants workspaceGrants
		if decode(snapshot.Config, &cfg) != nil || decode(snapshot.Grants, &grants) != nil || decode(snapshot.Usage, &records) != nil {
			return config.ErrBackup
		}
		if source != ws {
			accounts, err = transferredAccounts(source, ws, grants)
			if err != nil {
				return err
			}
		}
		directory, entries, err = restoreGrants(s, actor, ws, grants, in.GrantMappings, now)
		if err != nil {
			return err
		}
		for name, revision := range grants.Versions {
			if _, active := snapshot.ProviderKeys[revision]; !active || sp.Credentials[name].Revision != revision {
				revokeRoutes(&cfg, name)
			}
		}
		if source != ws {
			s.dropStrangePools(&cfg, ws)
		} else {
			keepForeignPools(sp.Config, &cfg, s.Identity.Person(actor))
		}
		for id, r := range records {
			if r.Workspace != source || r.ID != id || source != ws && r.Basis == metering.Unknown {
				return config.ErrBackup
			}
			r.Workspace = ws
			records[id] = r
		}
		return validateSettings(cfg, sp, ws)
	}
	preview, next, err := config.Restore(key, in.Archive[saltSize:], source, live, in.Confirmation, check, ws, actor, destination, in.GrantMappings)
	if err == nil {
		preview.Changes = slices.DeleteFunc(preview.Changes, func(c config.Change) bool { return c.Path == "/Grants" })
		if len(accounts) > 0 {
			preview.Changes = append(preview.Changes, config.Change{Path: "/Balances", Operation: config.Add})
		}
		for _, m := range in.GrantMappings {
			preview.Changes = append(preview.Changes, config.Change{Path: "/Grants/" + m.User + "/" + string(m.Role), Operation: config.Add})
		}
	}
	if err != nil || next == nil {
		return preview, err
	}
	// Commit after integrity, compatibility and confirmation checks. Never
	// replace active reservations, sessions, credentials or idempotency records.
	if s.Usage.Records == nil {
		s.Usage.Records = map[string]map[string]metering.Record{}
	}
	s.Usage.Records[ws] = records
	if len(accounts) > 0 {
		if s.Ledger.Accounts == nil {
			s.Ledger.Accounts = map[string]*ledger.Account{}
		}
		maps.Copy(s.Ledger.Accounts, accounts)
	}
	s.Identity.Bindings = directory.Bindings
	s.Audit = append(s.Audit, entries...)
	sp.Config = cfg
	sp.Epoch++
	s.Privacy.Invalidate(ws)
	return preview, nil
}
