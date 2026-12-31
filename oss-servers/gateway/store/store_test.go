// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestRefuseLegacyInstallation(t *testing.T) {
	url := os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	// Keep the legacy table invisible to other packages testing the same database.
	schema := "legacy_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer conn.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
	if _, err := conn.Exec(ctx, "CREATE TABLE "+schema+".openproxy_state (installation text)"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PGOPTIONS", "-c search_path="+schema)
	db, err := Open[struct{}](ctx, url, "delino-gateway", make([]byte, 32))
	if db != nil {
		db.Close()
	}
	if !errors.Is(err, ErrLegacyState) {
		t.Fatalf("expected legacy installation error, got %v", err)
	}
	var intact bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL AND to_regclass($2) IS NULL",
		schema+".openproxy_state", schema+".delino_gateway_state").Scan(&intact); err != nil || !intact {
		t.Fatalf("unexpected installation tables, intact=%v err=%v", intact, err)
	}
}

func TestReplicas(t *testing.T) {
	t.Parallel()
	url := os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := context.Background()
	type counter struct{ N int }
	name := uuid.Must(uuid.NewV7()).String()
	key := make([]byte, 32)
	open := func() *DB[counter] {
		db, err := Open[counter](ctx, url, name, key)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	a, b := open(), open()
	defer a.Close()
	defer a.pool.Exec(ctx, "DELETE FROM delino_gateway_state WHERE installation=$1", name)
	var wg sync.WaitGroup
	for i := range 20 {
		db := []*DB[counter]{a, b}[i%2]
		wg.Go(func() {
			if err := db.Update(ctx, func(c *counter) error { c.N++; return nil }); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	b.Close()
	err := a.Update(ctx, func(c *counter) error { c.N = 0; return errors.New("rollback") })
	if err == nil {
		t.Fatal("expected rollback")
	}
	c := open()
	defer c.Close()
	if err := c.View(ctx, func(v *counter) error {
		if v.N != 20 {
			t.Errorf("got %d", v.N)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	key[0] = 1
	if db, err := Open[counter](ctx, url, name, key); err == nil {
		db.Close()
		t.Fatal("wrong key accepted")
	}
}
