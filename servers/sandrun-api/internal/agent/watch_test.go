// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"
)

type watchVendor = Vendor

type restartRecorder struct {
	watchVendor
	delays []time.Duration
}

func (r *restartRecorder) Restarted(_ context.Context, _ *slog.Logger, delay time.Duration, _ error) {
	r.delays = append(r.delays, delay)
}

func TestWatchRunBackoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const initial, maximum = time.Second, 3 * time.Second
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		v := &restartRecorder{}
		w := &Watch{
			h:      &Hub{timing: Timing{BackoffMin: initial, BackoffMax: maximum}},
			v:      v,
			Logger: slog.New(slog.DiscardHandler),
		}
		failure := errors.New("watch failed")
		var starts []time.Time
		var canceledAt time.Time
		w.Run(ctx, func() error {
			starts = append(starts, time.Now())
			switch len(starts) {
			case 4:
				return nil // scheduled end resets the step without a wait
			case 6:
				time.Sleep(maximum + time.Nanosecond) // a long session resets the step
			case 7:
				time.AfterFunc(time.Nanosecond, func() {
					canceledAt = time.Now()
					cancel()
				})
			default:
				if len(starts) > 7 {
					t.Fatal("started another session after cancellation")
				}
			}
			return failure
		})
		steps := []time.Duration{initial, 2 * initial, maximum, initial, initial, 2 * initial}
		if len(v.delays) != len(steps) || len(starts) != 7 {
			t.Fatalf("got %d restart callbacks and %d sessions, want %d callbacks and seven sessions", len(v.delays), len(starts), len(steps))
		}
		for i, step := range steps {
			minimum := step - step/5
			if delay := v.delays[i]; delay < minimum || delay > step {
				t.Errorf("restart %d got delay %s, want %s–%s", i+1, delay, minimum, step)
			}
		}
		waited := []time.Duration{
			starts[1].Sub(starts[0]),
			starts[2].Sub(starts[1]),
			starts[3].Sub(starts[2]),
			starts[5].Sub(starts[4]),
			starts[6].Sub(starts[5]) - maximum - time.Nanosecond,
		}
		for i, delay := range waited {
			if delay != v.delays[i] {
				t.Errorf("restart %d waited %s, callback got %s", i+1, delay, v.delays[i])
			}
		}
		if !starts[4].Equal(starts[3]) {
			t.Error("scheduled reconnect did not start immediately")
		}
		if !time.Now().Equal(canceledAt) {
			t.Error("cancel did not end the wait immediately")
		}
	})
}
