// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// partitionPoll is the last observation of waitForPartitionSize, kept so a
// failure can report what the guest last answered.
type partitionPoll struct {
	// Attempts counts the probes that started.
	Attempts int
	// Size is the last partition size the guest reported, or zero when no
	// probe has produced a parsable size.
	Size int64
	// Output is the raw output of the last probe that returned.
	Output string
	// Err is the last probe error, or nil.
	Err error
}

func (p partitionPoll) String() string {
	return fmt.Sprintf("%d probes, last size %d, last output %q, last error %v", p.Attempts, p.Size, p.Output, p.Err)
}

// waitForPartitionSize polls probe until it reports a partition size above
// minSize. The context carries the only deadline: probe receives it, so a
// command cannot outlive the poll. The helper checks the context before it
// starts a probe and again before it accepts a probe's answer, so an answer
// that arrives after the deadline fails the poll even when it is large
// enough, and no probe starts after the deadline. A probe error or an
// unparsable answer is retried after interval until the deadline. The
// returned poll holds the last observation on success and on failure.
func waitForPartitionSize(ctx context.Context, minSize int64, interval time.Duration, probe func(context.Context) (string, error)) (partitionPoll, error) {
	var last partitionPoll
	for {
		if err := ctx.Err(); err != nil {
			return last, fmt.Errorf("partition did not exceed %d bytes before the deadline (%v): %w", minSize, last, err)
		}
		last.Attempts++
		out, err := probe(ctx)
		last.Output, last.Err = out, err
		if err := ctx.Err(); err != nil {
			// A late answer is not accepted, however large it is.
			return last, fmt.Errorf("partition probe answered after the deadline (%v): %w", last, err)
		}
		if err == nil {
			size, parseErr := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
			if parseErr != nil {
				last.Err = fmt.Errorf("parse partition size: %w", parseErr)
			} else {
				last.Size = size
				if size > minSize {
					return last, nil
				}
			}
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}
