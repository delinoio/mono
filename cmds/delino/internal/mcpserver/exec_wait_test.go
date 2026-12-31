// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/go/sandrun"
)

func TestRunWithWaitReturnsBeforeSDKCleanup(t *testing.T) {
	t.Parallel()
	const (
		execID = "test-exec"
		wait   = 20 * time.Millisecond
	)
	tests := []struct {
		name         string
		stdoutOffset int64
		stderrOffset int64
		events       []sandrun.ExecEvent
		want         execResult
	}{
		{name: "unconfirmed"},
		{
			name: "started",
			events: []sandrun.ExecEvent{
				{Kind: sandrun.ExecEventStarted, ExecID: execID},
				{Kind: sandrun.ExecEventStderr, ExecID: execID, Data: []byte("log")},
			},
			want: execResult{
				ExecID: execID, Running: true, NextStderrOffset: 3, Stderr: Output{Text: "log", To: 3},
			},
		},
		{
			name:         "attach output",
			stdoutOffset: 12,
			stderrOffset: 34,
			events:       []sandrun.ExecEvent{{Kind: sandrun.ExecEventStdout, ExecID: execID, Offset: 12, Data: []byte("hi")}},
			want: execResult{
				ExecID: execID, Running: true, NextStdoutOffset: 14, NextStderrOffset: 34,
				Stdout: Output{Text: "hi", From: 12, To: 14}, Stderr: Output{From: 34, To: 34},
			},
		},
		{
			name:         "attach missing range",
			stdoutOffset: 12,
			stderrOffset: 34,
			events: []sandrun.ExecEvent{{
				Kind: sandrun.ExecEventOutputTruncated, ExecID: execID,
				MissingStdout: sandrun.ByteRange{From: 12, To: 16},
			}},
			want: execResult{
				ExecID: execID, Running: true, NextStdoutOffset: 16, NextStderrOffset: 34,
				Stdout: Output{From: 12, To: 16}, Stderr: Output{From: 34, To: 34},
				OutputTruncated: []Truncated{{MissingStdout: &sandrun.ByteRange{From: 12, To: 16}}},
			},
		},
	}
	for _, tc := range tests {
		run := func(t *testing.T) {
			s := New(Config{maxWait: wait})
			defer s.Close()
			col := newCollector(tc.stdoutOffset, tc.stderrOffset)
			if len(tc.want.OutputTruncated) > 0 {
				// Leave room for the collector to append in place after the response.
				col.truncated = make([]Truncated, 0, 2)
			}
			canceled, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			releaseSDK := sync.OnceFunc(func() { close(release) })
			defer func() {
				releaseSDK()
				<-finished
			}()
			returned := make(chan execOutcome, 1)
			go func() {
				res, err := s.runWithWait(context.Background(), wait, col, func(ctx context.Context) (*sandrun.ExecResult, error) {
					defer close(finished)
					for _, ev := range tc.events {
						_ = col.on(ev)
					}
					<-ctx.Done()
					close(canceled)
					<-release
					_ = col.on(sandrun.ExecEvent{
						Kind: sandrun.ExecEventOutputTruncated, ExecID: execID,
						MissingStderr: sandrun.ByteRange{From: 37, To: 40},
					})
					return nil, ctx.Err()
				})
				returned <- execOutcome{res: res, err: err}
			}()
			<-canceled
			var o execOutcome
			select {
			case o = <-returned:
			case <-time.After(100 * time.Millisecond):
				t.Fatal("tool still waiting while SDK cleanup is blocked")
			}
			if len(tc.events) == 0 {
				if o.res != nil || !errors.Is(o.err, errExecUnconfirmed) {
					t.Fatalf("unconfirmed call returned %+v, %v", o.res, o.err)
				}
				return
			}
			if o.res != nil || o.err != nil {
				t.Fatalf("confirmed call returned %+v, %v", o.res, o.err)
			}
			got := col.result(execID, o.res)
			releaseSDK()
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("result = %+v, want %+v", got, tc.want)
			}
			<-finished
			if len(got.OutputTruncated) > 0 && &got.OutputTruncated[0] == &col.truncated[0] {
				t.Error("response shares its truncation slice with the collector")
			}
		}
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, run)
		})
	}
}

// TestRunWithWaitStopsOnCallerCancellation cancels the caller while
// runWithWait is blocked in a known phase. synctest.Wait returns only when the
// goroutine is durably blocked in that phase's select, so the "during grace"
// case cannot take the initial-wait path that a wait of 0 would otherwise
// allow when the timer and the canceled context are both ready.
func TestRunWithWaitStopsOnCallerCancellation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		wait time.Duration
	}{
		{name: "during wait", wait: MaxWait},
		{name: "during grace", wait: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := New(Config{})
				defer s.Close()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				started, release := make(chan struct{}), make(chan struct{})
				defer close(release)
				returned := make(chan error, 1)
				start := time.Now()
				go func() {
					_, err := s.runWithWait(ctx, tc.wait, newCollector(0, 0), func(ctx context.Context) (*sandrun.ExecResult, error) {
						close(started)
						<-release
						return nil, ctx.Err()
					})
					returned <- err
				}()
				<-started
				// The runWithWait goroutine is now durably blocked in the select
				// of the phase under test with its virtual timer pending.
				synctest.Wait()
				cancel()
				err := <-returned
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled caller received %v", err)
				}
				if elapsed := time.Since(start); elapsed != 0 {
					t.Fatalf("canceled caller returned after %v of virtual time, want 0 (confirmation grace %v)", elapsed, confirmationGrace)
				}
			})
		})
	}
}

func TestRunWithWaitUsesRemainingAbsoluteBudget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const (
			cap          = 800 * time.Millisecond
			setupElapsed = 600 * time.Millisecond
		)
		s := New(Config{maxWait: cap})
		defer s.Close()
		ctx, cancel := context.WithTimeout(t.Context(), cap)
		defer cancel()

		// Model client initialization consuming most of the absolute budget.
		time.Sleep(setupElapsed)
		remaining := remainingWait(ctx, MaxWait)
		if want := cap - setupElapsed - responseMargin; remaining != want {
			t.Fatalf("remaining wait = %v, want %v", remaining, want)
		}
		start := time.Now()
		_, err := s.runWithWait(ctx, 0, newCollector(0, 0), func(ctx context.Context) (*sandrun.ExecResult, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		if !errors.Is(err, errExecUnconfirmed) {
			t.Fatalf("unconfirmed exec result = %v, want exec confirmation deadline", err)
		}
		if elapsed := time.Since(start); elapsed != remaining {
			t.Fatalf("confirmation grace took %v, want remaining budget %v", elapsed, remaining)
		}
	})
}

// TestRunWithWaitAfterToolDeadline models a slow runner: the tool deadline
// expires before runWithWait sees the end of its own wait, and the stream
// fails because of that deadline. Each select order must give the outcome
// of an expired wait, not the deadline error of the stream.
func TestRunWithWaitAfterToolDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		confirmed bool
		streamErr func(error) error
		want      error
	}{
		{
			name:      "blocked token source",
			streamErr: func(err error) error { return fmt.Errorf("sandrun: token source: %w", err) },
			want:      errExecUnconfirmed,
		},
		{
			name:      "stream deadline before the start event",
			streamErr: func(err error) error { return connect.NewError(connect.CodeDeadlineExceeded, err) },
			want:      errExecUnconfirmed,
		},
		{
			name:      "stream deadline after the start event",
			confirmed: true,
			streamErr: func(err error) error { return connect.NewError(connect.CodeDeadlineExceeded, err) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := New(Config{maxWait: time.Second})
			t.Cleanup(s.Close)
			// The select order is random, so repeat the call.
			for range 200 {
				ctx, cancel := context.WithDeadlineCause(t.Context(), time.Now().Add(-time.Millisecond), errToolDeadline)
				col := newCollector(0, 0)
				if tc.confirmed {
					_ = col.on(sandrun.ExecEvent{Kind: sandrun.ExecEventStarted, ExecID: "test-exec"})
				}
				res, err := s.runWithWait(ctx, 0, col, func(sctx context.Context) (*sandrun.ExecResult, error) {
					<-sctx.Done()
					return nil, tc.streamErr(sctx.Err())
				})
				cancel()
				if res != nil || !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
					t.Fatalf("runWithWait after the tool deadline = %v, %v; want nil, %v", res, err, tc.want)
				}
			}
		})
	}
}

// TestRunWithWaitPeerDeadline checks which deadline the peer's error
// represents. Connect rounds down to whole milliseconds. The peer can
// return its error before the local timer fires.
func TestRunWithWaitPeerDeadline(t *testing.T) {
	t.Parallel()
	peerErr := &sandrun.ExecStreamError{
		ExecID: "test-exec",
		Err:    connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded),
	}
	for _, tc := range []struct {
		name        string
		confirmed   bool
		early       time.Duration
		callerEarly time.Duration
		want        error
	}{
		{name: "unconfirmed", early: time.Millisecond, want: errExecUnconfirmed},
		{name: "unconfirmed less than a millisecond early", early: 100 * time.Microsecond, want: errExecUnconfirmed},
		{name: "confirmed", confirmed: true, early: time.Millisecond},
		{name: "early upstream", early: 2 * time.Millisecond, want: peerErr},
		{name: "earlier caller deadline", early: 600*time.Millisecond + 500*time.Microsecond, callerEarly: 600 * time.Millisecond, want: peerErr},
		{name: "nearby caller deadline", confirmed: true, early: 300 * time.Microsecond, callerEarly: 200 * time.Microsecond, want: peerErr},
		{name: "expired caller deadline", confirmed: true, callerEarly: 200 * time.Microsecond, want: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				const cap = 800 * time.Millisecond
				s := New(Config{maxWait: cap})
				defer s.Close()
				ctx := t.Context()
				if tc.callerEarly > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, cap-tc.callerEarly)
					defer cancel()
				}
				col := newCollector(0, 0)
				if tc.confirmed {
					_ = col.on(sandrun.ExecEvent{Kind: sandrun.ExecEventStarted, ExecID: "test-exec"})
				}
				handler := func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, *sandrun.ExecResult, error) {
					handOffToolDeadline(ctx)
					// Keep the wait timer out of the way so the peer error decides the result.
					res, err := s.runWithWait(ctx, 2*cap, col, func(ctx context.Context) (*sandrun.ExecResult, error) {
						select {
						case <-time.After(cap - tc.early):
							return nil, peerErr
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					})
					return nil, res, err
				}
				_, res, err := withToolDeadline(cap, handler)(ctx, nil, noArgs{})
				if res != nil || !errors.Is(err, tc.want) {
					t.Fatalf("runWithWait with a peer deadline %v early = %v, %v; want nil, %v", tc.early, res, err, tc.want)
				}
			})
		})
	}
}

func TestRunWithWaitBeforeToolDeadlineTimerFires(t *testing.T) {
	t.Parallel()
	s := New(Config{maxWait: time.Second})
	t.Cleanup(s.Close)
	for _, tc := range []struct {
		name      string
		confirmed bool
		want      error
	}{
		{name: "unconfirmed", want: errExecUnconfirmed},
		{name: "confirmed", confirmed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The clock has passed the tool deadline. The timer has yet to cancel the context.
			ctx := context.WithValue(t.Context(), toolDeadlineKey{}, time.Now().Add(-time.Millisecond))
			col := newCollector(0, 0)
			if tc.confirmed {
				_ = col.on(sandrun.ExecEvent{Kind: sandrun.ExecEventStarted, ExecID: "test-exec"})
			}
			res, err := s.runWithWait(ctx, time.Second, col, func(context.Context) (*sandrun.ExecResult, error) {
				return nil, connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded)
			})
			if res != nil || !errors.Is(err, tc.want) {
				t.Fatalf("runWithWait before the timer fires = %v, %v; want nil, %v", res, err, tc.want)
			}
		})
	}
}
