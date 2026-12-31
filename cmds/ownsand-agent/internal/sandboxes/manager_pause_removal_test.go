// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"runtime/pprof"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestQueuedPauseResumeRechecksAdmission(t *testing.T) { //nolint:paralleltest // Not parallel: checks goroutine stacks across the process.
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *Manager, string, context.CancelFunc)
		code   ownsandv1.ErrorCode
	}{
		{"removal", func(t *testing.T, m *Manager, _ string, _ context.CancelFunc) {
			if err := m.fenceSnapshotImports(t.Context()); err != nil {
				t.Fatal(err)
			}
		}, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION},
		{"cancellation", func(_ *testing.T, _ *Manager, _ string, cancel context.CancelFunc) {
			cancel()
		}, ownsandv1.ErrorCode_ERROR_CODE_ABORTED},
		{"replacement", func(_ *testing.T, m *Manager, id string, _ context.CancelFunc) {
			m.mu.Lock()
			m.sandboxes[id] = &sandbox{rec: m.sandboxes[id].rec}
			m.mu.Unlock()
		}, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND},
	} {
		for _, action := range []string{"pause", "resume"} {
			t.Run(tc.name+"/"+action, func(t *testing.T) {
				e := newEnv(t)
				e.rt.snapshotViaHelper = true
				running := e.create(time.Hour, time.Hour)
				id := running.GetSandboxId()
				pause := &ownsandv1.PauseSandboxCommand{SandboxId: id}
				resume := &ownsandv1.ResumeSandboxCommand{SandboxId: id}
				updates := e.out.count()

				restore := failRevisions(t, e.st)
				e.rt.resumeErr = errors.New("resume rejected")
				snapID, _ := uuidv7.NewString()
				entry, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
				requireSnapshotFailedClean(t, e, snapID, entry, err)
				restore()
				paused, pauses, resumes := e.rt.vmState(id)
				if !paused || !proto.Equal(e.m.StateEntry(id), running) || e.out.count() != updates {
					t.Fatal("failed snapshot did not leave an unreported pause")
				}

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				type result struct {
					entry *ownsandv1.SandboxStateEntry
					err   error
				}
				done := make(chan result, 1)
				func() {
					sb := e.m.sandboxes[id]
					sb.cmdMu.Lock()
					defer sb.cmdMu.Unlock()
					go func() {
						var entry *ownsandv1.SandboxStateEntry
						var err error
						if action == "pause" {
							entry, err = e.m.Pause(ctx, pause)
						} else {
							entry, err = e.m.Resume(ctx, resume)
						}
						done <- result{entry, err}
					}()
					waitForPauseResumeCommandLock(t)
					tc.change(t, e.m, id, cancel)
				}()

				select {
				case res := <-done:
					var ce *CommandError
					if res.entry != nil || !errors.As(res.err, &ce) || ce.Code != tc.code {
						t.Errorf("queued %s returned %v, %v, want no state and %v", action, res.entry, res.err, tc.code)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("queued command did not finish")
				}
				if p, a, r := e.rt.vmState(id); p != paused || a != pauses || r != resumes {
					t.Error("refused command reached the runtime")
				}
				if !proto.Equal(e.m.StateEntry(id), running) || e.out.count() != updates {
					t.Error("refused command changed or published sandbox state")
				}
				agent, err := e.st.LoadAgent()
				if err != nil || agent.RevisionCounter != running.GetRevision().GetCounter() {
					t.Errorf("refused command changed the durable revision: %v, %v", agent, err)
				}
				if tc.name == "cancellation" {
					e.m.Tick(t.Context(), false)
					update := e.out.lastEntry(id)
					if e.out.count() != updates+1 || update.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED ||
						update.GetRevision().GetCounter() != running.GetRevision().GetCounter()+1 {
						t.Fatalf("tick published %v and %d updates, want one newer PAUSED", update, e.out.count()-updates)
					}
				}
			})
		}
	}
}

// Wait for the command to finish its lookup and block on cmdMu before changing admission.
func waitForPauseResumeCommandLock(t *testing.T) {
	t.Helper()
	buf := make([]byte, 64<<10)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		n := runtime.Stack(buf, true)
		if n == len(buf) {
			buf = make([]byte, len(buf)*2)
			continue
		}
		for trace := range strings.SplitSeq(string(buf[:n]), "\n\n") {
			header, _, _ := strings.Cut(trace, "\n")
			if (strings.Contains(header, "sync.Mutex.Lock") || strings.Contains(header, "semacquire")) &&
				strings.Contains(trace, "(*Manager).pauseResume") {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("pause or resume did not wait on the sandbox command lock")
}

// pauseResumeWorkerLabelKey is the goroutine label that marks the worker of one
// pause or resume command, so that a test can tell its own worker from the
// workers that parallel tests run.
const pauseResumeWorkerLabelKey = "ownsand_test_pause_resume_worker"

var pauseResumeWorkerLabels atomic.Uint64

// nextPauseResumeWorkerLabel returns a label value that no other command uses.
func nextPauseResumeWorkerLabel() string {
	return fmt.Sprintf("worker-%d", pauseResumeWorkerLabels.Add(1))
}

// waitForPauseResumeWorkerLockWait waits until the goroutine that carries the
// worker label, and no other goroutine, is blocked on a mutex inside
// Manager.pauseResume. The blocked mutex is the sandbox command lock, which
// the test holds and no other lock contends at that point. It fails the test
// after five seconds; the caller releases the lock.
func waitForPauseResumeWorkerLockWait(t *testing.T, worker string) {
	t.Helper()
	label := fmt.Sprintf("%q:%q", pauseResumeWorkerLabelKey, worker)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		var profile strings.Builder
		// Debug level 1 is the only goroutine profile format that prints the
		// goroutine labels.
		if err := pprof.Lookup("goroutine").WriteTo(&profile, 1); err != nil {
			t.Fatalf("read the goroutine profile: %v", err)
		}
		for group := range strings.SplitSeq(profile.String(), "\n\n") {
			if strings.Contains(group, label) &&
				strings.Contains(group, "(*Manager).pauseResume") &&
				strings.Contains(group, "runtime_SemacquireMutex") {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("worker %s did not wait on the sandbox command lock", worker)
}
