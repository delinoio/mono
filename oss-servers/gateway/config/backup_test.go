// SPDX-License-Identifier: Apache-2.0

package config

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

func TestUsageRequiresRecordIDs(t *testing.T) {
	t.Parallel()
	s := Snapshot{Workspace: "w", Config: json.RawMessage(`{}`), Usage: json.RawMessage(`[]`)}
	if _, err := Backup(make([]byte, 32), s); err != ErrBackup {
		t.Fatal("accepted a usage array", err)
	}
	if _, err := mergeUsage(json.RawMessage(`{}`), s.Usage); err != ErrBackup {
		t.Fatal("accepted a live usage array", err)
	}
	s.Usage = nil
	if _, err := Backup(make([]byte, 32), s); err != ErrBackup {
		t.Fatal("accepted missing usage", err)
	}
}

func TestRestoreNeverReactivatesCredentials(t *testing.T) {
	t.Parallel()
	key := make([]byte, 32)
	rand.Read(key)
	snapshot := Snapshot{
		Workspace: "team", Config: json.RawMessage(`{"alias":"private-model-name"}`),
		Grants:       json.RawMessage(`["former-member"]`),
		Usage:        json.RawMessage(`{"paid":42,"unsettled":0}`),
		ProviderKeys: map[string][]byte{"revoked-later": {1}, "retired": {2}}, Revoked: []string{"revoked-earlier"},
	}
	archive, err := Backup(key, snapshot)
	if err != nil || bytes.Contains(archive, []byte("private-model-name")) {
		t.Fatal("backup", err)
	}
	second, _ := Backup(key, snapshot)
	if bytes.Equal(archive, second) {
		t.Fatal("identical ciphertexts")
	}
	validate := func(Snapshot) error { return nil }
	current := Snapshot{Workspace: "team", Config: json.RawMessage(`{}`), Grants: json.RawMessage(`[]`), Usage: json.RawMessage(`{"unsettled":100}`), ProviderKeys: map[string][]byte{"active": {3}, "revoked-earlier": {4}}, Revoked: []string{"revoked-later"}}
	original, _ := json.Marshal(current)
	preview, result, err := Restore(key, archive, "team", current, "", validate)
	if err != nil || result != nil || len(preview.Changes) == 0 {
		t.Fatal("preview", err)
	}
	_, result, err = Restore(key, archive, "team", current, preview.Confirmation, validate)
	if err != nil || result == nil {
		t.Fatal(err)
	}
	if len(result.ProviderKeys) != 1 || result.ProviderKeys["active"][0] != 3 || !slices.Equal(result.Revoked, []string{"retired", "revoked-earlier", "revoked-later"}) {
		t.Fatal("credential state regression")
	}
	if string(result.Usage) != `{"paid":42,"unsettled":100}` || string(result.Grants) != "[]" {
		t.Fatal("usage or grant regression")
	}
	result.ProviderKeys["active"][0] = 42
	after, _ := json.Marshal(current)
	if !bytes.Equal(original, after) {
		t.Fatal("destination mutated")
	}
	preview, _, err = Restore(key, archive, "team", Snapshot{}, "", validate)
	if err != nil {
		t.Fatal(err)
	}
	_, result, err = Restore(key, archive, "team", Snapshot{}, preview.Confirmation, validate)
	if err != nil || len(result.ProviderKeys) != 0 || !slices.Contains(result.Revoked, "revoked-later") {
		t.Fatal("fresh restore enabled credentials", err)
	}
	if _, result, err = Restore(key, archive, "team", current, preview.Confirmation, validate); !errors.Is(err, ErrConfirmation) || result != nil {
		t.Fatal("stale preview")
	}
	if _, result, err = Restore(key, archive, "team", current, "", func(Snapshot) error { return errors.New("private") }); err != ErrBackup || result != nil {
		t.Fatal("validator rejection", err)
	}
	if _, result, err = Restore(key, archive, "other", Snapshot{}, "", validate); err != ErrBackup || result != nil {
		t.Fatal("wrong workspace")
	}
	if _, result, err = Restore(make([]byte, 32), archive, "team", current, "", validate); err != ErrBackup || result != nil {
		t.Fatal("wrong key")
	}
	for _, index := range []int{0, len(header), len(archive) - 1} {
		modified := bytes.Clone(archive)
		modified[index] ^= 1
		if _, result, err = Restore(key, modified, "team", current, "", validate); err != ErrBackup || result != nil {
			t.Fatal("corruption", index)
		}
	}
	snapshot.Config = json.RawMessage(`{"password":"secret"}`)
	if _, err = Backup(key, snapshot); err != ErrBackup {
		t.Fatal("accepted inline secret")
	}
	snapshot.Config = json.RawMessage(`{"Aliases":{"token":{"Name":"token"}},"Policy":{"Guard":{"Rules":[{"ID":"r","Pattern":"https?://\\S+"}]}}}`)
	snapshot.Grants = json.RawMessage(`{"Workspace":{"Name":"https://example.com/?team=a"},"Versions":{"token":"v","api-key":"w"},"Accounts":{"token":{}}}`)
	if _, err = Backup(key, snapshot); err != nil {
		t.Fatal("rejected names and patterns", err)
	}
	snapshot.Grants = json.RawMessage(`{"Versions":{"token":{"password":"secret"}}}`)
	if _, err = Backup(key, snapshot); err != ErrBackup {
		t.Fatal("accepted inline secret in grants")
	}
}

func TestSecretDetectorIgnoresUsageLabels(t *testing.T) {
	t.Parallel()
	key := make([]byte, 32)
	rand.Read(key)
	validate := func(Snapshot) error { return nil }
	const labels = `{"r":{"Customer":"https://c.example.com/?id=1","Tags":{"token":"x","page":"https://u:p@example.com/?a=1#b"}}}`
	snapshot := Snapshot{Workspace: "team", Config: json.RawMessage(`{}`), Usage: json.RawMessage(labels)}
	archive, err := Backup(key, snapshot)
	if err != nil {
		t.Fatal("rejected usage labels", err)
	}
	// Both the archived records and the records merged with live usage must pass.
	current := Snapshot{Workspace: "team", Config: json.RawMessage(`{}`), Usage: json.RawMessage(`{"live":{"Tags":{"password":"x"}}}`)}
	preview, _, err := Restore(key, archive, "team", current, "", validate)
	if err != nil {
		t.Fatal("preview", err)
	}
	if _, result, err := Restore(key, archive, "team", current, preview.Confirmation, validate); err != nil || result == nil {
		t.Fatal("restore", err)
	}
	// Configuration and grants still reject inline secrets.
	for _, secret := range []string{`{"token":"x"}`, `{"url":"https://example.com/?key=x"}`} {
		rejected := snapshot
		rejected.Config = json.RawMessage(secret)
		if _, err := Backup(key, rejected); err != ErrBackup {
			t.Fatal("accepted inline secret in configuration", secret)
		}
		rejected = snapshot
		rejected.Grants = json.RawMessage(secret)
		if _, err := Backup(key, rejected); err != ErrBackup {
			t.Fatal("accepted inline secret in grants", secret)
		}
	}
	snapshot.Usage = json.RawMessage(`{`)
	if _, err := Backup(key, snapshot); err != ErrBackup {
		t.Fatal("accepted malformed usage")
	}
}
