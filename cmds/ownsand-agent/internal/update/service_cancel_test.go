// SPDX-License-Identifier: FSL-1.1-ALv2

package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestServiceCancellationBeforeInstallAdmission(t *testing.T) {
	for _, name := range []string{"before run", "during idle check"} {
		t.Run(name, func(t *testing.T) {
			r := newRelease(t, nil)
			u, inst, restarts := newUpdater(t, r, "1.0.0", &atomic.Bool{})
			if err := update(u, "1.1.0", false); err != nil {
				t.Fatal(err)
			}
			artifact := u.artifact
			ctx, cancel := context.WithTimeout(t.Context(), gateTimeout)
			defer cancel()
			if name == "before run" {
				cancel()
			} else {
				u.opts.Busy = func() bool {
					cancel()
					return false
				}
			}

			u.Run(ctx)

			if ctx.Err() != context.Canceled {
				t.Fatalf("service context error = %v, want cancellation before the timeout", ctx.Err())
			}
			if state, target := u.State(); state != ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE || target != "1.1.0" {
				t.Fatalf("update state = %v %q, want PENDING_IDLE 1.1.0", state, target)
			}
			if u.artifact != artifact || u.installDone != nil {
				t.Fatalf("install admission changed the staged artifact or installation fence: artifact = %q, want %q", u.artifact, artifact)
			}
			if _, err := os.Stat(artifact); err != nil {
				t.Fatalf("staged artifact: %v", err)
			}
			if got, err := u.opts.Store.LoadAgent(); err != nil || got.PendingUpdate != nil {
				t.Fatalf("pending update after cancellation: state = %+v, err = %v", got, err)
			}
			if inst.installed.Load() != 0 || restarts.Load() != 0 {
				t.Fatalf("installer calls = %d, restarts = %d, want neither", inst.installed.Load(), restarts.Load())
			}
			if _, err := New(Options{Store: u.opts.Store, Running: "1.0.0"}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(artifact); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("startup cleanup left staged artifact: %v", err)
			}
		})
	}
}

func TestServiceCancellationDrainsAdmittedInstall(t *testing.T) {
	r := newRelease(t, nil)
	u, _, restarts := newUpdater(t, r, "1.0.0", &atomic.Bool{})
	if err := update(u, "1.1.0", false); err != nil {
		t.Fatal(err)
	}
	artifact := u.artifact

	synctest.Test(t, func(t *testing.T) {
		// Requeue the wake on a bubble-owned channel so synctest can track Run.
		u.wake = make(chan struct{}, 1)
		u.poke()
		installer := &gatedInstall{started: make(chan struct{}), release: make(chan struct{})}
		u.opts.Installer = installer
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		defer func() {
			// Bounded join: a Run that misses its deadline fails the fixture
			// instead of blocking the bubble on an unconditional receive.
			stopAndJoin(t, done, gateTimeout, func() {
				cancel()
				installer.open()
			})
		}()
		go func() {
			defer close(done)
			u.Run(ctx)
		}()

		synctest.Wait()
		select {
		case <-installer.started:
		default:
			t.Fatal("installer did not start")
		}

		cancel()
		// Wait until Run has returned or is blocked with the installer gate still closed.
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("updater returned while installation was blocked")
		default:
		}
		if got, err := u.opts.Store.LoadAgent(); err != nil || got.PendingUpdate == nil || got.PendingUpdate.TargetVersion != "1.1.0" || got.PendingUpdate.PreviousVersion != "1.0.0" {
			t.Fatalf("pending update during installation: state = %+v, err = %v", got, err)
		}
		if restarts.Load() != 0 {
			t.Fatal("updater signaled restart while installation was blocked")
		}

		installer.open()
		select {
		case <-done:
		case <-time.After(gateTimeout):
			t.Fatal("updater did not return after installation finished")
		}
		if restarts.Load() != 1 {
			t.Fatalf("restarts = %d, want 1", restarts.Load())
		}
		if _, err := os.Stat(artifact); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("installer cleanup left staged artifact: %v", err)
		}
	})
}

// failureRecorder is the part of testing.TB that stopAndJoin needs, so a
// helper test can observe the recorded failure without failing itself.
type failureRecorder interface {
	Helper()
	Errorf(format string, args ...any)
}

// stopAndJoin releases a worker through stop and then waits for done for at
// most timeout. It records a failure, without stopping the caller, when the
// worker misses the deadline. Inside a synctest bubble the deadline uses the
// bubble clock. It reports whether the worker finished in time.
func stopAndJoin(t failureRecorder, done <-chan struct{}, timeout time.Duration, stop func()) bool {
	t.Helper()
	stop()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		t.Errorf("the worker did not exit within %v of its release", timeout)
		return false
	}
}

type recordedFailures struct{ messages []string }

func (r *recordedFailures) Helper() {}

func (r *recordedFailures) Errorf(format string, args ...any) {
	r.messages = append(r.messages, fmt.Sprintf(format, args...))
}

func TestStopAndJoinBoundsTheWorkerJoin(t *testing.T) {
	const delay = 3 * gateTimeout

	t.Run("worker finishing after the deadline fails the join and is then released", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			recorder := &recordedFailures{}
			done := make(chan struct{})
			stopped := make(chan struct{})
			go func() {
				defer close(done)
				// Stand-in worker: ignores the stop request for longer than the deadline.
				time.Sleep(delay)
			}()
			start := time.Now()

			ok := stopAndJoin(recorder, done, gateTimeout, func() { close(stopped) })

			if ok || len(recorder.messages) != 1 {
				t.Fatalf("join = %v with failures %q, want one recorded failure", ok, recorder.messages)
			}
			if elapsed := time.Since(start); elapsed != gateTimeout {
				t.Fatalf("join returned after %v, want the %v deadline", elapsed, gateTimeout)
			}
			select {
			case <-stopped:
			default:
				t.Fatal("stop was not called before the bounded wait")
			}
			select {
			case <-done:
				t.Fatal("worker finished before its delay elapsed")
			default:
			}
			// The bubble ends only once the worker is released, which the
			// stand-in does by itself when its delay elapses.
			synctest.Wait()
			time.Sleep(delay)
			synctest.Wait()
			select {
			case <-done:
			default:
				t.Fatal("worker was not released after the bounded join")
			}
		})
	})

	t.Run("worker finishing before the deadline records no failure", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			recorder := &recordedFailures{}
			done := make(chan struct{})
			release := make(chan struct{})
			go func() {
				defer close(done)
				<-release
			}()

			ok := stopAndJoin(recorder, done, gateTimeout, func() { close(release) })

			if !ok || len(recorder.messages) != 0 {
				t.Fatalf("join = %v with failures %q, want a clean join", ok, recorder.messages)
			}
		})
	})
}
