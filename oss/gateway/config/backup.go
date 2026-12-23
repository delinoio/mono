// SPDX-License-Identifier: Apache-2.0

package config

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"slices"
)

// Snapshot deliberately has no authentication/session or virtual key store.
// Grants refer to identities, not authentication material. ProviderKeys maps
// immutable credential version IDs to locally sealed ciphertext only.
// Usage should be an object of immutable records keyed by request ID.
type Snapshot struct {
	Workspace             string
	Config, Grants, Usage json.RawMessage
	ProviderKeys          map[string][]byte
	Revoked               []string
}

var ErrBackup = errors.New("invalid or incompatible backup")

const header = "delino-gateway/backup/v1\n"

func backupCipher(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, ErrBackup
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrBackup
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func validSnapshot(s Snapshot) bool {
	doc, err := object(s.Config)
	if s.Workspace == "" || err != nil || !safeConfig(doc) {
		return false
	}
	if len(s.Grants) > 0 {
		var value any
		if json.Unmarshal(s.Grants, &value) != nil || !safeGrants(value) {
			return false
		}
	}
	// Usage records are not configuration. Their tags, customer and run values
	// are caller labels that inference accepts as sent, such as a page URL with
	// a query or a tag named "token". The inline secret detector would make the
	// whole workspace impossible to archive for them.
	if len(s.Usage) > 0 && !json.Valid(s.Usage) {
		return false
	}
	for id, sealed := range s.ProviderKeys {
		if id == "" || len(sealed) == 0 {
			return false
		}
	}
	return true
}

// safeGrants looks for inline credentials in archived grants. Credential names
// key Versions and account scopes key Accounts, and neither is a field name.
// Grants hold no URL, so workspace names and identity IDs are only text.
func safeGrants(value any) bool {
	return safeFields(value, func(field string, value any) bool {
		switch {
		case isField(field, "Versions", "Accounts"):
			return safeEntries(value, safeText)
		case isField(field, "Workspace", "Bindings"):
			return safeText(value)
		}
		return safeDocument(value)
	})
}

// Backup requires an independently managed 256-bit backup key. The format
// version is authenticated together with the encrypted workspace payload.
func Backup(key []byte, snapshot Snapshot) ([]byte, error) {
	box, err := backupCipher(key)
	if err != nil || !validSnapshot(snapshot) {
		return nil, ErrBackup
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return nil, ErrBackup
	}
	return box.Seal([]byte(header), nil, payload, []byte(header)), nil
}

// Restore returns no installable state until the caller confirms the exact
// preview against the same live workspace and revalidates the resulting
// snapshot. Commit the returned replacement inside the caller's transaction.
// Never replace active reservations, idempotency or authentication stores.
func Restore(key, archive []byte, workspace string, current Snapshot, confirmation string, validate func(Snapshot) error, context ...any) (Preview, *Snapshot, error) {
	box, err := backupCipher(key)
	if err != nil || !bytes.HasPrefix(archive, []byte(header)) || workspace == "" || validate == nil {
		return Preview{}, nil, ErrBackup
	}
	payload, err := box.Open(nil, nil, archive[len(header):], []byte(header))
	if err != nil {
		return Preview{}, nil, ErrBackup
	}
	var next Snapshot
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if !json.Valid(payload) || dec.Decode(&next) != nil || next.Workspace != workspace || !validSnapshot(next) {
		return Preview{}, nil, ErrBackup
	}
	if current.Workspace != "" && current.Workspace != workspace {
		return Preview{}, nil, ErrBackup
	}
	// A snapshot cannot prove that a credential was never revoked after it
	// was taken. Only the destination has fresh evidence of active versions.
	// On a new installation credentials must be provisioned again.
	next.Revoked = append(next.Revoked, current.Revoked...)
	for id := range next.ProviderKeys {
		if _, live := current.ProviderKeys[id]; !live {
			next.Revoked = append(next.Revoked, id)
		}
	}
	slices.Sort(next.Revoked)
	next.Revoked = slices.Compact(next.Revoked)
	next.ProviderKeys = make(map[string][]byte)
	for id, sealed := range current.ProviderKeys {
		if _, blocked := slices.BinarySearch(next.Revoked, id); !blocked {
			next.ProviderKeys[id] = bytes.Clone(sealed)
		}
	}
	// Existing grants are authoritative. Restoring them from an earlier backup
	// could undo a membership removal. Never reset counters or unresolved costs.
	if len(current.Grants) > 0 {
		next.Grants = bytes.Clone(current.Grants)
	}
	if len(current.Usage) > 0 {
		next.Usage, err = mergeUsage(next.Usage, current.Usage)
		if err != nil {
			return Preview{}, nil, ErrBackup
		}
	}
	if !validSnapshot(next) || validate(next) != nil {
		return Preview{}, nil, ErrBackup
	}
	preview := Preview{Version: 1, Confirmation: digest(workspace, archive, current, context), Changes: []Change{}}
	if preview.Confirmation == "" {
		return Preview{}, nil, ErrBackup
	}
	for _, item := range []struct {
		name          string
		before, after any
	}{
		{"Config", current.Config, next.Config},
		{"Grants", current.Grants, next.Grants},
		{"Usage", current.Usage, next.Usage},
		{"ProviderKeys", current.ProviderKeys, next.ProviderKeys},
		{"Revoked", current.Revoked, next.Revoked},
	} {
		if digest(item.before) != digest(item.after) {
			preview.Changes = append(preview.Changes, Change{"/" + item.name, Replace})
		}
	}
	if confirmation == "" {
		return preview, nil, nil
	}
	if confirmation != preview.Confirmation {
		return Preview{}, nil, ErrConfirmation
	}
	return preview, &next, nil
}

// Only merge immutable, uniquely identified usage records. For aggregate
// counters and legacy arrays the running installation stays authoritative.
func mergeUsage(old, live json.RawMessage) (json.RawMessage, error) {
	backup, err := object(old)
	if err != nil {
		return bytes.Clone(live), nil
	}
	existing, err := object(live)
	if err != nil {
		return bytes.Clone(live), nil
	}
	for k, v := range existing {
		backup[k] = v
	}
	return json.Marshal(backup)
}
