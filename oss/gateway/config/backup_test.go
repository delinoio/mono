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

func TestRestoreNeverReactivatesCredentials(t *testing.T) {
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
	if _, result, err = Restore(key, archive, "team", current, preview.Confirmation, validate); err != ErrConfirmation || result != nil {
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
