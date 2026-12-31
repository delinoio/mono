// SPDX-License-Identifier: FSL-1.1-ALv2

package devsession

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

func TestExecCompletionExpiresWithoutAnotherClaim(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := &Handler{timing: Timing{StreamLimit: 2 * time.Second, WriteGracePeriod: time.Second}}
		key := execCompletionKey{organizationID: "org", sessionID: "session", execID: "exec"}
		if !h.claimExecCompletion(key) {
			t.Fatal("first observation did not claim completion")
		}
		time.Sleep(10*time.Minute + 3*time.Second - time.Nanosecond)
		if h.claimExecCompletion(key) {
			t.Fatal("duplicate observation claimed completion before the replay and relay window ended")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if _, found := h.execCompletions.Load(key); found {
			t.Fatal("completion claim survived expiry")
		}
	})
}

func TestExecCompletionKeyIncludesOrganizationAndSession(t *testing.T) {
	t.Parallel()
	var h Handler
	for _, key := range []execCompletionKey{
		{organizationID: "org", sessionID: "session", execID: "exec"},
		{organizationID: "another org", sessionID: "session", execID: "exec"},
		{organizationID: "org", sessionID: "another session", execID: "exec"},
	} {
		if !h.claimExecCompletion(key) || h.claimExecCompletion(key) {
			t.Errorf("completion key %+v did not accept exactly one claim", key)
		}
	}
}

const (
	testSandbox    = "sandbox"
	testWriteKey   = testSandbox + "/write"
	secondWriteKey = testSandbox + "/second"
	thirdWriteKey  = testSandbox + "/third"
)

type testFileWrite struct{ ownsandclient.FileWrite }

func acquireTestWrite(t *testing.T, w *writes, sandboxID, key string) *writeEntry {
	t.Helper()
	e, err := w.acquire(t.Context(), sandboxID, key, "/file", false)
	if err != nil {
		t.Fatal(err)
	}
	if e.fw == nil {
		e.fw = testFileWrite{}
	}
	return e
}

func checkCachedWrite(t *testing.T, w *writes, want *writeEntry) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if got := w.entries[testWriteKey]; got != want {
		t.Fatalf("cached write = %p, want %p", got, want)
	}
}

func TestWriteExpiresWithoutAnotherAcquire(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := newWrites()
		e := acquireTestWrite(t, w, testSandbox, testWriteKey)
		w.release(testWriteKey, e, false, nil)

		time.Sleep(19 * time.Minute)
		checkCachedWrite(t, w, e)
		time.Sleep(time.Minute)
		synctest.Wait()
		checkCachedWrite(t, w, nil)
	})
}

func TestWriteRefreshSurvivesExpiryDuringChunk(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := newWrites()
		e := acquireTestWrite(t, w, testSandbox, testWriteKey)
		w.release(testWriteKey, e, false, nil)

		time.Sleep(19 * time.Minute)
		continuation := acquireTestWrite(t, w, testSandbox, testWriteKey)
		if continuation != e {
			t.Errorf("continuation = %p, want original entry %p", continuation, e)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		checkCachedWrite(t, w, e)
		w.release(testWriteKey, continuation, false, nil)
		synctest.Wait()
		checkCachedWrite(t, w, e)

		time.Sleep(writeIdle - time.Nanosecond)
		checkCachedWrite(t, w, e)
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		checkCachedWrite(t, w, nil)
	})
}

func TestWriteFailureDoesNotRefreshExpiry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := newWrites()
		e := acquireTestWrite(t, w, testSandbox, testWriteKey)
		w.release(testWriteKey, e, false, nil)

		time.Sleep(19 * time.Minute)
		continuation := acquireTestWrite(t, w, testSandbox, testWriteKey)
		w.release(testWriteKey, continuation, false, connect.NewError(connect.CodeUnavailable, errors.New("upload unavailable")))
		time.Sleep(time.Minute)
		synctest.Wait()
		checkCachedWrite(t, w, nil)
	})
}

func TestWriteTerminalReleasePreservesReplacement(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		finished bool
		err      error
	}{
		{name: "finalized", finished: true},
		{name: "guest not found", err: connect.NewError(connect.CodeNotFound, errors.New("write expired"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWrites()
				original := acquireTestWrite(t, w, testSandbox, testWriteKey)
				w.release(testWriteKey, original, false, nil)

				time.Sleep(19 * time.Minute)
				terminal := acquireTestWrite(t, w, testSandbox, testWriteKey)
				w.release(testWriteKey, terminal, tc.finished, tc.err)
				checkCachedWrite(t, w, nil)

				replacement := acquireTestWrite(t, w, testSandbox, testWriteKey)
				w.release(testWriteKey, replacement, false, nil)
				if replacement == original {
					t.Fatal("replacement reused the removed entry")
				}
				time.Sleep(time.Minute)
				// Run a stale callback as if it had already started when the timer stopped.
				w.expire(testWriteKey, original)
				checkCachedWrite(t, w, replacement)
			})
		})
	}
}

func TestWriteWaitHonorsContext(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		deadline bool
		want     error
	}{
		{name: "cancel", want: context.Canceled},
		{name: "deadline", deadline: true, want: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWrites()
				active := acquireTestWrite(t, w, testSandbox, testWriteKey)
				defer w.release(testWriteKey, active, false, nil)

				var ctx context.Context
				var cancel context.CancelFunc
				if tc.deadline {
					ctx, cancel = context.WithTimeout(t.Context(), time.Second)
				} else {
					ctx, cancel = context.WithCancel(t.Context())
				}
				defer cancel()
				result := make(chan error, 1)
				go func() {
					entry, err := w.acquire(ctx, testSandbox, testWriteKey, "/file", false)
					if err == nil {
						w.release(testWriteKey, entry, false, nil)
					}
					result <- err
				}()
				synctest.Wait()
				select {
				case err := <-result:
					t.Fatalf("waiter returned before context ended: %v", err)
				default:
				}

				if tc.deadline {
					time.Sleep(time.Second)
				} else {
					cancel()
				}
				synctest.Wait()
				select {
				case err := <-result:
					if !errors.Is(err, tc.want) {
						t.Fatalf("waiter error = %v, want %v", err, tc.want)
					}
				default:
					t.Fatal("waiter did not return while the active chunk held the entry")
				}
				checkCachedWrite(t, w, active)

				if _, err := w.acquire(ctx, "new", "new/write", "/file", false); !errors.Is(err, tc.want) {
					t.Fatalf("new write with ended context = %v, want %v", err, tc.want)
				}
			})
		})
	}
}

func TestWriteFailedSetupDoesNotBindPath(t *testing.T) {
	t.Parallel()
	w := newWrites()
	entry, err := w.acquire(t.Context(), testSandbox, testWriteKey, "/file", false)
	if err != nil {
		t.Fatal(err)
	}
	w.release(testWriteKey, entry, false, errors.New("setup failed"))
	checkCachedWrite(t, w, nil)

	retry, err := w.acquire(t.Context(), testSandbox, testWriteKey, "/other", false)
	if err != nil {
		t.Fatal(err)
	}
	w.release(testWriteKey, retry, false, errors.New("setup failed"))
}

func fillTestWriteCap(t *testing.T) (*writes, *writeEntry) {
	t.Helper()
	w := newWrites()
	w.limitPerSandbox = 2
	first := acquireTestWrite(t, w, testSandbox, testWriteKey)
	w.release(testWriteKey, first, false, nil)
	second := acquireTestWrite(t, w, testSandbox, secondWriteKey)
	w.release(secondWriteKey, second, false, nil)
	return w, first
}

func checkWriteCounts(t *testing.T, w *writes, entries int, bySandbox map[string]int) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.entries) != entries || !maps.Equal(w.openBySandbox, bySandbox) {
		t.Fatalf("entries=%d counts=%v, want entries=%d counts=%v", len(w.entries), w.openBySandbox, entries, bySandbox)
	}
}

func TestWriteCapRejectsNewKey(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w, _ := fillTestWriteCap(t)
		entry, err := w.acquire(t.Context(), testSandbox, thirdWriteKey, "/file", false)
		var rpcErr *connect.Error
		if entry != nil || !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeResourceExhausted ||
			rpcErr.Message() != "too many open file writes for this sandbox" {
			t.Fatalf("new write at capacity returned entry %p and error %v", entry, err)
		}
		checkWriteCounts(t, w, 2, map[string]int{testSandbox: 2})
	})
}

func TestWriteCapAllowsExistingKey(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w, original := fillTestWriteCap(t)
		existing := acquireTestWrite(t, w, testSandbox, testWriteKey)
		w.release(testWriteKey, existing, false, nil)
		if existing != original {
			t.Fatal("existing write did not reuse its entry at capacity")
		}
		checkWriteCounts(t, w, 2, map[string]int{testSandbox: 2})
	})
}

func TestWriteCapFreesOnExpiryAndFinish(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w, _ := fillTestWriteCap(t)
		first := acquireTestWrite(t, w, testSandbox, testWriteKey)
		w.release(testWriteKey, first, true, nil)
		checkWriteCounts(t, w, 1, map[string]int{testSandbox: 1})
		time.Sleep(writeIdle)
		synctest.Wait()
		checkWriteCounts(t, w, 0, nil)
		for _, key := range []string{thirdWriteKey, testSandbox + "/fourth"} {
			entry := acquireTestWrite(t, w, testSandbox, key)
			w.release(key, entry, false, nil)
		}
		checkWriteCounts(t, w, 2, map[string]int{testSandbox: 2})
	})
}

func TestWriteCapFreesOnNotFound(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w, original := fillTestWriteCap(t)
		first := acquireTestWrite(t, w, testSandbox, testWriteKey)
		w.release(testWriteKey, first, false, connect.NewError(connect.CodeNotFound, errors.New("write expired")))

		replacement := acquireTestWrite(t, w, testSandbox, thirdWriteKey)
		w.release(thirdWriteKey, replacement, false, nil)
		w.expire(testWriteKey, original)
		checkWriteCounts(t, w, 2, map[string]int{testSandbox: 2})
	})
}

func TestWriteCapPerSandbox(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w, _ := fillTestWriteCap(t)
		const otherSandbox = "other"
		const otherKey = otherSandbox + "/write"
		entry := acquireTestWrite(t, w, otherSandbox, otherKey)
		w.release(otherKey, entry, false, nil)
		checkWriteCounts(t, w, 3, map[string]int{testSandbox: 2, otherSandbox: 1})
	})
}

// finishTestWrite finishes a write, as a successful final chunk does.
func finishTestWrite(t *testing.T, w *writes, key string) {
	t.Helper()
	e := acquireTestWrite(t, w, testSandbox, key)
	w.release(key, e, true, nil)
}

// fillTestWriteCapAfterFinish finishes the write at testWriteKey and then
// opens writes up to the limit of 2.
func fillTestWriteCapAfterFinish(t *testing.T) *writes {
	t.Helper()
	w := newWrites()
	w.limitPerSandbox = 2
	finishTestWrite(t, w, testWriteKey)
	for _, key := range []string{secondWriteKey, thirdWriteKey} {
		e := acquireTestWrite(t, w, testSandbox, key)
		w.release(key, e, false, nil)
	}
	checkWriteCounts(t, w, 2, map[string]int{testSandbox: 2})
	return w
}

func checkWriteCapRejected(t *testing.T, w *writes, key, path string, final bool) {
	t.Helper()
	entry, err := w.acquire(t.Context(), testSandbox, key, path, final)
	var rpcErr *connect.Error
	if entry != nil || !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeResourceExhausted ||
		rpcErr.Message() != "too many open file writes for this sandbox" {
		t.Fatalf("acquire(%s, %s, final=%t) at capacity returned entry %p and error %v", key, path, final, entry, err)
	}
	checkWriteCounts(t, w, 2, map[string]int{testSandbox: 2})
}

func TestWriteCapReplaysFinishedFinalChunk(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := fillTestWriteCapAfterFinish(t)
		for range 2 {
			entry, err := w.acquire(t.Context(), testSandbox, testWriteKey, "/file", true)
			if err != nil {
				t.Fatalf("replay of a finished write at capacity: %v", err)
			}
			// The replay is not an open write.
			checkWriteCounts(t, w, 3, map[string]int{testSandbox: 2})
			entry.fw = testFileWrite{}
			w.release(testWriteKey, entry, true, nil)
			checkWriteCounts(t, w, 2, map[string]int{testSandbox: 2})
		}
	})
}

func TestWriteCapKeepsReplayFailureAndDropsReplayEntry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := fillTestWriteCapAfterFinish(t)
		entry, err := w.acquire(t.Context(), testSandbox, testWriteKey, "/file", true)
		if err != nil {
			t.Fatal(err)
		}
		entry.fw = testFileWrite{}
		// OwnSand rejects a final chunk with other finish fields.
		w.release(testWriteKey, entry, false, connect.NewError(connect.CodeFailedPrecondition, errors.New("other finish fields")))
		checkWriteCounts(t, w, 2, map[string]int{testSandbox: 2})
		// The original request can still replay.
		entry, err = w.acquire(t.Context(), testSandbox, testWriteKey, "/file", true)
		if err != nil {
			t.Fatalf("replay after a rejected final chunk: %v", err)
		}
		entry.fw = testFileWrite{}
		w.release(testWriteKey, entry, true, nil)
		checkWriteCounts(t, w, 2, map[string]int{testSandbox: 2})
	})
}

func TestWriteCapRejectsWhatIsNotAReplay(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := fillTestWriteCapAfterFinish(t)
		// A new write ID is rejected, also with a final chunk.
		checkWriteCapRejected(t, w, testSandbox+"/new", "/file", true)
		checkWriteCapRejected(t, w, testSandbox+"/new", "/file", false)
		// A finished write accepts only the final chunk that replays it.
		checkWriteCapRejected(t, w, testWriteKey, "/file", false)
		// Another sandbox has no record of this write ID.
		other := "other/write"
		entry, err := w.acquire(t.Context(), "other", other, "/file", true)
		if err != nil {
			t.Fatalf("other sandbox below its limit: %v", err)
		}
		w.release(other, entry, false, errors.New("setup failed"))
		checkWriteCounts(t, w, 2, map[string]int{testSandbox: 2})
	})
}

func TestWriteCapReplayKeepsPathBinding(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := fillTestWriteCapAfterFinish(t)
		entry, err := w.acquire(t.Context(), testSandbox, testWriteKey, "/other", true)
		var rpcErr *connect.Error
		if entry != nil || !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeInvalidArgument {
			t.Fatalf("replay with another path returned entry %p and error %v, want invalid_argument", entry, err)
		}
		checkWriteCounts(t, w, 2, map[string]int{testSandbox: 2})
	})
}

func TestWriteCapReplayEndsWithRetention(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := fillTestWriteCapAfterFinish(t)
		time.Sleep(finishRetention - time.Nanosecond)
		entry, err := w.acquire(t.Context(), testSandbox, testWriteKey, "/file", true)
		if err != nil {
			t.Fatalf("replay just before the retention ends: %v", err)
		}
		entry.fw = testFileWrite{}
		// A replay does not extend the retention.
		w.release(testWriteKey, entry, true, nil)
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		checkWriteCapRejected(t, w, testWriteKey, "/file", true)
		w.mu.Lock()
		defer w.mu.Unlock()
		if len(w.finished) != 0 || len(w.finishedOrder) != 0 {
			t.Fatalf("expired record survived: %v %v", w.finished, w.finishedOrder)
		}
	})
}

func TestWriteCapReplayEndsWhenOwnSandForgetsTheWrite(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := fillTestWriteCapAfterFinish(t)
		entry, err := w.acquire(t.Context(), testSandbox, testWriteKey, "/file", true)
		if err != nil {
			t.Fatal(err)
		}
		entry.fw = testFileWrite{}
		w.release(testWriteKey, entry, false, connect.NewError(connect.CodeNotFound, errors.New("write expired")))
		checkWriteCapRejected(t, w, testWriteKey, "/file", true)
	})
}

func TestFinishedWritesAreBounded(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := newWrites()
		for i := range maxFinishedWrites + 10 {
			w.recordFinished(fmt.Sprintf("%s/%d", testSandbox, i), "/file")
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		// Count without pruning: the bound must hold right after the insertion.
		if len(w.finished) != maxFinishedWrites || len(w.finishedOrder) != maxFinishedWrites {
			t.Fatalf("records = %d, order = %d, want %d", len(w.finished), len(w.finishedOrder), maxFinishedWrites)
		}
		if _, ok := w.finished[testSandbox+"/0"]; ok {
			t.Fatal("the oldest record survived")
		}
		if _, ok := w.finished[fmt.Sprintf("%s/%d", testSandbox, maxFinishedWrites+9)]; !ok {
			t.Fatal("the newest record was evicted")
		}
	})
}
