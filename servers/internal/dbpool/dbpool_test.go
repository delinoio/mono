// SPDX-License-Identifier: FSL-1.1-ALv2

package dbpool

import (
	"context"
	"errors"
	"testing"
)

func TestOpenReturnsNoPoolWhenPingIsCanceled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	pool, err := Open(ctx, "postgres://user:password@127.0.0.1:5432/database")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Open error = %v, want context.Canceled", err)
	}
	if pool != nil {
		pool.Close()
		t.Fatal("Open returned a pool after its ping failed")
	}
}
