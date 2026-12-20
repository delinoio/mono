// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const createGateTimeout = 5 * time.Second

type gateCreateResult struct {
	entry *ownsandv1.SandboxStateEntry
	err   error
}

// blockingGate holds creates in BeginCreate until the test or cleanup releases it.
// entered receives one value per BeginCreate call that started waiting.
type blockingGate struct {
	entered  chan struct{}
	released chan struct{}
	release  func()
	results  chan gateCreateResult
	workers  []<-chan struct{}
}

func newBlockingGate(t *testing.T, workerCount int) *blockingGate {
	released := make(chan struct{})
	g := &blockingGate{
		entered:  make(chan struct{}, workerCount),
		released: released,
		release:  sync.OnceFunc(func() { close(released) }),
		results:  make(chan gateCreateResult, workerCount),
	}
	// Tests construct the gate after newEnv so workers can finish before
	// cleanup closes the manager and removes its store.
	t.Cleanup(func() {
		g.release()
		timer := time.NewTimer(createGateTimeout)
		defer timer.Stop()
		for i, worker := range g.workers {
			select {
			case <-worker:
			case <-timer.C:
				t.Errorf("gate cleanup: create worker %d did not return within %s", i+1, createGateTimeout)
				return
			}
		}
	})
	return g
}

func (g *blockingGate) BeginCreate() (func(), error) {
	select {
	case g.entered <- struct{}{}:
	case <-g.released:
	}
	<-g.released
	return func() {}, nil
}

func (g *blockingGate) startCreate(ctx context.Context, m *Manager, cmd *ownsandv1.CreateSandboxCommand) {
	stopped := make(chan struct{})
	g.workers = append(g.workers, stopped)
	go func() {
		defer close(stopped)
		entry, err := m.Create(ctx, cmd)
		g.results <- gateCreateResult{entry, err}
	}()
}

func (g *blockingGate) waitEntry(ctx context.Context, stage string) error {
	var res gateCreateResult
	select {
	case <-g.entered:
		return nil
	case res = <-g.results:
	case <-ctx.Done():
		// Report the create result if it arrived by the time the wait expired.
		select {
		case res = <-g.results:
		default:
			return fmt.Errorf("%s: wait for gate entry: %w", stage, ctx.Err())
		}
	}
	if res.err != nil {
		return fmt.Errorf("%s: create returned before gate entry with entry %v: %w", stage, res.entry, res.err)
	}
	return fmt.Errorf("%s: create returned before gate entry with entry %v and no error", stage, res.entry)
}

func (g *blockingGate) requireEntry(t *testing.T, stage string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), createGateTimeout)
	defer cancel()
	if err := g.waitEntry(ctx, stage); err != nil {
		t.Fatal(err)
	}
}

func (g *blockingGate) waitResult(t *testing.T, stage string) gateCreateResult {
	t.Helper()
	select {
	case res := <-g.results:
		return res
	case <-time.After(createGateTimeout):
		t.Fatalf("%s: create did not return within %s", stage, createGateTimeout)
		return gateCreateResult{}
	}
}

type gateOperationResult[T any] struct {
	value T
	err   error
}

// runGateOperation runs fn, a call that competes with a create held at the gate,
// in a worker that the gate cleanup joins, and waits for it for at most timeout.
// The context that fn receives expires with the wait, so an operation that
// honors its context stops when the wait gives up. The returned error reports
// only a wait that expired; fn's own error is in the result.
func runGateOperation[T any](ctx context.Context, g *blockingGate, stage string, timeout time.Duration, fn func(context.Context) (T, error)) (gateOperationResult[T], error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stopped := make(chan struct{})
	g.workers = append(g.workers, stopped)
	done := make(chan gateOperationResult[T], 1)
	go func() {
		defer close(stopped)
		value, err := fn(ctx)
		done <- gateOperationResult[T]{value, err}
	}()
	select {
	case res := <-done:
		return res, nil
	case <-ctx.Done():
		// Report the operation result if it arrived by the time the wait expired.
		select {
		case res := <-done:
			return res, nil
		default:
			return gateOperationResult[T]{}, fmt.Errorf("%s: operation did not return within %s: %w", stage, timeout, ctx.Err())
		}
	}
}

// requireGateOperation fails the test when the competing operation does not
// return within createGateTimeout.
func requireGateOperation[T any](t *testing.T, g *blockingGate, stage string, fn func(context.Context) (T, error)) gateOperationResult[T] {
	t.Helper()
	res, err := runGateOperation(t.Context(), g, stage, createGateTimeout, fn)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestCreateGateRecheckAfterConcurrentDelete(t *testing.T) {
	e := newEnv(t)
	gate := newBlockingGate(t, 1)
	e.m.SetCreateGate(gate)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	gate.startCreate(t.Context(), e.m, cmd)
	gate.requireEntry(t, "create before concurrent delete")
	deleted := requireGateOperation(t, gate, "concurrent delete", func(ctx context.Context) (*ownsandv1.SandboxStateEntry, error) {
		return e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: cmd.GetSandboxId()})
	})
	del, err := deleted.value, deleted.err
	if err != nil || del.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("delete %v %v", del, err)
	}
	if entries := e.m.StateReport(1, nil).GetSandboxes(); len(entries) != 1 ||
		entries[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED ||
		entries[0].GetRevision().GetCounter() != del.GetRevision().GetCounter() {
		t.Fatalf("state report after delete = %v, want only the saved delete marker", entries)
	}
	gate.release()
	res := gate.waitResult(t, "create after concurrent delete")
	var ce *CommandError
	if !errors.As(res.err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("create after concurrent delete: %v", res.err)
	}
	if n := e.rt.startCount(); n != 0 {
		t.Fatalf("VM starts after delete = %d, want 0", n)
	}
	if got, _ := e.m.State(cmd.GetSandboxId()); got != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("record state %v, want DELETED", got)
	}
}

func TestStateReportDropsRejectedCreateReceipt(t *testing.T) {
	e := newEnv(t)
	// The commands are valid, but the device has no capacity to admit them.
	e.m.SetLimits(&ownsandv1.DeviceLimits{})
	cmd := e.createCmd(1, time.Hour, time.Hour)
	first, second := e.m.ReceiveCreate(cmd), e.m.ReceiveCreate(cmd)

	invalid := e.createCmd(1, time.Hour, time.Hour)
	invalid.MaxDeadline = nil
	rejectInvalid := e.m.ReceiveCreate(invalid)
	if entries := e.m.StateReport(1, nil).GetSandboxes(); len(entries) != 1 || entries[0].GetSandboxId() != cmd.GetSandboxId() {
		t.Fatalf("state report = %v, want only the valid create", entries)
	}
	if _, err := rejectInvalid(t.Context()); err == nil {
		t.Fatal("create without a deadline succeeded")
	}

	for i, create := range []func(context.Context) (*ownsandv1.SandboxStateEntry, error){first, second} {
		entry, err := create(t.Context())
		var commandErr *CommandError
		if entry != nil || !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
			t.Fatalf("create = (%v, %v), want FAILED_PRECONDITION", entry, err)
		}
		if entries := e.m.StateReport(uint64(i+2), nil).GetSandboxes(); len(entries) != 1-i {
			t.Fatalf("state report after rejection %d = %v", i+1, entries)
		}
	}
}

func TestCreateGateRecheckAfterRemoval(t *testing.T) {
	e := newEnv(t)
	gate := newBlockingGate(t, 1)
	e.m.SetCreateGate(gate)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	gate.startCreate(t.Context(), e.m, cmd)
	gate.requireEntry(t, "create before removal")
	removed := requireGateOperation(t, gate, "removal", func(ctx context.Context) (struct{}, error) {
		return struct{}{}, e.m.RemoveAll(ctx)
	})
	if removed.err != nil {
		t.Fatal(removed.err)
	}
	if entries := e.m.StateReport(1, nil).GetSandboxes(); len(entries) != 0 {
		t.Fatalf("state report during removal = %v, want no receipts", entries)
	}
	gate.release()
	res := gate.waitResult(t, "create after removal")
	var ce *CommandError
	if !errors.As(res.err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Errorf("create after removal: %v, want FAILED_PRECONDITION", res.err)
	}
	if n := e.rt.startCount(); n != 0 {
		t.Errorf("VM starts after removal = %d, want 0", n)
	}
	if entries := e.m.Entries(); len(entries) != 0 {
		t.Errorf("sandboxes registered after removal: %v", entries)
	}
	if _, err := os.Stat(e.st.Path(store.SandboxesDir, cmd.GetSandboxId()+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("sandbox record after removal: %v, want absent", err)
	}
}

func TestCreateGateRecheckDuplicateCreateStartsOnce(t *testing.T) {
	e := newEnv(t)
	gate := newBlockingGate(t, 2)
	e.m.SetCreateGate(gate)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	for range 2 {
		gate.startCreate(t.Context(), e.m, cmd)
	}
	gate.requireEntry(t, "first duplicate create")
	gate.requireEntry(t, "second duplicate create")
	gate.release()
	for i := range 2 {
		res := gate.waitResult(t, fmt.Sprintf("duplicate create result %d", i+1))
		if res.err != nil || res.entry.GetSandboxId() != cmd.GetSandboxId() {
			t.Fatalf("create: %v %v", res.entry, res.err)
		}
	}
	if n := e.rt.startCount(); n != 1 {
		t.Fatalf("VM starts = %d, want 1", n)
	}
}

func TestCreateGateControlStartsOnce(t *testing.T) {
	e := newEnv(t)
	gate := newBlockingGate(t, 1)
	gate.release()
	e.m.SetCreateGate(gate)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	gate.startCreate(t.Context(), e.m, cmd)
	res := gate.waitResult(t, "create through open gate")
	if res.err != nil || res.entry.GetSandboxId() != cmd.GetSandboxId() {
		t.Fatalf("create: %v %v", res.entry, res.err)
	}
	if n := e.rt.startCount(); n != 1 {
		t.Fatalf("VM starts = %d, want 1", n)
	}
}

func TestCreateGateControlEntryWait(t *testing.T) {
	t.Run("early result", func(t *testing.T) {
		e := newEnv(t)
		gate := newBlockingGate(t, 1)
		e.m.SetCreateGate(gate)
		cmd := e.createCmd(1, time.Hour, time.Hour)
		cmd.SandboxId = ""
		gate.startCreate(t.Context(), e.m, cmd)
		ctx, cancel := context.WithTimeout(t.Context(), createGateTimeout)
		defer cancel()
		err := gate.waitEntry(ctx, "invalid sandbox ID")
		var ce *CommandError
		if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT ||
			!strings.Contains(err.Error(), "invalid sandbox ID: create returned before gate entry") ||
			!strings.Contains(err.Error(), "sandbox_id") {
			t.Fatalf("gate entry wait = %v, want the sandbox ID validation error", err)
		}
	})
	t.Run("missing entry and result", func(t *testing.T) {
		gate := newBlockingGate(t, 1)
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		err := gate.waitEntry(ctx, "missing create")
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "missing create: wait for gate entry") {
			t.Fatalf("gate entry wait = %v, want a gate entry deadline", err)
		}
	})
}

func TestCreateGateControlOperationWait(t *testing.T) {
	gate := newBlockingGate(t, 1)
	// The operation waits for the gate release, as a delete that the held create
	// blocks would, so only the wait can end it and the gate cleanup joins the worker.
	_, err := runGateOperation(t.Context(), gate, "blocked operation", time.Millisecond, func(context.Context) (struct{}, error) {
		<-gate.released
		return struct{}{}, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "blocked operation: operation did not return within") {
		t.Fatalf("operation wait = %v, want a stage-named deadline", err)
	}
	if len(gate.workers) != 1 {
		t.Fatalf("tracked workers = %d, want 1", len(gate.workers))
	}
}

func TestCreateGateControlCleanupAfterDeleteFailure(t *testing.T) {
	// Skip in the parent: t.Run reports true for a subtest that newEnv skips,
	// and the code after it would then use a gate that was never assigned.
	requireTrustedProcess(t)
	var gate *blockingGate
	if !t.Run("failed delete", func(t *testing.T) {
		e := newEnv(t)
		gate = newBlockingGate(t, 1)
		e.m.SetCreateGate(gate)
		cmd := e.createCmd(1, time.Hour, time.Hour)
		gate.startCreate(t.Context(), e.m, cmd)
		gate.requireEntry(t, "create before failed delete")
		id := cmd.GetSandboxId()
		blockRecord(t, e.st, id)
		deleted := requireGateOperation(t, gate, "failed delete", func(ctx context.Context) (*ownsandv1.SandboxStateEntry, error) {
			return e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id})
		})
		requireInternal(t, deleted.err)
		// Exit with the gate held, as the delete test does on failure.
	}) {
		return
	}
	select {
	case <-gate.workers[0]:
	default:
		t.Fatal("gate cleanup did not join the create worker")
	}
	res := gate.waitResult(t, "create after failed delete cleanup")
	requireInternal(t, res.err)
}
