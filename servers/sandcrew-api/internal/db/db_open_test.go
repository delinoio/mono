// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
)

func TestOpenCanceledPingReturnsNoDB(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d, err := db.Open(ctx, "postgres://user:password@127.0.0.1:5432/database")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Open error = %v, want context.Canceled", err)
	}
	if d != nil {
		d.Close()
		t.Fatal("Open returned a database after its ping failed")
	}
}
