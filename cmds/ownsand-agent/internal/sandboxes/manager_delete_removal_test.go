// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestDeleteRefusesUnknownAndTrackedSandboxesDuringRemoval(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, time.Hour).GetSandboxId()
	unknown := e.createCmd(1, time.Hour, time.Hour).GetSandboxId()
	sb := e.m.sandboxes[id]
	canceled := false
	sb.createCancel = func() { canceled = true }

	if err := e.m.fenceSnapshotImports(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkUnchanged := checkNoDeleteWrites(t, e, id)
	for _, deleteID := range []string{unknown, id} {
		entry, err := e.m.Delete(t.Context(), &ownsandv1.DeleteSandboxCommand{SandboxId: deleteID})
		requireFailedPrecondition(t, err)
		if entry != nil {
			t.Errorf("refused Delete returned %v", entry)
		}
	}
	checkUnchanged()
	if canceled || sb.ending {
		t.Error("refused Delete canceled a create or marked it as ending")
	}
	if e.m.StateEntry(unknown) != nil {
		t.Error("refused Delete left a marker in memory")
	}
	if _, err := os.Stat(e.st.Path(store.SandboxesDir, unknown+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat of refused delete marker = %v, want not exist", err)
	}
}

func TestDeleteRechecksAdmissionAfterWaitingForSandboxCommand(t *testing.T) {
	for _, tc := range []struct {
		name     string
		removing bool
		want     ownsandv1.ErrorCode
	}{
		{"device removal", true, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION},
		{"replaced record", false, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id := e.create(time.Hour, time.Hour).GetSandboxId()
			sb := e.m.sandboxes[id]
			lookedUp := make(chan struct{})
			// The cancel callback tells the test when Delete found the record
			// under m.mu. Keep cmdMu held until the admission state changes.
			sb.createCancel = func() { close(lookedUp) }
			sb.cmdMu.Lock()
			unlock := sync.OnceFunc(sb.cmdMu.Unlock)
			defer unlock()
			checkUnchanged := checkNoDeleteWrites(t, e, id)

			done := make(chan error, 1)
			go func() {
				entry, err := e.m.Delete(t.Context(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
				if entry != nil {
					t.Errorf("refused Delete returned %v", entry)
				}
				done <- err
			}()
			select {
			case <-lookedUp:
			case <-time.After(5 * time.Second):
				t.Fatal("Delete did not reach the sandbox lookup")
			}
			if tc.removing {
				if err := e.m.fenceSnapshotImports(t.Context()); err != nil {
					t.Fatal(err)
				}
			} else {
				// Keep the same ID but transfer ownership to a different record.
				e.m.mu.Lock()
				e.m.sandboxes[id] = &sandbox{rec: sb.rec}
				e.m.mu.Unlock()
			}
			unlock()

			select {
			case err := <-done:
				var ce *CommandError
				if !errors.As(err, &ce) || ce.Code != tc.want {
					t.Errorf("Delete error = %v, want %v", err, tc.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Delete did not return after the command lock was released")
			}
			checkUnchanged()
		})
	}
}

func TestRemoveAllWaitsForAdmittedDeleteBeforeWipe(t *testing.T) {
	e := newEnv(t)
	id := e.create(time.Hour, time.Hour).GetSandboxId()
	sb := e.m.sandboxes[id]
	started, block := make(chan struct{}), make(chan struct{})
	e.rt.deleteStarted, e.rt.deleteBlock = started, block
	release := sync.OnceFunc(func() { close(block) })
	// Register the join after newEnv so that it runs before the store and
	// manager cleanup, whichever way the test ends.
	var workers workerGroup
	t.Cleanup(func() { workers.cleanup(t, release, fixtureWorkerJoinBound) })

	deleted := make(chan error, 1)
	workers.start(func() {
		_, err := e.m.Delete(t.Context(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
		deleted <- err
	})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("Delete did not enter runtime teardown")
	}
	if sb.cmdMu.TryLock() {
		sb.cmdMu.Unlock()
		t.Error("Delete released the sandbox command lock during teardown")
	}

	// Seed the removal-owned state that the wipe must delete besides the
	// sandbox record: VM, snapshot, image and update files and the exec and
	// status records.
	seedRemovalOwnedState(t, e.st)

	removed := make(chan error, 1)
	workers.start(func() {
		if err := e.removeAllAndWipe(t.Context()); err != nil {
			removed <- err
			return
		}
		// Check the wipe itself before Reset, which would hide data that the
		// wipe left behind. Report through the channel because t.Fatal must
		// not run off the test goroutine.
		if err := checkRemovalOwnedStateWiped(e.st, id); err != nil {
			removed <- err
			return
		}
		removed <- e.st.Reset()
	})
	// Wait for RemoveAll to fence admission while Delete holds cmdMu.
	deadline := time.Now().Add(5 * time.Second)
	for !time.Now().After(deadline) {
		e.m.mu.Lock()
		removing := e.m.removing
		e.m.mu.Unlock()
		if removing {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if time.Now().After(deadline) {
		t.Fatal("RemoveAll did not close admission")
	}
	if got := persistedRecord(t, e.st, id).State; got != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Errorf("record while teardown is blocked = %v, want DELETING", got)
	}
	release()

	for _, done := range []<-chan error{deleted, removed} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("teardown or removal did not finish")
		}
	}
	if calls := e.rt.deleteCallCount(); calls != 1 {
		t.Errorf("runtime Delete calls = %d, want 1", calls)
	}
	entries, err := os.ReadDir(e.st.Dir())
	if err != nil || len(entries) != 1 || entries[0].Name() != store.EnrollmentLockFile {
		t.Errorf("state after removal = %v, %v, want only %s", entries, err, store.EnrollmentLockFile)
	}
}

// fixtureWorkerJoinBound bounds how long a test cleanup waits for the workers
// that the test started.
const fixtureWorkerJoinBound = 5 * time.Second

// workerGroup tracks goroutines that a test starts and that use test-owned
// state, such as the store. Completion is observable through the wait group,
// not through the workers' result channels, so the cleanup can join workers
// whose results the test body already consumed.
type workerGroup struct {
	wg sync.WaitGroup
}

// start runs fn on its own goroutine and tracks it.
func (g *workerGroup) start(fn func()) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		fn()
	}()
}

// cleanup releases the gate that blocks the workers, then waits at most bound
// for every started worker. It reports a worker that does not finish, and
// runs on every exit path of the test, including t.Fatal.
func (g *workerGroup) cleanup(t testing.TB, release func(), bound time.Duration) {
	t.Helper()
	release()
	finished := make(chan struct{})
	go func() {
		g.wg.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(bound):
		t.Errorf("fixture workers did not finish within %v of the release", bound)
	}
}

// TestWorkerGroupCleanupJoinsStartedWorkersBeforeEarlierCleanup checks the
// ordering that TestRemoveAllWaitsForAdmittedDeleteBeforeWipe relies on with
// controlled workers: a cleanup registered earlier, like the store cleanup,
// runs only after the release and after every started worker returned.
func TestWorkerGroupCleanupJoinsStartedWorkersBeforeEarlierCleanup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		workers int
		// consume reads each worker result before cleanup, like the normal
		// path of the fixture.
		consume bool
	}{
		{"only Delete started", 1, false},
		{"both workers started", 2, false},
		{"results consumed before cleanup", 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu     sync.Mutex
				events []string
			)
			record := func(event string) {
				mu.Lock()
				defer mu.Unlock()
				events = append(events, event)
			}
			t.Run("body", func(t *testing.T) {
				// Registered first, so it runs last, like the store cleanup.
				t.Cleanup(func() { record("store cleanup") })
				block := make(chan struct{})
				release := sync.OnceFunc(func() {
					record("release")
					close(block)
				})
				var workers workerGroup
				t.Cleanup(func() { workers.cleanup(t, release, fixtureWorkerJoinBound) })
				results := make([]chan struct{}, tc.workers)
				for i := range results {
					results[i] = make(chan struct{}, 1)
					workers.start(func() {
						<-block
						// Keep the worker running after the release, like
						// Delete saving terminal state.
						time.Sleep(20 * time.Millisecond)
						record(fmt.Sprintf("worker %d done", i))
						results[i] <- struct{}{}
					})
				}
				if tc.consume {
					release()
					for _, result := range results {
						<-result
					}
				}
			})
			mu.Lock()
			defer mu.Unlock()
			if len(events) < 2 || events[0] != "release" || events[len(events)-1] != "store cleanup" {
				t.Fatalf("cleanup events = %v, want release first and store cleanup last", events)
			}
			if got, want := len(events), tc.workers+2; got != want {
				t.Errorf("cleanup events = %v, want %d entries with every worker done before store cleanup", events, want)
			}
		})
	}
}

func TestWorkerGroupCleanupBoundsAWorkerThatNeverFinishes(t *testing.T) {
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	var workers workerGroup
	workers.start(func() { <-stuck })
	rec := &failureRecorder{}
	released := false
	workers.cleanup(rec, func() { released = true }, 20*time.Millisecond)
	if !released || !rec.failed {
		t.Errorf("released = %v, failed = %v, want both true", released, rec.failed)
	}
}

// failureRecorder is a testing.TB that records Errorf instead of failing the
// real test.
type failureRecorder struct {
	testing.TB
	failed bool
}

func (r *failureRecorder) Helper()               {}
func (r *failureRecorder) Errorf(string, ...any) { r.failed = true }

// removalOwnedFiles are the seeded state paths below the state directory that
// device removal owns, outside the sandbox record.
var removalOwnedFiles = [][]string{
	{store.SandboxesDir, "leftover.tmp"},
	{store.SnapshotsDir, "snap", "disk"},
	{store.VMsDir, "vm", "rootfs"},
	{store.ImagesDir, "base.img"},
	{store.UpdateDir, "download"},
	{store.ExecsFile},
	{store.StatusFile},
}

func seedRemovalOwnedState(t *testing.T, st *store.Store) {
	t.Helper()
	for _, parts := range removalOwnedFiles {
		path := st.Path(parts...)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("seed"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// checkRemovalOwnedStateWiped reports removal-owned data that is still on disk
// after the wipe. The identity and agent.json stay, and the state
// subdirectories stay as empty directories.
func checkRemovalOwnedStateWiped(st *store.Store, id string) error {
	var errs []error
	if _, err := os.Stat(st.Path(store.SandboxesDir, id+".json")); !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, fmt.Errorf("sandbox record after wipe: stat = %v, want not exist", err))
	}
	for _, parts := range removalOwnedFiles {
		if _, err := os.Lstat(st.Path(parts...)); !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("%s after wipe: lstat = %v, want not exist", filepath.Join(parts...), err))
		}
	}
	for _, sub := range []string{store.SandboxesDir, store.SnapshotsDir, store.VMsDir, store.ImagesDir, store.UpdateDir} {
		entries, err := os.ReadDir(st.Path(sub))
		if err != nil || len(entries) != 0 {
			errs = append(errs, fmt.Errorf("state subdirectory %s after wipe = %v, %v, want empty", sub, entries, err))
		}
	}
	if _, err := os.Stat(st.Path(store.AgentFile)); err != nil {
		errs = append(errs, fmt.Errorf("agent.json after wipe: %w, want kept", err))
	}
	return errors.Join(errs...)
}

func checkNoDeleteWrites(t *testing.T, e *env, id string) func() {
	t.Helper()
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	agentPath := e.st.Path(store.AgentFile)
	recordPath := e.st.Path(store.SandboxesDir, id+".json")
	agent, record := read(agentPath), read(recordPath)
	count := e.out.count()
	return func() {
		t.Helper()
		if !bytes.Equal(agent, read(agentPath)) || !bytes.Equal(record, read(recordPath)) {
			t.Error("refused Delete changed the agent revision or sandbox record")
		}
		if e.out.count() != count || e.rt.deleteCallCount() != 0 {
			t.Error("refused Delete sent a sandbox update or entered runtime teardown")
		}
	}
}
