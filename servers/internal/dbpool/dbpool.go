// SPDX-License-Identifier: FSL-1.1-ALv2

// Package dbpool opens a PostgreSQL pool and confirms it can answer a ping.
package dbpool

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Open creates a pool, pings it with ctx and closes it when the ping fails.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}
