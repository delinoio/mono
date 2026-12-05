// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/fcrt"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// envOutbound opts into the OUTBOUND durable-boundary test, which needs the
// same Firecracker inputs as TestFirecrackerIntegration plus root privileges
// (a tap device and an nftables policy) and the ip and nft tools.
const envOutbound = "OWNSAND_FC_TEST_OUTBOUND"

// writerScript starts a guest process that rewrites /root/counter without
// stopping, so that a write is in flight at any pause.
const writerScript = `nohup /bin/sh -c 'i=0; while :; do echo "$i" > /root/counter.tmp && mv /root/counter.tmp /root/counter; i=$((i+1)); done' >/dev/null 2>&1 &`

func (e *env) createOutbound() *ownsandv1.SandboxStateEntry {
	e.t.Helper()
	cmd := createCommand("", 256, 1, false)
	cmd.NetworkMode = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	entry, err := e.m.Create(context.Background(), cmd)
	if err != nil {
		e.t.Fatalf("create OUTBOUND sandbox: %v", err)
	}
	return entry
}

// requireMarker checks a file of a sandbox (the cold-booted restore of a
// disk-only snapshot, or the resumed source).
func (e *env) requireMarker(sandboxID, path, want string) {
	e.t.Helper()
	out, ex := e.exec(sandboxID, "/bin/cat", path)
	if !execSucceeded(ex) || out != want {
		e.t.Fatalf("%s of %s = %q (exited %q), want %q", path, sandboxID, out, ex, want)
	}
}

// requireWriting checks that the sandbox can write after a capture: the
// writer advances its counter between two reads.
func (e *env) requireWriting(sandboxID string) {
	e.t.Helper()
	read := func() string {
		out, ex := e.exec(sandboxID, "/bin/sh", "-c", "cat /root/counter; sleep 1; cat /root/counter")
		if !execSucceeded(ex) {
			e.t.Fatalf("read counter of %s: %q exited %q", sandboxID, out, ex)
		}
		return out
	}
	lines := strings.Fields(read())
	if len(lines) != 2 || lines[0] == lines[1] {
		e.t.Fatalf("the source of %s does not write after the capture: counters %q", sandboxID, lines)
	}
}

// TestFirecrackerOutboundDurableBoundary exercises the disk-only snapshot
// rules of an OUTBOUND sandbox on a real microVM: an explicit pause and the
// temporary pause of a snapshot both capture a quiesced disk that a cold boot
// restores with the writes completed before the pause, a pause whose freeze
// cannot run publishes no disk-only snapshot, and the source writes again
// after every capture.
func TestFirecrackerOutboundDurableBoundary(t *testing.T) {
	binary, kernel, rootfs := os.Getenv(envBinary), os.Getenv(envKernel), os.Getenv(envLifecycleRootfs)
	if os.Getenv(envOutbound) == "" || binary == "" || kernel == "" || rootfs == "" {
		t.Skipf("set %s, %s, %s and %s (and run as root) to boot OUTBOUND microVMs", envOutbound, envBinary, envKernel, envLifecycleRootfs)
	}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	if os.Getenv("OWNSAND_TEST_VERBOSE") != "" {
		logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt, err := fcrt.New(fcrt.Options{
		Binary: binary, Kernel: kernel, Rootfs: rootfs, VMsDir: st.Path(store.VMsDir),
		Network: netpolicy.NewManager(logger), Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	m, err := sandboxes.New(context.Background(), sandboxes.Options{Store: st, Runtime: rt, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	d, err := ops.New(m, st, ops.Options{Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	m.SetExecTracker(d)
	t.Cleanup(func() {
		d.Close()
		m.Close()
		rt.Close()
	})
	e := &env{t: t, m: m, d: d}
	ctx := context.Background()

	src := e.createOutbound()
	id := src.GetSandboxId()
	if out, ex := e.exec(id, "/bin/sh", "-c", writerScript); !execSucceeded(ex) {
		t.Fatalf("start writer: %q exited %q", out, ex)
	}

	snapshot := func() (*ownsandv1.SnapshotStateEntry, error) {
		snapID, _ := uuidv7.NewString()
		return m.CreateSnapshot(ctx, &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
	}
	// restore cold-boots a disk-only snapshot into a new sandbox.
	restore := func(snap *ownsandv1.SnapshotStateEntry) string {
		t.Helper()
		if snap.GetHasMemoryState() {
			t.Fatalf("an OUTBOUND snapshot holds memory state: %v", snap)
		}
		cmd := createCommand(snap.GetSnapshotId(), 256, 1, false)
		cmd.NetworkMode = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
		restored, err := m.Create(ctx, cmd)
		if err != nil {
			t.Fatalf("restore %s: %v", snap.GetSnapshotId(), err)
		}
		return restored.GetSandboxId()
	}

	// Explicit pause: the capture of the paused sandbox holds the marker that
	// the page cache held when the pause command arrived.
	if out, ex := e.exec(id, "/bin/sh", "-c", "echo explicit > /root/marker-explicit"); !execSucceeded(ex) {
		t.Fatalf("write marker: %q exited %q", out, ex)
	}
	if _, err := m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil {
		t.Fatal(err)
	}
	explicit, err := snapshot()
	if err != nil {
		t.Fatalf("snapshot of the explicitly paused sandbox: %v", err)
	}
	if _, err := m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id}); err != nil {
		t.Fatal(err)
	}
	e.requireWriting(id)
	e.requireMarker(restore(explicit), "/root/marker-explicit", "explicit\n")

	// Temporary pause of a snapshot of a running sandbox.
	if out, ex := e.exec(id, "/bin/sh", "-c", "echo temporary > /root/marker-temporary"); !execSucceeded(ex) {
		t.Fatalf("write marker: %q exited %q", out, ex)
	}
	temporary, err := snapshot()
	if err != nil {
		t.Fatalf("snapshot of the running sandbox: %v", err)
	}
	e.requireWriting(id)
	e.requireMarker(restore(temporary), "/root/marker-temporary", "temporary\n")

	// Boundary failure injection: without the freeze command, a snapshot of a
	// running sandbox fails and an explicit pause gives no durable boundary, so
	// a snapshot of the paused sandbox fails too. Neither publishes a snapshot.
	if out, ex := e.exec(id, "/bin/sh", "-c", "mv /bin/fsfreeze /bin/fsfreeze.off"); !execSucceeded(ex) {
		t.Fatalf("hide fsfreeze: %q exited %q", out, ex)
	}
	if snap, err := snapshot(); err == nil {
		t.Fatalf("a snapshot succeeded without a durable boundary: %v", snap)
	}
	e.requireWriting(id)
	if _, err := m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil {
		t.Fatal(err)
	}
	if snap, err := snapshot(); err == nil {
		t.Fatalf("a snapshot of a pause without a durable boundary succeeded: %v", snap)
	}
	if _, err := m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id}); err != nil {
		t.Fatal(err)
	}
	if out, ex := e.exec(id, "/bin/sh", "-c", "mv /bin/fsfreeze.off /bin/fsfreeze"); !execSucceeded(ex) {
		t.Fatalf("restore fsfreeze: %q exited %q", out, ex)
	}
	e.requireWriting(id)
}
