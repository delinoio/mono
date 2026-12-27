// SPDX-License-Identifier: FSL-1.1-ALv2

package secrets

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
)

func rings(t *testing.T) (*Keyring, *Keyring) {
	t.Helper()
	first := "old:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{255}, 32))
	old, err := ParseKeys(first)
	if err != nil {
		t.Fatal(err)
	}
	both, err := ParseKeys("new:" + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{254}, 32)) + ", " + first)
	if err != nil {
		t.Fatal(err)
	}
	return old, both
}
func TestKeyring(t *testing.T) {
	old, both := rings(t)
	b := Binding{"org", "owner", SessionSecret, "entity"}
	s := old.Seal([]byte("value"), b)
	if plain, err := both.Open(s, b); err != nil || string(plain) != "value" {
		t.Fatal(err)
	}
	if both.Seal(nil, b).KeyID != "new" || bytes.Equal(s.Ciphertext, old.Seal([]byte("value"), b).Ciphertext) {
		t.Fatal("wrong primary or nonce")
	}
	for _, wrong := range []Binding{{"x", "owner", SessionSecret, "entity"}, {"org", "x", SessionSecret, "entity"}, {"org", "owner", VendorCredential, "entity"}, {"org", "owner", SessionSecret, "x"}} {
		if _, err := both.Open(s, wrong); err == nil {
			t.Fatal("accepted wrong binding")
		}
	}
	s.Ciphertext[0] ^= 1
	if _, err := both.Open(s, b); err == nil {
		t.Fatal("accepted corrupt ciphertext")
	}
	valid := "a:" + base64.StdEncoding.EncodeToString(make([]byte, 32))
	for _, bad := range []string{"", ",", "bad", "bad:key", valid + "," + valid, "!" + valid, " " + valid} {
		if _, err := ParseKeys(bad); err == nil {
			t.Error("accepted invalid keys")
		}
	}
}
func TestParseKeysNamesInvalidEntry(t *testing.T) {
	// Placeholders that no error text contains by chance.
	const idA, idB = "zqid-alpha", "zqid-bravo"
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	first := idA + ":" + key
	for name, tc := range map[string]struct {
		value, want string
	}{
		"no colon":            {"bad", "entry 1 must have the form <key ID>:<base64 key>"},
		"no colon after":      {first + ",zqid-bravo", "entry 2 must have the form <key ID>:<base64 key>"},
		"duplicate":           {first + "," + first, "entry 2 repeats the key ID of entry 1"},
		"blank fields count":  {" ," + first + ",, " + first, "entry 4 repeats the key ID of entry 2"},
		"short key":           {first + "," + idB + ":AAAA", "entry 2: the key must be 32 bytes in base64"},
		"not base64":          {first + "," + idB + ":!!!!", "entry 2: the key must be 32 bytes in base64"},
		"line break in key":   {first + "," + idB + ":" + key[:8] + "\n" + key[8:], "entry 2: the key must be 32 bytes in base64"},
		"bad key ID":          {first + "," + idB + "!:" + key, "entry 2: the key ID must be"},
		"non-ASCII space":     {first + "," + idB + ":" + key + "\u00a0", "entry 2: the key must be 32 bytes in base64"},
		"non-ASCII space, ID": {"\u00a0" + first, "entry 1: the key ID must be"},
		"empty":               {"", "it has no entry"},
		"only commas":         {" , ,", "it has no entry"},
	} {
		_, err := ParseKeys(tc.value)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		text := err.Error()
		if !strings.HasPrefix(text, "invalid SANDCREW_SECRET_KEYS: ") || !strings.Contains(text, tc.want) {
			t.Errorf("%s: %q", name, text)
		}
		for _, part := range []string{idA, idB, key, key[:8], "AAAA", "!!!!", "bad"} {
			if strings.Contains(text, part) {
				t.Errorf("%s: the error contains %q", name, part)
			}
		}
	}
}
func TestParseKeysAcceptsSurroundingSpace(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	r, err := ParseKeys(" \ta:" + key + "\t , ,\t b : " + key + " ,")
	if err != nil {
		t.Fatal(err)
	}
	if r.primary != "a" || len(r.keys) != 2 {
		t.Fatal("wrong keys", r.primary, len(r.keys))
	}
}
func TestRotation(t *testing.T) {
	d := dbtest.New(t)
	ctx := t.Context()
	old, both := rings(t)
	org := dbtest.ID(t)
	for _, tc := range []struct {
		b             Binding
		insert, table string
	}{
		{Binding{org, "", VendorCredential, dbtest.ID(t)}, `insert into vendor_credentials(vendor_credential_id,key_id,ciphertext,organization_id,scope,vendor,kind,updated_by_user_id) values($1,$2,$3,$4,1,2,3,'owner')`, "vendor_credentials"},
		{Binding{org, "owner", SessionSecret, dbtest.ID(t)}, `insert into session_secrets(session_secret_id,key_id,ciphertext,organization_id,owner_user_id,name) values($1,$2,$3,$4,'owner','TOKEN')`, "session_secrets"},
		{Binding{"", "owner", PushSubscription, dbtest.ID(t)}, `insert into push_subscriptions(push_subscription_id,key_id,ciphertext,user_id,endpoint) values($1,$2,$3,'owner','https://example.test')`, "push_subscriptions"},
	} {
		s := old.Seal([]byte("value"), tc.b)
		args := []any{tc.b.EntityID, s.KeyID, s.Ciphertext}
		if tc.b.OrganizationID != "" {
			args = append(args, org)
		}
		if _, err := d.Pool.Exec(ctx, tc.insert, args...); err != nil {
			t.Fatal(err)
		}
		if n, err := both.ReencryptOldKeys(ctx, d); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		var next Sealed
		if err := d.Pool.QueryRow(ctx, "select key_id,ciphertext from "+tc.table).Scan(&next.KeyID, &next.Ciphertext); err != nil {
			t.Fatal(err)
		}
		if v, err := both.Open(next, tc.b); err != nil || next.KeyID != "new" || string(v) != "value" {
			t.Fatal(err)
		}
	}
	if n, err := both.ReencryptOldKeys(ctx, d); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
