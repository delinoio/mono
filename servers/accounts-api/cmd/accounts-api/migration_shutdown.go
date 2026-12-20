// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
)

// migrationStoppedByShutdown reports whether err only reports that the startup
// shutdown signal stopped the migration. It is true only when ctx was canceled
// and every leaf of the error tree is context.Canceled, a value that matches it
// through its own Is method, or the cancellation cause of ctx. A leaf that has
// another origin, such as a failed lock release, a closed connection, a
// deadline or an SQL error, makes it false so that run keeps returning the
// error. errors.Is on the whole tree would not do: it matches when any one
// branch matches, so a cleanup failure that goose appends to the cancellation
// would be swallowed.
func migrationStoppedByShutdown(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != context.Canceled {
		return false
	}
	return onlyShutdownLeaves(err, context.Cause(ctx))
}

func onlyShutdownLeaves(err, cause error) bool {
	switch e := err.(type) {
	case interface{ Unwrap() []error }:
		children := e.Unwrap()
		if len(children) == 0 {
			return false
		}
		for _, child := range children {
			if child == nil || !onlyShutdownLeaves(child, cause) {
				return false
			}
		}
		return true
	case interface{ Unwrap() error }:
		if next := e.Unwrap(); next != nil {
			return onlyShutdownLeaves(next, cause)
		}
	}
	// A dial that the cancellation interrupts returns net's own canceled error,
	// whose text is "operation was canceled". It is a different value from
	// context.Canceled and matches it only through its Is method, so == misses
	// it. The leaf has no Unwrap, so errors.Is calls only that Is method and
	// cannot match another branch of the tree.
	return err == context.Canceled || (cause != nil && err == cause) || errors.Is(err, context.Canceled)
}
