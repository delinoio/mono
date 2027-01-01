// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package ops_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func holdExecSave(t *testing.T, d *ops.Dispatcher) (<-chan struct{}, func()) {
	t.Helper()
	entered, release := make(chan struct{}), make(chan struct{})
	var enterOnce, releaseOnce sync.Once
	d.SetPersistHookForTest(func() {
		enterOnce.Do(func() { close(entered) })
		<-release
	})
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	return entered, unblock
}

func awaitExecSignal(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(waitBound):
		t.Fatalf("%s did not complete within %s", what, waitBound)
	}
}

func dispatchExecRequest(ctx context.Context, d *ops.Dispatcher, sandboxID string, msg proto.Message, s *sink) chan ops.Outcome {
	done := make(chan ops.Outcome, 1)
	go func() {
		done <- d.Handle(ctx, ops.Request{
			Frame: datapath.MustNewFrame(1, sandboxID, msg), SandboxID: sandboxID,
		}, s)
	}()
	return done
}

func waitExecOutcome(t *testing.T, done <-chan ops.Outcome) ops.Outcome {
	t.Helper()
	if out, ok := awaitOutcome(done, waitBound); ok {
		return out
	}
	t.Fatal("exec request did not return")
	return ops.Outcome{}
}

// signalDoneContext signals when the request reaches a cancellation-aware
// wait. A blocked save keeps it at the admission wait before any streaming.
type signalDoneContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *signalDoneContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func dispatchWaitingForSave(t *testing.T, ctx context.Context, e *env, msg proto.Message, s *sink) chan ops.Outcome {
	t.Helper()
	waitCtx := &signalDoneContext{Context: ctx, waiting: make(chan struct{})}
	done := dispatchExecRequest(waitCtx, e.d, e.sandbox, msg, s)
	awaitExecSignal(t, waitCtx.waiting, "request waiting for the exec save")
	return done
}

func assertExecRecords(t *testing.T, st *store.Store, ids ...string) {
	t.Helper()
	var records []struct {
		ExecID string `json:"exec_id"`
	}
	if err := st.LoadExecs(&records); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(records))
	for _, p := range records {
		got = append(got, p.ExecID)
	}
	slices.Sort(got)
	slices.Sort(ids)
	if !slices.Equal(got, ids) {
		t.Fatalf("durable exec IDs: %v, want %v", got, ids)
	}
}

func TestExecSaveLeavesManagerAndRunningExecAvailable(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	other := e.createSandbox()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	running := e.execReq("/bin/sleep", "60")
	running.SandboxId = other
	runningStarted := make(chan struct{})
	runningDone := dispatchExecRequest(ctx, e.d, other, running, &sink{onFrame: func(f *ownsandv1.DataFrame) {
		if f.GetExecEvent().GetStarted() != nil {
			close(runningStarted)
		}
	}})
	awaitExecSignal(t, runningStarted, "exec in the other sandbox")

	entered, unblock := holdExecSave(t, e.d)
	marker := filepath.Join(t.TempDir(), "starts")
	req := e.execReq("/bin/sh", "-c", `printf x >> "$1"`, "exec", marker)
	pending := dispatchExecRequest(ctx, e.d, e.sandbox, req, &sink{})
	awaitExecSignal(t, entered, "exec record write")

	managerDone := make(chan struct{})
	go func() {
		defer close(managerDone)
		if state, ok := e.m.State(e.sandbox); !ok || state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Errorf("state during write: %v, known %v", state, ok)
		}
		e.m.Touch(other)
		e.m.Tick(ctx, false)
	}()
	awaitExecSignal(t, managerDone, "State, Touch and Tick during a blocked write")

	attachCtx, stopAttach := context.WithCancel(ctx)
	defer stopAttach()
	attached := make(chan struct{})
	attach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: other, ExecId: running.GetExecId()}
	attachDone := dispatchExecRequest(attachCtx, e.d, other, attach, &sink{onFrame: func(f *ownsandv1.DataFrame) {
		if f.GetExecEvent().GetStarted() != nil {
			close(attached)
			stopAttach()
		}
	}})
	awaitExecSignal(t, attached, "attach to the running exec during a blocked write")
	if out := waitExecOutcome(t, attachDone); out.Error != nil {
		t.Fatalf("running exec attach: %+v", out)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("guest command started before the write: %v", err)
	}
	unblock()
	if out := waitExecOutcome(t, pending); !out.Finished || out.Error != nil {
		t.Fatalf("pending exec: %+v", out)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "x" {
		t.Fatalf("command start marker: %q, %v; want one start", data, err)
	}
	cancel()
	waitExecOutcome(t, runningDone)
}

func TestExecSaveBatchesAdmissionsBehindBlockedWrite(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var writes atomic.Int32
	e.d.SetPersistHookForTest(func() {
		if writes.Add(1) == 1 {
			close(entered)
			<-release
		}
	})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	first := e.execReq("/bin/true")
	requests := []chan ops.Outcome{dispatchExecRequest(ctx, e.d, e.sandbox, first, &sink{})}
	awaitExecSignal(t, entered, "first exec write")
	ids := []string{first.GetExecId()}
	for range 3 {
		req := e.execReq("/bin/true")
		requests = append(requests, dispatchWaitingForSave(t, ctx, e, req, &sink{}))
		ids = append(ids, req.GetExecId())
	}
	assertExecRecords(t, e.st)
	unblock()
	for _, request := range requests {
		if out := waitExecOutcome(t, request); !out.Finished || out.Error != nil {
			t.Fatalf("batched exec: %+v", out)
		}
	}
	assertExecRecords(t, e.st, ids...)
	if got := writes.Load(); got != 2 {
		t.Fatalf("record writes: %d, want one initial write and one batched write", got)
	}
}

func TestExecSaveFailureReachesWaitersAndReleasesEviction(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{maxHeldExecs: 1})
	old := e.execReq("/bin/true")
	if out, _, _ := e.handle(old, nil); !out.Finished || out.Error != nil {
		t.Fatalf("exec before eviction: %+v", out)
	}
	entered, unblock := holdExecSave(t, e.d)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	marker := filepath.Join(t.TempDir(), "starts")
	req := e.execReq("/bin/sh", "-c", `printf x >> "$1"`, "exec", marker)
	original := dispatchExecRequest(ctx, e.d, e.sandbox, req, &sink{})
	awaitExecSignal(t, entered, "replacement exec write")
	retry := dispatchWaitingForSave(t, ctx, e, req, &sink{})
	attach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: e.sandbox, ExecId: req.GetExecId()}
	attached := dispatchWaitingForSave(t, ctx, e, attach, &sink{})

	stopCtx, stop := context.WithCancel(ctx)
	defer stop()
	canceled := dispatchWaitingForSave(t, stopCtx, e, attach, &sink{})
	stop()
	if out := waitExecOutcome(t, canceled); out.Finished || out.Error != nil {
		t.Fatalf("canceled attach: %+v", out)
	}

	// Put a directory at the publication target to fail the atomic replace.
	path := e.st.Path(store.ExecsFile)
	backup := path + ".backup"
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	unblock()
	for _, done := range []chan ops.Outcome{original, retry, attached} {
		if out := waitExecOutcome(t, done); out.Finished || out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
			t.Fatalf("exec save failure: %+v", out)
		}
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("guest command reached a failed save: %v", err)
	}
	if _, kept := e.d.ExecContextErr(req.GetExecId()); kept || e.d.ExecEnded(req.GetExecId()) {
		t.Fatal("failed admission left an exec record")
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("failed save changed the publication target: %v", err)
	}
	if err := os.Rename(backup, path); err != nil {
		t.Fatal(err)
	}
	assertExecRecords(t, e.st, old.GetExecId())
	attach.ExecId = old.GetExecId()
	if out, _, _ := e.handle(attach, nil); !out.Finished || out.Error != nil {
		t.Fatalf("attach to the retained exec after failed replacement: %+v", out)
	}
	if out, _, _ := e.handle(req, nil); !out.Finished || out.Error != nil {
		t.Fatalf("retry after the write failure: %+v", out)
	}
	assertExecRecords(t, e.st, old.GetExecId(), req.GetExecId())
	if data, err := os.ReadFile(marker); err != nil || string(data) != "x" {
		t.Fatalf("command start marker: %q, %v; want one start", data, err)
	}
}

func TestExecSavePendingDuringSandboxEnd(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	entered, unblock := holdExecSave(t, e.d)
	marker := filepath.Join(t.TempDir(), "starts")
	req := e.execReq("/bin/sh", "-c", `printf x >> "$1"`, "exec", marker)
	response := &sink{}
	pending := dispatchExecRequest(ctx, e.d, e.sandbox, req, response)
	awaitExecSignal(t, entered, "exec record write")

	deleted := make(chan struct{})
	go func() {
		defer close(deleted)
		if _, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: e.sandbox}); err != nil {
			t.Errorf("delete sandbox during exec write: %v", err)
		}
	}()
	awaitExecSignal(t, deleted, "sandbox end during a blocked exec write")
	if e.d.ExecEnded(req.GetExecId()) {
		t.Fatal("pending exec was reported as accepted before the save")
	}

	unblock()
	if out := waitExecOutcome(t, pending); !out.Finished || out.Error != nil {
		t.Fatalf("exec in an ended sandbox: %+v", out)
	}
	ends := 0
	for _, frame := range response.frames {
		event := frame.GetExecEvent()
		if end := event.GetSandboxEnded(); end != nil {
			ends++
			if end.GetReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
				t.Errorf("sandbox end reason: %s", end.GetReason())
			}
		}
	}
	if ends != 1 || last(response.frames).GetExecEvent().GetSandboxEnded() == nil {
		t.Fatalf("want one terminal sandbox_ended event, got %v", response.frames)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("command started in the ended sandbox: %v", err)
	}
	assertExecRecords(t, e.st, req.GetExecId())
}

func TestExecRemovalFenceRejectsPendingAdmissionBeforeSave(t *testing.T) {
	t.Parallel()
	var gate *admittedSandboxes
	e := newEnvWith(t, envOptions{wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		gate = newAdmittedSandboxes(m)
		return gate
	}})
	t.Cleanup(gate.Release)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req := e.execReq("/bin/true")
	pending := dispatchExecRequest(ctx, e.d, e.sandbox, req, &sink{})
	awaitExecSignal(t, gate.admitted, "pending exec registration")
	retry := dispatchWaitingForSave(t, ctx, e, req, &sink{})

	e.d.FenceForRemoval()
	e.d.ResumeAfterFailedRemoval()
	gate.Release()
	for _, done := range []chan ops.Outcome{pending, retry} {
		if out := waitExecOutcome(t, done); out.Finished || out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
			t.Fatalf("exec registered before fence: %+v", out)
		}
	}
	assertExecRecords(t, e.st)
}
