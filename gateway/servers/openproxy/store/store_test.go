package store

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"os"
	"sync"
	"testing"
)

func TestReplicas(t *testing.T) {
	url := os.Getenv("OPENPROXY_TEST_DATABASE_URL")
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
	defer a.pool.Exec(ctx, "DELETE FROM openproxy_state WHERE installation=$1", name)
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
