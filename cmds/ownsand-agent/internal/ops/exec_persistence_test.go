// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package ops_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestExecSaveReleasesManagerAndBatchesPendingAdmissions(t *testing.T) {
	e, guests := newExecSaveEnv(t)
	otherSandbox := e.createSandbox()
	ctx, cancel := context.WithTimeout(t.Context(), waitBound)
	defer cancel()
	dir := t.TempDir()
	runningMarker := filepath.Join(dir, "running")
	finishRunning := filepath.Join(dir, "finish")
	running := e.execReq("/bin/sh", "-c", `touch "$1"; while [ ! -e "$2" ]; do sleep 0.02; done`, "exec", runningMarker, finishRunning)
	running.SandboxId = otherSandbox
	runningDone, runningResponse := startExecRecordRequest(ctx, e, running)
	if !waitUntil(waitBound, func() bool {
		_, err := os.Stat(runningMarker)
		return err == nil
	}) {
		t.Fatal("the other sandbox's command did not start")
	}
	before := guests.calls.Load()
	blocked, openGate, saves := blockNextExecSave(t, e.d)

	marker := filepath.Join(dir, "starts")
	first := e.execReq("/bin/sh", "-c", `printf x >> "$1"`, "exec", marker)
	firstDone, firstResponse := startExecRecordRequest(ctx, e, first)
	waitForExecRecordSignal(t, ctx, blocked, "first save")

	managerDone := make(chan struct{})
	go func() {
		e.m.State(e.sandbox)
		e.m.Touch(otherSandbox)
		e.m.Tick(ctx, false)
		close(managerDone)
	}()
	waitForExecRecordSignal(t, ctx, managerDone, "State, Touch and Tick")
	attachDone, runningAttach := startExecRecordRequest(ctx, e, &ownsandv1.AttachExecRequest{
		OrganizationId: orgID, SandboxId: otherSandbox, ExecId: running.GetExecId(),
	})
	if err := os.WriteFile(finishRunning, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitForExecRecordExit(t, ctx, runningDone, runningResponse)
	waitForExecRecordExit(t, ctx, attachDone, runningAttach)

	second := e.execReq("/bin/sh", "-c", ":")
	second.SandboxId = otherSandbox
	third := e.execReq("/bin/sh", "-c", ":")
	secondDone, secondResponse := startExecRecordRequest(ctx, e, second)
	thirdDone, thirdResponse := startExecRecordRequest(ctx, e, third)
	if !waitUntil(waitBound, func() bool {
		_, secondPending := e.d.ExecContextErr(second.GetExecId())
		_, thirdPending := e.d.ExecContextErr(third.GetExecId())
		return secondPending && thirdPending
	}) {
		t.Fatal("other execs could not register during the first save")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected no guest start before the save: %v", err)
	}
	if got := guests.calls.Load(); got != before {
		t.Fatalf("guest lookups during the blocked save = %d, want 0", got-before)
	}
	assertExecRecordIDs(t, e.st, running.GetExecId())

	openGate()
	waitForExecRecordExit(t, ctx, firstDone, firstResponse)
	waitForExecRecordExit(t, ctx, secondDone, secondResponse)
	waitForExecRecordExit(t, ctx, thirdDone, thirdResponse)
	if data, err := os.ReadFile(marker); err != nil || string(data) != "x" {
		t.Fatalf("command start marker: %q, %v; want one start", data, err)
	}
	if got := saves.Load(); got != 2 {
		t.Fatalf("save count = %d, want 2", got)
	}
	assertExecRecordIDs(t, e.st, running.GetExecId(), first.GetExecId(), second.GetExecId(), third.GetExecId())
}

func TestDetachedExecReportsAcceptanceAfterSave(t *testing.T) {
	e := newEnv(t)
	blocked, openGate, _ := blockNextExecSave(t, e.d)
	ctx, cancel := context.WithTimeout(t.Context(), waitBound)
	defer cancel()
	streamCtx, detach := context.WithCancel(ctx)
	defer detach()
	req := e.execReq("/bin/sh", "-c", ":")
	accepted := make(chan struct{})
	done := make(chan ops.Outcome, 1)
	go func() {
		done <- e.d.Handle(streamCtx, ops.Request{
			Frame:      datapath.MustNewFrame(1, e.sandbox, req),
			SandboxID:  e.sandbox,
			OnAccepted: func() { close(accepted) },
		}, &sink{})
	}()
	waitForExecRecordSignal(t, ctx, blocked, "pending exec save")
	detach()
	select {
	case <-done:
		t.Fatal("request returned before it could report acceptance")
	case <-accepted:
		t.Fatal("request reported acceptance before the save")
	case <-time.After(100 * time.Millisecond):
	}
	openGate()
	waitForExecRecordSignal(t, ctx, accepted, "detached exec acceptance")
	if out := waitForExecRecordOutcome(t, ctx, done); out.Error != nil {
		t.Fatalf("detached exec: %+v", out)
	}
	if !waitUntil(waitBound, func() bool { return e.d.ExecEnded(req.GetExecId()) }) {
		t.Fatal("accepted exec did not finish after its stream detached")
	}
	attachDone, response := startExecRecordRequest(ctx, e, &ownsandv1.AttachExecRequest{
		OrganizationId: orgID, SandboxId: e.sandbox, ExecId: req.GetExecId(),
	})
	waitForExecRecordExit(t, ctx, attachDone, response)
}

func TestPendingAttachUsesSandboxStateAfterSave(t *testing.T) {
	e := newEnv(t)
	blocked, openGate, _ := blockNextExecSave(t, e.d)
	ctx, cancel := context.WithTimeout(t.Context(), waitBound)
	defer cancel()
	req := e.execReq("/bin/sh", "-c", ":")
	execDone, original := startExecRecordRequest(ctx, e, req)
	waitForExecRecordSignal(t, ctx, blocked, "pending exec save")

	attachCtx := &recordWaitContext{Context: ctx, waiting: make(chan struct{})}
	attachDone, response := startExecRecordRequest(attachCtx, e, &ownsandv1.AttachExecRequest{
		OrganizationId: orgID, SandboxId: e.sandbox, ExecId: req.GetExecId(),
	})
	waitForExecRecordSignal(t, ctx, attachCtx.waiting, "attach waiting for the save")
	if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: e.sandbox}); err != nil {
		t.Fatal(err)
	}
	openGate()
	select {
	case out := <-attachDone:
		if out.Error != nil || out.Finished || last(response.frames).GetExecEvent().GetPaused() == nil {
			t.Fatalf("attach after the save of a paused exec: %+v %v", out, response.frames)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("attach stayed open after the exec record was saved for a paused sandbox")
	}
	if _, err := e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: e.sandbox}); err != nil {
		t.Fatal(err)
	}
	if out := waitForExecRecordOutcome(t, ctx, execDone); !out.Finished {
		t.Fatalf("exec did not finish after resume: %+v", out)
	}
	requireCleanExit(t, original.frames)
}

func TestPendingExecDoesNotRenewIdleTTL(t *testing.T) {
	base := time.Now()
	mgrClock := &clock{frozen: base}
	e := newEnvWith(t, envOptions{createTime: base, idleTTL: time.Minute, managerNow: mgrClock.Now})
	blocked, openGate, _ := blockNextExecSave(t, e.d)
	ctx, cancel := context.WithTimeout(t.Context(), waitBound)
	defer cancel()
	marker := filepath.Join(t.TempDir(), "starts")
	req := e.execReq("/bin/sh", "-c", `printf x >> "$1"`, "exec", marker)
	done, response := startExecRecordRequest(ctx, e, req)
	waitForExecRecordSignal(t, ctx, blocked, "pending exec save")
	deadline := e.m.StateEntry(e.sandbox).GetIdleDeadline().AsTime()

	mgrClock.Advance(2 * time.Minute)
	e.m.Tick(ctx, false)
	if e.d.HasRunningExec(e.sandbox) {
		t.Error("pending exec counted as running during the save")
	}
	if entry := e.m.StateEntry(e.sandbox); entry.GetIdleDeadline().AsTime().After(deadline) {
		t.Fatalf("tick moved the idle deadline to %v while the save was blocked", entry.GetIdleDeadline().AsTime())
	}
	if !waitUntil(waitBound, func() bool {
		return e.m.StateEntry(e.sandbox).GetState() == ownsandv1.SandboxState_SANDBOX_STATE_DELETED
	}) {
		t.Fatal("idle expiry did not finish while the save was blocked")
	}

	openGate()
	if out := waitForExecRecordOutcome(t, ctx, done); !out.Finished {
		t.Fatalf("exec of an expired sandbox: %+v", out)
	}
	if ended := last(response.frames).GetExecEvent().GetSandboxEnded(); ended.GetReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("want idle expiry result, got %v", response.frames)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("command started after idle expiry: %v", err)
	}
}

func TestExecSavedAfterDeadlineCannotStartBeforeTick(t *testing.T) {
	for _, tc := range []struct {
		name    string
		idle    time.Duration
		advance time.Duration
		reason  ownsandv1.SandboxEndReason
	}{
		{"idle", time.Minute, time.Minute, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED},
		{"maximum", time.Hour, time.Hour, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := time.Now()
			mgrClock := &clock{frozen: base}
			var guests *execSaveGuestObserver
			e := newEnvWith(t, envOptions{
				createTime: base, idleTTL: tc.idle, managerNow: mgrClock.Now,
				wrap: func(m *sandboxes.Manager) ops.Sandboxes {
					guests = &execSaveGuestObserver{Manager: m}
					return guests
				},
			})
			blocked, openGate, _ := blockNextExecSave(t, e.d)
			ctx, cancel := context.WithTimeout(t.Context(), waitBound)
			defer cancel()
			req := e.execReq("/bin/sh", "-c", ":")
			done, response := startExecRecordRequest(ctx, e, req)
			waitForExecRecordSignal(t, ctx, blocked, "pending exec save")
			if tc.reason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
				// Keep the idle deadline ahead of the maximum deadline.
				mgrClock.Advance(time.Minute)
				e.m.Touch(e.sandbox)
				mgrClock.Advance(tc.advance - time.Minute)
			} else {
				mgrClock.Advance(tc.advance)
			}
			openGate()
			if !waitUntil(waitBound, func() bool { return guests.calls.Load() > 0 }) {
				t.Fatal("forwarding did not check the guest after the save")
			}
			if got := guests.granted.Load(); got != 0 {
				t.Fatalf("guest lookups granted after expiry = %d, want 0", got)
			}
			if e.d.HasRunningExec(e.sandbox) {
				t.Fatal("an exec denied at the deadline counts as running")
			}

			e.m.Tick(ctx, false)
			if out := waitForExecRecordOutcome(t, ctx, done); !out.Finished {
				t.Fatalf("exec of an expired sandbox: %+v", out)
			}
			if ended := last(response.frames).GetExecEvent().GetSandboxEnded(); ended.GetReason() != tc.reason {
				t.Fatalf("want %v, got %v", tc.reason, response.frames)
			}
		})
	}
}

func TestExecSaveFailureSharesResultAndReleasesReservedSlot(t *testing.T) {
	e := newEnvWith(t, envOptions{maxHeldExecs: 1})
	kept := e.execReq("/bin/sh", "-c", ":")
	out, frames, _ := e.handle(kept, nil)
	if !out.Finished {
		t.Fatalf("setup exec: %+v", out)
	}
	requireCleanExit(t, frames)
	blocked, openGate, _ := blockNextExecSave(t, e.d)
	ctx, cancel := context.WithTimeout(t.Context(), waitBound)
	defer cancel()
	marker := filepath.Join(t.TempDir(), "starts")
	req := e.execReq("/bin/sh", "-c", `printf x >> "$1"`, "exec", marker)
	original, _ := startExecRecordRequest(ctx, e, req)
	waitForExecRecordSignal(t, ctx, blocked, "failing save")

	retryCtx := &recordWaitContext{Context: ctx, waiting: make(chan struct{})}
	retry, _ := startExecRecordRequest(retryCtx, e, req)
	attachCtx := &recordWaitContext{Context: ctx, waiting: make(chan struct{})}
	attach, _ := startExecRecordRequest(attachCtx, e, &ownsandv1.AttachExecRequest{
		OrganizationId: orgID, SandboxId: e.sandbox, ExecId: req.GetExecId(),
	})
	waitForExecRecordSignal(t, ctx, retryCtx.waiting, "retry waiting for the save")
	waitForExecRecordSignal(t, ctx, attachCtx.waiting, "attach waiting for the save")

	restore := obstructExecRecordSave(t, e.st)
	openGate()
	for _, done := range []<-chan ops.Outcome{original, retry, attach} {
		out := waitForExecRecordOutcome(t, ctx, done)
		if out.Finished || out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
			t.Fatalf("request waiting on a failed save: %+v", out)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected no guest start after the failure: %v", err)
	}
	if _, kept := e.d.ExecContextErr(req.GetExecId()); kept {
		t.Fatal("failed admission still has an exec record")
	}
	restore()
	assertExecRecordIDs(t, e.st, kept.GetExecId())
	attachResult, response := startExecRecordRequest(ctx, e, &ownsandv1.AttachExecRequest{
		OrganizationId: orgID, SandboxId: e.sandbox, ExecId: kept.GetExecId(),
	})
	waitForExecRecordExit(t, ctx, attachResult, response)
	retryResult, retryResponse := startExecRecordRequest(ctx, e, req)
	waitForExecRecordExit(t, ctx, retryResult, retryResponse)
	if data, err := os.ReadFile(marker); err != nil || string(data) != "x" {
		t.Fatalf("command start marker: %q, %v; want one start", data, err)
	}
	assertExecRecordIDs(t, e.st, kept.GetExecId(), req.GetExecId())
}

func TestExecSaveRechecksEvictionAfterEarlierBatchFails(t *testing.T) {
	e := newEnvWith(t, envOptions{maxHeldExecs: 2})
	kept := e.execReq("/bin/sh", "-c", ":")
	out, frames, _ := e.handle(kept, nil)
	if !out.Finished {
		t.Fatalf("setup exec: %+v", out)
	}
	requireCleanExit(t, frames)
	ctx, cancel := context.WithTimeout(t.Context(), waitBound)
	defer cancel()
	started := make(chan int, 2)
	releaseFirst, releaseSecond := make(chan struct{}), make(chan struct{})
	openFirst := sync.OnceFunc(func() { close(releaseFirst) })
	openSecond := sync.OnceFunc(func() { close(releaseSecond) })
	t.Cleanup(openFirst)
	t.Cleanup(openSecond)
	var saves int
	e.d.SetPersistHookForTest(func() {
		saves++
		switch saves {
		case 1:
			started <- 1
			<-releaseFirst
		case 2:
			started <- 2
			<-releaseSecond
		}
	})
	waitForSave := func(want int) {
		t.Helper()
		select {
		case got := <-started:
			if got != want {
				t.Fatalf("save = %d, want %d", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for save %d", want)
		}
	}

	first := e.execReq("/bin/sh", "-c", ":")
	firstDone, _ := startExecRecordRequest(ctx, e, first)
	waitForSave(1)
	second := e.execReq("/bin/sh", "-c", ":")
	secondDone, secondResponse := startExecRecordRequest(ctx, e, second)
	if !waitUntil(waitBound, func() bool {
		_, pending := e.d.ExecContextErr(second.GetExecId())
		return pending
	}) {
		t.Fatal("second exec did not register before the first save failed")
	}

	restore := obstructExecRecordSave(t, e.st)
	openFirst()
	if out := waitForExecRecordOutcome(t, ctx, firstDone); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("failed first exec: %+v", out)
	}
	waitForSave(2)
	restore()
	openSecond()
	waitForExecRecordExit(t, ctx, secondDone, secondResponse)
	attachDone, response := startExecRecordRequest(ctx, e, &ownsandv1.AttachExecRequest{
		OrganizationId: orgID, SandboxId: e.sandbox, ExecId: kept.GetExecId(),
	})
	waitForExecRecordExit(t, ctx, attachDone, response)
	assertExecRecordIDs(t, e.st, kept.GetExecId(), second.GetExecId())
}

// obstructExecRecordSave forces an atomic replacement to fail even as root.
func obstructExecRecordSave(t *testing.T, st *store.Store) func() {
	t.Helper()
	path := st.Path(store.ExecsFile)
	backup := path + ".backup"
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(backup, path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSandboxEndWhileExecRecordIsPending(t *testing.T) {
	e, guests := newExecSaveEnv(t)
	ctx, cancel := context.WithTimeout(t.Context(), waitBound)
	defer cancel()
	blocked, openGate, _ := blockNextExecSave(t, e.d)
	marker := filepath.Join(t.TempDir(), "starts")
	req := e.execReq("/bin/sh", "-c", `printf x >> "$1"`, "exec", marker)
	original, response := startExecRecordRequest(ctx, e, req)
	waitForExecRecordSignal(t, ctx, blocked, "pending save")

	deleted := make(chan error, 1)
	go func() {
		_, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: e.sandbox})
		deleted <- err
	}()
	select {
	case err := <-deleted:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("sandbox delete waited for the blocked exec save")
	}
	if e.d.ExecEnded(req.GetExecId()) {
		t.Fatal("pending record reported as an accepted and ended exec")
	}

	openGate()
	if out := waitForExecRecordOutcome(t, ctx, original); !out.Finished {
		t.Fatalf("exec of a deleted sandbox: %+v", out)
	}
	var ended int
	for _, frame := range response.frames {
		if event := frame.GetExecEvent().GetSandboxEnded(); event != nil {
			ended++
			if event.GetReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
				t.Fatalf("sandbox end reason: %v", event.GetReason())
			}
		}
	}
	if ended != 1 || !e.d.ExecEnded(req.GetExecId()) {
		t.Fatalf("expected one sandbox_ended event and a kept result, got %v", response.frames)
	}
	if last(response.frames).GetExecEvent().GetSandboxEnded() == nil {
		t.Fatalf("expected terminal sandbox_ended, got %v", response.frames)
	}
	e.d.Close()
	if got := guests.calls.Load(); got != 0 {
		t.Fatalf("guest lookups for a pending exec of an ended sandbox = %d, want 0", got)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected no command start after the sandbox ended: %v", err)
	}
	assertExecRecordIDs(t, e.st, req.GetExecId())
}

type execSaveGuestObserver struct {
	*sandboxes.Manager
	calls   atomic.Int32
	granted atomic.Int32
}

func (s *execSaveGuestObserver) Guest(id string) (*guestclient.Client, bool) {
	return s.observeGuest(s.Manager.Guest(id))
}

func (s *execSaveGuestObserver) GuestForExecStart(id string, markStarted func()) (*guestclient.Client, bool) {
	return s.observeGuest(s.Manager.GuestForExecStart(id, markStarted))
}

func (s *execSaveGuestObserver) observeGuest(guest *guestclient.Client, ok bool) (*guestclient.Client, bool) {
	if ok {
		s.granted.Add(1)
	}
	s.calls.Add(1)
	return guest, ok
}

func newExecSaveEnv(t *testing.T) (*env, *execSaveGuestObserver) {
	t.Helper()
	var guestObserver *execSaveGuestObserver
	e := newEnvWith(t, envOptions{wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		guestObserver = &execSaveGuestObserver{Manager: m}
		return guestObserver
	}})
	return e, guestObserver
}

func blockNextExecSave(t *testing.T, d *ops.Dispatcher) (<-chan struct{}, func(), *atomic.Int32) {
	t.Helper()
	blocked := make(chan struct{})
	release := make(chan struct{})
	openGate := sync.OnceFunc(func() { close(release) })
	t.Cleanup(openGate)
	var saves atomic.Int32
	d.SetPersistHookForTest(func() {
		if saves.Add(1) == 1 {
			close(blocked)
			<-release
		}
	})
	return blocked, openGate, &saves
}

// recordWaitContext signals when a request evaluates the cancellation arm of
// its wait for the record. The caller keeps the save blocked until that point.
type recordWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *recordWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func startExecRecordRequest(ctx context.Context, e *env, payload interface {
	proto.Message
	GetSandboxId() string
}) (<-chan ops.Outcome, *sink) {
	s := &sink{}
	done := make(chan ops.Outcome, 1)
	go func() {
		sandboxID := payload.GetSandboxId()
		frame := datapath.MustNewFrame(1, sandboxID, payload)
		done <- e.d.Handle(ctx, ops.Request{Frame: frame, SandboxID: sandboxID}, s)
	}()
	return done, s
}

func waitForExecRecordSignal(t *testing.T, ctx context.Context, signal <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-signal:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %s", description)
	}
}

func waitForExecRecordOutcome(t *testing.T, ctx context.Context, done <-chan ops.Outcome) ops.Outcome {
	t.Helper()
	select {
	case out := <-done:
		return out
	case <-ctx.Done():
		t.Fatal("exec record request did not finish")
		return ops.Outcome{}
	}
}

func waitForExecRecordExit(t *testing.T, ctx context.Context, done <-chan ops.Outcome, response *sink) {
	t.Helper()
	if out := waitForExecRecordOutcome(t, ctx, done); !out.Finished {
		t.Fatalf("exec stream did not finish: %+v", out)
	}
	requireCleanExit(t, response.frames)
}

func assertExecRecordIDs(t *testing.T, st *store.Store, want ...string) {
	t.Helper()
	var records []struct {
		ExecID string `json:"exec_id"`
	}
	if err := st.LoadExecs(&records); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(records))
	for _, record := range records {
		got = append(got, record.ExecID)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("saved exec IDs = %v, want %v", got, want)
	}
}
