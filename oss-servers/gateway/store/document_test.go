// SPDX-License-Identifier: Apache-2.0

package store

import (
	"bytes"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestDocuments(t *testing.T) {
	t.Parallel()
	url := os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	name := uuid.Must(uuid.NewV7()).String()
	key := make([]byte, 32)
	db, err := Open[struct{}](ctx, url, name, key)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	defer conn.Exec(ctx, "DELETE FROM delino_gateway_state WHERE installation=$1", name)
	defer conn.Exec(ctx, "DELETE FROM delino_gateway_documents WHERE installation=$1", name)
	if _, found, err := db.LoadDocument(ctx, "catalog", ""); found || err != nil {
		t.Fatal("unexpected document", err)
	}
	if db.SaveDocument(ctx, "catalog", Document{Payload: []byte("x")}) == nil || db.SaveDocument(ctx, "", Document{Version: "1"}) == nil {
		t.Fatal("saved an unidentified document")
	}
	for _, version := range []string{"1", "2"} {
		if err := db.SaveDocument(ctx, "catalog", Document{Version: version, Source: "s", Tag: `"t"`, Payload: []byte("price " + version)}); err != nil {
			t.Fatal(err)
		}
	}
	// A second replica opens the existing table and reads the shared copy.
	replica, err := Open[struct{}](ctx, url, name, key)
	if err != nil {
		t.Fatal(err)
	}
	defer replica.Close()
	doc, found, err := replica.LoadDocument(ctx, "catalog", "1")
	if err != nil || !found || doc.Version != "2" || doc.Source != "s" || doc.Tag != `"t"` || string(doc.Payload) != "price 2" {
		t.Fatal(doc, found, err)
	}
	if _, found, err := replica.LoadDocument(ctx, "catalog", "2"); found || err != nil {
		t.Fatal("reloaded a known version", err)
	}
	if _, found, err := replica.LoadDocument(ctx, "other", ""); found || err != nil {
		t.Fatal("mixed two kinds", err)
	}
	var raw []byte
	if err := conn.QueryRow(ctx, "SELECT payload FROM delino_gateway_documents WHERE installation=$1", name).Scan(&raw); err != nil || bytes.Contains(raw, []byte("price")) {
		t.Fatal("unprotected payload", err)
	}
	for _, change := range []string{"payload=set_byte(payload, 0, get_byte(payload, 0) # 1)", "version='9'"} {
		if err := db.SaveDocument(ctx, "catalog", Document{Version: "3", Payload: []byte("x")}); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, "UPDATE delino_gateway_documents SET "+change+" WHERE installation=$1", name); err != nil {
			t.Fatal(err)
		}
		if _, _, err := db.LoadDocument(ctx, "catalog", ""); err == nil {
			t.Errorf("accepted a changed document: %s", change)
		}
	}
	other, err := Open[struct{}](ctx, url, name+"-other", key)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	defer conn.Exec(ctx, "DELETE FROM delino_gateway_state WHERE installation=$1", name+"-other")
	if _, found, err := other.LoadDocument(ctx, "catalog", ""); found || err != nil {
		t.Fatal("cross-installation document", err)
	}
}
