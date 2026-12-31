// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/go/sandrun"
)

// setupWatchdog bounds, in fake time, how long a test waits for the call under
// test to reach client setup.
const setupWatchdog = 10 * time.Second

// awaitSetup waits until the call under test enters client setup. The call
// can instead finish before it does (for example when it fails early); then
// nothing closes started and a bare receive from it deadlocks the synctest
// bubble with an opaque panic. This fails the test with the early reply, or
// with a timeout, instead.
func awaitSetup[T any](t *testing.T, started <-chan struct{}, returned <-chan T) {
	t.Helper()
	watchdog := time.NewTimer(setupWatchdog)
	defer watchdog.Stop()
	select {
	case <-started:
	case early := <-returned:
		t.Fatalf("transfer_status returned before client setup started: %+v", early)
	case <-watchdog.C:
		t.Fatalf("client setup did not start within %v", setupWatchdog)
	}
}

func TestTransferStatusMissingIDToolDeadline(t *testing.T) {
	t.Parallel()
	const maxWait = 200 * time.Millisecond
	for _, name := range []string{"omitted wait", "zero wait"} {
		t.Run(name, func(t *testing.T) {
			// The fake clock of the bubble makes the cap exact. The in-memory
			// transport keeps the whole call inside the bubble.
			synctest.Test(t, func(t *testing.T) {
				started, release := make(chan struct{}), make(chan struct{})
				s := New(Config{maxWait: maxWait, Client: func(context.Context) (*sandrun.Client, error) {
					close(started)
					<-release // Simulate a credential read that ignores cancellation.
					return nil, nil
				}})
				defer s.Close()
				defer close(release)
				st, ct := mcp.NewInMemoryTransports()
				if _, err := s.Connect(t.Context(), st); err != nil {
					t.Fatal(err)
				}
				cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer cs.Close()

				args := map[string]any{"transfer_id": "missing"}
				if name == "zero wait" {
					args["wait_seconds"] = 0
				}
				type reply struct {
					result *mcp.CallToolResult
					err    error
					at     time.Duration
				}
				begin := time.Now()
				returned := make(chan reply, 1)
				go func() {
					result, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "transfer_status", Arguments: args})
					returned <- reply{result: result, err: err, at: time.Since(begin)}
				}()

				awaitSetup(t, started, returned)
				if got := time.Since(begin); got >= maxWait {
					t.Fatalf("client setup started at %v, want before the %v cap", got, maxWait)
				}
				// The call stays blocked until the cap elapses.
				time.Sleep(maxWait - time.Nanosecond)
				synctest.Wait()
				select {
				case r := <-returned:
					t.Fatalf("transfer_status returned at %v, before the %v cap: %+v, %v", r.at, maxWait, r.result, r.err)
				default:
				}
				time.Sleep(time.Nanosecond)
				synctest.Wait()
				var r reply
				select {
				case r = <-returned:
				default:
					t.Fatalf("transfer_status did not return at the %v cap", maxWait)
				}
				if r.err != nil {
					t.Fatal(r.err)
				}
				if r.at != maxWait {
					t.Errorf("transfer_status returned at %v, want exactly %v", r.at, maxWait)
				}
				if !r.result.IsError || len(r.result.Content) != 1 {
					t.Fatalf("tool result = %+v, want one error message", r.result)
				}
				if msg, ok := r.result.Content[0].(*mcp.TextContent); !ok || !strings.HasPrefix(msg.Text, "deadline_exceeded:") {
					t.Errorf("tool error = %v, want deadline_exceeded", r.result.Content[0])
				}
			})
		})
	}
}

func TestTransferStatusMissingIDCallerContext(t *testing.T) {
	t.Parallel()
	for _, code := range []connect.Code{connect.CodeDeadlineExceeded, connect.CodeCanceled} {
		t.Run(code.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started, release := make(chan struct{}), make(chan struct{})
				s := New(Config{maxWait: time.Minute, Client: func(context.Context) (*sandrun.Client, error) {
					close(started)
					<-release
					return nil, nil
				}})
				defer s.Close()
				defer close(release)
				const callerTimeout = time.Second
				ctx, cancel := context.WithTimeout(t.Context(), callerTimeout)
				defer cancel()
				// The fake clock makes elapsed time exact: a deadline return must
				// take the caller's full timeout, and a cancellation none of it.
				wantElapsed := callerTimeout
				if code == connect.CodeCanceled {
					wantElapsed = 0
				}
				begin := time.Now()
				returned := make(chan error, 1)
				go func() {
					_, _, err := s.transferStatus(ctx, nil, transferStatusArgs{TransferID: "missing", WaitSeconds: new(0)})
					returned <- err
				}()
				awaitSetup(t, started, returned)
				if code == connect.CodeCanceled {
					cancel()
				}
				select {
				case err := <-returned:
					if err == nil || !strings.HasPrefix(err.Error(), code.String()+":") {
						t.Errorf("transfer_status = %v, want %v", err, code)
					}
					// Setup is still blocked here, so only the caller context can
					// have ended the call; an earlier tool timer would shorten this.
					if elapsed := time.Since(begin); elapsed != wantElapsed {
						t.Errorf("transfer_status returned after %v, want %v", elapsed, wantElapsed)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("transfer_status did not return while client setup was blocked")
				}
			})
		})
	}
}

func TestTransferStatusRetainsMostRecentCompletions(t *testing.T) {
	t.Parallel()
	client, err := sandrun.New(sandrun.Options{BaseURL: "http://127.0.0.1:1", APIKey: "test"})
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{Client: func(context.Context) (*sandrun.Client, error) { return client, nil }})
	defer s.Close()

	const limit = 64
	progressReady := make(chan struct{})
	release := make(chan struct{})
	active, err := s.startTransfer("sync", "", func(ctx context.Context, t *transfer) {
		t.onProgress(sandrun.TransferProgress{Phase: sandrun.TransferUploading, BytesDone: 1})
		close(progressReady)
		select {
		case <-release:
			t.sync = &sandrun.SyncResult{Uploaded: 1}
		case <-ctx.Done():
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	<-progressReady

	noWait := 0
	status := func(id string) (transferResult, error) {
		_, got, err := s.transferStatus(t.Context(), nil, transferStatusArgs{TransferID: id, WaitSeconds: &noWait})
		return got, err
	}
	checkSize := func(want int) {
		t.Helper()
		s.mu.Lock()
		defer s.mu.Unlock()
		if got := len(s.transfers); got != want {
			t.Fatalf("transfer registry has %d entries, want %d", got, want)
		}
	}
	checkEvicted := func(id string) {
		t.Helper()
		if _, err := status(id); err == nil || !strings.HasPrefix(err.Error(), "not_found:") ||
			!strings.Contains(err.Error(), "64 most recent") {
			t.Fatalf("evicted transfer %s: %v", id, err)
		}
	}

	type outcome struct {
		result transferResult
		err    string
	}
	outcomes := make([]outcome, 0, limit+1)
	failure := connect.NewError(connect.CodeFailedPrecondition, context.Canceled)
	for i := range limit + 1 {
		// The first failure can be evicted and the second can still be polled.
		// Build the expected payload and the stored payload separately, so a
		// change to the stored result cannot also change the expectation.
		newOutcome := func() outcome {
			switch {
			case i < 2:
				return outcome{result: transferResult{Kind: "download"}, err: "failed_precondition: context canceled"}
			case i%2 == 0:
				return outcome{result: transferResult{Kind: "sync", Sync: &sandrun.SyncResult{Uploaded: i}}}
			default:
				return outcome{result: transferResult{Kind: "download", Download: &sandrun.DownloadResult{Files: i}}}
			}
		}
		want := newOutcome()
		stored := newOutcome()
		failed := stored.err != ""
		entry, err := s.startTransfer(stored.result.Kind, "", func(_ context.Context, t *transfer) {
			t.sync, t.download = stored.result.Sync, stored.result.Download
			if failed {
				t.err = failure
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		<-entry.done
		checkSize(min(i+1, limit) + 1)
		want.result.TransferID = entry.id
		outcomes = append(outcomes, want)
	}

	checkEvicted(outcomes[0].result.TransferID)
	for _, want := range outcomes[1:] {
		for range 2 {
			got, err := status(want.result.TransferID)
			if want.err != "" {
				if err == nil || want.err != err.Error() {
					t.Fatalf("retained failure %s: %v, want %q", want.result.TransferID, err, want.err)
				}
			} else if err != nil || !reflect.DeepEqual(got, want.result) {
				t.Fatalf("retained result %+v, %v, want %+v", got, err, want.result)
			}
		}
	}
	for range 2 {
		got, err := status(active.id)
		if err != nil || !got.Running || got.Progress == nil || got.Progress.Phase != "uploading" || got.Progress.BytesDone != 1 {
			t.Fatalf("active transfer: %+v, %v", got, err)
		}
	}

	close(release)
	<-active.done
	checkSize(limit)
	checkEvicted(outcomes[1].result.TransferID)
	if got, err := status(active.id); err != nil || got.Running || got.Sync == nil || got.Sync.Uploaded != 1 {
		t.Fatalf("most recent completion: %+v, %v", got, err)
	}
}

func TestTransferStatusInFlightSurvivesEviction(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// The hook parks the status call right after its wait ends, before
		// any post-wait work. The registry then evicts the transfer while the
		// call is parked, so a post-wait registry lookup would miss it.
		woke := make(chan struct{})
		resume := make(chan struct{})
		s := New(Config{afterTransferWait: func() {
			close(woke)
			<-resume
		}})
		defer s.Close()
		// Release the parked status call on every exit path. A t.Fatal before
		// the success path would otherwise leave that goroutine blocked in the
		// hook, which Server.Close cannot release, and synctest would then
		// report a deadlock panic that hides the original failure. This defer
		// is registered after the Close defer so that it runs first.
		var resumeOnce sync.Once
		releaseStatus := func() { resumeOnce.Do(func() { close(resume) }) }
		defer releaseStatus()

		release := make(chan struct{})
		stored := &sandrun.DownloadResult{Files: 1, Bytes: 7}
		first, err := s.startTransfer("download", "", func(ctx context.Context, t *transfer) {
			t.download = stored
			select {
			case <-release:
			case <-ctx.Done():
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		type outcome struct {
			result transferResult
			err    error
		}
		waited := make(chan outcome, 1)
		go func() {
			_, result, err := s.transferStatus(t.Context(), nil, transferStatusArgs{TransferID: first.id})
			waited <- outcome{result, err}
		}()
		synctest.Wait()

		close(release)
		<-first.done
		<-woke
		for range 64 {
			newer, err := s.startTransfer("sync", "", func(context.Context, *transfer) {})
			if err != nil {
				t.Fatal(err)
			}
			<-newer.done
		}
		s.mu.Lock()
		registered := s.transfers[first.id] != nil
		s.mu.Unlock()
		if registered {
			t.Fatal("first transfer still registered")
		}
		releaseStatus()

		got := <-waited
		if got.err != nil || got.result.Running || got.result.TransferID != first.id ||
			!reflect.DeepEqual(got.result.Download, &sandrun.DownloadResult{Files: 1, Bytes: 7}) {
			t.Fatalf("in-flight status after eviction: %+v, %v", got.result, got.err)
		}
	})
}

func TestTransferStatusKnownIDCallerContext(t *testing.T) {
	t.Parallel()
	for _, code := range []connect.Code{connect.CodeDeadlineExceeded, connect.CodeCanceled} {
		for _, zeroWait := range []bool{false, true} {
			name := code.String()
			if zeroWait {
				// A zero wait on an already-ended caller context returns the
				// context error too: the caller has gone.
				name += "/zero_wait"
			}
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := New(Config{maxWait: time.Minute})
					defer s.Close()
					release := make(chan struct{})
					want := &sandrun.DownloadResult{Files: 1, Bytes: 7}
					tr, err := s.startTransfer("download", "", func(ctx context.Context, t *transfer) {
						select {
						case <-release:
							t.mu.Lock()
							t.download = want
							t.mu.Unlock()
						case <-ctx.Done():
						}
					})
					if err != nil {
						t.Fatal(err)
					}
					poll := func(ctx context.Context, wait *int) (transferResult, error) {
						_, r, err := s.transferStatus(ctx, nil, transferStatusArgs{TransferID: tr.id, WaitSeconds: wait})
						return r, err
					}
					if r, err := poll(t.Context(), new(0)); err != nil || !r.Running {
						t.Fatalf("poll before caller ends = %+v, %v", r, err)
					}

					ctx, cancel := context.WithTimeout(t.Context(), time.Second)
					defer cancel()
					var wait *int
					if zeroWait {
						wait = new(0)
						if code == connect.CodeCanceled {
							cancel()
						} else {
							time.Sleep(2 * time.Second)
						}
					} else {
						if code == connect.CodeCanceled {
							time.AfterFunc(time.Second/2, cancel)
						}
					}
					_, err = poll(ctx, wait)
					if err == nil || !strings.HasPrefix(err.Error(), code.String()+":") {
						t.Fatalf("transfer_status = %v, want %v", err, code)
					}

					if r, err := poll(t.Context(), new(0)); err != nil || !r.Running {
						t.Fatalf("poll after caller ended = %+v, %v", r, err)
					}
					close(release)
					<-tr.done
					r, err := poll(t.Context(), new(0))
					if err != nil || r.Running || !reflect.DeepEqual(r.Download, want) {
						t.Fatalf("poll after release = %+v, %v", r, err)
					}
				})
			})
		}
	}
}

// An ended caller gets its context error even when the transfer already failed,
// and the stored failure stays available to a fresh poll.
func TestTransferStatusKnownIDFailedTransferCallerContext(t *testing.T) {
	t.Parallel()
	for _, code := range []connect.Code{connect.CodeDeadlineExceeded, connect.CodeCanceled} {
		for _, wait := range []int{0, 1} {
			t.Run(fmt.Sprintf("%s/wait_%d", code, wait), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := New(Config{maxWait: time.Minute})
					defer s.Close()
					tr, err := s.startTransfer("download", "", func(_ context.Context, t *transfer) {
						t.mu.Lock()
						t.err = connect.NewError(connect.CodeFailedPrecondition, errors.New("fixture did not download"))
						t.mu.Unlock()
					})
					if err != nil {
						t.Fatal(err)
					}
					<-tr.done
					poll := func(ctx context.Context, wait int) error {
						_, _, err := s.transferStatus(ctx, nil, transferStatusArgs{TransferID: tr.id, WaitSeconds: &wait})
						return err
					}

					ctx, cancel := context.WithTimeout(t.Context(), time.Second)
					defer cancel()
					if code == connect.CodeCanceled {
						cancel()
					} else {
						time.Sleep(2 * time.Second)
					}
					if err := poll(ctx, wait); err == nil || !strings.HasPrefix(err.Error(), code.String()+":") {
						t.Fatalf("transfer_status = %v, want %v", err, code)
					}

					const want = "failed_precondition: fixture did not download"
					if err := poll(t.Context(), 0); err == nil || err.Error() != want {
						t.Fatalf("poll after caller ended = %v, want %q", err, want)
					}
				})
			})
		}
	}
}

// A caller deadline ends the poll even when the context has not published the
// error yet: a successful outcome that is ready at or after the deadline is late.
func TestTransferStatusKnownIDPendingCallerDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// deadline, finish and resume are relative to the start of the poll.
		// resume is when the waiting poll runs again after its wake-up, as
		// when the scheduler delays it. Zero means that it runs at once.
		deadline, finish, resume time.Duration
		wait                     int
		late                     bool
	}{
		{name: "passed before a zero wait", deadline: -time.Second, wait: 0, late: true},
		{name: "passed before a positive wait", deadline: -time.Second, wait: 1, late: true},
		{name: "outcome at the deadline", deadline: time.Second, finish: time.Second, wait: 10, late: true},
		{name: "outcome after the deadline", deadline: time.Second, finish: 2 * time.Second, wait: 10, late: true},
		{name: "outcome before the deadline", deadline: 2 * time.Second, finish: time.Second, wait: 10},
		{name: "outcome before the deadline, poll resumes after it", deadline: 2 * time.Second, finish: time.Second, resume: 3 * time.Second, wait: 10},
		{name: "outcome at the deadline, poll resumes after it", deadline: 2 * time.Second, finish: 2 * time.Second, resume: 3 * time.Second, wait: 10, late: true},
		{name: "outcome after the deadline, poll resumes after it", deadline: time.Second, finish: 2 * time.Second, resume: 3 * time.Second, wait: 10, late: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// The hook runs when the wait ends and holds the poll until
				// resumeAt, so the poll observes the outcome later than the
				// time at which the outcome was ready.
				var resumeAt time.Time
				s := New(Config{maxWait: time.Minute, afterTransferWait: func() {
					if d := time.Until(resumeAt); d > 0 {
						time.Sleep(d)
					}
				}})
				defer s.Close()
				want := &sandrun.DownloadResult{Files: 1, Bytes: 7}
				tr, err := s.startTransfer("download", "", func(ctx context.Context, t *transfer) {
					select {
					case <-time.After(tc.finish):
						t.mu.Lock()
						t.download = want
						t.mu.Unlock()
					case <-ctx.Done():
					}
				})
				if err != nil {
					t.Fatal(err)
				}
				if tc.finish == 0 {
					<-tr.done
				}
				var deadline atomic.Pointer[time.Time]
				at := time.Now().Add(tc.deadline)
				deadline.Store(&at)
				resumeAt = time.Now().Add(tc.resume)
				ctx := movableDeadlineContext{Context: t.Context(), deadline: &deadline}

				_, r, err := s.transferStatus(ctx, nil, transferStatusArgs{TransferID: tr.id, WaitSeconds: &tc.wait})
				if tc.late {
					if err == nil || !strings.HasPrefix(err.Error(), "deadline_exceeded:") || r.TransferID != "" {
						t.Fatalf("transfer_status = %+v, %v; want deadline_exceeded", r, err)
					}
				} else if err != nil || r.Running || !reflect.DeepEqual(r.Download, want) {
					t.Fatalf("transfer_status = %+v, %v; want the download result", r, err)
				}

				_, r, err = s.transferStatus(t.Context(), nil, transferStatusArgs{TransferID: tr.id})
				if err != nil || r.Running || !reflect.DeepEqual(r.Download, want) {
					t.Fatalf("poll with a fresh context = %+v, %v", r, err)
				}
			})
		})
	}
}

// A regular wait timeout still returns the current snapshot.
func TestTransferStatusKnownIDWaitTimeoutSnapshot(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := New(Config{maxWait: time.Minute})
		defer s.Close()
		tr, err := s.startTransfer("sync", "", func(ctx context.Context, _ *transfer) { <-ctx.Done() })
		if err != nil {
			t.Fatal(err)
		}
		// The synctest clock only advances while every goroutine is blocked, so
		// the elapsed fake time is exactly the wait that transfer_status honored.
		start := time.Now()
		_, r, err := s.transferStatus(t.Context(), nil, transferStatusArgs{TransferID: tr.id, WaitSeconds: new(1)})
		if err != nil || !r.Running || r.Progress == nil {
			t.Fatalf("status after wait timeout = %+v, %v", r, err)
		}
		if got := time.Since(start); got != time.Second {
			t.Fatalf("transfer_status waited %v, want exactly %v", got, time.Second)
		}
	})
}
