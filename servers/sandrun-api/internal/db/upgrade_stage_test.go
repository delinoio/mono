// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"testing"
	"time"
)

// upgradeStageTimeout bounds each database operation that a schema upgrade test
// runs after its fixture setup.
const upgradeStageTimeout = 45 * time.Second

// withinStage runs op under its own deadline and fails the test with the stage
// name when op returns an error. A database that stops answering then fails
// that stage instead of blocking until the package test timeout, so the cleanup
// hooks still close the pool and drop the fixture database.
func withinStage(t *testing.T, stage string, op func(ctx context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), upgradeStageTimeout)
	defer cancel()
	if err := op(ctx); err != nil {
		t.Fatalf("%s: %v", stage, err)
	}
}
