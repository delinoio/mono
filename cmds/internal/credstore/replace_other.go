// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package credstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

// errReadTimeout reports that a credential file read was still pending at the
// store wait limit.
var errReadTimeout = errors.New("timed out reading the credential file")

// loadContext ignores retryDeadline: it bounds lock waits and sharing
// violation retries, which only Windows has. It must not end a read here,
// because a caller reads once more after that deadline passed.
func (s Store) loadContext(ctx context.Context, _ time.Time) ([]byte, error) {
	return s.loadWithin(ctx, os.ReadFile)
}

// readLocked reads the credential file while the caller already holds the
// store lock. It stops waiting for the read at ctx, retryDeadline or WaitLimit,
// whichever comes first.
func (s Store) readLocked(ctx context.Context, retryDeadline time.Time) ([]byte, error) {
	return s.readWithin(ctx, retryDeadline, os.ReadFile)
}

// loadWithin reads the credential file and stops waiting for the read when ctx
// ends or after WaitLimit, whichever comes first.
func (s Store) loadWithin(ctx context.Context, read func(string) ([]byte, error)) ([]byte, error) {
	return s.readWithin(ctx, time.Time{}, read)
}

// readWithin reads the credential file and stops waiting for the read at ctx,
// retryDeadline or WaitLimit, whichever comes first. A zero retryDeadline has no
// store deadline.
//
// Workaround: a pending filesystem read cannot be interrupted, and os.File
// deadlines do not apply to a regular file. The read therefore runs in its own
// goroutine, which stays blocked after the caller gives up until the
// filesystem returns, and its result is then discarded. The buffered channel
// lets it exit without a receiver. Remove this when the Go runtime can cancel
// a file read.
func (s Store) readWithin(ctx context.Context, retryDeadline time.Time, read func(string) ([]byte, error)) ([]byte, error) {
	if err := operationDeadlineError(ctx, retryDeadline); err != nil {
		return nil, err
	}
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	path := s.Path()
	go func() {
		data, err := read(path)
		done <- result{data: data, err: err}
	}()
	limit := time.Now().Add(WaitLimit)
	if !retryDeadline.IsZero() && retryDeadline.Before(limit) {
		limit = retryDeadline
	}
	if d, ok := ctx.Deadline(); ok && d.Before(limit) {
		limit = d
	}
	timer := time.NewTimer(time.Until(limit))
	defer timer.Stop()
	select {
	case r := <-done:
		return s.read(func(string) ([]byte, error) { return r.data, r.err })
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		if err := operationDeadlineError(ctx, retryDeadline); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("credstore: read: %w", errReadTimeout)
	}
}

// removeFile deletes path once. On Linux and macOS, unlinking a file works
// while another program has it open, so no retry is needed.
func removeFile(path string) error {
	return os.Remove(path)
}
