// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package ops_test

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"google.golang.org/protobuf/proto"
)

func TestExecPersistenceDoesNotBlockSandboxManager(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	other := e.createSandbox()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	running := e.execReq("/bin/sh", "-c", "sleep 60")
	running.SandboxId = other
	activeSink, activeStarted := startedSink()
	startPersistenceRequest(ctx, e, other, running, activeSink)
	if !activeStarted() {
		t.Fatal("exec in the other sandbox did not start")
	}
	marker := filepath.Join(t.TempDir(), "starts")
	req := e.execReq("/bin/sh", "-c", `printf x >> "$1"`, "exec", marker)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	e.d.SetPersistHookForTest(func() {
		close(entered)
		<-release
	})
	result := make(chan ops.Outcome, 1)
	go func() {
		out, _, _ := e.handle(req, nil)
		result <- out
	}()
	select {
	case <-entered:
	case <-time.After(waitBound):
		t.Fatal("exec did not reach the record write")
	}
	managerDone := make(chan struct{})
	go func() {
		e.m.State(other)
		e.m.Touch(other)
		e.m.Tick(context.Background(), false)
		close(managerDone)
	}()
	select {
	case <-managerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("sandbox manager waited for the record write")
	}
	attach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: other, ExecId: running.GetExecId()}
	attachSink, attachStarted := startedSink()
	startPersistenceRequest(ctx, e, other, attach, attachSink)
	if !attachStarted() {
		t.Fatal("attach to running exec waited for another exec's record write")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("before the record was saved, expected no command start: %v", err)
	}
	unblock()
	select {
	case out := <-result:
		if !out.Finished || out.Error != nil {
			t.Fatalf("exec after saving its record: %+v", out)
		}
	case <-time.After(waitBound):
		t.Fatal("exec did not finish")
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "x" {
		t.Fatalf("command start marker: %q, %v; want one start", data, err)
	}
}

func TestExecPersistenceBatchesRegistrations(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	gates := make(chan chan struct{}, 3)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.d.SetPersistHookForTest(func() {
		release := make(chan struct{})
		gates <- release
		select {
		case <-release:
		case <-ctx.Done():
		}
	})
	first := e.execReq("/bin/sh", "-c", "true")
	firstDone := startPersistenceRequest(ctx, e, e.sandbox, first, &sink{})
	firstWrite := awaitPersistenceValue(t, gates)
	second, third := e.execReq("/bin/sh", "-c", "true"), e.execReq("/bin/sh", "-c", "true")
	secondDone := startPersistenceRequest(ctx, e, e.sandbox, second, &sink{})
	thirdDone := startPersistenceRequest(ctx, e, e.sandbox, third, &sink{})
	if !waitUntil(waitBound, func() bool {
		_, secondKept := e.d.ExecContextErr(second.GetExecId())
		_, thirdKept := e.d.ExecContextErr(third.GetExecId())
		return secondKept && thirdKept
	}) {
		t.Fatal("other execs did not register while the first save was blocked")
	}
	close(firstWrite)
	secondWrite := awaitPersistenceValue(t, gates)
	checkPersistedExecIDs(t, e, first.GetExecId())
	if out := awaitPersistenceValue(t, firstDone); !out.Finished {
		t.Fatalf("first exec while the second write was blocked: %+v", out)
	}
	close(secondWrite)
	for _, done := range []<-chan ops.Outcome{secondDone, thirdDone} {
		if out := awaitPersistenceValue(t, done); !out.Finished {
			t.Fatalf("batched exec: %+v", out)
		}
	}
	checkPersistedExecIDs(t, e, first.GetExecId(), second.GetExecId(), third.GetExecId())
}

func TestExecPersistenceAcceptsAfterRequestCancellation(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	marker := filepath.Join(t.TempDir(), "starts")
	req := e.execReq("/bin/sh", "-c", `printf x >> "$1"`, "exec", marker)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	e.d.SetPersistHookForTest(func() {
		close(entered)
		<-release
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	accepted := 0
	done := make(chan ops.Outcome, 1)
	go func() {
		done <- e.d.Handle(ctx, ops.Request{
			Frame:      datapath.MustNewFrame(1, e.sandbox, req),
			SandboxID:  e.sandbox,
			OnAccepted: func() { accepted++ },
		}, &sink{})
	}()
	awaitPersistenceValue(t, entered)
	cancel()
	select {
	case out := <-done:
		t.Fatalf("request returned before recording acceptance: %+v", out)
	case <-time.After(100 * time.Millisecond):
	}
	unblock()
	out := awaitPersistenceValue(t, done)
	if out.Error != nil || accepted != 1 {
		t.Fatalf("canceled request outcome %+v, acceptance calls %d; want one acceptance", out, accepted)
	}
	if !waitUntil(waitBound, func() bool { return e.d.ExecEnded(req.GetExecId()) }) {
		t.Fatal("exec did not end after the request was canceled")
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "x" {
		t.Fatalf("command start marker: %q, %v; want one start", data, err)
	}
}

func TestExecPersistenceFailureRollsBackForAllWaiters(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{maxHeldExecs: 1})
	old := e.execReq("/bin/sh", "-c", "true")
	if out, _, _ := e.handle(old, nil); !out.Finished {
		t.Fatalf("exec whose result is kept at capacity: %+v", out)
	}
	req := e.execReq("/bin/sh", "-c", "true")
	attach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: e.sandbox, ExecId: req.GetExecId()}
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	e.d.SetPersistHookForTest(func() {
		close(entered)
		<-release
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	requestDone := startPersistenceRequest(ctx, e, e.sandbox, req, &sink{})
	awaitPersistenceValue(t, entered)
	retryCtx, retryWaiting := newDirectRecordWaitContext(ctx)
	retryDone := startPersistenceRequest(retryCtx, e, e.sandbox, req, &sink{})
	awaitPersistenceValue(t, retryWaiting)
	attachCtx, attachWaiting := newDirectRecordWaitContext(ctx)
	attachDone := startPersistenceRequest(attachCtx, e, e.sandbox, attach, &sink{})
	awaitPersistenceValue(t, attachWaiting)

	restore := obstructExecRecordWrite(t, e.st.Path(store.ExecsFile))
	defer restore()
	unblock()
	for _, done := range []<-chan ops.Outcome{requestDone, retryDone, attachDone} {
		requireExecRecordFailure(t, done)
	}
	restore()
	e.d.SetPersistHookForTest(nil)
	checkPersistedExecIDs(t, e, old.GetExecId())
	if _, kept := e.d.ExecContextErr(req.GetExecId()); kept || e.d.ExecEnded(req.GetExecId()) {
		t.Fatal("failed registration left a record")
	}
	attach.ExecId = old.GetExecId()
	if out, _, _ := e.handle(attach, nil); !out.Finished {
		t.Fatalf("attach to the restored exec result: %+v", out)
	}
	if out, _, _ := e.handle(req, nil); !out.Finished {
		t.Fatalf("retry after a failed write: %+v", out)
	}
	checkPersistedExecIDs(t, e, old.GetExecId(), req.GetExecId())
}

func TestExecPersistenceKeepsSandboxEndWhilePending(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	marker := filepath.Join(t.TempDir(), "starts")
	req := e.execReq("/bin/sh", "-c", `printf x >> "$1"`, "exec", marker)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	e.d.SetPersistHookForTest(func() {
		close(entered)
		<-release
	})
	ctx, cancel := context.WithTimeout(context.Background(), waitBound)
	t.Cleanup(cancel)
	response := &sink{}
	result := startPersistenceRequest(ctx, e, e.sandbox, req, response)
	awaitPersistenceValue(t, entered)
	if _, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: e.sandbox}); err != nil {
		t.Fatal(err)
	}
	unblock()
	out := awaitPersistenceValue(t, result)
	wantReason := ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER
	// The kept log supplies a Started event before its terminal event even
	// when the dispatcher did not forward the command to the guest.
	if !out.Finished || len(response.frames) != 2 ||
		response.frames[0].GetExecEvent().GetStarted().GetExecId() != req.GetExecId() ||
		response.frames[1].GetExecEvent().GetSandboxEnded().GetReason() != wantReason {
		t.Fatalf("want started and one sandbox_ended event, got %+v, %v", out, response.frames)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected no command start: %v", err)
	}
	checkPersistedExecIDs(t, e, req.GetExecId())
}

func TestExecPersistenceFenceRejectsQueuedRegistration(t *testing.T) {
	t.Parallel()
	e, gate, req, marker := newExecSweepFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	e.d.SetPersistHookForTest(func() {
		close(entered)
		<-release
	})
	swept := make(chan struct{})
	go func() {
		e.d.Sweep()
		close(swept)
	}()
	awaitPersistenceValue(t, entered)
	ctx, cancel := context.WithTimeout(context.Background(), waitBound)
	t.Cleanup(cancel)
	done := startPersistenceRequest(ctx, e, e.sandbox, req, &sink{})
	awaitPersistenceValue(t, gate.admitted)
	fenced := make(chan struct{})
	go func() {
		e.d.FenceForRemoval()
		close(fenced)
	}()
	unblock()
	awaitPersistenceValue(t, swept)
	awaitPersistenceValue(t, fenced)
	e.d.SetPersistHookForTest(nil)

	path := e.st.Path(store.ExecsFile)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	gate.Release()
	requireExecRecordFailure(t, done)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("exec records after the wipe and rejected registration: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected no start for the rejected exec: %v", err)
	}
	e.d.ResumeAfterFailedRemoval()
	if out, _, _ := e.handle(req, nil); !out.Finished || out.Error != nil {
		t.Fatalf("retry after resuming writes: %+v", out)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "x" {
		t.Fatalf("command start marker after retry: %q, %v; want one start", data, err)
	}
}

func TestExecPersistenceFailedSweepRollsBackPendingRegistration(t *testing.T) {
	t.Parallel()
	e, gate, req, marker := newExecSweepFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), waitBound)
	t.Cleanup(cancel)
	done := startPersistenceRequest(ctx, e, e.sandbox, req, &sink{})
	awaitPersistenceValue(t, gate.admitted)
	restore := obstructExecRecordWrite(t, e.st.Path(store.ExecsFile))
	defer restore()
	e.d.Sweep()
	restore()
	gate.Release()
	requireExecRecordFailure(t, done)
	if _, kept := e.d.ExecContextErr(req.GetExecId()); kept || e.d.ExecEnded(req.GetExecId()) {
		t.Fatal("failed sweep left a record for the pending exec")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected no start after the failed sweep: %v", err)
	}
	if out, _, _ := e.handle(req, nil); !out.Finished || out.Error != nil {
		t.Fatalf("retry after a failed sweep: %+v", out)
	}
}

func TestExecPersistenceCloseWaitsForBlockedSave(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	marker := filepath.Join(t.TempDir(), "starts")
	req := e.execReq("/bin/sh", "-c", `printf x >> "$1"`, "exec", marker)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	e.d.SetPersistHookForTest(func() {
		close(entered)
		<-release
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := startPersistenceRequest(ctx, e, e.sandbox, req, &sink{})
	awaitPersistenceValue(t, entered)
	closed := make(chan struct{})
	go func() {
		e.d.Close()
		close(closed)
	}()
	if !waitUntil(waitBound, func() bool {
		err, kept := e.d.ExecContextErr(req.GetExecId())
		return kept && err == context.Canceled
	}) {
		t.Fatal("dispatcher did not cancel the exec during shutdown")
	}
	select {
	case <-closed:
		t.Fatal("dispatcher returned before the in-flight save")
	default:
	}
	cancel()
	unblock()
	awaitPersistenceValue(t, closed)
	if out := awaitPersistenceValue(t, done); out.Error != nil {
		t.Fatalf("exec result after dispatcher shutdown: %+v", out)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected no start after shutdown: %v", err)
	}
	checkPersistedExecIDs(t, e, req.GetExecId())
}

// newExecSweepFixture makes a kept result due for retention and gates the
// next admission after registration so only Sweep or the fence can see it.
func newExecSweepFixture(t *testing.T) (*env, *admittedSandboxes, *ownsandv1.ExecRequest, string) {
	t.Helper()
	var gate *admittedSandboxes
	e := newEnvWith(t, envOptions{frozenClock: true, wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		gate = newAdmittedSandboxes(m)
		gate.claimed.Store(true)
		return gate
	}})
	t.Cleanup(gate.Release)
	if out, _, _ := e.handle(e.execReq("/bin/sh", "-c", "true"), nil); !out.Finished || out.Error != nil {
		t.Fatalf("exec whose record will expire: %+v", out)
	}
	if !waitUntil(waitBound, func() bool { return !e.d.ExecRecordWriterRunningForTest() }) {
		t.Fatal("previous record writer did not exit")
	}
	e.clk.Advance(11 * time.Minute)
	gate.claimed.Store(false)
	marker := filepath.Join(t.TempDir(), "starts")
	req := e.execReq("/bin/sh", "-c", `printf x >> "$1"`, "exec", marker)
	id, err := uuidv7.FromTime(e.clk.Now(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	req.ExecId = id.String()
	return e, gate, req, marker
}

func requireExecRecordFailure(t *testing.T, done <-chan ops.Outcome) {
	t.Helper()
	if out := awaitPersistenceValue(t, done); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("waiter on failed write: %+v", out)
	}
}

func obstructExecRecordWrite(t *testing.T, path string) func() {
	t.Helper()
	backup := path + ".backup"
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return sync.OnceFunc(func() {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(backup, path); err != nil {
			t.Fatal(err)
		}
	})
}

func startPersistenceRequest(ctx context.Context, e *env, sandboxID string, req proto.Message, response *sink) <-chan ops.Outcome {
	result := make(chan ops.Outcome, 1)
	go func() {
		result <- e.d.Handle(ctx, ops.Request{
			Frame:     datapath.MustNewFrame(1, sandboxID, req),
			SandboxID: sandboxID,
		}, response)
	}()
	return result
}

func awaitPersistenceValue[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(waitBound):
		t.Fatal("timed out waiting for exec persistence test step")
		var zero T
		return zero
	}
}

func checkPersistedExecIDs(t *testing.T, e *env, ids ...string) {
	t.Helper()
	var records []struct {
		ExecID string `json:"exec_id"`
	}
	if err := e.st.LoadExecs(&records); err != nil {
		t.Fatal(err)
	}
	got := make(map[string]bool, len(records))
	for _, record := range records {
		got[record.ExecID] = true
	}
	if len(records) != len(ids) {
		t.Fatalf("stored exec records %v, want %v", records, ids)
	}
	for _, id := range ids {
		if !got[id] {
			t.Fatalf("stored exec records %v, missing %s", records, id)
		}
	}
}

// directRecordWaitContext signals when a direct request begins waiting for
// either its context or the shared record result.
type directRecordWaitContext struct {
	context.Context
	waiting func()
}

func newDirectRecordWaitContext(ctx context.Context) (context.Context, <-chan struct{}) {
	waiting := make(chan struct{})
	return directRecordWaitContext{Context: ctx, waiting: sync.OnceFunc(func() { close(waiting) })}, waiting
}

func (c directRecordWaitContext) Done() <-chan struct{} {
	c.waiting()
	return c.Context.Done()
}
