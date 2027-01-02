// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package ops_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-guest/guest"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// newGuestExpiryEnv returns a dispatcher and an in-process guest helper that
// share the frozen test clock. The guest sweeps run only when the test calls
// them, so that retries can land at exact offsets from the last real call.
func newGuestExpiryEnv(t *testing.T) (*env, *guest.Server, string) {
	t.Helper()
	var client atomic.Pointer[guestclient.Client]
	e := newEnvWith(t, envOptions{frozenClock: true, wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		return replaceableGuest{Manager: m, client: &client}
	}})
	state := t.TempDir()
	srv, first, _ := startHelperServer(t, state, e.clk.Now)
	client.Store(first)
	return e, srv, state
}

func readSnapshotFile(t *testing.T, stateDir, readID string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(stateDir, "reads", "snapshots-*", readID))
	if err != nil {
		t.Fatal(err)
	}
	switch len(matches) {
	case 0:
		return ""
	case 1:
		return matches[0]
	default:
		t.Fatalf("snapshots of %s: %v", readID, matches)
		return ""
	}
}

func readData(frames []*ownsandv1.DataFrame) []byte {
	var data []byte
	for _, f := range frames {
		data = append(data, f.GetFileReadEvent().GetChunk().GetData()...)
	}
	return data
}

func requireReadContent(t *testing.T, out ops.Outcome, frames []*ownsandv1.DataFrame, want string) {
	t.Helper()
	if data := readData(frames); out.Error != nil || !out.Finished || string(data) != want {
		t.Fatalf("read outcome %+v, data %q, want %q", out, data, want)
	}
}

func requireExpiredRetry(t *testing.T, out ops.Outcome, frames []*ownsandv1.DataFrame) {
	t.Helper()
	if out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || out.Finished {
		t.Fatalf("retry of expired operation: outcome %+v, frames %v", out, frames)
	}
	for _, f := range frames {
		if f.GetFileReadEvent() != nil || f.GetFileWriteResult() != nil {
			t.Fatalf("retry of expired operation returned an operation frame: %v", f)
		}
	}
}

// Retries of an expired read that reach the guest while it remembers the
// expired ID must not extend the agent's record beyond the guest's 30-minute
// expired-ID memory.
func TestExpiredReadRetriesNeverStartANewSnapshot(t *testing.T) {
	t.Parallel()
	e, srv, state := newGuestExpiryEnv(t)
	path := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	req := e.readReq(path)
	out, frames, _ := e.handle(req, nil)
	requireReadContent(t, out, frames, "original")
	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}

	elapsed := time.Duration(0)
	advanceTo := func(d time.Duration) {
		e.clk.Advance(d - elapsed)
		elapsed = d
	}
	retry := func() {
		t.Helper()
		r := proto.Clone(req).(*ownsandv1.ReadFileRequest)
		r.Offset = 0
		out, frames, _ := e.handle(r, nil)
		requireExpiredRetry(t, out, frames)
	}

	// First retry after guest retention ends, before the agent sweeps.
	advanceTo(15*time.Minute + time.Second)
	srv.Sweep()
	retry()
	e.d.Sweep()
	for _, at := range []time.Duration{25 * time.Minute, 35 * time.Minute, 43 * time.Minute} {
		advanceTo(at)
		srv.Sweep()
		e.d.Sweep()
		retry()
	}
	// The guest has now forgotten the expired ID; the agent still rejects it.
	advanceTo(46 * time.Minute)
	srv.Sweep()
	e.d.Sweep()
	retry()
	if got := readSnapshotFile(t, state, req.GetReadId()); got != "" {
		t.Fatalf("expired retry prepared a new snapshot: %s", got)
	}
}

// A successful retry before expiry keeps the original snapshot and extends the
// agent record's lifetime.
func TestSuccessfulReadRetryExtendsRetention(t *testing.T) {
	t.Parallel()
	e, _, state := newGuestExpiryEnv(t)
	path := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	req := e.readReq(path)
	out, frames, _ := e.handle(req, nil)
	requireReadContent(t, out, frames, "original")
	snapshot := readSnapshotFile(t, state, req.GetReadId())
	if snapshot == "" {
		t.Fatal("the first read created no snapshot")
	}
	before, err := os.Stat(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}

	elapsed := time.Duration(0)
	retry := func(to time.Duration) {
		t.Helper()
		e.clk.Advance(to - elapsed)
		elapsed = to
		r := proto.Clone(req).(*ownsandv1.ReadFileRequest)
		r.Offset = 0
		out, frames, _ := e.handle(r, nil)
		requireReadContent(t, out, frames, "original")
		e.d.Sweep()
	}
	retry(10 * time.Minute)
	retry(20 * time.Minute)
	after, err := os.Stat(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("a successful retry replaced the snapshot")
	}
}

// A successful write retry before expiry extends the write's lifetime, so a
// finish after the original 15-minute deadline still succeeds.
func TestSuccessfulWriteRetryExtendsRetention(t *testing.T) {
	t.Parallel()
	e, _, _ := newGuestExpiryEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "target")
	first := e.writeReq(path, "abcd")
	e.requireWritten(first, nil)
	requireStaging(t, dir, first.GetWriteId())

	elapsed := time.Duration(0)
	retryAt := func(to time.Duration) {
		t.Helper()
		e.clk.Advance(to - elapsed)
		elapsed = to
		e.requireWritten(proto.Clone(first).(*ownsandv1.WriteFileRequest), nil)
		e.d.Sweep()
	}
	retryAt(10 * time.Minute)
	retryAt(20 * time.Minute)
	e.clk.Advance(9 * time.Minute)
	e.requireWritten(finishing(writeChunk(first, 4, ""), 4), nil)
	requireContent(t, path, "abcd")
	requireStaging(t, dir)
}

// A retry of a finished write after the guest forgot the expired ID must not
// rewrite the target.
func TestExpiredFinishedWriteRetryKeepsTarget(t *testing.T) {
	t.Parallel()
	e, srv, _ := newGuestExpiryEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "target")
	req := finishing(e.writeReq(path, "old"), 3)
	e.requireWritten(req, nil)
	requireContent(t, path, "old")
	if err := os.WriteFile(path, []byte("newer"), 0o600); err != nil {
		t.Fatal(err)
	}

	elapsed := time.Duration(0)
	advanceTo := func(d time.Duration) {
		e.clk.Advance(d - elapsed)
		elapsed = d
	}
	retry := func() {
		t.Helper()
		out, frames, _ := e.handle(proto.Clone(req).(*ownsandv1.WriteFileRequest), nil)
		requireExpiredRetry(t, out, frames)
	}

	advanceTo(15*time.Minute + time.Second)
	srv.Sweep()
	retry()
	e.d.Sweep()
	for _, at := range []time.Duration{25 * time.Minute, 35 * time.Minute, 43 * time.Minute} {
		advanceTo(at)
		srv.Sweep()
		e.d.Sweep()
		retry()
	}
	advanceTo(46 * time.Minute)
	srv.Sweep()
	e.d.Sweep()
	retry()
	requireContent(t, path, "newer")
	requireStaging(t, dir)
}

// A retry of an unfinished write after the guest forgot the expired ID must
// not create a new staging file.
func TestExpiredUnfinishedWriteRetryCreatesNoStagingFile(t *testing.T) {
	t.Parallel()
	e, srv, _ := newGuestExpiryEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "target")
	req := e.writeReq(path, "abc")
	e.requireWritten(req, nil)
	requireStaging(t, dir, req.GetWriteId())

	elapsed := time.Duration(0)
	advanceTo := func(d time.Duration) {
		e.clk.Advance(d - elapsed)
		elapsed = d
	}
	retry := func() {
		t.Helper()
		out, frames, _ := e.handle(proto.Clone(req).(*ownsandv1.WriteFileRequest), nil)
		requireExpiredRetry(t, out, frames)
	}

	advanceTo(15*time.Minute + time.Second)
	srv.Sweep()
	requireStaging(t, dir)
	retry()
	e.d.Sweep()
	for _, at := range []time.Duration{25 * time.Minute, 35 * time.Minute, 43 * time.Minute} {
		advanceTo(at)
		srv.Sweep()
		e.d.Sweep()
		retry()
	}
	advanceTo(46 * time.Minute)
	srv.Sweep()
	e.d.Sweep()
	retry()
	requireStaging(t, dir)
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expired unfinished write changed the target: %v", err)
	}
}
