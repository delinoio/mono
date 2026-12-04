// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/processrt"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

var guestBinary string

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run builds the guest helper into a scratch directory, runs the tests and
// returns the process exit code. The scratch directory is removed on every
// path, including a failed build, because the deferred cleanup runs before
// TestMain calls os.Exit.
func run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "ownsand-dataplane-test-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create guest helper scratch directory: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)
	guestBinary = filepath.Join(dir, "ownsand-guest")
	if out, err := exec.Command("go", "build", "-o", guestBinary, "github.com/delinoio/mono/cmds/ownsand-guest").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build guest helper: %v\n%s", err, out)
		return 1
	}
	return m.Run()
}

const orgID = "0192f4b6-7c3a-7def-8abc-0123456789ab"

func logger() *slog.Logger {
	if os.Getenv("OWNSAND_TEST_VERBOSE") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

// fakeChannel is an agent channel that records envelopes.
type fakeChannel struct {
	gen  uint64
	mu   sync.Mutex
	sent []*ownsandv1.AgentEnvelope
	// closed is guarded by mu so Send decides against Close atomically with
	// the append.
	closed   bool
	closedAt time.Time
	done     chan struct{}
}

func newChannel(gen uint64) *fakeChannel {
	return &fakeChannel{gen: gen, done: make(chan struct{})}
}

func (c *fakeChannel) Generation() uint64    { return c.gen }
func (c *fakeChannel) Done() <-chan struct{} { return c.done }

// ClosedAt returns the closure time, which tests may set before Close.
func (c *fakeChannel) ClosedAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closedAt
}

// Close is idempotent. Once it returns, Send records nothing.
func (c *fakeChannel) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	if c.closedAt.IsZero() {
		c.closedAt = time.Now()
	}
	close(c.done)
}

// Send follows the agent.Channel contract: it returns false and records
// nothing once the channel is closed.
func (c *fakeChannel) Send(env *ownsandv1.AgentEnvelope) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	c.sent = append(c.sent, env)
	return true
}

func (c *fakeChannel) released(grantID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.sent {
		if e.GetRelayGrantRelease().GetGrantId() == grantID {
			return true
		}
	}
	return false
}

// world is a running sandbox with the dispatcher.
type world struct {
	t       *testing.T
	m       *sandboxes.Manager
	d       *ops.Dispatcher
	sandbox string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt, err := processrt.New(guestBinary, logger())
	if err != nil {
		t.Fatal(err)
	}
	m, err := sandboxes.New(context.Background(), sandboxes.Options{Store: st, Runtime: rt, Logger: logger()})
	if err != nil {
		t.Fatal(err)
	}
	d, err := ops.New(m, st, ops.Options{Logger: logger()})
	if err != nil {
		t.Fatal(err)
	}
	m.SetExecTracker(d)
	t.Cleanup(func() {
		d.Close()
		m.Close()
		closeRuntime(t, rt.Close)
	})
	w := &world{t: t, m: m, d: d, sandbox: newID(t)}
	now := time.Now()
	// The process runtime runs only guests of the host OS.
	guestOS, baseImage := processrt.HostGuest()
	if _, err := m.Create(context.Background(), &ownsandv1.CreateSandboxCommand{
		SandboxId: w.sandbox, Source: &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: baseImage},
		Resources: &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 128, DiskGib: 1}, NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE,
		GuestOs: guestOS, IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(time.Hour),
		CreateTime: timestamppb.New(now), MaxDeadline: timestamppb.New(now.Add(time.Hour)),
		Limits: &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: 4, VcpuOvercommitPercent: 100},
	}); err != nil {
		t.Fatal(err)
	}
	return w
}

// errorReporter is the part of testing.TB that closeRuntime needs. A fake can
// implement it, which testing.TB does not allow.
type errorReporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// closeRuntime closes the process runtime and fails the owning test when the
// close returns an error. processrt.Runtime.Close joins every guest deletion
// error, so a guest helper that cannot be deleted must not pass silently.
func closeRuntime(tb errorReporter, closeFn func() error) {
	tb.Helper()
	if err := closeFn(); err != nil {
		tb.Errorf("close process runtime: %v", err)
	}
}

func newID(t *testing.T) string {
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (w *world) execReq(cmd ...string) *ownsandv1.ExecRequest {
	salt := make([]byte, 32)
	rand.Read(salt)
	return &ownsandv1.ExecRequest{OrganizationId: orgID, SandboxId: w.sandbox, ExecId: newID(w.t), Command: cmd, BindingSalt: salt}
}

// A closed fake channel rejects envelopes like the production channel, so a
// grant release sent after close is not reported as released.
func TestFakeChannelRejectsSendAfterClose(t *testing.T) {
	t.Parallel()
	ch := newChannel(1)
	release := func(id string) *ownsandv1.AgentEnvelope {
		return &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RelayGrantRelease{
			RelayGrantRelease: &ownsandv1.RelayGrantRelease{GrantId: id},
		}}
	}
	if !ch.Send(release("before")) {
		t.Fatal("Send on an open channel returned false")
	}
	ch.Close()
	ch.Close()
	if ch.Send(release("after")) {
		t.Fatal("Send after Close returned true")
	}
	if n := len(ch.sent); n != 1 {
		t.Fatalf("recorded %d envelopes, want 1", n)
	}
	if !ch.released("before") || ch.released("after") {
		t.Fatal("released reports a post-close envelope")
	}
}
