// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package ops_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/processrt"
	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

var guestBinary string

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

const orgID = "0192f4b6-7c3a-7def-8abc-0123456789ab"

// clock is the test clock. By default it follows wall time plus the advanced
// offset. With a non-zero frozen base it never moves except through Advance,
// so a test can assert an exact interval boundary.
type clock struct {
	mu     sync.Mutex
	off    time.Duration
	frozen time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.frozen.IsZero() {
		return c.frozen.Add(c.off)
	}
	return time.Now().Add(c.off)
}
func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.off += d
	c.mu.Unlock()
}

type env struct {
	t       *testing.T
	st      *store.Store
	m       *sandboxes.Manager
	d       *ops.Dispatcher
	clk     *clock
	sandbox string
}

func newEnv(t *testing.T) *env { return newEnvWith(t, envOptions{}) }

// envOptions tune the fixture of one test.
type envOptions struct {
	// createTime defaults to the real clock. idleTTL defaults to one hour.
	createTime time.Time
	idleTTL    time.Duration
	// managerNow is the clock of the sandbox manager; nil uses the real clock.
	managerNow func() time.Time
	// wrap lets a test observe or pause the calls of the dispatcher into the
	// sandbox manager; nil passes the manager itself.
	wrap func(*sandboxes.Manager) ops.Sandboxes
	// frozenClock makes the dispatcher clock move only through Advance, which
	// lets a test assert an exact interval boundary. It starts at the real
	// time of the fixture creation.
	frozenClock bool
	// The held-record limits and dispatcher logger can be overridden in tests.
	maxHeldExecs   int
	maxHeldFileOps int
	execLog        *slog.Logger
}

func newEnvWith(t *testing.T, o envOptions) *env {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	rt, err := processrt.New(guestBinary, logger)
	if err != nil {
		t.Fatal(err)
	}
	m, err := sandboxes.New(context.Background(), sandboxes.Options{Store: st, Runtime: rt, Logger: logger, Now: o.managerNow})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, st: st, m: m, clk: &clock{}}
	if o.frozenClock {
		e.clk.frozen = time.Now()
	}
	var dispatcherSandboxes ops.Sandboxes = m
	if o.wrap != nil {
		dispatcherSandboxes = o.wrap(m)
	}
	if o.execLog == nil {
		o.execLog = logger
	}
	dispatcherOpts := ops.Options{Now: e.clk.Now, Logger: o.execLog}
	dispatcherOpts = ops.WithMaxHeldExecsForTest(dispatcherOpts, o.maxHeldExecs)
	dispatcherOpts = ops.WithMaxHeldFileOpsForTest(dispatcherOpts, o.maxHeldFileOps)
	e.d, err = ops.New(dispatcherSandboxes, st, dispatcherOpts)
	if err != nil {
		t.Fatal(err)
	}
	m.SetExecTracker(e.d)
	t.Cleanup(func() {
		e.d.Close()
		m.Close()
		rt.Close()
	})
	if o.createTime.IsZero() {
		o.createTime = time.Now()
	}
	if o.idleTTL == 0 {
		o.idleTTL = time.Hour
	}
	e.sandbox = e.createSandboxAt(o.createTime, o.idleTTL)
	return e
}

func (e *env) createSandbox() string {
	e.t.Helper()
	return e.createSandboxAt(time.Now(), time.Hour)
}

func (e *env) createSandboxAt(now time.Time, idleTTL time.Duration) string {
	e.t.Helper()
	id := newID(e.t)
	// The process runtime runs only guests of the host OS.
	guestOS, baseImage := processrt.HostGuest()
	if _, err := e.m.Create(context.Background(), &ownsandv1.CreateSandboxCommand{
		SandboxId:   id,
		Source:      &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: baseImage},
		Resources:   &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 256, DiskGib: 1},
		NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE,
		GuestOs:     guestOS,
		IdleTtl:     durationpb.New(idleTTL),
		MaxTtl:      durationpb.New(time.Hour),
		CreateTime:  timestamppb.New(now),
		MaxDeadline: timestamppb.New(now.Add(time.Hour)),
		Limits:      &ownsandv1.DeviceLimits{VcpuCount: 8, MemoryMib: 8192, DiskGib: 2, VcpuOvercommitPercent: 100},
	}); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func newID(t *testing.T) string {
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func salt() []byte {
	b := make([]byte, 32)
	rand.Read(b)
	return b
}

type sink struct {
	mu     sync.Mutex
	frames []*ownsandv1.DataFrame
}

func (s *sink) Send(_ context.Context, f *ownsandv1.DataFrame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frames = append(s.frames, proto.Clone(f).(*ownsandv1.DataFrame))
	return nil
}

func (e *env) handle(payload proto.Message, grant *ops.GrantCheck) (ops.Outcome, []*ownsandv1.DataFrame, bool) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s := &sink{}
	accepted := false
	out := e.d.Handle(ctx, ops.Request{
		Frame:      datapath.MustNewFrame(7, e.sandbox, payload),
		SandboxID:  e.sandbox,
		Grant:      grant,
		OnAccepted: func() { accepted = true },
	}, s)
	for _, f := range s.frames {
		if f.GetStreamId() != 7 || f.GetSandboxId() != e.sandbox {
			e.t.Fatalf("frame on stream %d sandbox %s", f.GetStreamId(), f.GetSandboxId())
		}
	}
	return out, s.frames, accepted
}

func (e *env) execReq(cmd ...string) *ownsandv1.ExecRequest {
	return &ownsandv1.ExecRequest{OrganizationId: orgID, SandboxId: e.sandbox, ExecId: newID(e.t), Command: cmd, BindingSalt: salt()}
}

func stdout(frames []*ownsandv1.DataFrame) string {
	var b strings.Builder
	for _, f := range frames {
		b.Write(f.GetExecEvent().GetStdout().GetData())
	}
	return b.String()
}

// started reports whether a frame says that a command started.
func started(frames []*ownsandv1.DataFrame) bool {
	for _, f := range frames {
		if f.GetExecEvent().GetStarted() != nil {
			return true
		}
	}
	return false
}

// first returns the first frame, or nil for an empty slice. The generated
// getters accept a nil frame, so a check on a missing frame fails its assertion
// and does not panic.
func first(frames []*ownsandv1.DataFrame) *ownsandv1.DataFrame {
	if len(frames) == 0 {
		return nil
	}
	return frames[0]
}

// last returns the last frame, or nil for an empty slice. See first.
func last(frames []*ownsandv1.DataFrame) *ownsandv1.DataFrame {
	if len(frames) == 0 {
		return nil
	}
	return frames[len(frames)-1]
}

// exitEvent returns the exit event of an exec. It reports an error when no
// frame carries one: the generated getter returns the zero exit code for an
// absent event, so a check of GetExitCode alone passes for a stream that never
// ended.
func exitEvent(frames []*ownsandv1.DataFrame) (*ownsandv1.ExecExited, error) {
	for _, f := range frames {
		if exited := f.GetExecEvent().GetExited(); exited != nil {
			return exited, nil
		}
	}
	return nil, fmt.Errorf("no exited event in %d frames", len(frames))
}

// cleanExitError reports why the frames do not carry a clean exit. A clean exit
// is an exit event with the exit code status variant, exit code 0 and no
// timeout. It returns nil for a clean exit.
func cleanExitError(frames []*ownsandv1.DataFrame) error {
	exited, err := exitEvent(frames)
	if err != nil {
		return fmt.Errorf("%w (stdout %q)", err, stdout(frames))
	}
	// A command that a signal ended also reads as exit code 0, so check the
	// status variant too. A command that a timeout ended can also report exit
	// code 0, so check the timeout flag as well.
	if _, ok := exited.GetStatus().(*ownsandv1.ExecExited_ExitCode); !ok || exited.GetExitCode() != 0 || exited.GetTimedOut() {
		return fmt.Errorf("exited %v, want exit code 0 without a timeout (stdout %q)", exited, stdout(frames))
	}
	return nil
}

// requireCleanExit fails the test unless the frames carry an exit event with
// exit code 0 that a timeout did not cause.
func requireCleanExit(t *testing.T, frames []*ownsandv1.DataFrame) {
	t.Helper()
	if err := cleanExitError(frames); err != nil {
		t.Fatal(err)
	}
}

func stdoutFrame(data string) *ownsandv1.DataFrame {
	return &ownsandv1.DataFrame{Payload: &ownsandv1.DataFrame_ExecEvent{ExecEvent: &ownsandv1.ExecEvent{
		Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte(data)}},
	}}}
}

func exitedFrame(code int64) *ownsandv1.DataFrame {
	return &ownsandv1.DataFrame{Payload: &ownsandv1.DataFrame_ExecEvent{ExecEvent: &ownsandv1.ExecEvent{
		Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: code}}},
	}}}
}

func TestExitEvent(t *testing.T) {
	cases := []struct {
		name    string
		frames  []*ownsandv1.DataFrame
		wantErr bool
		code    int64
	}{
		{name: "stdout without an exited event", frames: []*ownsandv1.DataFrame{stdoutFrame("run\n")}, wantErr: true},
		{name: "no frames", wantErr: true},
		{name: "exited with code 0", frames: []*ownsandv1.DataFrame{stdoutFrame("run\n"), exitedFrame(0)}},
		{name: "exited with a non-zero code", frames: []*ownsandv1.DataFrame{stdoutFrame("run\n"), exitedFrame(3)}, code: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exited, err := exitEvent(tc.frames)
			if tc.wantErr {
				if err == nil || exited != nil {
					t.Fatalf("exit event %v err %v, want an error", exited, err)
				}
				return
			}
			if err != nil || exited.GetExitCode() != tc.code {
				t.Fatalf("exit event %v err %v, want code %d", exited, err, tc.code)
			}
		})
	}
}

func exitedStatusFrame(exited *ownsandv1.ExecExited) *ownsandv1.DataFrame {
	return &ownsandv1.DataFrame{Payload: &ownsandv1.DataFrame_ExecEvent{ExecEvent: &ownsandv1.ExecEvent{
		Event: &ownsandv1.ExecEvent_Exited{Exited: exited},
	}}}
}

func TestCleanExitError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		frames  []*ownsandv1.DataFrame
		wantErr bool
		// wantText is a part of the error text that the failure must print.
		wantText string
	}{
		{name: "zero exit code", frames: []*ownsandv1.DataFrame{stdoutFrame("run\n"), exitedFrame(0)}},
		{
			name: "explicit untimed-out zero exit code",
			frames: []*ownsandv1.DataFrame{exitedStatusFrame(&ownsandv1.ExecExited{
				Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}, TimedOut: false,
			})},
		},
		{
			name: "timed-out zero exit code",
			frames: []*ownsandv1.DataFrame{exitedStatusFrame(&ownsandv1.ExecExited{
				Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}, TimedOut: true,
			})},
			wantErr:  true,
			wantText: "timed_out",
		},
		{name: "non-zero exit code", frames: []*ownsandv1.DataFrame{exitedFrame(3)}, wantErr: true},
		{name: "missing status", frames: []*ownsandv1.DataFrame{exitedStatusFrame(&ownsandv1.ExecExited{})}, wantErr: true},
		{name: "no exited event", frames: []*ownsandv1.DataFrame{stdoutFrame("run\n")}, wantErr: true},
		{name: "no frames", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := cleanExitError(tc.frames)
			if tc.wantErr != (err != nil) {
				t.Fatalf("clean exit error %v, want error %v", err, tc.wantErr)
			}
			if tc.wantText != "" && !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("error %q does not print the terminal event %q", err, tc.wantText)
			}
		})
	}
}

func TestFrameHelpersAcceptEmptyFrames(t *testing.T) {
	t.Parallel()
	for _, frames := range [][]*ownsandv1.DataFrame{nil, {}} {
		if first(frames) != nil || last(frames) != nil {
			t.Fatalf("first %v last %v, want nil frames", first(frames), last(frames))
		}
		// An unfinished outcome without frames fails the started check and does
		// not panic.
		if first(frames).GetExecEvent().GetStarted() != nil || last(frames).GetExecEvent().GetExited() != nil {
			t.Fatal("an empty frame slice carries an exec event")
		}
	}
	frames := []*ownsandv1.DataFrame{stdoutFrame("a"), exitedFrame(0)}
	if first(frames) != frames[0] || last(frames) != frames[1] {
		t.Fatalf("first %v last %v for %v", first(frames), last(frames), frames)
	}
}

func TestExecAtMostOnce(t *testing.T) {
	e := newEnv(t)
	req := e.execReq("/bin/sh", "-c", "echo run >> count; cat count")
	// Use the dispatcher clock for admission and force a lowercase hex letter.
	id, err := uuidv7.FromTime(e.clk.Now(), bytes.NewReader([]byte{9: 0x0a}))
	if err != nil {
		t.Fatal(err)
	}
	req.ExecId = id.String()
	out, frames, accepted := e.handle(req, nil)
	if !out.Finished || !accepted || len(frames) == 0 || first(frames).GetExecEvent().GetStarted() == nil {
		t.Fatalf("outcome %+v accepted %v frames %v", out, accepted, frames)
	}
	if stdout(frames) != "run\n" {
		t.Fatalf("outcome %+v stdout %q last %v", out, stdout(frames), last(frames))
	}
	requireCleanExit(t, frames)
	// The identical request attaches and does not run the command again.
	out, frames, _ = e.handle(req, nil)
	if !out.Finished || stdout(frames) != "run\n" {
		t.Fatalf("repeat: %+v %q", out, stdout(frames))
	}
	requireCleanExit(t, frames)
	other := proto.Clone(req).(*ownsandv1.ExecRequest)
	other.Command = []string{"/bin/true"}
	out, _, _ = e.handle(other, nil)
	if out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ALREADY_EXISTS || !out.Terminal {
		t.Fatalf("other request with the same exec_id: %+v", out)
	}
	// Another spelling of the same exec_id is rejected before admission, so
	// the command does not run a second time: its output would be "run\nrun\n".
	upper := proto.Clone(req).(*ownsandv1.ExecRequest)
	upper.ExecId = strings.ToUpper(req.GetExecId())
	if upper.GetExecId() == req.GetExecId() {
		t.Fatal("test exec_id has no letter to change the case of")
	}
	out, frames, accepted = e.handle(upper, nil)
	if out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT || !out.Terminal || accepted || started(frames) {
		t.Fatalf("uppercase exec_id: %+v accepted %v started %v", out, accepted, started(frames))
	}
	attachUpper := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: e.sandbox, ExecId: upper.GetExecId()}
	if out, _, _ = e.handle(attachUpper, nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Fatalf("attach with an uppercase exec_id: %+v", out)
	}
	if out, frames, _ = e.handle(req, nil); !out.Finished || stdout(frames) != "run\n" {
		t.Fatalf("lowercase retry after the uppercase request: %+v %q", out, stdout(frames))
	}
	// The record survives an agent restart; the command never runs again.
	d2, err := ops.New(e.m, e.st, ops.Options{Now: e.clk.Now, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	s := &sink{}
	out = d2.Handle(context.Background(), ops.Request{Frame: datapath.MustNewFrame(1, e.sandbox, req), SandboxID: e.sandbox}, s)
	if out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("after restart: %+v", out)
	}
	out = d2.Handle(context.Background(), ops.Request{Frame: datapath.MustNewFrame(1, e.sandbox, other), SandboxID: e.sandbox}, s)
	if out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ALREADY_EXISTS {
		t.Fatalf("other after restart: %+v", out)
	}
}

// detachOnStart closes the caller stream as soon as the guest reports a start.
type detachOnStart struct {
	sink
	cancel context.CancelFunc
}

func (s *detachOnStart) Send(ctx context.Context, f *ownsandv1.DataFrame) error {
	if f.GetExecEvent().GetStarted() != nil {
		s.cancel()
	}
	return s.sink.Send(ctx, f)
}

func (e *env) detachExec(req *ownsandv1.ExecRequest) (ops.Outcome, []*ownsandv1.DataFrame) {
	ctx, cancel := context.WithTimeout(context.Background(), waitBound)
	defer cancel()
	s := &detachOnStart{cancel: cancel}
	out := e.d.Handle(ctx, ops.Request{
		Frame: datapath.MustNewFrame(7, req.GetSandboxId(), req), SandboxID: req.GetSandboxId(),
	}, s)
	return out, s.frames
}

// heldExec starts a command that waits for a file, with a deadline so failed
// tests do not leave a waiting process.
func (e *env) heldExec() (*ownsandv1.ExecRequest, string) {
	e.t.Helper()
	gate := filepath.Join(e.t.TempDir(), "release")
	req := e.execReq("/bin/sh", "-c", `i=0; until test -e "$1"; do
		i=$((i+1)); if test "$i" -ge 600; then exit 1; fi; sleep 0.1
	done`, "hold", gate)
	out, frames := e.detachExec(req)
	if out.Error != nil || !started(frames) {
		e.t.Fatalf("held exec failed to start: outcome %+v frames %v", out, frames)
	}
	return req, gate
}

func (e *env) savedExecIDs() map[string]bool {
	e.t.Helper()
	var records []struct {
		ExecID string `json:"exec_id"`
	}
	if err := e.st.LoadExecs(&records); err != nil {
		e.t.Fatal(err)
	}
	ids := make(map[string]bool)
	for _, rec := range records {
		if ids[rec.ExecID] {
			e.t.Fatalf("duplicate saved record %s", rec.ExecID)
		}
		ids[rec.ExecID] = true
	}
	return ids
}

func requireCapacityRejection(t *testing.T, out ops.Outcome, frames []*ownsandv1.DataFrame) {
	t.Helper()
	if out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED ||
		out.Error.GetMessage() != "agent exec capacity for this sandbox reached" ||
		out.Finished || out.Terminal || len(frames) != 1 || !proto.Equal(frames[0].GetError(), out.Error) {
		t.Fatalf("outcome %+v frames %v, want a retryable capacity error", out, frames)
	}
}

func TestExecHeldLimitRejectsWhenAllRunning(t *testing.T) {
	e := newEnvWith(t, envOptions{maxHeldExecs: 2})
	first, gate := e.heldExec()
	second, _ := e.heldExec()
	count := filepath.Join(t.TempDir(), "count")
	retry := e.execReq("/bin/sh", "-c", `echo run >> "$1"`, "count", count)

	out, frames, accepted := e.handle(retry, nil)
	requireCapacityRejection(t, out, frames)
	if accepted || readCount(t, count) != 0 {
		t.Fatal("the rejected exec reached admission or ran in the guest")
	}
	if ids := e.savedExecIDs(); len(ids) != 2 || !ids[first.GetExecId()] || !ids[second.GetExecId()] {
		t.Fatalf("saved execs %v, want only the two running IDs", ids)
	}
	// An identical request can attach to a held exec even at capacity.
	out, frames = e.detachExec(second)
	if out.Error != nil || !started(frames) {
		t.Fatalf("retry of a held exec: outcome %+v frames %v", out, frames)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	attach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: e.sandbox, ExecId: first.GetExecId()}
	_, frames, _ = e.handle(attach, nil)
	requireCleanExit(t, frames)

	out, frames, accepted = e.handle(retry, nil)
	if !out.Finished || !accepted || readCount(t, count) != 1 {
		t.Fatalf("retry: outcome %+v accepted %v", out, accepted)
	}
	requireCleanExit(t, frames)
	if ids := e.savedExecIDs(); len(ids) != 3 || !ids[first.GetExecId()] || !ids[second.GetExecId()] || !ids[retry.GetExecId()] {
		t.Fatalf("saved execs %v, want both first IDs and the retried ID", ids)
	}
}

func TestExecHeldLimitConcurrentAdmission(t *testing.T) {
	e := newEnvWith(t, envOptions{maxHeldExecs: 2})
	first, _ := e.heldExec()
	type response struct {
		out    ops.Outcome
		frames []*ownsandv1.DataFrame
		id     string
	}
	ready := make(chan struct{})
	done := make(chan response, 2)
	for range 2 {
		req := e.execReq("/bin/sleep", "60")
		go func() {
			<-ready
			out, frames := e.detachExec(req)
			done <- response{out: out, frames: frames, id: req.GetExecId()}
		}()
	}
	close(ready)
	var admitted, rejected string
	for range 2 {
		r := <-done
		if r.out.Error == nil && started(r.frames) {
			admitted = r.id
		} else {
			requireCapacityRejection(t, r.out, r.frames)
			rejected = r.id
		}
	}
	if admitted == "" || rejected == "" {
		t.Fatalf("admitted %q, rejected %q, want one of each", admitted, rejected)
	}
	if ids := e.savedExecIDs(); len(ids) != 2 || !ids[first.GetExecId()] || !ids[admitted] {
		t.Fatalf("saved execs %v, want the original and the winner of concurrent admission", ids)
	}
}

func TestExecHeldLimitEvictsOldestEnded(t *testing.T) {
	e := newEnvWith(t, envOptions{maxHeldExecs: 2})
	count := filepath.Join(t.TempDir(), "count")
	// Admit this request first but let it end second.
	later, gate := e.heldExec()
	oldest := e.execReq("/bin/sh", "-c", `echo run >> "$1"`, "count", count)
	_, frames, _ := e.handle(oldest, nil)
	requireCleanExit(t, frames)
	e.clk.Advance(time.Second)
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	laterAttach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: e.sandbox, ExecId: later.GetExecId()}
	_, frames, _ = e.handle(laterAttach, nil)
	requireCleanExit(t, frames)

	// A failed save leaves the oldest result attachable and permits a retry.
	next := e.execReq("/bin/sh", "-c", "exit 0")
	path := e.st.Path(store.ExecsFile)
	backup := path + ".backup"
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	out, _, accepted := e.handle(next, nil)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, path); err != nil {
		t.Fatal(err)
	}
	if out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE || accepted {
		t.Fatalf("failed save: outcome %+v accepted %v", out, accepted)
	}
	oldestAttach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: e.sandbox, ExecId: oldest.GetExecId()}
	_, frames, _ = e.handle(oldestAttach, nil)
	requireCleanExit(t, frames)

	_, frames, _ = e.handle(next, nil)
	requireCleanExit(t, frames)
	out, _, _ = e.handle(oldestAttach, nil)
	if out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND ||
		out.Error.GetMessage() != "exec is unknown or its result is no longer kept" || !e.d.ExecEnded(oldest.GetExecId()) {
		t.Fatalf("attach to the evicted result: %+v", out)
	}
	_, frames, _ = e.handle(laterAttach, nil)
	requireCleanExit(t, frames)
	out, _, accepted = e.handle(oldest, nil)
	if out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND ||
		out.Error.GetMessage() != "the exec result is no longer kept; its outcome is unknown" || accepted || readCount(t, count) != 1 {
		t.Fatalf("retry of the evicted exec: outcome %+v accepted %v", out, accepted)
	}
	if ids := e.savedExecIDs(); len(ids) != 3 || !ids[oldest.GetExecId()] || !ids[later.GetExecId()] || !ids[next.GetExecId()] {
		t.Fatalf("saved execs %v, want the two held records and the evicted ID", ids)
	}
	restarted, err := ops.New(e.m, e.st, ops.Options{Now: e.clk.Now, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	out = restarted.Handle(context.Background(), ops.Request{
		Frame: datapath.MustNewFrame(7, e.sandbox, oldest), SandboxID: e.sandbox,
	}, &sink{})
	if out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || readCount(t, count) != 1 {
		t.Fatalf("retry of the evicted exec after restart: %+v", out)
	}
	// The persisted record expires before the in-memory ended ID.
	e.clk.Advance(21 * time.Minute)
	e.d.Sweep()
	if ids := e.savedExecIDs(); ids[oldest.GetExecId()] || !e.d.ExecEnded(oldest.GetExecId()) {
		t.Fatal("ended ID must survive expiry of the persisted record")
	}
	e.clk.Advance(10 * time.Minute)
	e.d.Sweep()
	if e.d.ExecEnded(oldest.GetExecId()) {
		t.Fatal("ended ID survived the end of its retention window")
	}
}

func TestExecHeldLimitPerSandbox(t *testing.T) {
	e := newEnvWith(t, envOptions{maxHeldExecs: 1})
	e.heldExec()
	out, frames, _ := e.handle(e.execReq("/bin/sh", "-c", "exit 0"), nil)
	requireCapacityRejection(t, out, frames)
	e.sandbox = e.createSandbox()
	out, frames, accepted := e.handle(e.execReq("/bin/sh", "-c", "exit 0"), nil)
	if !out.Finished || !accepted {
		t.Fatalf("other sandbox: outcome %+v accepted %v", out, accepted)
	}
	requireCleanExit(t, frames)
}

func TestExecHeldLimitRejectLog(t *testing.T) {
	var logs bytes.Buffer
	e := newEnvWith(t, envOptions{maxHeldExecs: 1, frozenClock: true, execLog: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))})
	e.heldExec()
	req := e.execReq("/bin/sh", "-c", "exit 0")
	reject := func() {
		out, frames, _ := e.handle(req, nil)
		requireCapacityRejection(t, out, frames)
	}
	readWarning := func(count int) {
		t.Helper()
		line, err := logs.ReadBytes('\n')
		if err != nil {
			t.Fatalf("warning missing: %v", err)
		}
		var rec struct {
			Level     string `json:"level"`
			Message   string `json:"msg"`
			SandboxID string `json:"sandbox_id"`
			Limit     int    `json:"limit"`
			Rejected  int    `json:"rejected"`
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Level != "WARN" || rec.Message != "exec rejected at sandbox capacity" ||
			rec.SandboxID != e.sandbox || rec.Limit != 1 || rec.Rejected != count {
			t.Fatalf("warning %s, want sandbox %s limit 1 rejected %d", line, e.sandbox, count)
		}
		if logs.Len() != 0 {
			t.Fatalf("unexpected extra logs: %s", &logs)
		}
	}
	// The first rejection warns. The next eight, at the same instant, only
	// count.
	for range 9 {
		reject()
	}
	readWarning(1)
	// One nanosecond before the interval ends, the rejection only counts.
	e.clk.Advance(capacityWarningInterval - time.Nanosecond)
	reject()
	if logs.Len() != 0 {
		t.Fatalf("warning before the interval ended: %s", &logs)
	}
	// At exactly the interval, the rejection warns and the count includes it.
	e.clk.Advance(time.Nanosecond)
	reject()
	readWarning(10)
}

func TestExecAdmissionWindow(t *testing.T) {
	e := newEnv(t)
	old, _ := uuidv7.FromTime(time.Now().Add(-16*time.Minute), rand.Reader)
	req := e.execReq("/bin/true")
	req.ExecId = old.String()
	if out, _, _ := e.handle(req, nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("old exec_id: %+v", out)
	}
	future, _ := uuidv7.FromTime(time.Now().Add(6*time.Minute), rand.Reader)
	req.ExecId = future.String()
	if out, _, _ := e.handle(req, nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("future exec_id: %+v", out)
	}
}

func TestExecRetentionAndEndedMemory(t *testing.T) {
	e := newEnv(t)
	req := e.execReq("/bin/true")
	e.handle(req, nil)
	attach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: e.sandbox, ExecId: req.GetExecId()}
	e.clk.Advance(9 * time.Minute)
	e.d.Sweep()
	if out, _, _ := e.handle(attach, nil); !out.Finished {
		t.Fatalf("attach within 10 minutes: %+v", out)
	}
	e.clk.Advance(2 * time.Minute)
	e.d.Sweep()
	if out, _, _ := e.handle(attach, nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("attach after 10 minutes: %+v", out)
	}
	// The ID is remembered: the same request never runs again.
	if out, _, _ := e.handle(req, nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("exec after retention: %+v", out)
	}
}

// TestFenceForRemovalStopsExecRecordWrites checks that a save held at its
// write boundary finishes before FenceForRemoval returns, that no later sweep
// or exec admission writes execs.json while the fence is set, and that
// ResumeAfterFailedRemoval restores ordinary persistence.
func TestFenceForRemovalStopsExecRecordWrites(t *testing.T) {
	e := newEnv(t)
	execsPath := e.st.Path(store.ExecsFile)
	req := e.execReq("/bin/true")
	e.handle(req, nil)
	if _, err := os.Stat(execsPath); err != nil {
		t.Fatalf("exec records after an admitted exec: %v", err)
	}

	// Hold a retention sweep at its save boundary.
	e.clk.Advance(11 * time.Minute)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	e.d.SetPersistHookForTest(func() {
		once.Do(func() { close(entered) })
		<-release
	})
	// Open the gate on every exit after the hook is installed. Sweep holds the
	// dispatcher lock across the blocked save, so an early t.Fatal would
	// otherwise make the dispatcher Close in newEnv's cleanup wait forever.
	// Cleanups run last in, first out, so this runs before that Close. The
	// normal release below calls it too; the Once makes the second call a no-op.
	var releaseOnce sync.Once
	releaseGate := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseGate)
	swept := make(chan struct{})
	go func() {
		defer close(swept)
		e.d.Sweep()
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the sweep did not reach its save")
	}
	fenced := make(chan struct{})
	go func() {
		defer close(fenced)
		e.d.FenceForRemoval()
	}()
	select {
	case <-fenced:
		t.Fatal("the fence returned while a save was in flight")
	case <-time.After(100 * time.Millisecond):
	}
	releaseGate()
	for _, c := range []chan struct{}{swept, fenced} {
		select {
		case <-c:
		case <-time.After(10 * time.Second):
			t.Fatal("the sweep or the fence did not finish after the save was released")
		}
	}
	e.d.SetPersistHookForTest(nil)

	// The state directory wipe deletes the records; nothing may write them again.
	if err := os.Remove(execsPath); err != nil {
		t.Fatal(err)
	}
	later := e.execReq("/bin/true")
	if out, _, _ := e.handle(later, nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("exec while the exec store is fenced: %+v", out)
	}
	e.clk.Advance(30 * time.Minute)
	e.d.Sweep()
	if _, err := os.Stat(execsPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("execs.json after a fenced save: %v", err)
	}

	// A failed removal keeps the agent enrolled: persistence works again.
	e.d.ResumeAfterFailedRemoval()
	if _, err := os.Stat(execsPath); err != nil {
		t.Fatalf("exec records after the fence was lifted: %v", err)
	}
	// The test clock moved on, so the new exec_id must carry the clock time.
	after := e.execReq("/bin/true")
	id, err := uuidv7.FromTime(e.clk.Now(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	after.ExecId = id.String()
	if out, _, _ := e.handle(after, nil); !out.Finished {
		t.Fatalf("exec after the fence was lifted: %+v", out)
	}
}

func TestAttachOffsetsAndPaused(t *testing.T) {
	e := newEnv(t)
	req := e.execReq("/bin/sh", "-c", "printf 0123456789; sleep 60")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &sink{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.d.Handle(ctx, ops.Request{Frame: datapath.MustNewFrame(1, e.sandbox, req), SandboxID: e.sandbox}, s)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		s.mu.Lock()
		got := stdout(s.frames)
		s.mu.Unlock()
		if got == "0123456789" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no output: %q", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(waitBound):
		t.Fatal("first exec stream did not stop after cancellation")
	}
	attach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: e.sandbox, ExecId: req.GetExecId(), StdoutOffset: 4}
	if _, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: e.sandbox}); err != nil {
		t.Fatal(err)
	}
	out, frames, accepted := e.handle(attach, nil)
	if !accepted || out.Finished || len(frames) != 3 ||
		frames[0].GetExecEvent().GetStarted().GetStartTime() == nil ||
		frames[1].GetExecEvent().GetStdout().GetOffset() != 4 ||
		stdout(frames) != "456789" || frames[2].GetExecEvent().GetPaused() == nil {
		t.Fatalf("paused attach: %+v %v", out, frames)
	}
	// Exec on a paused sandbox fails the state rule.
	if out, _, _ := e.handle(e.execReq("/bin/true"), nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("exec on paused: %+v", out)
	}
	if _, err := e.m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: e.sandbox}); err != nil {
		t.Fatal(err)
	}
	if !e.d.HasRunningExec(e.sandbox) {
		t.Fatal("running exec not reported")
	}
	attach.StdoutOffset = 10
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	s2 := &sink{}
	e.d.Handle(ctx2, ops.Request{Frame: datapath.MustNewFrame(2, e.sandbox, attach), SandboxID: e.sandbox}, s2)
	if len(s2.frames) == 0 || s2.frames[0].GetExecEvent().GetStarted() == nil {
		t.Fatalf("live attach after resume: %v", s2.frames)
	}
}

// waitBound bounds every wait of a test on the exec of a guest command, so a
// command that never starts or never completes fails the test and does not
// hang it until the test binary times out.
const waitBound = 15 * time.Second

// waitPollInterval is the longest pause between two polls of waitUntil.
const waitPollInterval = 10 * time.Millisecond

// waitUntil polls cond until it holds and reports whether it held within bound.
// A poll that returns true after the deadline does not count as success, and a
// pause never runs past the deadline.
func waitUntil(bound time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(bound)
	for {
		held := cond()
		now := time.Now()
		if now.After(deadline) {
			return false
		}
		if held {
			return true
		}
		remaining := deadline.Sub(now)
		if remaining <= 0 {
			return false
		}
		time.Sleep(min(waitPollInterval, remaining))
	}
}

// awaitOutcome receives the outcome of an exec and reports whether it arrived
// within bound.
func awaitOutcome(done <-chan ops.Outcome, bound time.Duration) (ops.Outcome, bool) {
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case out := <-done:
		return out, true
	case <-timer.C:
		return ops.Outcome{}, false
	}
}

// checkRequestedTimeout runs a wait whose condition or outcome never arrives
// and reports a failure unless it gives up after exactly bound. It must run in a
// synctest bubble. A watchdog calls release when the wait is still blocked at
// twice the bound, so a helper without a timeout fails its own test instead of
// running into the cutoff of the test binary. release must make wait return.
func checkRequestedTimeout(t *testing.T, bound time.Duration, wait func() bool, release func()) {
	t.Helper()
	type result struct {
		succeeded bool
		elapsed   time.Duration
	}
	finished := make(chan result, 1)
	begin := time.Now()
	go func() {
		succeeded := wait()
		finished <- result{succeeded: succeeded, elapsed: time.Since(begin)}
	}()
	watchdog := time.NewTimer(2 * bound)
	defer watchdog.Stop()
	select {
	case got := <-finished:
		if got.succeeded || got.elapsed != bound {
			t.Fatalf("succeeded=%v after %v, want a timeout after exactly %v", got.succeeded, got.elapsed, bound)
		}
	case <-watchdog.C:
		release()
		<-finished
		t.Fatalf("no timeout within %v for a %v bound", 2*bound, bound)
	}
}

func TestWaitHelpersAreBounded(t *testing.T) {
	t.Parallel()
	const bound = 50 * time.Millisecond
	// The cases run in virtual time, so each helper's requested duration is
	// checked exactly and on its own.
	t.Run("waitUntil times out", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var released atomic.Bool
			checkRequestedTimeout(t, bound,
				func() bool { return waitUntil(bound, released.Load) },
				func() { released.Store(true) })
		})
	})
	t.Run("awaitOutcome times out", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			done := make(chan ops.Outcome, 1)
			checkRequestedTimeout(t, bound,
				func() bool { _, ok := awaitOutcome(done, bound); return ok },
				func() { done <- ops.Outcome{} })
		})
	})
	t.Run("success", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			calls := 0
			if !waitUntil(bound, func() bool { calls++; return calls == 3 }) {
				t.Fatal("waitUntil missed a condition that holds")
			}
			done := make(chan ops.Outcome, 1)
			done <- ops.Outcome{Finished: true}
			if out, ok := awaitOutcome(done, bound); !ok || !out.Finished {
				t.Fatalf("awaitOutcome: %+v %v", out, ok)
			}
		})
	})
}

func TestWaitUntilRejectsLateSuccess(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// The condition takes 2ms to answer, so its true answer arrives after
		// the 1ms deadline and must not count as success.
		if waitUntil(time.Millisecond, func() bool {
			time.Sleep(2 * time.Millisecond)
			return true
		}) {
			t.Fatal("waitUntil accepted a condition that held only after the deadline")
		}

		// A condition that holds at the deadline is still timely.
		begin := time.Now()
		if !waitUntil(25*time.Millisecond, func() bool { return time.Since(begin) >= 20*time.Millisecond }) {
			t.Fatal("waitUntil missed a condition that holds before the deadline")
		}

		// The pause is capped to the time left, so the wait never ends later
		// than the bound.
		begin = time.Now()
		if waitUntil(15*time.Millisecond, func() bool { return false }) {
			t.Fatal("waitUntil reported a condition that never holds")
		}
		if elapsed := time.Since(begin); elapsed != 15*time.Millisecond {
			t.Fatalf("waitUntil took %v for a 15ms bound", elapsed)
		}
	})
}

func TestExecSandboxEnded(t *testing.T) {
	e := newEnv(t)
	req := e.execReq("/bin/sh", "-c", "sleep 60")
	s := &sink{}
	// Cancelling the context ends the forwarding of the exec, and with it the
	// handler goroutine, when the test fails before the sandbox ends.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan ops.Outcome, 1)
	go func() {
		done <- e.d.Handle(ctx, ops.Request{Frame: datapath.MustNewFrame(1, e.sandbox, req), SandboxID: e.sandbox}, s)
	}()
	if !waitUntil(waitBound, func() bool { return e.d.HasRunningExec(e.sandbox) }) {
		cancel()
		t.Fatalf("exec did not start within %v", waitBound)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: e.sandbox}); err != nil {
		t.Fatal(err)
	}
	out, ok := awaitOutcome(done, waitBound)
	if !ok {
		cancel()
		t.Fatalf("exec did not complete within %v after its sandbox was deleted", waitBound)
	}
	if !out.Finished || last(s.frames).GetExecEvent().GetSandboxEnded().GetReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("outcome %+v last %v", out, last(s.frames))
	}
}

// pausedSandboxes pauses the first State call of the dispatcher after it read
// the state of the sandbox, so that a test can end the sandbox between the
// state check of an exec and its admission.
type pausedSandboxes struct {
	*sandboxes.Manager
	once        sync.Once
	releaseOnce sync.Once
	observed    chan struct{}
	release     chan struct{}
}

func newPausedSandboxes(m *sandboxes.Manager) *pausedSandboxes {
	return &pausedSandboxes{Manager: m, observed: make(chan struct{}), release: make(chan struct{})}
}

// Release lets the paused State call return. It is idempotent, so a test can
// release the gate on its success path and again from t.Cleanup.
func (p *pausedSandboxes) Release() {
	p.releaseOnce.Do(func() { close(p.release) })
}

// gateOutcome is the result of waiting for a handler to reach a pause gate.
type gateOutcome int

const (
	// gateReached means the handler reached the gate and is paused there.
	gateReached gateOutcome = iota
	// gateHandlerReturned means the handler returned before it reached the gate.
	gateHandlerReturned
	// gateTimedOut means the handler neither reached the gate nor returned
	// within the bound.
	gateTimedOut
)

// awaitGate waits until observed is closed, the handler reports its result on
// done, or bound elapses, so a handler that returns early or never reaches the
// gate fails its test and does not hang it until the test binary times out. A
// result received from done is returned with gateHandlerReturned.
func awaitGate[T any](observed <-chan struct{}, done <-chan T, bound time.Duration) (gateOutcome, T) {
	var zero T
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case <-observed:
		return gateReached, zero
	case r := <-done:
		return gateHandlerReturned, r
	case <-timer.C:
		return gateTimedOut, zero
	}
}

func TestAwaitGate(t *testing.T) {
	t.Run("reached", func(t *testing.T) {
		observed := make(chan struct{})
		close(observed)
		if got, _ := awaitGate(observed, make(chan int, 1), time.Second); got != gateReached {
			t.Fatalf("outcome %v", got)
		}
	})
	t.Run("handler returned early", func(t *testing.T) {
		done := make(chan int, 1)
		done <- 7
		got, r := awaitGate(make(chan struct{}), done, time.Second)
		if got != gateHandlerReturned || r != 7 {
			t.Fatalf("outcome %v result %v", got, r)
		}
	})
	// The timeout case runs in virtual time, so it checks the timer arm itself:
	// an immediate gateTimedOut ends at 0ms and a helper without a timer arm
	// ends at 40ms with the fallback result below. Both fail the 20ms check
	// without relying on the cutoff of the test binary.
	t.Run("never reached", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const (
				bound    = 20 * time.Millisecond
				fallback = 2 * bound
			)
			observed := make(chan struct{})
			done := make(chan int, 1)
			// The fallback lets a helper without a timer arm return with a
			// distinguishable outcome instead of blocking until the binary times
			// out.
			fallbackEnded := make(chan struct{})
			go func() {
				defer close(fallbackEnded)
				time.Sleep(fallback)
				done <- 1
			}()
			// The bubble ends only when every goroutine in it has ended, so wait
			// for the fallback even when awaitGate returned before it fired.
			defer func() { <-fallbackEnded }()
			type result struct {
				outcome gateOutcome
				elapsed time.Duration
			}
			finished := make(chan result, 1)
			begin := time.Now()
			go func() {
				outcome, _ := awaitGate(observed, done, bound)
				finished <- result{outcome: outcome, elapsed: time.Since(begin)}
			}()
			got := <-finished
			if got.outcome != gateTimedOut {
				t.Fatalf("outcome %v, want gateTimedOut", got.outcome)
			}
			if got.elapsed != bound {
				t.Fatalf("awaitGate returned after %v, want exactly the %v bound", got.elapsed, bound)
			}
		})
	})
}

func TestPausedSandboxesReleaseIsIdempotent(t *testing.T) {
	p := newPausedSandboxes(nil)
	p.Release()
	p.Release()
	select {
	case <-p.release:
	default:
		t.Fatal("gate was not released")
	}
}

func (p *pausedSandboxes) State(id string) (ownsandv1.SandboxState, bool) {
	state, ok := p.Manager.State(id)
	p.once.Do(func() {
		close(p.observed)
		<-p.release
	})
	return state, ok
}

// restartCleanupRuntime has no live VMs and cannot remove the retained files.
type restartCleanupRuntime struct{ vmruntime.Runtime }

func (restartCleanupRuntime) Running(context.Context) ([]string, error) { return nil, nil }

func (restartCleanupRuntime) Delete(context.Context, string) error { return os.ErrPermission }

func TestExecRejectsRestartPendingCleanup(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := newID(t)
	now := time.Now()
	record := sandboxes.Record{
		SandboxID:    id,
		State:        ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
		IdleTTL:      time.Hour,
		IdleDeadline: now.Add(30 * time.Minute),
		MaxDeadline:  now.Add(2 * time.Hour),
	}
	if err := st.SaveSandbox(id, record); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	m, err := sandboxes.New(context.Background(), sandboxes.Options{Store: st, Runtime: restartCleanupRuntime{}, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if state, ok := m.State(id); !ok || state != record.State {
		t.Fatalf("retained state = %v, present = %v, want RUNNING", state, ok)
	}
	d, err := ops.New(m, st, ops.Options{Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	m.SetExecTracker(d)
	e := &env{t: t, st: st, d: d, sandbox: id}

	req := e.execReq("/bin/true")
	out, frames, accepted := e.handle(req, nil)
	if accepted || !out.Terminal || out.Finished || out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION ||
		len(frames) != 1 || !proto.Equal(frames[0].GetError(), out.Error) {
		t.Errorf("outcome = %+v, frames = %v, accepted = %v, want one terminal FAILED_PRECONDITION error", out, frames, accepted)
	}
	if _, kept := d.ExecContextErr(req.GetExecId()); kept || d.HasRunningExec(id) || e.savedExecIDs()[req.GetExecId()] {
		t.Error("exec was recorded for a sandbox without a VM")
	}
	if deadline := m.Entries()[0].GetIdleDeadline().AsTime(); !deadline.Equal(record.IdleDeadline) {
		t.Errorf("idle deadline = %v, want %v", deadline, record.IdleDeadline)
	}
}

// TestExecAdmissionRacesSandboxEnd covers an exec that read a running state
// and then lost the race with the end of its sandbox: the exec is refused and
// leaves no record and no forwarding goroutine behind.
func TestExecAdmissionRacesSandboxEnd(t *testing.T) {
	ends := []struct {
		name string
		// end ends the sandbox and returns when the manager has recorded the end.
		end func(t *testing.T, e *env, mgrClk *clock)
	}{
		{"delete", func(t *testing.T, e *env, _ *clock) {
			if _, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: e.sandbox}); err != nil {
				t.Fatal(err)
			}
		}},
		{"ttl", func(t *testing.T, e *env, mgrClk *clock) {
			mgrClk.Advance(3 * time.Hour)
			e.m.Tick(context.Background(), false)
			deadline := time.Now().Add(30 * time.Second)
			for {
				if state, _ := e.m.State(e.sandbox); state == ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
					return
				}
				if time.Now().After(deadline) {
					t.Fatal("sandbox did not end after its TTL")
				}
				time.Sleep(10 * time.Millisecond)
			}
		}},
	}
	for _, tc := range ends {
		t.Run(tc.name, func(t *testing.T) {
			var gate *pausedSandboxes
			mgrClk := &clock{}
			e := newEnvWith(t, envOptions{
				managerNow: mgrClk.Now,
				wrap: func(m *sandboxes.Manager) ops.Sandboxes {
					gate = newPausedSandboxes(m)
					return gate
				},
			})
			// Release the gate on every exit of the test, so a handler that is
			// paused in State cannot outlive a failed test and hang the package.
			t.Cleanup(gate.Release)
			req := e.execReq("/bin/sh", "-c", "sleep 60")
			type result struct {
				out      ops.Outcome
				frames   []*ownsandv1.DataFrame
				accepted bool
			}
			done := make(chan result, 1)
			go func() {
				out, frames, accepted := e.handle(req, nil)
				done <- result{out, frames, accepted}
			}()
			switch outcome, early := awaitGate(gate.observed, done, waitBound); outcome {
			case gateHandlerReturned:
				t.Fatalf("exec handler returned before reaching the state gate: %+v", early)
			case gateTimedOut:
				t.Fatalf("exec handler never reached the state gate within %v", waitBound)
			}
			tc.end(t, e, mgrClk)
			gate.Release()
			var r result
			select {
			case r = <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("exec of an ended sandbox did not return")
			}
			if r.accepted || r.out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION || !r.out.Terminal {
				t.Fatalf("outcome %+v accepted %v", r.out, r.accepted)
			}
			if e.d.HasRunningExec(e.sandbox) {
				t.Fatal("exec registered for an ended sandbox")
			}
			if _, kept := e.d.ExecContextErr(req.GetExecId()); kept {
				t.Fatal("exec record kept for an ended sandbox")
			}
			if e.d.ExecEnded(req.GetExecId()) {
				t.Fatal("exec reported as accepted and ended")
			}
		})
	}
}

// admittedSandboxes pauses the first successful WithRunning call after its
// function returns. Later calls can return while the first exec is still held
// between admission and the start of its forwarding goroutine.
type admittedSandboxes struct {
	*sandboxes.Manager
	claimed     atomic.Bool
	admitted    chan struct{}
	release     chan struct{}
	releaseOnce sync.Once
}

func newAdmittedSandboxes(m *sandboxes.Manager) *admittedSandboxes {
	return &admittedSandboxes{Manager: m, admitted: make(chan struct{}), release: make(chan struct{})}
}

// Release lets the paused WithRunning call return. It is safe to call again
// during cleanup after the test has already released the gate.
func (a *admittedSandboxes) Release() {
	a.releaseOnce.Do(func() { close(a.release) })
}

func (a *admittedSandboxes) WithRunning(id string, fn func()) bool {
	ok := a.Manager.WithRunning(id, fn)
	if ok && a.claimed.CompareAndSwap(false, true) {
		close(a.admitted)
		<-a.release
	}
	return ok
}

func TestAttachPausedBeforeGuestStart(t *testing.T) {
	var gate *admittedSandboxes
	e := newEnvWith(t, envOptions{wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		gate = newAdmittedSandboxes(m)
		return gate
	}})
	t.Cleanup(gate.Release)
	marker := filepath.Join(t.TempDir(), "starts")
	req := e.execReq("/bin/sh", "-c", `printf x >> "$1" || exit 1; printf 0123456789`, "exec", marker)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	original := &sink{}
	handled := make(chan ops.Outcome, 1)
	go func() {
		handled <- e.d.Handle(ctx, ops.Request{
			Frame: datapath.MustNewFrame(1, e.sandbox, req), SandboxID: e.sandbox,
		}, original)
	}()
	select {
	case <-gate.admitted:
	case <-ctx.Done():
		t.Fatal("exec was not admitted")
	}
	if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: e.sandbox}); err != nil {
		t.Fatal(err)
	}
	attach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: e.sandbox, ExecId: req.GetExecId()}
	for _, transport := range []string{"direct", "relay"} {
		t.Run(transport, func(t *testing.T) {
			response := &sink{}
			request := ops.Request{Frame: datapath.MustNewFrame(2, e.sandbox, attach), SandboxID: e.sandbox}
			wantFrames := 2
			if transport == "relay" {
				request.Grant = &ops.GrantCheck{
					Kind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC, OperationID: req.GetExecId(),
				}
				request.OnAccepted = func() {
					_ = response.Send(ctx, datapath.MustNewFrame(2, e.sandbox, &ownsandv1.RequestAccepted{}))
				}
				wantFrames++
			}
			out := e.d.Handle(ctx, request, response)
			frames := response.frames
			if out.Finished || out.Error != nil || len(frames) != wantFrames {
				t.Fatalf("paused attach: %+v %v", out, frames)
			}
			if transport == "relay" && frames[0].GetRequestAccepted() == nil {
				t.Fatalf("expected relay acceptance first: %v", frames)
			}
			start := frames[wantFrames-2].GetExecEvent().GetStarted()
			if start.GetExecId() != req.GetExecId() || start.GetStartTime() != nil ||
				frames[wantFrames-1].GetExecEvent().GetPaused() == nil {
				t.Fatalf("expected start without timestamp followed by paused: %v", frames)
			}
		})
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("before resume, expected no command start: %v", err)
	}
	if _, err := e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: e.sandbox}); err != nil {
		t.Fatal(err)
	}
	gate.Release()
	select {
	case out := <-handled:
		if !out.Finished || out.Error != nil || last(original.frames).GetExecEvent().GetExited() == nil {
			t.Fatalf("original exec: %+v %v", out, original.frames)
		}
	case <-ctx.Done():
		t.Fatal("original exec did not finish")
	}
	start := first(original.frames).GetExecEvent().GetStarted()
	if start.GetExecId() != req.GetExecId() || start.GetStartTime() == nil || !start.GetStartTime().IsValid() {
		t.Fatalf("expected a valid guest start timestamp: %v", start)
	}
	if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: e.sandbox}); err != nil {
		t.Fatal(err)
	}
	attach.StdoutOffset = 4
	out, frames, accepted := e.handle(attach, nil)
	if !accepted || !out.Finished || out.Error != nil || len(frames) != 3 ||
		!proto.Equal(frames[0].GetExecEvent().GetStarted(), start) ||
		frames[1].GetExecEvent().GetStdout().GetOffset() != 4 || stdout(frames) != "456789" ||
		!proto.Equal(frames[2].GetExecEvent(), last(original.frames).GetExecEvent()) {
		t.Fatalf("completed attach on paused sandbox: %+v %v", out, frames)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "x" {
		t.Fatalf("command start marker: %q, %v; want one start", data, err)
	}
}

// TestCloseWaitsForAdmittedExec covers a shutdown that starts after an exec
// was admitted and before its forwarding goroutine started: Close does not
// return until that worker has finished, and an exec that arrives once
// shutdown has started is refused.
func TestCloseWaitsForAdmittedExec(t *testing.T) {
	var gate *admittedSandboxes
	e := newEnvWith(t, envOptions{wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		gate = newAdmittedSandboxes(m)
		return gate
	}})
	req := e.execReq("/bin/sh", "-c", "sleep 60")
	ctx, cancel := context.WithCancel(context.Background())
	handled := make(chan struct{})
	var closed chan struct{}
	// Release the gate and join both goroutines before the fixture shuts down.
	t.Cleanup(func() {
		cancel()
		gate.Release()
		cleanupCtx, stop := context.WithTimeout(context.Background(), waitBound)
		defer stop()
		select {
		case <-handled:
		case <-cleanupCtx.Done():
			t.Error("the handler of the admitted exec did not return")
		}
		if closed != nil {
			select {
			case <-closed:
			case <-cleanupCtx.Done():
				t.Error("the dispatcher shutdown goroutine did not return")
			}
		}
	})
	go func() {
		defer close(handled)
		e.d.Handle(ctx, ops.Request{
			Frame:     datapath.MustNewFrame(7, e.sandbox, req),
			SandboxID: e.sandbox,
		}, &sink{})
	}()
	select {
	case <-gate.admitted:
	case <-time.After(waitBound):
		t.Fatal("exec was not admitted")
	}
	// The exec is registered, but its worker has not started yet.
	if err, kept := e.d.ExecContextErr(req.GetExecId()); !kept || err != nil {
		t.Fatalf("admitted exec: kept %v err %v", kept, err)
	}

	closed = make(chan struct{})
	go func() {
		e.d.Close()
		close(closed)
	}()
	// A worker also cancels its context on exit. Keep the gate closed so that
	// observing cancellation proves that Close has reached shutdown.
	if !waitUntil(waitBound, func() bool {
		err, kept := e.d.ExecContextErr(req.GetExecId())
		return kept && err == context.Canceled
	}) {
		t.Fatal("Close did not cancel the admitted exec context")
	}

	// Make a new request while the admitted exec still holds shutdown open.
	late := e.execReq("/bin/sh", "-c", "sleep 60")
	out, frames, accepted := e.handle(late, nil)
	if accepted || out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("exec during Close: outcome %+v accepted %v frames %d", out, accepted, len(frames))
	}
	if _, kept := e.d.ExecContextErr(late.GetExecId()); kept {
		t.Fatal("exec record kept for an exec refused at shutdown")
	}

	select {
	case <-closed:
		t.Fatal("Close returned while an admitted exec worker had not started")
	case <-time.After(300 * time.Millisecond):
	}
	gate.Release()
	select {
	case <-closed:
	case <-time.After(waitBound):
		t.Fatal("Close did not return after the admitted exec was released")
	}
}

func TestGrantChecks(t *testing.T) {
	e := newEnv(t)
	req := e.execReq("/bin/echo", "hi")
	digest := relaybinding.ExecDigest(req)
	execGrant := &ops.GrantCheck{Kind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, OperationID: req.GetExecId(), Digest: digest}
	bad := &ops.GrantCheck{Kind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, OperationID: req.GetExecId(), Digest: make([]byte, 32)}
	if out, _, accepted := e.handle(req, bad); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED || accepted || !out.Terminal {
		t.Fatalf("digest mismatch: %+v", out)
	}
	wrongKind := &ops.GrantCheck{Kind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC, OperationID: req.GetExecId()}
	if out, _, _ := e.handle(req, wrongKind); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED {
		t.Fatalf("exec under attach grant: %+v", out)
	}
	attach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: e.sandbox, ExecId: req.GetExecId()}
	// AttachExec not_found under an EXEC grant keeps the grant.
	if out, _, _ := e.handle(attach, execGrant); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || out.Terminal {
		t.Fatalf("attach before exec: %+v", out)
	}
	if out, frames, _ := e.handle(req, execGrant); !out.Finished || stdout(frames) != "hi\n" {
		t.Fatalf("exec under grant: %+v", out)
	}
	if out, _, _ := e.handle(attach, execGrant); !out.Finished {
		t.Fatalf("attach under exec grant: %+v", out)
	}
	if out, _, _ := e.handle(attach, bad); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED {
		t.Fatalf("attach with another digest: %+v", out)
	}
	if out, _, _ := e.handle(attach, wrongKind); !out.Finished {
		t.Fatalf("attach under attach grant: %+v", out)
	}
	otherOp := &ops.GrantCheck{Kind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC, OperationID: newID(t)}
	if out, _, _ := e.handle(attach, otherOp); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED {
		t.Fatalf("attach of another exec_id: %+v", out)
	}
	// A frame for another sandbox.
	s := &sink{}
	out := e.d.Handle(context.Background(), ops.Request{Frame: datapath.MustNewFrame(1, newID(t), req), SandboxID: e.sandbox}, s)
	if out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED {
		t.Fatalf("other sandbox: %+v", out)
	}
}

type frameSink func(context.Context, *ownsandv1.DataFrame) error

func (s frameSink) Send(ctx context.Context, frame *ownsandv1.DataFrame) error {
	return s(ctx, frame)
}

// execCompletionGate holds the guest forwarder after it publishes the final
// event. This keeps later work in the forwarder from affecting the tick.
type execCompletionGate struct {
	reached chan struct{}
	release chan struct{}
}

func (g execCompletionGate) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(`"msg":"exec ended in the guest"`)) {
		close(g.reached)
		<-g.release
	}
	return len(p), nil
}

func TestExecCompletionRenewsIdleDeadlineBeforeTick(t *testing.T) {
	t.Parallel()

	truePath, err := exec.LookPath("true")
	if err != nil {
		t.Fatal(err)
	}

	const idleTTL = 5 * time.Minute
	for _, tc := range []struct {
		name            string
		completionAfter time.Duration
		end             ownsandv1.SandboxEndReason
	}{
		{name: "idle expiry", completionAfter: 6 * time.Minute, end: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED},
		{name: "max expiry", completionAfter: 57 * time.Minute, end: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED},
		{name: "caller delete", completionAfter: 6 * time.Minute, end: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			start := time.Now()
			completion := start.Add(tc.completionAfter)
			var elapsed atomic.Int64
			gate := execCompletionGate{reached: make(chan struct{}), release: make(chan struct{})}
			e := newEnvWith(t, envOptions{
				createTime: start,
				idleTTL:    idleTTL,
				managerNow: func() time.Time { return start.Add(time.Duration(elapsed.Load())) },
				execLog:    slog.New(slog.NewJSONHandler(gate, nil)),
				wrap: func(m *sandboxes.Manager) ops.Sandboxes {
					return &faultySandboxes{Manager: m, wrap: func(real guestclient.Dialer) guestclient.Dialer {
						return func(ctx context.Context) (net.Conn, error) {
							elapsed.Store(int64(completion.Sub(start)))
							return real(ctx)
						}
					}}
				},
			})
			defer close(gate.release)

			req := e.execReq(truePath)
			out, frames, _ := e.handle(req, nil)
			if !out.Finished {
				t.Fatalf("exec did not finish: %+v", out)
			}
			requireCleanExit(t, frames)
			select {
			case <-gate.reached:
			case <-time.After(waitBound):
				t.Fatal("guest forwarder did not reach the completion barrier")
			}
			if e.d.HasRunningExec(e.sandbox) {
				t.Fatal("finished exec still counts as running")
			}

			e.m.Tick(t.Context(), false)
			entry := e.m.StateEntry(e.sandbox)
			deadline := completion.Add(idleTTL)
			if entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING ||
				!entry.GetIdleDeadline().AsTime().Equal(deadline) {
				t.Fatalf("tick after old idle deadline: state=%v idle deadline=%v, want RUNNING until %v",
					entry.GetState(), entry.GetIdleDeadline().AsTime(), deadline)
			}

			switch tc.end {
			case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED:
				deadline = start.Add(time.Hour)
			case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER:
				if _, err := e.m.Delete(t.Context(), &ownsandv1.DeleteSandboxCommand{SandboxId: e.sandbox}); err != nil {
					t.Fatal(err)
				}
			}
			elapsed.Store(int64(deadline.Add(-time.Nanosecond).Sub(start)))
			e.m.Tick(t.Context(), false)
			if tc.end != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
				if state, _ := e.m.State(e.sandbox); state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
					t.Fatalf("state just before deadline = %v, want RUNNING", state)
				}
			}
			elapsed.Store(int64(deadline.Sub(start)))
			e.m.Tick(t.Context(), false)
			if !waitUntil(waitBound, func() bool {
				return e.m.StateEntry(e.sandbox).GetState() == ownsandv1.SandboxState_SANDBOX_STATE_DELETED
			}) {
				t.Fatal("sandbox did not become DELETED at its deadline")
			}
			if reason := e.m.StateEntry(e.sandbox).GetEndReason(); reason != tc.end {
				t.Fatalf("end reason = %v, want %v", reason, tc.end)
			}
		})
	}
}

func TestWriteIdleDeadlineAtResponse(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		finish  *ownsandv1.WriteFileFinish
		wantErr bool
	}{
		{name: "final", finish: &ownsandv1.WriteFileFinish{SizeBytes: 1}},
		{name: "non-final"},
		{name: "guest error", finish: &ownsandv1.WriteFileFinish{SizeBytes: 1}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			start := time.Now().Add(-time.Minute)
			var elapsed atomic.Int64
			admission := start.Add(time.Second)
			completion := start.Add(9 * time.Second)
			admissionDeadline := admission.Add(time.Hour)
			e := newEnvWith(t, envOptions{
				managerNow: func() time.Time { return start.Add(time.Duration(elapsed.Load())) },
				wrap: func(m *sandboxes.Manager) ops.Sandboxes {
					return &faultySandboxes{Manager: m, wrap: func(real guestclient.Dialer) guestclient.Dialer {
						return func(ctx context.Context) (net.Conn, error) {
							if entries := m.Entries(); len(entries) != 1 || !entries[0].GetIdleDeadline().AsTime().Equal(admissionDeadline) {
								t.Errorf("idle deadline at guest dial = %v, want %v", entries, admissionDeadline)
							}
							elapsed.Store(int64(completion.Sub(start)))
							return real(ctx)
						}
					}}
				},
			})
			target := filepath.Join(t.TempDir(), "file")
			if tc.wantErr {
				target = filepath.Join(target, "missing-parent")
			}
			req := &ownsandv1.WriteFileRequest{
				OrganizationId: orgID,
				SandboxId:      e.sandbox,
				WriteId:        newID(t),
				Path:           target,
				BindingSalt:    salt(),
				Data:           []byte("x"),
				Finish:         tc.finish,
			}
			wantFinished := tc.finish != nil && !tc.wantErr
			wantDeadline := admissionDeadline
			if wantFinished {
				wantDeadline = completion.Add(time.Hour)
			}
			elapsed.Store(int64(admission.Sub(start)))

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			called := false
			out := e.d.Handle(ctx, ops.Request{
				Frame:     datapath.MustNewFrame(7, e.sandbox, req),
				SandboxID: e.sandbox,
			}, frameSink(func(_ context.Context, frame *ownsandv1.DataFrame) error {
				called = true
				if got := e.m.StateEntry(e.sandbox).GetIdleDeadline().AsTime(); !got.Equal(wantDeadline) {
					t.Errorf("idle deadline when forwarding response = %v, want %v", got, wantDeadline)
				}
				if tc.wantErr {
					if frame.GetError() == nil {
						t.Errorf("response = %v, want a guest error", frame)
					}
				} else if result := frame.GetFileWriteResult(); result == nil || result.GetFinished() != wantFinished {
					t.Errorf("response = %v, want a write result with finished=%t", frame, wantFinished)
				}
				return nil
			}))
			if !called || out.Finished != wantFinished || (out.Error != nil) != tc.wantErr {
				t.Fatalf("response forwarded=%t, outcome=%+v", called, out)
			}
		})
	}
}

func TestReadAndWrite(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "f.txt")
	w := &ownsandv1.WriteFileRequest{OrganizationId: orgID, SandboxId: e.sandbox, WriteId: newID(t), Path: target, BindingSalt: salt(), Data: []byte("hello ")}
	wdigest := relaybinding.WriteFileDigest(w)
	wgrant := &ops.GrantCheck{Kind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, OperationID: w.GetWriteId(), Digest: wdigest}
	out, frames, accepted := e.handle(w, wgrant)
	if out.Error != nil || accepted || first(frames).GetFileWriteResult().GetLength() != 6 {
		t.Fatalf("first chunk: %+v %v", out, frames)
	}
	// A continuation without bound fields is checked against the recorded
	// digest.
	cont := &ownsandv1.WriteFileRequest{OrganizationId: orgID, SandboxId: e.sandbox, WriteId: w.GetWriteId(), Offset: 6, Data: []byte("world"), Finish: &ownsandv1.WriteFileFinish{SizeBytes: 11, Mode: 0o644}}
	badGrant := &ops.GrantCheck{Kind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, OperationID: w.GetWriteId(), Digest: make([]byte, 32)}
	if out, _, _ := e.handle(cont, badGrant); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED {
		t.Fatalf("continuation with another digest: %+v", out)
	}
	out, frames, _ = e.handle(cont, wgrant)
	if !out.Finished || !first(frames).GetFileWriteResult().GetFinished() {
		t.Fatalf("finish: %+v %v", out, frames)
	}
	if b, _ := os.ReadFile(target); string(b) != "hello world" {
		t.Fatalf("target %q", b)
	}
	unknown := &ownsandv1.WriteFileRequest{OrganizationId: orgID, SandboxId: e.sandbox, WriteId: newID(t), Data: []byte("x")}
	if out, _, _ := e.handle(unknown, nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("unknown write: %+v", out)
	}

	r := &ownsandv1.ReadFileRequest{OrganizationId: orgID, SandboxId: e.sandbox, ReadId: newID(t), Path: target, BindingSalt: salt()}
	rgrant := &ops.GrantCheck{Kind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, OperationID: r.GetReadId(), Digest: relaybinding.ReadFileDigest(r)}
	out, frames, accepted = e.handle(r, rgrant)
	var data []byte
	for _, f := range frames {
		data = append(data, f.GetFileReadEvent().GetChunk().GetData()...)
	}
	if !out.Finished || !accepted || !bytes.Equal(data, []byte("hello world")) || last(frames).GetFileReadEvent().GetEnd().GetSizeBytes() != 11 {
		t.Fatalf("read: %+v %q", out, data)
	}
	other := proto.Clone(r).(*ownsandv1.ReadFileRequest)
	other.Path = filepath.Join(dir, "other")
	if out, _, _ := e.handle(other, nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED {
		t.Fatalf("read_id with another path: %+v", out)
	}
	missing := &ownsandv1.ReadFileRequest{OrganizationId: orgID, SandboxId: e.sandbox, ReadId: newID(t), Path: filepath.Join(dir, "missing"), BindingSalt: salt()}
	if out, _, _ := e.handle(missing, nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || !out.Terminal {
		t.Fatalf("missing file: %+v", out)
	}
	// File operation IDs expire 15 minutes after their last use and are
	// remembered for 30 minutes.
	e.clk.Advance(16 * time.Minute)
	e.d.Sweep()
	r.Offset = 0
	if out, _, _ := e.handle(r, nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("expired read: %+v", out)
	}
}

func (e *env) readReq(path string) *ownsandv1.ReadFileRequest {
	return &ownsandv1.ReadFileRequest{
		OrganizationId: orgID, SandboxId: e.sandbox,
		ReadId: newID(e.t), Path: path, BindingSalt: salt(),
	}
}

func (e *env) requireGuestNotFound(req *ownsandv1.ReadFileRequest) {
	e.t.Helper()
	out, _, accepted := e.handle(req, nil)
	if !accepted || out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		e.t.Fatalf("expected the guest to report a missing file: outcome %+v, accepted %v", out, accepted)
	}
}

func (e *env) requireFileOpError(req proto.Message, code ownsandv1.ErrorCode, message string) {
	e.t.Helper()
	out, frames, accepted := e.handle(req, nil)
	if accepted || out.Error.GetCode() != code || out.Error.GetMessage() != message ||
		len(frames) != 1 || !proto.Equal(frames[0].GetError(), out.Error) {
		e.t.Fatalf("expected agent error %s %q: outcome %+v, frames %v, accepted %v", code, message, out, frames, accepted)
	}
	if code == ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED && out.Terminal {
		e.t.Fatal("capacity rejection must allow a retry")
	}
}

// capacityWarningInterval is the documented minimum time between two capacity
// warnings of one sandbox. The tests keep their own copy so a change of the
// production interval is noticed.
const capacityWarningInterval = 5 * time.Second

const (
	fileOpExpiredMessage  = "operation expired, or the caller's clock may be behind"
	fileOpCapacityMessage = "agent file operation capacity for this sandbox reached"
)

func TestFileOpHeldLimitEvictsOldestIdle(t *testing.T) {
	e := newEnvWith(t, envOptions{maxHeldFileOps: 2})
	path := filepath.Join(t.TempDir(), "missing")
	first, second := e.readReq(path), e.readReq(path)
	e.requireGuestNotFound(first)
	e.clk.Advance(time.Second)
	e.requireGuestNotFound(second)
	// Reuse the first record, so it was created first but used last. Evicting
	// by creation order would then expire the first record, and only eviction
	// by last use expires the second.
	e.clk.Advance(time.Second)
	e.requireGuestNotFound(first)
	e.clk.Advance(time.Second)
	e.requireGuestNotFound(e.readReq(path))
	e.requireFileOpError(second, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, fileOpExpiredMessage)
	e.requireGuestNotFound(first)
}

type holdFileReadSink struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *holdFileReadSink) Send(ctx context.Context, _ *ownsandv1.DataFrame) error {
	s.once.Do(func() { close(s.started) })
	select {
	case <-s.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// heldRead is a read handler that runs while its sink holds the stream open.
// Every wait on it is bounded, so that a handler that ignores cancellation
// fails its test instead of stalling it until the package timeout.
type heldRead struct {
	sink   *holdFileReadSink
	cancel context.CancelFunc
	done   chan struct{}
	// out is valid only after done is closed.
	out ops.Outcome
}

// startHeldRead runs handle and waits up to bound for its first response. It
// returns a non-nil heldRead even on failure, so that the caller can stop it.
func startHeldRead(handle func(context.Context, *holdFileReadSink) ops.Outcome, bound time.Duration) (*heldRead, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	h := &heldRead{
		sink:   &holdFileReadSink{started: make(chan struct{}), release: make(chan struct{})},
		cancel: cancel,
		done:   make(chan struct{}),
	}
	go func() {
		defer close(h.done)
		h.out = handle(ctx, h.sink)
	}()
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case <-h.sink.started:
		// The request ran far enough for the guest to send a response.
		return h, nil
	case <-h.done:
		return h, fmt.Errorf("read ended before the first response: %+v", h.out)
	case <-timer.C:
		return h, fmt.Errorf("no first read response within %v", bound)
	}
}

// join waits up to bound for the handler to return.
func (h *heldRead) join(bound time.Duration) bool {
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case <-h.done:
		return true
	case <-timer.C:
		return false
	}
}

// release lets the held stream continue and waits for the read to finish.
func (h *heldRead) release(bound time.Duration) error {
	close(h.sink.release)
	if !h.join(bound) {
		return fmt.Errorf("released read did not return within %v", bound)
	}
	if !h.out.Finished {
		return fmt.Errorf("released read did not finish: %+v", h.out)
	}
	return nil
}

// stop cancels the read and waits for the handler to return.
func (h *heldRead) stop(bound time.Duration) error {
	h.cancel()
	if !h.join(bound) {
		return fmt.Errorf("canceled read did not return within %v", bound)
	}
	return nil
}

// holdFileRead waits for the first response and holds the stream open until
// the returned function releases it and waits for completion.
func (e *env) holdFileRead(req *ownsandv1.ReadFileRequest) func() {
	e.t.Helper()
	h, err := startHeldRead(func(ctx context.Context, s *holdFileReadSink) ops.Outcome {
		return e.d.Handle(ctx, ops.Request{
			Frame: datapath.MustNewFrame(7, req.GetSandboxId(), req), SandboxID: req.GetSandboxId(),
		}, s)
	}, waitBound)
	e.t.Cleanup(func() {
		if err := h.stop(waitBound); err != nil {
			e.t.Error(err)
		}
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return func() {
		e.t.Helper()
		if err := h.release(waitBound); err != nil {
			e.t.Fatal(err)
		}
	}
}

// The controls below use handlers that ignore cancellation.
func TestHeldReadJoinsAreBounded(t *testing.T) {
	const stallBound = 50 * time.Millisecond
	expect := func(t *testing.T, err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error %v, want %q", err, want)
		}
	}
	// unstall lets the stalled handler return before the subtest ends.
	unstall := func(t *testing.T, h *heldRead, stalled chan struct{}) {
		close(stalled)
		if !h.join(waitBound) {
			t.Errorf("handler did not return within %v", waitBound)
		}
		h.cancel()
	}

	t.Run("before-first-response", func(t *testing.T) {
		stalled := make(chan struct{})
		h, err := startHeldRead(func(context.Context, *holdFileReadSink) ops.Outcome {
			<-stalled
			return ops.Outcome{}
		}, stallBound)
		defer unstall(t, h, stalled)
		expect(t, err, "no first read response")
		expect(t, h.stop(stallBound), "canceled read did not return")
	})

	t.Run("after-release", func(t *testing.T) {
		stalled := make(chan struct{})
		h, err := startHeldRead(func(_ context.Context, s *holdFileReadSink) ops.Outcome {
			// The send ignores cancellation, so only release ends it.
			_ = s.Send(context.Background(), nil)
			<-stalled
			return ops.Outcome{Finished: true}
		}, waitBound)
		defer unstall(t, h, stalled)
		if err != nil {
			t.Fatal(err)
		}
		expect(t, h.release(stallBound), "released read did not return")
		expect(t, h.stop(stallBound), "canceled read did not return")
	})
}

func TestFileOpHeldLimitRejectsWhenAllOpen(t *testing.T) {
	e := newEnvWith(t, envOptions{maxHeldFileOps: 2})
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	release := e.holdFileRead(e.readReq(path))
	releaseSecond := e.holdFileRead(e.readReq(path))
	third := e.readReq(path)
	e.requireFileOpError(third, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, fileOpCapacityMessage)
	// A second request with the same ID and a different digest must still
	// reach the capacity check, because rejection leaves no record.
	changed := proto.Clone(third).(*ownsandv1.ReadFileRequest)
	changed.BindingSalt = salt()
	e.requireFileOpError(changed, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, fileOpCapacityMessage)
	release()
	out, _, accepted := e.handle(third, nil)
	if !out.Finished || !accepted {
		t.Fatalf("retry after release: outcome %+v, accepted %v", out, accepted)
	}
	releaseSecond()
}

func TestFileOpHeldLimitCountsWrites(t *testing.T) {
	e := newEnvWith(t, envOptions{maxHeldFileOps: 2})
	dir := t.TempDir()
	w := &ownsandv1.WriteFileRequest{
		OrganizationId: orgID, SandboxId: e.sandbox, WriteId: newID(t),
		Path: filepath.Join(dir, "file"), BindingSalt: salt(), Data: []byte("x"),
	}
	if out, frames, _ := e.handle(w, nil); out.Error != nil || len(frames) != 1 ||
		frames[0].GetFileWriteResult().GetLength() != 1 {
		t.Fatalf("first write chunk: outcome %+v, frames %v", out, frames)
	}
	e.clk.Advance(time.Second)
	path := filepath.Join(dir, "missing")
	e.requireGuestNotFound(e.readReq(path))
	e.requireGuestNotFound(e.readReq(path))
	cont := &ownsandv1.WriteFileRequest{
		OrganizationId: orgID, SandboxId: e.sandbox, WriteId: w.GetWriteId(),
		Offset: 1, Data: []byte("y"),
	}
	e.requireFileOpError(cont, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, fileOpExpiredMessage)
}

func TestFileOpHeldLimitPerSandbox(t *testing.T) {
	e := newEnvWith(t, envOptions{maxHeldFileOps: 1})
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	release := e.holdFileRead(e.readReq(path))
	e.requireFileOpError(e.readReq(path), ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, fileOpCapacityMessage)
	e.sandbox = e.createSandbox()
	otherPath := filepath.Join(dir, "other")
	if err := os.WriteFile(otherPath, []byte("world"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, frames, accepted := e.handle(e.readReq(otherPath), nil)
	if !out.Finished || !accepted || len(frames) == 0 ||
		last(frames).GetFileReadEvent().GetEnd().GetSizeBytes() != 5 {
		t.Fatalf("read in other sandbox: outcome %+v, frames %v, accepted %v", out, frames, accepted)
	}
	release()
}

func TestFileOpHeldLimitRejectLog(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	e := newEnvWith(t, envOptions{maxHeldFileOps: 1, frozenClock: true, execLog: logger})
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	release := e.holdFileRead(e.readReq(path))
	req := e.readReq(path)
	reject := func() {
		e.requireFileOpError(req, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, fileOpCapacityMessage)
	}
	readWarning := func(count int) {
		t.Helper()
		var rec struct {
			Level     string `json:"level"`
			Message   string `json:"msg"`
			SandboxID string `json:"sandbox_id"`
			Limit     int    `json:"limit"`
			Rejected  int    `json:"rejected"`
		}
		line, err := logs.ReadBytes('\n')
		if err != nil {
			t.Fatalf("warning missing: %v", err)
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Level != "WARN" || rec.Message != "file operation rejected at sandbox capacity" ||
			rec.SandboxID != e.sandbox || rec.Limit != 1 || rec.Rejected != count {
			t.Fatalf("warning %s, want sandbox %s limit 1 rejected %d", line, e.sandbox, count)
		}
		if logs.Len() != 0 {
			t.Fatalf("unexpected extra logs: %s", &logs)
		}
	}
	// The first rejection warns. The next eight, at the same instant, only
	// count.
	for range 9 {
		reject()
	}
	readWarning(1)
	// One nanosecond before the interval ends, the rejection only counts.
	e.clk.Advance(capacityWarningInterval - time.Nanosecond)
	reject()
	if logs.Len() != 0 {
		t.Fatalf("warning before the interval ended: %s", &logs)
	}
	// At exactly the interval, the rejection warns and the count includes it.
	e.clk.Advance(time.Nanosecond)
	reject()
	readWarning(10)
	release()
}

func TestExecContextCanceledWhenForwardingEnds(t *testing.T) {
	e := newEnv(t)
	// Control: a running exec keeps its context live.
	running := e.execReq("/bin/sh", "-c", "sleep 60")
	rs := &sink{}
	// Cancelling the context ends the forwarding of the exec, and with it the
	// handler goroutine, when the test fails before the sandbox ends.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	rdone := make(chan ops.Outcome, 1)
	go func() {
		rdone <- e.d.Handle(ctx, ops.Request{Frame: datapath.MustNewFrame(1, e.sandbox, running), SandboxID: e.sandbox}, rs)
	}()
	// The handler returns early when the exec is not admitted, so the wait
	// also watches its outcome and reports why it ended.
	for deadline := time.Now().Add(waitBound); !e.d.HasRunningExec(e.sandbox); {
		select {
		case out := <-rdone:
			t.Fatalf("exec handler returned before the exec started: finished %v error %v", out.Finished, out.Error)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("exec did not start within %v", waitBound)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err, kept := e.d.ExecContextErr(running.GetExecId()); !kept || err != nil {
		t.Fatalf("running exec context: kept %v err %v", kept, err)
	}

	// A finished exec cancels its context and keeps its result.
	req := e.execReq("/bin/sh", "-c", "echo done")
	if out, _, _ := e.handle(req, nil); !out.Finished {
		t.Fatalf("exec: %+v", out)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		err, kept := e.d.ExecContextErr(req.GetExecId())
		if !kept {
			t.Fatal("finished exec is not kept")
		}
		if err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("exec context not canceled after forwarding ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
	attach := &ownsandv1.AttachExecRequest{OrganizationId: orgID, SandboxId: e.sandbox, ExecId: req.GetExecId()}
	out, frames, _ := e.handle(attach, nil)
	if !out.Finished || stdout(frames) != "done\n" {
		t.Fatalf("attach after cancel: %+v %q", out, stdout(frames))
	}
	e.clk.Advance(11 * time.Minute)
	e.d.Sweep()
	if out, _, _ := e.handle(attach, nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("attach after sweep: %+v", out)
	}

	// The running exec is still live, and its handler returns after deletion.
	if err, _ := e.d.ExecContextErr(running.GetExecId()); err != nil {
		t.Fatalf("running exec context canceled early: %v", err)
	}
	if _, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: e.sandbox}); err != nil {
		t.Fatal(err)
	}
	if _, ok := awaitOutcome(rdone, waitBound); !ok {
		t.Fatalf("exec handler did not return within %v after the sandbox ended", waitBound)
	}

	t.Run("sandbox-deletion", func(t *testing.T) {
		var gate *admittedSandboxes
		e := newEnvWith(t, envOptions{wrap: func(m *sandboxes.Manager) ops.Sandboxes {
			gate = newAdmittedSandboxes(m)
			return gate
		}})
		// Release the admitted worker before dispatcher cleanup waits for it.
		t.Cleanup(gate.Release)
		req := e.execReq("/bin/sh", "-c", "echo done")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan ops.Outcome, 1)
		go func() {
			done <- e.d.Handle(ctx, ops.Request{
				Frame:     datapath.MustNewFrame(1, e.sandbox, req),
				SandboxID: e.sandbox,
			}, &sink{})
		}()
		switch outcome, early := awaitGate(gate.admitted, done, waitBound); outcome {
		case gateHandlerReturned:
			t.Fatalf("exec handler returned before admission: %+v", early)
		case gateTimedOut:
			t.Fatalf("exec was not admitted within %v", waitBound)
		}
		if err, kept := e.d.ExecContextErr(req.GetExecId()); !kept || err != nil {
			t.Fatalf("admitted exec context: kept %v, err %v, want a retained exec with a live context", kept, err)
		}

		if _, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: e.sandbox}); err != nil {
			t.Fatal(err)
		}
		// Check before release because the worker also cancels its context on exit.
		if err, kept := e.d.ExecContextErr(req.GetExecId()); !kept || err != context.Canceled {
			t.Fatalf("exec context after deletion: kept %v, err %v, want a retained exec with context.Canceled", kept, err)
		}
		gate.Release()
		if _, ok := awaitOutcome(done, waitBound); !ok {
			t.Fatalf("exec handler did not return within %v after admission was released", waitBound)
		}
	})
}

// refusingSandboxes models a sandbox whose record is RUNNING but that the
// manager refuses to admit (for example a retained snapshot-paused VM after a
// failed resume) while refuse is set. Its guest stays reachable, so a request
// that skips the admission check would reach the guest.
type refusingSandboxes struct {
	*sandboxes.Manager
	refuse atomic.Bool
}

func (r *refusingSandboxes) WithRunning(id string, fn func()) bool {
	if r.refuse.Load() {
		return false
	}
	return r.Manager.WithRunning(id, fn)
}

// hasFileEvent reports whether a frame carries guest file data.
func hasFileEvent(frames []*ownsandv1.DataFrame) bool {
	for _, f := range frames {
		if f.GetFileReadEvent() != nil || f.GetFileWriteResult() != nil {
			return true
		}
	}
	return false
}

// TestFileOpsRefusedWhileSandboxNotAdmitted checks that read and write return
// the state error at once while the manager does not admit the sandbox, and
// work again after it does.
func TestFileOpsRefusedWhileSandboxNotAdmitted(t *testing.T) {
	var gate *refusingSandboxes
	e := newEnvWith(t, envOptions{wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		gate = &refusingSandboxes{Manager: m}
		return gate
	}})
	target := filepath.Join(t.TempDir(), "f.txt")
	if err := os.WriteFile(target, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	gate.refuse.Store(true)
	r := e.readReq(target)
	if out, frames, accepted := e.handle(r, nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION || accepted || hasFileEvent(frames) {
		t.Fatalf("read while refused: %+v %v %v", out, frames, accepted)
	}
	w := &ownsandv1.WriteFileRequest{OrganizationId: orgID, SandboxId: e.sandbox, WriteId: newID(t), Path: filepath.Join(filepath.Dir(target), "w.txt"), BindingSalt: salt(), Data: []byte("x"), Finish: &ownsandv1.WriteFileFinish{SizeBytes: 1, Mode: 0o644}}
	if out, frames, accepted := e.handle(w, nil); out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION || accepted || hasFileEvent(frames) {
		t.Fatalf("write while refused: %+v %v %v", out, frames, accepted)
	}
	gate.refuse.Store(false)
	if out, _, _ := e.handle(r, nil); out.Error != nil || !out.Finished {
		t.Fatalf("read after admission: %+v", out)
	}
	if out, _, _ := e.handle(w, nil); out.Error != nil || !out.Finished {
		t.Fatalf("write after admission: %+v", out)
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(target), "w.txt")); string(b) != "x" {
		t.Fatalf("written file %q", b)
	}
}

// faultySandboxes gives the dispatcher a guest client whose dialer a test
// controls. It keeps one client for the sandbox, so the failure counters
// of the dialer span the retries of one exec.
type faultySandboxes struct {
	*sandboxes.Manager
	wrap func(guestclient.Dialer) guestclient.Dialer

	mu     sync.Mutex
	client *guestclient.Client
}

func (f *faultySandboxes) Guest(id string) (*guestclient.Client, bool) {
	real, ok := f.Manager.Guest(id)
	if !ok {
		return nil, false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.client == nil {
		f.client = real.WithDialer(f.wrap)
	}
	return f.client, true
}

// cutConn is a connection that a test can close from outside.
type cutConn struct {
	net.Conn
}

// gatedCommand is the shell prologue of a command that cutFirstAfterStart
// controls: it records its start in "$1", then blocks until the fixture creates
// the gate file "$2" after it cut the connection. The loop gives up after about
// ten seconds so that a failed fixture cannot hang the test.
const gatedCommand = `echo run >> "$1"; i=0; while [ ! -e "$2" ] && [ "$i" -lt 500 ]; do sleep 0.02; i=$((i+1)); done; `

// cutPollInterval is the delay between two reads of the start marker.
const cutPollInterval = 10 * time.Millisecond

// cutDeadline bounds how long the worker of cutFirstAfterStart waits for the
// start marker, so that a command that never starts cannot hang the test.
const cutDeadline = 10 * time.Second

// cutWorker is the goroutine of cutFirstAfterStart. It polls count until the
// command wrote its start marker, then closes the first connection and creates
// the gate file.
//
// The worker ends when ctx ends, at the next poll and without a cut: a test
// that returns early no longer waits for the deadline. A marker that cannot be
// read for a reason other than a missing file ends the worker at once. Every
// failure is sent on the returned channel, which the worker closes when it
// has exited. The worker creates the gate file on every path so that the
// command never waits for its own timeout. cut reports whether the worker
// closed the connection.
func cutWorker(ctx context.Context, count, gate string, first func() *cutConn) (problems <-chan string, cut *atomic.Bool) {
	out := make(chan string, 3)
	didCut := new(atomic.Bool)
	go func() {
		defer close(out)
		defer func() {
			if err := os.WriteFile(gate, nil, 0o600); err != nil {
				out <- fmt.Sprintf("create the gate file: %v", err)
			}
		}()
		// started reports whether the command wrote its marker. An error is a
		// read failure other than a missing file: a missing file only means that
		// the command has not started yet.
		started := func() (bool, error) {
			data, err := os.ReadFile(count)
			if errors.Is(err, fs.ErrNotExist) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			return strings.Count(string(data), "\n") >= 1, nil
		}
		deadline := time.NewTimer(cutDeadline)
		defer deadline.Stop()
		ticker := time.NewTicker(cutPollInterval)
		defer ticker.Stop()
		for {
			ok, err := started()
			if err != nil {
				out <- fmt.Sprintf("read the start marker %s: %v", count, err)
				return
			}
			if ok {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-deadline.C:
				out <- "the command did not start before the deadline"
				return
			case <-ticker.C:
			}
		}
		cutPollHook()
		conn := first()
		if conn == nil {
			out <- "no first connection to cut"
			return
		}
		didCut.Store(true)
		if err := conn.Close(); err != nil {
			out <- fmt.Sprintf("cut the first connection: %v", err)
		}
	}()
	return out, didCut
}

// cutFirstAfterStart closes the first guest connection after the command wrote
// its start marker to count and before the command may finish: the command
// waits for the gate file, which the worker creates only after the cut, so a
// late poll cannot let the command complete before the cut. It returns the
// gate path to pass to the command.
//
// The worker stops and is joined by t.Cleanup, which runs before the cleanup
// of the temporary directory that holds the gate, so the worker never
// outlives the directory even when the test ends early through t.Fatalf. The
// returned function ends the polling, waits for the worker and reports its
// problems through t; call it after the dispatch returned. It also reports a
// dispatch that returned before the connection was cut.
func cutFirstAfterStart(t *testing.T, count string, first func() *cutConn) (gate string, wait func()) {
	t.Helper()
	// The gate directory comes first: cleanups run in reverse order, so the
	// join below runs before the directory is removed.
	gate = filepath.Join(t.TempDir(), "gate")
	ctx, cancel := context.WithCancel(context.Background())
	var (
		problems <-chan string
		cut      *atomic.Bool
	)
	// join ends the polling and drains the channel until the worker closes it.
	join := func() (reported int) {
		cancel()
		for msg := range problems {
			reported++
			t.Error(msg)
		}
		return reported
	}
	// Register the join before the worker starts, so that no path leaves a
	// running worker without it.
	t.Cleanup(func() { join() })
	problems, cut = cutWorker(ctx, count, gate, first)
	return gate, func() {
		t.Helper()
		if join() == 0 && !cut.Load() {
			t.Error("the dispatch returned before the helper cut the first connection")
		}
	}
}

// cutPollHook runs between the start marker and the cut. It is a no-op and
// exists so that a scratch run can delay the cut to prove the gate.
func cutPollHook() {}

// drainCutProblems returns the problems that a cutWorker reported once it has
// exited. It fails the test when the worker does not exit within limit, which
// is far below the deadline of the worker.
func drainCutProblems(t *testing.T, problems <-chan string, limit time.Duration) []string {
	t.Helper()
	var got []string
	timeout := time.After(limit)
	for {
		select {
		case msg, ok := <-problems:
			if !ok {
				return got
			}
			got = append(got, msg)
		case <-timeout:
			t.Fatalf("the worker did not exit within %v", limit)
		}
	}
}

// TestCutWorkerStopsWhenTheScopeEndsBeforeTheStart checks that ending the
// context of the worker before the command wrote a marker ends the polling at
// once: the worker neither cuts the connection nor reports a problem, and it
// still creates the gate file so that the command never waits for it.
func TestCutWorkerStopsWhenTheScopeEndsBeforeTheStart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gate := filepath.Join(dir, "gate")
	var asked atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	problems, cut := cutWorker(ctx, filepath.Join(dir, "never written"), gate, func() *cutConn {
		asked.Store(true)
		return nil
	})
	cancel()
	if got := drainCutProblems(t, problems, 5*time.Second); len(got) != 0 {
		t.Fatalf("problems %v, want none after the scope ended", got)
	}
	if asked.Load() || cut.Load() {
		t.Fatal("the worker cut the connection after its scope ended")
	}
	if _, err := os.Stat(gate); err != nil {
		t.Fatalf("gate file: %v, want it created on every path", err)
	}
}

// TestCutWorkerReportsAMarkerReadError checks that a start marker that cannot
// be read for a reason other than a missing file is reported at once with its
// cause, not as a command that did not start before the deadline. A directory
// at the marker path stands for such a marker on every platform.
func TestCutWorkerReportsAMarkerReadError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker")
	if err := os.Mkdir(marker, 0o755); err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(dir, "gate")
	var asked atomic.Bool
	problems, cut := cutWorker(context.Background(), marker, gate, func() *cutConn {
		asked.Store(true)
		return nil
	})
	got := drainCutProblems(t, problems, 5*time.Second)
	if len(got) != 1 || !strings.Contains(got[0], "read the start marker") || !strings.Contains(got[0], marker) {
		t.Fatalf("problems %q, want one read error for %s", got, marker)
	}
	if asked.Load() || cut.Load() {
		t.Fatal("the worker cut the connection although it could not read the marker")
	}
	if _, err := os.Stat(gate); err != nil {
		t.Fatalf("gate file: %v, want it created on every path", err)
	}
}

// TestCutFirstAfterStartEndsPollingWhenTheTestEnds checks that a test that
// returns before the command started does not wait for the ten second
// deadline of the worker: the cleanup of the fixture ends the polling and
// joins the worker, and reports nothing for a worker that was only stopped.
func TestCutFirstAfterStartEndsPollingWhenTheTestEnds(t *testing.T) {
	t.Parallel()
	begin := time.Now()
	t.Run("returns before the command started", func(t *testing.T) {
		count := filepath.Join(t.TempDir(), "run count")
		cutFirstAfterStart(t, count, func() *cutConn {
			t.Error("cut the connection of a command that never started")
			return nil
		})
	})
	if elapsed := time.Since(begin); elapsed > 5*time.Second {
		t.Fatalf("the test took %v to end, want the polling to stop at once", elapsed)
	}
}

// TestCutFirstAfterStartJoinsTheWorkerOnCleanup checks that the cleanup of the
// fixture waits for a worker that is in the middle of the cut, so that the
// worker never outlives the test or its temporary directory. The subtest
// returns without calling wait, as a test does after a t.Fatalf.
func TestCutFirstAfterStartJoinsTheWorkerOnCleanup(t *testing.T) {
	t.Parallel()
	var reached, finished atomic.Bool
	t.Run("returns while the worker cuts", func(t *testing.T) {
		count := filepath.Join(t.TempDir(), "run count")
		if err := os.WriteFile(count, []byte("run\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cutFirstAfterStart(t, count, func() *cutConn {
			reached.Store(true)
			time.Sleep(200 * time.Millisecond)
			finished.Store(true)
			return &cutConn{Conn: nopConn{}}
		})
		for !reached.Load() {
			time.Sleep(time.Millisecond)
		}
	})
	if !finished.Load() {
		t.Fatal("the subtest ended while the worker was still running")
	}
}

// nopConn is a connection that accepts a close and nothing else.
type nopConn struct{ net.Conn }

func (nopConn) Close() error { return nil }

// readCount returns the number of lines that commands appended to path.
func readCount(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

func waitForCount(t *testing.T, path string, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for readCount(t, path) < want {
		if time.Now().After(deadline) {
			t.Fatalf("%s has %d lines after 10 seconds, want %d", path, readCount(t, path), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestExecStartsOnceWhenTheFirstDialFails checks that an exec whose first
// connection to the guest helper fails before any request was sent starts the
// command once on the next connection and reports its result, instead of
// attaching to an exec that the helper never saw.
func TestExecStartsOnceWhenTheFirstDialFails(t *testing.T) {
	var dials atomic.Int32
	e := newEnvWith(t, envOptions{wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		return &faultySandboxes{Manager: m, wrap: func(real guestclient.Dialer) guestclient.Dialer {
			return func(ctx context.Context) (net.Conn, error) {
				if dials.Add(1) == 1 {
					return nil, fmt.Errorf("injected dial failure")
				}
				return real(ctx)
			}
		}}
	}})
	count := filepath.Join(t.TempDir(), "run count")
	req := e.execReq("/bin/sh", "-c", `echo run >> "$1"; echo done`, "sh", count)
	out, frames, accepted := e.handle(req, nil)
	if !out.Finished || !accepted {
		t.Fatalf("outcome %+v accepted %v", out, accepted)
	}
	if got := last(frames).GetExecEvent().GetFailed(); got != nil {
		t.Fatalf("exec failed: %v", got)
	}
	requireCleanExit(t, frames)
	if stdout(frames) != "done\n" {
		t.Fatalf("stdout %q", stdout(frames))
	}
	if n := dials.Load(); n < 2 {
		t.Fatalf("dials %d, want the failed dial and a retry", n)
	}
	if n := readCount(t, count); n != 1 {
		t.Fatalf("command ran %d times, want 1", n)
	}
}

// TestExecAttachesAfterTheStartWasDelivered checks that a guest stream that is
// cut after the guest started the command makes the next attempt attach from
// the kept offsets, so the command runs once and its output is complete.
func TestExecAttachesAfterTheStartWasDelivered(t *testing.T) {
	var (
		mu    sync.Mutex
		first *cutConn
		dials int
	)
	e := newEnvWith(t, envOptions{wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		return &faultySandboxes{Manager: m, wrap: func(real guestclient.Dialer) guestclient.Dialer {
			return func(ctx context.Context) (net.Conn, error) {
				conn, err := real(ctx)
				if err != nil {
					return nil, err
				}
				mu.Lock()
				defer mu.Unlock()
				dials++
				if dials > 1 {
					return conn, nil
				}
				first = &cutConn{Conn: conn}
				return first, nil
			}
		}}
	}})
	count := filepath.Join(t.TempDir(), "run count")
	gate, waitCut := cutFirstAfterStart(t, count, func() *cutConn {
		mu.Lock()
		defer mu.Unlock()
		return first
	})
	req := e.execReq("/bin/sh", "-c", gatedCommand+`echo before; sleep 2; echo after`, "sh", count, gate)
	out, frames, _ := e.handle(req, nil)
	waitCut()
	if !out.Finished {
		t.Fatalf("outcome %+v", out)
	}
	requireCleanExit(t, frames)
	if stdout(frames) != "before\nafter\n" {
		t.Fatalf("stdout %q, want the complete output once", stdout(frames))
	}
	mu.Lock()
	n := dials
	mu.Unlock()
	if n < 2 {
		t.Fatalf("dials %d, want a second connection after the cut", n)
	}
	if n := readCount(t, count); n != 1 {
		t.Fatalf("command ran %d times, want 1", n)
	}
}

// TestExecDoesNotRestartWhenTheHelperHasNoRecord checks that a guest helper
// that lost its record of the exec (a restarted helper) is only asked to
// attach: the exec ends with the failure of the guest and the command does not
// run again. The second sandbox stands for the restarted helper: it never saw
// the exec ID.
func TestExecDoesNotRestartWhenTheHelperHasNoRecord(t *testing.T) {
	fresh := newEnv(t)
	freshClient, ok := fresh.m.Guest(fresh.sandbox)
	if !ok {
		t.Fatal("no guest client for the second sandbox")
	}
	var freshDial guestclient.Dialer
	freshClient.WithDialer(func(d guestclient.Dialer) guestclient.Dialer { freshDial = d; return d }).Close()

	var (
		mu    sync.Mutex
		first *cutConn
		dials int
	)
	e := newEnvWith(t, envOptions{wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		return &faultySandboxes{Manager: m, wrap: func(real guestclient.Dialer) guestclient.Dialer {
			return func(ctx context.Context) (net.Conn, error) {
				mu.Lock()
				defer mu.Unlock()
				dials++
				if dials > 1 {
					// Every later connection reaches the helper without a record.
					return freshDial(ctx)
				}
				conn, err := real(ctx)
				if err != nil {
					return nil, err
				}
				first = &cutConn{Conn: conn}
				return first, nil
			}
		}}
	}})
	count := filepath.Join(t.TempDir(), "run count")
	gate, waitCut := cutFirstAfterStart(t, count, func() *cutConn {
		mu.Lock()
		defer mu.Unlock()
		return first
	})
	req := e.execReq("/bin/sh", "-c", gatedCommand+`sleep 5`, "sh", count, gate)
	out, frames, _ := e.handle(req, nil)
	waitCut()
	if !out.Finished {
		t.Fatalf("outcome %+v", out)
	}
	failed := last(frames).GetExecEvent().GetFailed()
	if failed == nil || !strings.Contains(failed.GetMessage(), "guest helper") {
		t.Fatalf("last frame %v, want the failure of the guest helper for an unknown exec", last(frames))
	}
	mu.Lock()
	n := dials
	mu.Unlock()
	if n < 2 {
		t.Fatalf("dials %d, want the attach on a second connection", n)
	}
	// Neither helper started the command a second time.
	time.Sleep(500 * time.Millisecond)
	if n := readCount(t, count); n != 1 {
		t.Fatalf("command ran %d times, want 1", n)
	}
}
