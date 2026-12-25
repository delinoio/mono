// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/snapxfer"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/update"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/processrt"
	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/internal/fsutil"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

var guestBinary string

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run builds the guest helper into a scratch directory, runs the tests and
// returns the process exit code. The scratch directory is removed on every
// path, including a failed or timed-out build, because the deferred cleanup
// runs before TestMain calls os.Exit.
func run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "ownsand-agent-test-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create guest helper scratch directory: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)
	guestBinary = filepath.Join(dir, "ownsand-guest")
	timeout := guestBuildTimeout
	if v := os.Getenv(guestBuildTimeoutEnv); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			fmt.Fprintf(os.Stderr, "invalid %s %q\n", guestBuildTimeoutEnv, v)
			return 1
		}
		timeout = d
	}
	if err := buildGuestHelper("go", guestBinary, timeout, guestBuildWaitDelay); err != nil {
		fmt.Fprintf(os.Stderr, "build guest helper: %v\n", err)
		return 1
	}
	// The process runtime starts the helper with the environment of this test
	// binary, and the helper exits before it listens when its inherited
	// OWNSAND_GUEST_LOG_LEVEL is invalid. Pin a known level, before any test
	// runs, so a log level in the caller's shell cannot stop the fixtures
	// before their assertions. The helper still validates its level.
	if err := os.Setenv("OWNSAND_GUEST_LOG_LEVEL", "info"); err != nil {
		fmt.Fprintf(os.Stderr, "pin guest log level: %v\n", err)
		return 1
	}
	return m.Run()
}

const (
	// guestBuildTimeout bounds the nested go build of the guest helper. The
	// bootstrap runs before m.Run, so the test alarm and the outer go test
	// timeout do not cover it. It matches the dataplane package.
	guestBuildTimeout = 10 * time.Minute
	// guestBuildWaitDelay bounds how long a killed build may keep its output
	// pipes open through a surviving child process.
	guestBuildWaitDelay = 5 * time.Second
	// guestBuildTimeoutEnv overrides guestBuildTimeout with a Go duration, so
	// that the stalled-build path can be exercised in a standalone test binary
	// with a PATH-shimmed go command.
	guestBuildTimeoutEnv = "OWNSAND_TEST_GUEST_BUILD_TIMEOUT"
)

// buildGuestHelper runs goCommand build to produce the guest helper at output.
// The build is killed when timeout passes, and waitDelay bounds the wait for
// output pipes that a surviving child process keeps open. A failure returns
// the error followed by the combined output; a timeout reports "timed out
// after" with the output collected so far.
func buildGuestHelper(goCommand, output string, timeout, waitDelay time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, goCommand, "build", "-o", output, "github.com/delinoio/mono/cmds/ownsand-guest")
	cmd.WaitDelay = waitDelay
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("timed out after %s (%v)\n%s", timeout, err, out)
	}
	return fmt.Errorf("%w\n%s", err, out)
}

type harness struct {
	t     *testing.T
	cp    *testcp.Server
	st    *store.Store
	id    *store.Identity
	agent *Agent
	errc  <-chan error
	stop  context.CancelFunc
}

func quietLogger() *slog.Logger {
	if os.Getenv("OWNSAND_TEST_VERBOSE") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func enrollDevice(t *testing.T, cp *testcp.Server) (*store.Store, *store.Identity) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	client, err := cpclient.New(cp.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Enroll(context.Background(), st, client, "ose_wrong", "host", quietLogger()); err == nil {
		t.Fatal("wrong token enrolled")
	}
	id, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger()); !errors.Is(err, ErrAlreadyEnrolled) {
		t.Fatalf("second enroll: %v", err)
	}
	return st, id
}

func start(t *testing.T, cp *testcp.Server, st *store.Store, id *store.Identity) *harness {
	t.Helper()
	return startWith(t, cp, st, id, nil)
}

// startWith starts the agent like start, after tweak changed its options.
func startWith(t *testing.T, cp *testcp.Server, st *store.Store, id *store.Identity, tweak func(*Options)) *harness {
	t.Helper()
	return startAgent(t, cp, st, id, newAgent(t, cp, st, id, tweak))
}

// startAgent runs an agent that newAgent built, so that a test can change the
// agent before it runs.
func startAgent(t *testing.T, cp *testcp.Server, st *store.Store, id *store.Identity, a *Agent) *harness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	done := make(chan struct{})
	h := &harness{t: t, cp: cp, st: st, id: id, agent: a, errc: errc, stop: cancel}
	go func() {
		errc <- a.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		notifyTeardown(t, teardownAgent)
		cancel()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Error("agent did not stop")
		}
	})
	return h
}

// newAgent builds the agent like start, after tweak changed its options,
// and does not run it.
func newAgent(t *testing.T, cp *testcp.Server, st *store.Store, id *store.Identity, tweak func(*Options)) *Agent {
	t.Helper()
	logger := quietLogger()
	rt, err := processrt.New(guestBinary, logger)
	if err != nil {
		t.Fatal(err)
	}
	client, _ := cpclient.New(cp.URL, nil)
	opts := Options{
		Store: st, Identity: id, Control: client, Runtime: rt, Logger: logger,
		// Keep the regular acknowledgement deadline for command fixtures.
		// A short interval gives tests prompt heartbeats without ending a
		// channel when the runner briefly stalls the receiver.
		HeartbeatInterval: 50 * time.Millisecond,
		BackoffMin:        20 * time.Millisecond, BackoffMax: 100 * time.Millisecond,
		Update: update.Options{Platform: "linux-amd64", Running: "1.0.0", Installer: update.ExecutableInstaller{Path: filepath.Join(t.TempDir(), "exe")}},
	}
	if tweak != nil {
		tweak(&opts)
	}
	a, err := New(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (h *harness) wait(from int, what string, match func(*ownsandv1.AgentEnvelope) bool) (*ownsandv1.AgentEnvelope, int) {
	h.t.Helper()
	env, i := h.cp.WaitFor(10*time.Second, from, match)
	if env == nil {
		h.t.Fatalf("no %s from the agent", what)
	}
	return env, i
}

func (h *harness) command(cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
	h.t.Helper()
	cmd.CommandId, _ = uuidv7.NewString()
	if !h.cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: cmd}}) {
		h.t.Fatal("no channel")
	}
	res := h.cp.CommandResult(30*time.Second, cmd.GetCommandId())
	if res == nil {
		h.t.Fatalf("no command result for %T after %d control channels", cmd.GetCommand(), h.cp.Channels())
	}
	return res
}

var limits = &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: 4, VcpuOvercommitPercent: 100}

// createCommand creates a sandbox of the guest OS that the process runtime
// runs on this host.
func createCommand(id string) *ownsandv1.AgentCommand {
	now := time.Now()
	guestOS, baseImage := processrt.HostGuest()
	return &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSandbox{CreateSandbox: &ownsandv1.CreateSandboxCommand{
		SandboxId:   id,
		Source:      &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: baseImage},
		Resources:   &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 256, DiskGib: 1},
		NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE,
		GuestOs:     guestOS,
		IdleTtl:     durationpb.New(time.Hour),
		MaxTtl:      durationpb.New(time.Hour),
		CreateTime:  timestamppb.New(now),
		MaxDeadline: timestamppb.New(now.Add(time.Hour)),
		Limits:      limits,
	}}}
}

func TestChannelLifecycleCommandsAndRemoval(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	h := start(t, cp, st, id)

	capEnv, _ := h.wait(0, "capability report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil })
	caps := capEnv.GetCapabilityReport()
	if caps.GetHostOs() == 0 || caps.GetCapabilities().GetLogicalCpuCount() < 1 || len(caps.GetCapabilities().GetGuestOses()) == 0 || !caps.GetCapabilities().GetOptionalMaxTtlSupported() {
		t.Fatalf("capability report %v", caps)
	}
	report, _ := h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	if report.GetStateReport().GetStateEpoch() == "" {
		t.Fatal("state report without epoch")
	}
	h.wait(0, "heartbeat", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeat().GetSequence() > 2 })
	cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{StunUrls: []string{"stun:127.0.0.1:3478"}, Limits: limits}}})

	sandboxID, _ := uuidv7.NewString()
	res := h.command(createCommand(sandboxID))
	if res.GetError() != nil || res.GetCreateSandbox().GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("create result %v", res)
	}
	h.wait(0, "running update", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSandboxUpdate().GetSandbox().GetState() == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
	})
	res = h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_PauseSandbox{PauseSandbox: &ownsandv1.PauseSandboxCommand{SandboxId: sandboxID}}})
	if res.GetSandbox().GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("pause result %v", res)
	}
	res = h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ResumeSandbox{ResumeSandbox: &ownsandv1.ResumeSandboxCommand{SandboxId: sandboxID}}})
	if res.GetSandbox().GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("resume result %v", res)
	}
	snapID, _ := uuidv7.NewString()
	res = h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}}})
	if res.GetCreateSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("snapshot result %v", res)
	}
	// Revocations are acknowledged also for unknown sessions.
	cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SessionRevocation{SessionRevocation: &ownsandv1.SessionRevocation{RevocationId: "r1", Target: &ownsandv1.SessionRevocation_SessionId{SessionId: "s"}}}})
	h.wait(0, "revocation ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetRevocationAck().GetRevocationId() == "r1" })

	// Close the channel and wait for a report from its replacement before
	// sending more commands. The heartbeat-deadline test exercises the
	// timer separately.
	channels := cp.Channels()
	cursor := cp.Received()
	cp.Current().Close()
	deadline := time.Now().Add(10 * time.Second)
	for cp.Channels() == channels {
		if time.Now().After(deadline) {
			t.Fatal("agent did not reconnect after the control plane closed the channel")
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.wait(cursor, "state report after reconnect", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })

	res = h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSandbox{DeleteSandbox: &ownsandv1.DeleteSandboxCommand{SandboxId: sandboxID}}})
	if res.GetSandbox().GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("delete result %v", res)
	}

	// Removal: the control plane marks the device removed and sends the
	// clean-up command.
	cp.MarkRemoved(id.DeviceID)
	cmdID, _ := uuidv7.NewString()
	cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: &ownsandv1.AgentCommand{CommandId: cmdID, Command: &ownsandv1.AgentCommand_CleanUp{CleanUp: &ownsandv1.CleanUpCommand{}}}}})
	select {
	case err := <-h.errc:
		if !errors.Is(err, ErrRemoved) {
			t.Fatalf("run returned %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("agent did not finish the removal")
	}
	if cp.Confirms() != 1 {
		t.Fatal("removal not confirmed")
	}
	if _, err := st.LoadIdentity(); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("device key kept after removal")
	}
	requireEmptyStateDir(t, st)
}

// requireEmptyStateDir checks that cleanup removed all state. The empty
// enrollment lock file stays so later operations use the same lock.
// matchDirEntries returns the paths of the entries in dir whose base name
// matches the filepath.Match pattern. It lists dir literally, so a dir that
// contains glob metacharacters (for example a TMPDIR such as "tmp[1]") is
// never read as part of a pattern, and it returns the ReadDir error.
func matchDirEntries(dir, pattern string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var matches []string
	for _, entry := range entries {
		ok, err := filepath.Match(pattern, entry.Name())
		if err != nil {
			return nil, err
		}
		if ok {
			matches = append(matches, filepath.Join(dir, entry.Name()))
		}
	}
	return matches, nil
}

func requireEmptyStateDir(t *testing.T, st *store.Store) {
	t.Helper()
	entries, err := os.ReadDir(st.Path())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != store.EnrollmentLockFile {
		t.Errorf("state directory holds %v after cleanup, want only %s", entries, store.EnrollmentLockFile)
	}
}

// TestRemovalFencesInFlightStatusWrite pauses a status write inside the
// writer, starts the removal and releases the write: the removal waits for
// the write, deletes the state directory afterwards, and no status write
// (statusLoop or setConnected) re-creates a file.
func TestRemovalFencesInFlightStatusWrite(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	a := newAgent(t, cp, st, id, nil)
	t.Cleanup(a.shutdown)

	// Normal renewal is unchanged: the writer creates the status file.
	a.writeStatus(t.Context())
	var status Status
	if err := st.LoadStatus(&status); err != nil || status.DeviceID != id.DeviceID {
		t.Fatalf("status file before the removal: %+v, %v", status, err)
	}

	cp.MarkRemoved(id.DeviceID)
	entered := make(chan struct{})
	release := make(chan struct{})
	// The removal also writes the status after its local wipe, so only the
	// first write signals and waits; later writes pass the hook.
	signalEntered := sync.OnceFunc(func() { close(entered) })
	a.statusWriteHook = func() {
		signalEntered()
		<-release
	}
	written := make(chan struct{})
	var finishWriterOnce sync.Once
	finishWriter := func() {
		finishWriterOnce.Do(func() {
			close(release)
			waitClosed(t, written, "the status write to finish")
		})
	}
	// The drain hook proves that the removal reached stopStatusWriter while
	// the writer still holds statusMu, so the wait below is not a guess about
	// goroutine scheduling.
	drainEntered := make(chan struct{})
	a.statusDrainHook = func() { close(drainEntered) }
	removalStarted := make(chan struct{})
	removed := make(chan error, 1)
	removalDone := make(chan struct{})
	// The cleanup releases the writer first and then joins the removal
	// goroutine, so no goroutine outlives the test on any exit path.
	t.Cleanup(func() {
		finishWriter()
		select {
		case <-removalStarted:
			select {
			case <-removalDone:
			case <-time.After(20 * time.Second):
				t.Error("removal goroutine did not finish")
			}
		default:
		}
	})
	go func() {
		defer close(written)
		a.writeStatus(t.Context())
	}()
	waitClosed(t, entered, "the status write to enter the hook")

	go func() {
		defer close(removalDone)
		close(removalStarted)
		removed <- a.removeDevice(context.Background())
	}()
	waitClosed(t, drainEntered, "the removal to reach the status drain")
	select {
	case err := <-removed:
		t.Fatalf("removal finished while a status write was in flight: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	finishWriter()
	select {
	case err := <-removed:
		if !errors.Is(err, ErrRemoved) {
			t.Fatalf("removal returned %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("removal did not finish")
	}
	requireEmptyStateDir(t, st)

	// The writer stays fenced: later writes do nothing.
	a.writeStatus(t.Context())
	a.setConnected(t.Context(), true)
	a.setConnected(t.Context(), false)
	requireEmptyStateDir(t, st)
}

func TestFreeDiskCapabilityAndAdmission(t *testing.T) {
	for _, tc := range []struct {
		name string
		free int64
		fits bool
	}{
		{"saturated capacity", math.MaxInt64, true},
		{"insufficient capacity", (1 << 30) - 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := testcp.New(t)
			var downloadStarted atomic.Bool
			b := bucketWithHook(t, func(r *http.Request) int {
				if r.Method == http.MethodGet {
					downloadStarted.Store(true)
				}
				return http.StatusNotFound
			})
			cp.SetSignedURLBase(b.URL)
			st, id := enrollDevice(t, cp)
			h := startWith(t, cp, st, id, func(opts *Options) {
				opts.FreeDisk = func() (int64, error) { return tc.free, nil }
			})
			env, _ := h.wait(0, "capability report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil })
			if got := env.GetCapabilityReport().GetCapabilities().GetFreeDiskBytes(); got != tc.free {
				t.Fatalf("reported free disk = %d, want %d", got, tc.free)
			}
			h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })

			sandboxID, _ := uuidv7.NewString()
			create := h.command(createCommand(sandboxID))
			if tc.fits {
				if create.GetError() != nil || create.GetCreateSandbox().GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
					t.Fatalf("create with %d free bytes = %v, want a running sandbox", tc.free, create)
				}
			} else if err := create.GetError(); err.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED ||
				err.GetMessage() != "free disk of the state directory does not fit the sandbox disk" {
				t.Fatalf("create with %d free bytes = %v, want insufficient disk", tc.free, create)
			}

			// The part metadata declares 1 GiB. The bucket returns 404 so
			// the test can check admission without transferring 1 GiB.
			snapshotID, _ := uuidv7.NewString()
			res := h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ImportSnapshot{
				ImportSnapshot: &ownsandv1.ImportSnapshotCommand{
					Snapshot: &ownsandv1.SnapshotStateEntry{SnapshotId: snapshotID},
					Parts:    []*ownsandv1.SnapshotPart{{PartNumber: 1, SizeBytes: 1 << 30, Sha256: make([]byte, sha256.Size)}},
				},
			}})
			if tc.fits {
				if res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_DATA_LOSS || !downloadStarted.Load() {
					t.Fatalf("import with %d free bytes = %v, want a download attempt", tc.free, res)
				}
			} else if err := res.GetError(); err.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED ||
				err.GetMessage() != "free disk does not fit the snapshot import" || downloadStarted.Load() {
				t.Fatalf("import with %d free bytes = %v, want insufficient disk before download", tc.free, res)
			}
		})
	}
}

func TestHeartbeatReportsFreeDiskChanges(t *testing.T) {
	const gib = 1 << 30
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	samples := []int64{
		10 * gib, // Initial capability report.
		8 * gib,  // First heartbeat probe.
		6 * gib,  // Free space changes again as the refresh is built.
		8 * gib,  // Second heartbeat probe.
	}
	var sample atomic.Int64
	h := startWith(t, cp, st, id, func(opts *Options) {
		opts.FreeDisk = func() (int64, error) {
			i := min(sample.Add(1)-1, int64(len(samples)-1))
			return samples[i], nil
		}
	})
	// A refresh runs after its heartbeat on a worker goroutine, so a slow
	// probe lets the next heartbeat reach the control plane first. Follow the
	// heartbeats and the capability reports as two ordered streams instead of
	// one interleaved sequence.
	isHeartbeat := func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeat() != nil }
	isReport := func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil }
	env, index := h.wait(0, "initial capability report", isReport)
	if got := env.GetCapabilityReport().GetCapabilities().GetFreeDiskBytes(); got != 10*gib {
		t.Fatalf("initial report free disk = %d, want %d", got, 10*gib)
	}
	reportFrom, heartbeatFrom := index+1, 0
	for i, want := range []int64{6 * gib, 8 * gib} {
		env, index = h.wait(heartbeatFrom, "heartbeat", isHeartbeat)
		heartbeatFrom = index + 1
		if got := env.GetHeartbeat().GetSequence(); got != uint64(i+1) {
			t.Fatalf("heartbeat sequence = %d, want %d", got, i+1)
		}
		env, index = h.wait(reportFrom, "free disk refresh", isReport)
		reportFrom = index + 1
		if got := env.GetCapabilityReport().GetCapabilities().GetFreeDiskBytes(); got != want {
			t.Fatalf("capability report after heartbeat %d has free disk %d, want %d", i+1, got, want)
		}
	}
}

func TestHeartbeatReportsSmallFreeDiskChangeAtPeriodicRefresh(t *testing.T) {
	const lastFree = 10 << 30
	const free = lastFree - (1 << 29)
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	a := newAgent(t, cp, st, id, func(opts *Options) {
		opts.FreeDisk = func() (int64, error) { return free, nil }
		opts.HeartbeatInterval = CapabilityInterval / 2
		opts.AckTimeout = 2 * CapabilityInterval
	})
	t.Cleanup(a.shutdown)

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := &conn{queue: make(chan *ownsandv1.AgentEnvelope, sendQueue), done: make(chan struct{}), acked: time.Now()}
		initial, _ := a.sampleCapabilities(ctx)
		initial.GetCapabilities().FreeDiskBytes = lastFree
		go a.heartbeats(ctx, c, cancel, time.Now(), initial)

		time.Sleep(a.opts.HeartbeatInterval)
		synctest.Wait()
		if len(c.queue) != 1 || (<-c.queue).GetHeartbeat().GetSequence() != 1 {
			t.Fatal("expected only the first heartbeat before the periodic refresh")
		}

		time.Sleep(a.opts.HeartbeatInterval)
		synctest.Wait()
		if len(c.queue) != 2 || (<-c.queue).GetHeartbeat().GetSequence() != 2 {
			t.Fatal("expected the second heartbeat and a periodic refresh")
		}
		if got := (<-c.queue).GetCapabilityReport().GetCapabilities().GetFreeDiskBytes(); got != free {
			t.Fatalf("periodic refresh free disk = %d, want %d", got, free)
		}
	})
}

type capabilityRuntime struct {
	vmruntime.Runtime
	probe func(context.Context) vmruntime.Capabilities
}

func (r capabilityRuntime) Capabilities(ctx context.Context) vmruntime.Capabilities {
	return r.probe(ctx)
}

func TestHeartbeatReportsCapabilityChanges(t *testing.T) {
	t.Parallel()
	const free = 10 << 30
	linux := ownsandv1.BaseImage_BASE_IMAGE_LINUX
	macos := ownsandv1.BaseImage_BASE_IMAGE_MACOS
	var published atomic.Pointer[vmruntime.Capabilities]
	published.Store(&vmruntime.Capabilities{})
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	a := newAgent(t, cp, st, id, func(opts *Options) {
		opts.FreeDisk = func() (int64, error) { return free, nil }
		opts.Runtime = capabilityRuntime{Runtime: opts.Runtime, probe: func(context.Context) vmruntime.Capabilities {
			return *published.Load()
		}}
	})
	t.Cleanup(a.shutdown)

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := &conn{queue: make(chan *ownsandv1.AgentEnvelope, sendQueue), done: make(chan struct{}), acked: time.Now()}
		a.conn = c
		sample := vmruntime.Capabilities{
			GuestOSes:           []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.GuestOs_GUEST_OS_MACOS},
			BaseImages:          []ownsandv1.BaseImage{linux, macos},
			MacOSHardwareModels: [][]byte{{1}, {2}},
			Checks: []*ownsandv1.HypervisorCheck{
				{CheckId: "hypervisor", Passed: true},
				{CheckId: "image", Passed: true},
			},
		}
		publish := func() {
			view := sample
			published.Store(&view)
		}
		publish()
		initial, _ := a.sampleCapabilities(ctx)
		a.setCapabilities(ctx, c, initial.GetCapabilities())
		initialStatusAt := a.status.CapabilitiesAt
		go a.heartbeats(ctx, c, cancel, time.Now(), initial)

		tick := func(sequence uint64, wantReport bool) *ownsandv1.DeviceCapabilities {
			t.Helper()
			time.Sleep(a.opts.HeartbeatInterval)
			synctest.Wait()
			select {
			case e := <-c.queue:
				if got := e.GetHeartbeat().GetSequence(); got != sequence {
					t.Fatalf("heartbeat sequence = %d, want %d", got, sequence)
				}
			default:
				t.Fatalf("missing heartbeat %d", sequence)
			}
			select {
			case e := <-c.queue:
				caps := e.GetCapabilityReport().GetCapabilities()
				if !wantReport || caps.GetFreeDiskBytes() != free {
					t.Fatalf("unexpected capability report after heartbeat %d: %v", sequence, e)
				}
				return caps
			default:
				if wantReport {
					t.Fatalf("missing capability report after heartbeat %d", sequence)
				}
				return nil
			}
		}

		sample.GuestOSes = []ownsandv1.GuestOs{sample.GuestOSes[1], sample.GuestOSes[0]}
		sample.BaseImages = []ownsandv1.BaseImage{macos, linux}
		sample.MacOSHardwareModels = [][]byte{{2}, {1}}
		sample.Checks = []*ownsandv1.HypervisorCheck{sample.Checks[1], sample.Checks[0]}
		publish()
		tick(1, false)
		if !a.status.CapabilitiesAt.Equal(initialStatusAt) {
			t.Fatal("reordering updated the last report time in local status")
		}

		sample.BaseImages = []ownsandv1.BaseImage{linux}
		publish()
		got := tick(2, true)
		if !slices.Equal(got.GetBuiltBaseImages(), []ownsandv1.BaseImage{linux}) {
			t.Fatalf("changed report images = %v, want only Linux", got.GetBuiltBaseImages())
		}
		if !a.status.CapabilitiesAt.After(initialStatusAt) || !slices.Equal(a.status.BaseImages, []string{linux.String()}) {
			t.Fatal("the changed capability report did not update local status")
		}
		tick(3, false)

		sample.Checks = []*ownsandv1.HypervisorCheck{sample.Checks[0], {CheckId: "hypervisor", Detail: "unavailable"}}
		publish()
		got = tick(4, true)
		if check := got.GetHypervisorChecks()[1]; check.GetCheckId() != "hypervisor" || check.GetPassed() || check.GetDetail() != "unavailable" {
			t.Fatalf("changed hypervisor check = %v", check)
		}
		tick(5, false)
	})
}

func TestHeartbeatsAndAcksContinueDuringCapabilityProbe(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	var hold <-chan struct{}
	var probes int
	a := newAgent(t, cp, st, id, func(opts *Options) {
		opts.HeartbeatInterval = time.Second
		opts.AckTimeout = 3 * opts.HeartbeatInterval
		opts.Runtime = capabilityRuntime{Runtime: opts.Runtime, probe: func(context.Context) vmruntime.Capabilities {
			probes++
			if hold != nil {
				<-hold
				return vmruntime.Capabilities{Checks: []*ownsandv1.HypervisorCheck{{CheckId: "changed"}}}
			}
			return vmruntime.Capabilities{}
		}}
	})
	t.Cleanup(a.shutdown)

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		c := &conn{queue: make(chan *ownsandv1.AgentEnvelope, sendQueue), done: make(chan struct{}), acked: time.Now()}
		initial, _ := a.sampleCapabilities(ctx)
		a.conn = c
		hold = release
		go a.heartbeats(ctx, c, cancel, time.Now(), initial)

		for seq := uint64(1); seq <= 6; seq++ {
			time.Sleep(a.opts.HeartbeatInterval)
			synctest.Wait()
			select {
			case env := <-c.queue:
				if got := env.GetHeartbeat().GetSequence(); got != seq {
					t.Fatalf("heartbeat sequence = %d, want %d", got, seq)
				}
			default:
				t.Fatalf("heartbeat %d stalled behind the capability probe", seq)
			}
			a.dispatch(ctx, ctx, c, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_HeartbeatAck{
				HeartbeatAck: &ownsandv1.HeartbeatAck{Sequence: seq},
			}})
		}
		if probes != 2 {
			t.Fatalf("ran %d probes while blocked, want one initial and one blocked", probes)
		}

		cancel()
		unblock()
		synctest.Wait()
		if probes != 2 || len(c.queue) != 0 || !a.status.CapabilitiesAt.IsZero() {
			t.Fatal("the canceled probe published a report, updated status, or started another probe")
		}
	})
}

// TestStatusRecordsCapabilities checks that the status file holds the
// capabilities of the capability report that the agent sent, so that
// `ownsand-agent status` can print the hypervisor checks.
func TestStatusRecordsCapabilities(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	h := start(t, cp, st, id)
	env, _ := h.wait(0, "capability report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil })
	caps := env.GetCapabilityReport().GetCapabilities()
	var status Status
	deadline := time.Now().Add(10 * time.Second)
	for {
		status = Status{}
		if err := st.LoadStatus(&status); err == nil && !status.CapabilitiesAt.IsZero() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the status file has no capabilities: %+v", status)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(status.Checks) == 0 || len(status.Checks) != len(caps.GetHypervisorChecks()) {
		t.Fatalf("status checks %+v, report %v", status.Checks, caps.GetHypervisorChecks())
	}
	for i, ch := range caps.GetHypervisorChecks() {
		if got := status.Checks[i]; got.ID != ch.GetCheckId() || got.Passed != ch.GetPassed() || got.Detail != ch.GetDetail() {
			t.Errorf("status check %d = %+v, want %v", i, got, ch)
		}
	}
	// The process runtime reports at least one guest OS, so an empty list
	// means the status lost the capabilities instead of matching the report.
	wantGuests := make([]string, 0, len(caps.GetGuestOses()))
	for _, g := range caps.GetGuestOses() {
		wantGuests = append(wantGuests, g.String())
	}
	if len(wantGuests) == 0 {
		t.Fatalf("the capability report has no guest OSes: %v", caps)
	}
	if !slices.Equal(status.GuestOSes, wantGuests) {
		t.Errorf("status guest OSes %v, report %v", status.GuestOSes, wantGuests)
	}
	wantImages := make([]string, 0, len(caps.GetBuiltBaseImages()))
	for _, b := range caps.GetBuiltBaseImages() {
		wantImages = append(wantImages, b.String())
	}
	if !slices.Equal(status.BaseImages, wantImages) {
		t.Errorf("status base images %v, report %v", status.BaseImages, wantImages)
	}
}

// TestFailedRemovalResumesStatusWrites checks that a removal that fails
// keeps the agent enrolled and lifts the status fence, so the status file
// renews while the removal retries.
func TestFailedRemovalResumesStatusWrites(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	a := newAgent(t, cp, st, id, nil)
	t.Cleanup(a.shutdown)

	// A canceled context makes the removal fail before it deletes the
	// device key.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.removeDevice(ctx); err == nil || errors.Is(err, ErrRemoved) {
		t.Fatalf("removal with a canceled context returned %v", err)
	}
	if _, err := st.LoadIdentity(); err != nil {
		t.Fatalf("device key after a failed removal: %v", err)
	}
	a.writeStatus(t.Context())
	var status Status
	if err := st.LoadStatus(&status); err != nil || status.DeviceID != id.DeviceID {
		t.Fatalf("status file after a failed removal: %+v, %v", status, err)
	}
}

func TestRemovalNoticeAtAuthenticate(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	cp.MarkRemoved(id.DeviceID)
	h := start(t, cp, st, id)
	select {
	case err := <-h.errc:
		if !errors.Is(err, ErrRemoved) {
			t.Fatalf("run returned %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("agent did not finish the removal")
	}
	if cp.Confirms() != 1 {
		t.Fatal("removal not confirmed")
	}
	requireEmptyStateDir(t, st)
}

// createAdmissionGate holds a create before the manager can register it.
type createAdmissionGate struct {
	entered, resume, finished chan struct{}
}

func (g createAdmissionGate) BeginCreate() (func(), error) {
	close(g.entered)
	<-g.resume
	return func() { close(g.finished) }, nil
}

// confirmRemovalGate holds the removal RPC before the control plane accepts it.
type confirmRemovalGate struct {
	ownsandv1connect.AgentServiceClient
	entered, resume chan struct{}
	once            sync.Once
}

func (g *confirmRemovalGate) ConfirmRemoval(ctx context.Context, req *connect.Request[ownsandv1.ConfirmRemovalRequest]) (*connect.Response[ownsandv1.ConfirmRemovalResponse], error) {
	g.once.Do(func() { close(g.entered) })
	select {
	case <-g.resume:
		return g.AgentServiceClient.ConfirmRemoval(ctx, req)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestDeviceRemovalFencesDispatchedCreate(t *testing.T) {
	for _, name := range []string{"cleanup-command", "authenticate-notice"} {
		t.Run(name, func(t *testing.T) {
			cp := testcp.New(t)
			st, id := enrollDevice(t, cp)
			confirm := confirmRemovalGate{entered: make(chan struct{}), resume: make(chan struct{})}
			h := startWith(t, cp, st, id, func(o *Options) {
				confirm.AgentServiceClient = o.Control.Agent
				o.Control.Agent = &confirm
			})
			h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
			admittedID, _ := uuidv7.NewString()
			if res := h.command(createCommand(admittedID)); res.GetCreateSandbox().GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
				t.Fatalf("create before removal: %v", res)
			}

			gate := createAdmissionGate{entered: make(chan struct{}), resume: make(chan struct{}), finished: make(chan struct{})}
			h.agent.Sandboxes.SetCreateGate(gate)
			resumeCreate := sync.OnceFunc(func() { close(gate.resume) })
			t.Cleanup(resumeCreate)
			lateID, _ := uuidv7.NewString()
			cmd := createCommand(lateID)
			cmd.CommandId, _ = uuidv7.NewString()
			if !cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: cmd}}) {
				t.Fatal("could not send the late create")
			}
			select {
			case <-gate.entered:
			case <-time.After(10 * time.Second):
				t.Fatal("late create did not reach the gate")
			}

			cp.MarkRemoved(id.DeviceID)
			if name == "cleanup-command" {
				cmdID, _ := uuidv7.NewString()
				cmd := &ownsandv1.AgentCommand{CommandId: cmdID, Command: &ownsandv1.AgentCommand_CleanUp{CleanUp: &ownsandv1.CleanUpCommand{}}}
				if !cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: cmd}}) {
					t.Fatal("could not send the clean-up command")
				}
			} else {
				cp.Current().Close()
			}
			select {
			case <-confirm.entered:
			case <-time.After(10 * time.Second):
				t.Fatal("agent did not reach removal confirmation")
			}
			if state := loadAgentState(t, st, "clean-up recorded before confirmation"); !state.Removal.CleanupDone {
				t.Fatalf("clean-up was not recorded before confirmation: %+v", state.Removal)
			}

			resumeCreate()
			select {
			case <-gate.finished:
			case <-time.After(10 * time.Second):
				t.Fatal("late create did not finish")
			}
			if entries := h.agent.Sandboxes.Entries(); len(entries) != 0 {
				t.Errorf("sandboxes at removal confirmation: %v, want none", entries)
			}
			if running, err := h.agent.rt.Running(t.Context()); err != nil || len(running) != 0 {
				t.Errorf("running sandboxes at removal confirmation: %v, %v", running, err)
			}
			for _, sandboxID := range []string{admittedID, lateID} {
				if _, err := os.Stat(st.Path(store.SandboxesDir, sandboxID+".json")); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("sandbox %s record at removal confirmation: %v, want absent", sandboxID, err)
				}
			}

			close(confirm.resume)
			select {
			case err := <-h.errc:
				if !errors.Is(err, ErrRemoved) {
					t.Fatalf("run returned %v, want ErrRemoved", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("agent did not finish removal")
			}
			if cp.Confirms() != 1 {
				t.Fatal("removal was not confirmed")
			}
			requireEmptyStateDir(t, st)
		})
	}
}

// hostCleanerRuntime is a runtime with host resources outside the state
// directory, like the Linux Firecracker runtime: it records the CleanupHost
// calls and the sandboxes that still ran at each call.
type hostCleanerRuntime struct {
	vmruntime.Runtime
	mu      sync.Mutex
	calls   int
	running []string
	err     error
}

func (r *hostCleanerRuntime) CleanupHost() error {
	ids, _ := r.Runtime.Running(context.Background())
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.running = append(r.running, ids...)
	return r.err
}

// TestRemovalCleansUpHostNetwork checks that the device removal deletes the
// host network resources of the runtime after it deleted every sandbox: a
// removed agent exits for good and never runs the clean-up of the next
// start. A failed host clean-up is logged and does not stop the removal.
func TestRemovalCleansUpHostNetwork(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{{"success", nil}, {"failure", errors.New("delete nftables table inet ownsand: simulated")}} {
		t.Run(tc.name, func(t *testing.T) {
			cp := testcp.New(t)
			st, id := enrollDevice(t, cp)
			var rt *hostCleanerRuntime
			rec := newRecordingHandler()
			h := startWith(t, cp, st, id, func(o *Options) {
				rt = &hostCleanerRuntime{Runtime: o.Runtime, err: tc.err}
				o.Runtime = rt
				o.Logger = slog.New(rec)
			})
			h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
			cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{Limits: limits}}})
			sandboxID, _ := uuidv7.NewString()
			if res := h.command(createCommand(sandboxID)); res.GetCreateSandbox().GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
				t.Fatalf("create result %v", res)
			}
			cp.MarkRemoved(id.DeviceID)
			cmdID, _ := uuidv7.NewString()
			cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: &ownsandv1.AgentCommand{CommandId: cmdID, Command: &ownsandv1.AgentCommand_CleanUp{CleanUp: &ownsandv1.CleanUpCommand{}}}}})
			select {
			case err := <-h.errc:
				if !errors.Is(err, ErrRemoved) {
					t.Fatalf("run returned %v", err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("agent did not finish the removal")
			}
			rt.mu.Lock()
			calls, running := rt.calls, rt.running
			rt.mu.Unlock()
			if calls != 1 {
				t.Fatalf("CleanupHost calls = %d, want 1", calls)
			}
			if len(running) != 0 {
				t.Fatalf("CleanupHost ran while sandboxes ran: %v", running)
			}
			if cp.Confirms() != 1 {
				t.Fatal("removal not confirmed")
			}
			requireEmptyStateDir(t, st)

			rec.mu.Lock()
			defer rec.mu.Unlock()
			var warnings []slog.Record
			for _, r := range *rec.records {
				if r.Message == "removal host network clean-up failed" {
					warnings = append(warnings, r)
				}
			}
			if tc.err == nil {
				if len(warnings) != 0 {
					t.Fatalf("got %d clean-up warnings, want 0", len(warnings))
				}
				return
			}
			if len(warnings) != 1 {
				t.Fatalf("got %d clean-up warnings, want 1", len(warnings))
			}
			if warnings[0].Level != slog.LevelWarn {
				t.Fatalf("clean-up warning level = %v, want %v", warnings[0].Level, slog.LevelWarn)
			}
			var logged error
			warnings[0].Attrs(func(a slog.Attr) bool {
				if a.Key == "error" {
					logged, _ = a.Value.Any().(error)
				}
				return true
			})
			if !errors.Is(logged, tc.err) {
				t.Fatalf("clean-up warning error = %v, want %v", logged, tc.err)
			}
		})
	}
}

// failFirstDeleteRuntime fails the first Delete call and counts all calls.
type failFirstDeleteRuntime struct {
	vmruntime.Runtime
	mu          sync.Mutex
	deleteCalls int
}

func (r *failFirstDeleteRuntime) Delete(ctx context.Context, id string) error {
	r.mu.Lock()
	r.deleteCalls++
	first := r.deleteCalls == 1
	r.mu.Unlock()
	if first {
		return errors.New("injected stop failure")
	}
	return r.Runtime.Delete(ctx, id)
}

// fatalfer is the part of testing.TB that loadAgentState reports through, so
// a test can observe the failure message.
type fatalfer interface {
	Helper()
	Fatalf(format string, args ...any)
}

// loadAgentState loads agent.json and fails the test with the load error and
// the given description when the record is unreadable, so a caller never
// dereferences the nil state that store.LoadAgent returns with an error.
func loadAgentState(t fatalfer, st *store.Store, what string) *store.AgentState {
	t.Helper()
	state, err := st.LoadAgent()
	if err != nil {
		t.Fatalf("%s: load agent state: %v", what, err)
		return nil
	}
	return state
}

// failureRecorder captures a Fatalf call without ending the test; it panics
// with a sentinel so that the code after Fatalf does not run, as FailNow does.
type failureRecorder struct{ msg string }

type recordedFatal struct{}

func (*failureRecorder) Helper() {}

func (r *failureRecorder) Fatalf(format string, args ...any) {
	r.msg = fmt.Sprintf(format, args...)
	panic(recordedFatal{})
}

// TestLoadAgentStateReportsLoadError checks that an unreadable agent.json is
// reported with the load error instead of a nil-state dereference, and that
// a valid record is returned unchanged.
func TestLoadAgentStateReportsLoadError(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, _ := enrollDevice(t, cp)
	if state := loadAgentState(t, st, "valid record"); state == nil {
		t.Fatal("valid record: nil state")
	}
	if err := os.WriteFile(st.Path(store.AgentFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := &failureRecorder{}
	func() {
		defer func() {
			if r := recover(); r != nil {
				if _, ok := r.(recordedFatal); !ok {
					t.Fatalf("loadAgentState panicked with %v, want a reported load error", r)
				}
			}
		}()
		loadAgentState(rec, st, "unreadable record")
	}()
	if !strings.Contains(rec.msg, "unreadable record: load agent state:") || !strings.Contains(rec.msg, "invalid character") {
		t.Fatalf("failure message %q does not name the load error", rec.msg)
	}
}

// TestRemovalRetriesFailedSandboxDeletion checks that a runtime deletion
// that fails during the device removal keeps the clean-up pending, with the
// sandbox record on disk and no removal confirmation, and that the retry of
// the removal (the interrupted-removal path of the next agent start) deletes
// the sandbox again and confirms the removal only then.
func TestRemovalRetriesFailedSandboxDeletion(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	var rt *failFirstDeleteRuntime
	h := startWith(t, cp, st, id, func(o *Options) {
		rt = &failFirstDeleteRuntime{Runtime: o.Runtime}
		o.Runtime = rt
	})
	h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{Limits: limits}}})
	sandboxID, _ := uuidv7.NewString()
	if res := h.command(createCommand(sandboxID)); res.GetCreateSandbox().GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("create result %v", res)
	}
	cp.MarkRemoved(id.DeviceID)
	cmdID, _ := uuidv7.NewString()
	cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: &ownsandv1.AgentCommand{CommandId: cmdID, Command: &ownsandv1.AgentCommand_CleanUp{CleanUp: &ownsandv1.CleanUpCommand{}}}}})
	select {
	case err := <-h.errc:
		if err == nil || errors.Is(err, ErrRemoved) {
			t.Fatalf("run returned %v, want the failed deletion", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("agent did not finish the first removal attempt")
	}
	rt.mu.Lock()
	calls := rt.deleteCalls
	rt.mu.Unlock()
	if calls != 1 {
		t.Fatalf("Delete calls after the first attempt = %d, want 1", calls)
	}
	if cp.Confirms() != 0 {
		t.Fatal("removal confirmed although the clean-up failed")
	}
	if state := loadAgentState(t, st, "removal state after the failed clean-up"); !state.Removal.NoticeReceived || state.Removal.CleanupDone {
		t.Fatalf("removal state after the failed clean-up: %+v", state.Removal)
	}
	if _, err := os.Stat(st.Path(store.SandboxesDir, sandboxID+".json")); err != nil {
		t.Fatalf("sandbox record after the failed clean-up: %v", err)
	}

	// The retry: the next agent start continues the interrupted removal.
	h2 := start(t, cp, st, id)
	select {
	case err := <-h2.errc:
		if !errors.Is(err, ErrRemoved) {
			t.Fatalf("retry returned %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("agent did not finish the retried removal")
	}
	if cp.Confirms() != 1 {
		t.Fatalf("removal confirmations = %d, want 1", cp.Confirms())
	}
	requireEmptyStateDir(t, st)
}

func TestInterruptedRemovalTreatsUnknownDeviceAsConfirmed(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	// An earlier process finished the clean-up and its confirmation
	// succeeded, but the response was lost.
	if _, err := st.UpdateAgent(func(a *store.AgentState) error {
		a.Removal = store.RemovalRecord{NoticeReceived: true, CleanupDone: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cp.Forget(id.DeviceID)
	h := start(t, cp, st, id)
	select {
	case err := <-h.errc:
		if !errors.Is(err, ErrRemoved) {
			t.Fatalf("run returned %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("agent did not finish the removal")
	}
	// The retry still deletes the identity and the removal record.
	requireEmptyStateDir(t, st)
}

type unknownDeviceChallengeClient struct {
	ownsandv1connect.AgentServiceClient
	deviceID string
	notFound chan<- struct{}
}

func (c unknownDeviceChallengeClient) CreateChallenge(ctx context.Context, req *connect.Request[ownsandv1.CreateChallengeRequest]) (*connect.Response[ownsandv1.CreateChallengeResponse], error) {
	resp, err := c.AgentServiceClient.CreateChallenge(ctx, req)
	if req.Msg.GetDeviceId() == c.deviceID && connect.CodeOf(err) == connect.CodeNotFound {
		select {
		case c.notFound <- struct{}{}:
		default:
		}
	}
	return resp, err
}

func TestUnknownDeviceKeepsData(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	cp.Forget(id.DeviceID)
	seeded := seedReadySnapshot(t, st)

	const wantChallenges = 2
	notFound := make(chan struct{}, wantChallenges)
	h := startWith(t, cp, st, id, func(o *Options) {
		o.Control.Agent = unknownDeviceChallengeClient{
			AgentServiceClient: o.Control.Agent,
			deviceID:           id.DeviceID,
			notFound:           notFound,
		}
	})

	// The retry shows that the agent handled the first NotFound response.
	const waitTimeout = 5 * time.Second
	deadline := time.NewTimer(waitTimeout)
	defer deadline.Stop()
	// The harness cleanup waits on its own done channel if this test reads errc.
	for received := range wantChallenges {
		select {
		case <-notFound:
		case err := <-h.errc:
			t.Fatalf("agent stopped after %d of %d NotFound challenge responses: %v", received, wantChallenges, err)
		case <-deadline.C:
			t.Fatalf("received %d of %d NotFound challenge responses in %s", received, wantChallenges, waitTimeout)
		}
	}
	select {
	case err := <-h.errc:
		t.Fatalf("agent stopped before the identity check: %v", err)
	default:
	}
	gotID, err := st.LoadIdentity()
	if err != nil {
		t.Fatalf("cannot read the enrolled identity after the unknown-device retry: %v", err)
	}
	if !reflect.DeepEqual(gotID, id) {
		t.Fatalf("identity after the unknown-device retry = %+v, want %+v", gotID, id)
	}
	seeded.requireUnchanged(t)
}

// seededSnapshot is a persisted local workload that a test writes before the
// agent starts, with the bytes that it wrote.
type seededSnapshot struct {
	files map[string][]byte
}

// seedReadySnapshot persists a READY snapshot, the local workload data that
// startup recovery keeps and does not rewrite. A sandbox record would not
// serve here, because startup recovery legitimately ends a sandbox that was
// running when the agent stopped.
func seedReadySnapshot(t *testing.T, st *store.Store) seededSnapshot {
	t.Helper()
	snapID, err := uuidv7.NewString()
	if err != nil {
		t.Fatalf("generate snapshot ID: %v", err)
	}
	if err := st.SaveSnapshot(snapID, sandboxes.SnapshotRecord{
		SnapshotID: snapID,
		State:      ownsandv1.SnapshotState_SNAPSHOT_STATE_READY,
		GuestOS:    ownsandv1.GuestOs_GUEST_OS_LINUX,
		SizeBytes:  int64(len("seeded snapshot content")),
	}); err != nil {
		t.Fatalf("seed the snapshot record: %v", err)
	}
	dir, err := st.SnapshotDir(snapID)
	if err != nil {
		t.Fatal(err)
	}
	contentDir := filepath.Join(dir, "content")
	if err := os.MkdirAll(contentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contentDir, "disk.img"), []byte("seeded snapshot content"), 0o600); err != nil {
		t.Fatalf("seed the snapshot content: %v", err)
	}
	s := seededSnapshot{files: map[string][]byte{}}
	for _, name := range []string{filepath.Join(dir, "record.json"), filepath.Join(contentDir, "disk.img")} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read the seeded file %s: %v", name, err)
		}
		s.files[name] = data
	}
	return s
}

// requireUnchanged checks that every seeded file still holds its bytes.
func (s seededSnapshot) requireUnchanged(t *testing.T) {
	t.Helper()
	for name, want := range s.files {
		got, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("seeded workload file %s after the unknown-device retry: %v", filepath.Base(name), err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("seeded workload file %s changed after the unknown-device retry: got %q, want %q", filepath.Base(name), got, want)
		}
	}
}

// bucket is a fake R2 bucket: PUT stores, GET returns.
func bucket(t *testing.T) *httptest.Server {
	return bucketWithHook(t, nil)
}

// bucketWithHook is bucket with a hook that sees every request before the
// bucket serves it, without holding the bucket lock, so that it can block.
// When the hook returns a non-zero status, the bucket answers with it and
// does not serve the request.
func bucketWithHook(t *testing.T, hook func(r *http.Request) int) *httptest.Server {
	var mu sync.Mutex
	objects := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hook != nil {
			if status := hook(r); status != 0 {
				http.Error(w, "injected failure", status)
				return
			}
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			objects[r.URL.Path] = b
		case http.MethodGet:
			b, ok := objects[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Write(b)
		}
	}))
	t.Cleanup(func() {
		notifyTeardown(t, teardownBucket)
		srv.Close()
	})
	return srv
}

// teardownStage names a fixture teardown step that a teardownObserver sees.
type teardownStage string

const (
	// teardownAgent is the entry of the cleanup that stops the agent.
	teardownAgent teardownStage = "agent"
	// teardownBucket is the entry of the cleanup that closes the bucket
	// server, which waits for the requests that are still active.
	teardownBucket teardownStage = "bucket"
)

// teardownObservers maps a *testing.T to the func that observes the teardown
// steps of the fixtures that this test created.
var teardownObservers sync.Map

// observeTeardown makes observe run at the entry of every agent and bucket
// teardown cleanup of t. It removes the observer in the cleanup that runs
// last, so call it before the fixture is created.
func observeTeardown(t *testing.T, observe func(teardownStage)) {
	t.Helper()
	teardownObservers.Store(t, observe)
	t.Cleanup(func() { teardownObservers.Delete(t) })
}

func notifyTeardown(t *testing.T, stage teardownStage) {
	if observe, ok := teardownObservers.Load(t); ok {
		observe.(func(teardownStage))(stage)
	}
}

func TestSnapshotExportImport(t *testing.T) {
	cp := testcp.New(t)
	b := bucket(t)
	cp.SetSignedURLBase(b.URL)
	st, id := enrollDevice(t, cp)
	// The recorded logs tell a checksum failure from a missing download: both
	// reach the control plane as the same DATA_LOSS status.
	rec := newRecordingHandler()
	h := startWith(t, cp, st, id, func(o *Options) { o.Logger = slog.New(rec) })
	h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	sandboxID, _ := uuidv7.NewString()
	if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
		t.Fatal(res.GetError())
	}
	snapID, _ := uuidv7.NewString()
	res := h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}}})
	snap := res.GetCreateSnapshot().GetSnapshot()
	res = h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ExportSnapshot{ExportSnapshot: &ownsandv1.ExportSnapshotCommand{SnapshotId: snapID, PartSizeBytes: 512}}})
	if res.GetError() != nil || len(res.GetExportSnapshot().GetParts()) == 0 {
		t.Fatalf("export %v", res)
	}
	parts := res.GetExportSnapshot().GetParts()
	// Import under a new ID, as another device would.
	imported, _ := uuidv7.NewString()
	b2 := proto.Clone(snap).(*ownsandv1.SnapshotStateEntry)
	b2.SnapshotId = imported
	copyParts(t, b.URL, "snapshot export/import: copy the exported parts", snapID, imported, parts)
	res = h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ImportSnapshot{ImportSnapshot: &ownsandv1.ImportSnapshotCommand{Snapshot: b2, Parts: parts}}})
	if res.GetError() != nil || res.GetImportSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("import %v", res)
	}
	// A sandbox from the imported snapshot.
	fromSnap, _ := uuidv7.NewString()
	cmd := createCommand(fromSnap)
	cmd.GetCreateSandbox().Source = &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: imported}
	if res := h.command(cmd); res.GetCreateSandbox().GetSandbox().GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT {
		t.Fatalf("create from imported snapshot %v", res)
	}
	// A tampered hash fails the import. The parts exist in the bucket, so the
	// failure must come from the checksum comparison and not from a download
	// error.
	bad, _ := uuidv7.NewString()
	copyParts(t, b.URL, "snapshot export/import: copy the parts for the tampered import", snapID, bad, parts)
	badParts := make([]*ownsandv1.SnapshotPart, len(parts))
	for i, p := range parts {
		badParts[i] = proto.Clone(p).(*ownsandv1.SnapshotPart)
	}
	badParts[0].Sha256[0] ^= 1
	b3 := proto.Clone(snap).(*ownsandv1.SnapshotStateEntry)
	b3.SnapshotId = bad
	res = h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ImportSnapshot{ImportSnapshot: &ownsandv1.ImportSnapshotCommand{Snapshot: b3, Parts: badParts}}})
	if res.GetError() == nil {
		t.Fatal("tampered import accepted")
	}
	if got := res.GetError().GetCode(); got != ownsandv1.ErrorCode_ERROR_CODE_DATA_LOSS {
		t.Fatalf("tampered import code %v, want DATA_LOSS", got)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var failures []string
	for _, r := range *rec.records {
		if r.Message != "snapshot import failed" {
			continue
		}
		attrs := map[string]string{}
		r.Attrs(func(a slog.Attr) bool { attrs[a.Key] = a.Value.String(); return true })
		if attrs["snapshot_id"] == bad {
			failures = append(failures, attrs["error"])
		}
	}
	if len(failures) != 1 || !strings.Contains(failures[0], "does not match its size and SHA-256") || strings.Contains(failures[0], "HTTP 404") {
		t.Fatalf("tampered import failures %q, want one checksum mismatch", failures)
	}
}

// sendCommand sends a command without waiting for its result.
func (h *harness) sendCommand(cmd *ownsandv1.AgentCommand) string {
	h.t.Helper()
	cmd.CommandId, _ = uuidv7.NewString()
	if !h.cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: cmd}}) {
		h.t.Fatal("no channel")
	}
	return cmd.GetCommandId()
}

func (h *harness) result(commandID string) *ownsandv1.AgentCommandResult {
	h.t.Helper()
	res := h.cp.CommandResult(30*time.Second, commandID)
	if res == nil {
		h.t.Fatal("no command result")
	}
	return res
}

// importFixture holds a snapshot that was exported from the agent and whose
// parts the fake bucket serves under other snapshot IDs.
type importFixture struct {
	h         *harness
	b         *httptest.Server
	sandboxID string
	snap      *ownsandv1.SnapshotStateEntry
	parts     []*ownsandv1.SnapshotPart
}

func newImportFixture(t *testing.T, hook func(r *http.Request) int) *importFixture {
	t.Helper()
	return newImportFixtureWith(t, hook, nil)
}

// newImportFixtureWith is newImportFixture with options that tweak the agent.
func newImportFixtureWith(t *testing.T, hook func(r *http.Request) int, tweak func(*Options)) *importFixture {
	t.Helper()
	return newImportFixtureWithSource(t, hook, tweak, nil)
}

func newImportFixtureWithSource(t *testing.T, hook func(r *http.Request) int, tweak func(*Options), prepare func(root string)) *importFixture {
	t.Helper()
	cp := testcp.New(t)
	b := bucketWithHook(t, hook)
	cp.SetSignedURLBase(b.URL)
	st, id := enrollDevice(t, cp)
	if prepare != nil {
		t.Cleanup(func() {
			if err := fsutil.RemoveAll(st.Dir()); err != nil {
				t.Errorf("remove fixture state: %v", err)
			}
		})
	}
	h := startWith(t, cp, st, id, tweak)
	h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	sandboxID, _ := uuidv7.NewString()
	if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
		t.Fatal(res.GetError())
	}
	if prepare != nil {
		prepare(st.Path(store.VMsDir, sandboxID, "root"))
	}
	snapID, _ := uuidv7.NewString()
	res := h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}}})
	snap := res.GetCreateSnapshot().GetSnapshot()
	res = h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ExportSnapshot{ExportSnapshot: &ownsandv1.ExportSnapshotCommand{SnapshotId: snapID, PartSizeBytes: 512}}})
	if res.GetError() != nil || len(res.GetExportSnapshot().GetParts()) == 0 {
		t.Fatalf("export %v", res)
	}
	return &importFixture{h: h, b: b, sandboxID: sandboxID, snap: snap, parts: res.GetExportSnapshot().GetParts()}
}

// stage copies the exported parts to the bucket under a new snapshot ID and
// returns an import command for it. With badHash the command carries a
// wrong hash for the first part, so the import fails its hash check.
func (f *importFixture) stage(t *testing.T, id string, badHash bool) *ownsandv1.AgentCommand {
	t.Helper()
	copyParts(t, f.b.URL, "stage import fixture", f.snap.GetSnapshotId(), id, f.parts)
	return f.command(id, badHash)
}

func (f *importFixture) command(id string, badHash bool) *ownsandv1.AgentCommand {
	entry := proto.Clone(f.snap).(*ownsandv1.SnapshotStateEntry)
	entry.SnapshotId = id
	parts := make([]*ownsandv1.SnapshotPart, len(f.parts))
	for i, p := range f.parts {
		parts[i] = proto.Clone(p).(*ownsandv1.SnapshotPart)
	}
	if badHash {
		parts[0].Sha256[0] ^= 1
	}
	return &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ImportSnapshot{ImportSnapshot: &ownsandv1.ImportSnapshotCommand{Snapshot: entry, Parts: parts}}}
}

// requireRestorable checks that the snapshot content is on disk and that a
// sandbox restores from it.
func (f *importFixture) requireRestorable(t *testing.T, id string) {
	t.Helper()
	dir, err := f.h.st.SnapshotDir(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "content")); err != nil {
		t.Fatalf("snapshot content after the import: %v", err)
	}
	fromSnap, _ := uuidv7.NewString()
	cmd := createCommand(fromSnap)
	cmd.GetCreateSandbox().Source = &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: id}
	if res := f.h.command(cmd); res.GetError() != nil || res.GetCreateSandbox().GetSandbox().GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT {
		t.Fatalf("create from the imported snapshot %v", res)
	}
	// Delete the restored sandbox, so that a test can check several
	// snapshots: the process runtime runs macOS guests on a macOS host, and
	// the agent runs at most two macOS guests at a time.
	if res := f.h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSandbox{DeleteSandbox: &ownsandv1.DeleteSandboxCommand{SandboxId: fromSnap}}}); res.GetError() != nil {
		t.Fatalf("delete the sandbox restored from the imported snapshot %v", res)
	}
}

// getGate counts the part downloads of one snapshot ID and blocks the first
// of them until Release is called or the request ends. The bucket calls the
// hook synchronously, and httptest.Server.Close waits for active requests,
// so a blocked handler would otherwise strand the test teardown.
type getGate struct {
	id       string
	mu       sync.Mutex
	gets     int
	started  chan struct{}
	holding  chan struct{}
	earlyGET chan struct{}
	release  chan struct{}
	once     sync.Once

	teardownSeen []teardownStage
	teardownHeld []teardownStage
}

func newGetGate(id string) *getGate {
	return &getGate{
		id:       id,
		started:  make(chan struct{}),
		holding:  make(chan struct{}),
		earlyGET: make(chan struct{}),
		release:  make(chan struct{}),
	}
}

// newGatedImportFixture creates the fixture whose bucket uses a new gate for
// id and registers the gate release right after the fixture exists. Cleanups
// run last in, first out, so the release runs before the bucket and agent
// teardown wait for the blocked download, and it is registered before any
// matching GET can start. The gate records whether it was still held at the
// entry of each of those teardown steps.
func newGatedImportFixture(t *testing.T, id string, tweak func(*Options)) (*getGate, *importFixture) {
	t.Helper()
	return newGatedImportFixtureWith(t, id, tweak, true)
}

// newGatedImportFixtureWith is newGatedImportFixture that registers the early
// gate release only when releaseEarly is true. Without it, the teardown starts
// while the gate is held, which is the negative control of the ordering check.
func newGatedImportFixtureWith(t *testing.T, id string, tweak func(*Options), releaseEarly bool) (*getGate, *importFixture) {
	t.Helper()
	gate := newGetGate(id)
	observeTeardown(t, gate.observeTeardown)
	f := newImportFixtureWith(t, gate.hook, tweak)
	if releaseEarly {
		t.Cleanup(gate.Release)
	}
	return gate, f
}

// observeTeardown records the teardown step stage when the gate is still held.
// It also records every step it sees, so that a test can tell a missing
// observation from a released gate.
func (g *getGate) observeTeardown(stage teardownStage) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.teardownSeen = append(g.teardownSeen, stage)
	select {
	case <-g.release:
	default:
		g.teardownHeld = append(g.teardownHeld, stage)
	}
}

// teardownObservations returns the teardown steps seen so far and the ones
// that started while the gate was held.
func (g *getGate) teardownObservations() (seen, held []teardownStage) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.teardownSeen), slices.Clone(g.teardownHeld)
}

// Release unblocks the gated download. It is idempotent, and every release
// of the gate, explicit or from a cleanup, goes through it.
func (g *getGate) Release() {
	g.once.Do(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		close(g.release)
	})
}

func (g *getGate) hook(r *http.Request) int {
	if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/"+g.id+"/") {
		return 0
	}
	g.mu.Lock()
	g.gets++
	first := g.gets == 1
	if g.gets == 2 {
		select {
		case <-g.release:
		default:
			close(g.earlyGET)
		}
	}
	g.mu.Unlock()
	if first {
		close(g.started)
		g.hold(r.Context())
	}
	return 0
}

// hold is the wait of the first matching download. It closes holding on the
// way into the wait and returns only after the gate is released or ctx ends,
// so a closed holding channel proves the request is parked here and cannot
// have returned: started alone only proves that the hook was entered. A select
// cannot signal after it commits, so holding closes just before it; the
// request cannot leave hold without that select returning.
func (g *getGate) hold(ctx context.Context) {
	close(g.holding)
	select {
	case <-g.release:
	case <-ctx.Done():
	}
}

func (g *getGate) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.gets
}

func (f *importFixture) observeImportWaiter(t *testing.T, id string) <-chan struct{} {
	t.Helper()
	waiting := make(chan struct{})
	signal := sync.OnceFunc(func() { close(waiting) })
	m := f.h.agent.Sandboxes
	m.SetSnapshotImportWaiterHookForTest(func(waiterID string) {
		if waiterID == id {
			signal()
		}
	})
	t.Cleanup(func() { m.SetSnapshotImportWaiterHookForTest(nil) })
	return waiting
}

func (g *getGate) releaseAfterWaiter(t *testing.T, waiting <-chan struct{}) {
	t.Helper()
	select {
	case <-g.earlyGET:
		t.Fatal("a second part GET reached the bucket before gate release")
	case <-waiting:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the second import to register on the held snapshot import lock")
	}
	g.Release()
	// Catch a GET that arrived between the waiter signal and gate release.
	select {
	case <-g.earlyGET:
		t.Fatal("a second part GET reached the bucket before gate release")
	default:
	}
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// settle gives a command that waits for a lock time to reach it. The
// assertions below hold whether or not it arrived, so the delay only makes
// the contended path likely and never makes the test flaky.
func settle() { time.Sleep(300 * time.Millisecond) }

// TestConcurrentImportsOfOneSnapshotDownloadOnce checks that two imports of
// the same absent snapshot return the same ready entry after one download.
func TestConcurrentImportsOfOneSnapshotDownloadOnce(t *testing.T) {
	id, _ := uuidv7.NewString()
	gate, f := newGatedImportFixture(t, id, nil)
	waiting := f.observeImportWaiter(t, id)
	first := f.h.sendCommand(f.stage(t, id, false))
	waitClosed(t, gate.started, "the first download")
	second := f.h.sendCommand(f.command(id, false))
	gate.releaseAfterWaiter(t, waiting)
	r1, r2 := f.h.result(first), f.h.result(second)
	for _, r := range []*ownsandv1.AgentCommandResult{r1, r2} {
		if r.GetError() != nil || r.GetImportSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
			t.Fatalf("import %v", r)
		}
	}
	if !proto.Equal(r1.GetImportSnapshot().GetSnapshot(), r2.GetImportSnapshot().GetSnapshot()) {
		t.Fatalf("entries differ: %v and %v", r1.GetImportSnapshot().GetSnapshot(), r2.GetImportSnapshot().GetSnapshot())
	}
	if got := gate.count(); got != len(f.parts) {
		t.Fatalf("part downloads = %d, want one download of %d parts", got, len(f.parts))
	}
	f.requireRestorable(t, id)
}

// TestFailedImportDoesNotDeleteAPublishedCopy checks that a failing import
// of a snapshot neither blocks the waiting import of the same snapshot from
// downloading and publishing it nor deletes the copy it publishes, and that
// a later import reuses the copy.
func TestFailedImportDoesNotDeleteAPublishedCopy(t *testing.T) {
	id, _ := uuidv7.NewString()
	gate, f := newGatedImportFixture(t, id, nil)
	waiting := f.observeImportWaiter(t, id)
	bad := f.h.sendCommand(f.stage(t, id, true))
	waitClosed(t, gate.started, "the first download")
	good := f.h.sendCommand(f.command(id, false))
	gate.releaseAfterWaiter(t, waiting)
	badRes, goodRes := f.h.result(bad), f.h.result(good)
	if badRes.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_DATA_LOSS {
		t.Fatalf("bad import = %v", badRes)
	}
	if goodRes.GetError() != nil || goodRes.GetImportSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("good import = %v", goodRes)
	}
	f.requireRestorable(t, id)
	// A later import reuses the copy: even one that would fail its hash check
	// returns the ready entry and leaves the content alone.
	gets := gate.count()
	if res := f.h.command(f.command(id, true)); res.GetError() != nil || res.GetImportSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("later import = %v", res)
	}
	if got := gate.count(); got != gets {
		t.Fatalf("part downloads after the later import = %d, want %d", got, gets)
	}
	f.requireRestorable(t, id)
}

// TestImportStopsWithItsChannelContext checks the command result and log
// when the context ends during a download. A later import can restore the
// snapshot after the interrupted attempt removes its partial files.
func TestImportStopsWithItsChannelContext(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		code    ownsandv1.ErrorCode
		message string
	}{
		{"canceled", 10 * time.Second, ownsandv1.ErrorCode_ERROR_CODE_CANCELED, "snapshot import canceled"},
		{"deadline", 2 * time.Second, ownsandv1.ErrorCode_ERROR_CODE_DEADLINE_EXCEEDED, "snapshot import deadline exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, _ := uuidv7.NewString()
			secondDownload := make(chan struct{})
			var downloads atomic.Int32
			rec := newRecordingHandler()
			f := newImportFixtureWith(t, func(r *http.Request) int {
				if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/"+id+"/") && downloads.Add(1) == 2 {
					close(secondDownload)
					<-r.Context().Done()
				}
				return 0
			}, func(o *Options) { o.Logger = slog.New(rec) })
			cmd := f.stage(t, id, false)
			if parts := len(cmd.GetImportSnapshot().GetParts()); parts < 3 {
				t.Fatalf("the fixture needs at least 3 parts, has %d", parts)
			}
			cmd.CommandId, _ = uuidv7.NewString()
			ctx, cancel := context.WithTimeout(context.Background(), tc.timeout)
			defer cancel()
			if tc.code == ownsandv1.ErrorCode_ERROR_CODE_CANCELED {
				go func() {
					select {
					case <-secondDownload:
						cancel()
					case <-ctx.Done():
					}
				}()
			}
			f.h.agent.handleCommand(ctx, context.Background(), cmd, 0)
			if got := downloads.Load(); got != 2 {
				t.Fatalf("interrupted after %d downloads, want 2", got)
			}
			if res := f.h.result(cmd.GetCommandId()); res.GetError().GetCode() != tc.code || res.GetError().GetMessage() != tc.message || res.GetImportSnapshot() != nil {
				t.Fatalf("interrupted import = %v, want %v (%s)", res, tc.code, tc.message)
			}
			rec.mu.Lock()
			var loggedCode, loggedError string
			for _, r := range *rec.records {
				if r.Message != "command failed" {
					continue
				}
				attrs := map[string]string{}
				r.Attrs(func(a slog.Attr) bool { attrs[a.Key] = a.Value.String(); return true })
				if attrs["command_id"] == cmd.GetCommandId() {
					loggedCode, loggedError = attrs["code"], attrs["error"]
				}
			}
			rec.mu.Unlock()
			if loggedCode != tc.code.String() || loggedError != tc.message {
				t.Fatalf("command failed log = (%q, %q), want (%q, %q)", loggedCode, loggedError, tc.code, tc.message)
			}
			if _, _, ok := f.h.agent.Sandboxes.SnapshotContent(id); ok {
				t.Fatal("an interrupted import left a ready snapshot")
			}
			dir, err := f.h.st.SnapshotDir(id)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("snapshot directory after an interrupted import: %v", err)
			}
			if left, err := matchDirEntries(f.h.st.Path(store.SnapshotsDir), ".import-*"); err != nil || len(left) != 0 {
				t.Fatalf("temporary archives after interruption: %v, %v", left, err)
			}
			if res := f.h.command(f.command(id, false)); res.GetError() != nil {
				t.Fatalf("import after the interrupted one = %v", res)
			}
			f.requireRestorable(t, id)
		})
	}
}

// TestImportCanceledBeforeSnapshotPublication cancels the channel after
// extraction and checks that a later import can publish and restore the copy.
func TestImportCanceledBeforeSnapshotPublication(t *testing.T) {
	f := newImportFixture(t, nil)
	a := f.h.agent
	id, _ := uuidv7.NewString()
	cmd := f.stage(t, id, false)
	cmd.CommandId, _ = uuidv7.NewString()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.beforeSnapshotPublishHook = cancel
	a.handleCommand(ctx, context.Background(), cmd, 0)
	a.beforeSnapshotPublishHook = nil
	if res := f.h.result(cmd.GetCommandId()); res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_CANCELED || res.GetImportSnapshot() != nil {
		t.Fatalf("import at publication = %v, want CANCELED and no snapshot", res)
	}
	if a.Sandboxes.HasSnapshot(id) {
		t.Fatal("the canceled import left a snapshot record in memory")
	}
	dir, err := f.h.st.SnapshotDir(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot directory after cancellation: %v", err)
	}
	for _, snapshot := range a.Sandboxes.StateReport(0, nil).GetSnapshots() {
		if snapshot.GetSnapshotId() == id {
			t.Fatalf("state report contains canceled import %s", id)
		}
	}

	retryCtx, cancelRetry := context.WithCancel(context.Background())
	defer cancelRetry()
	entry, err := a.importSnapshot(retryCtx, cmd.GetImportSnapshot())
	cancelRetry()
	if err != nil || entry.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("retry import = (%v, %v), want READY", entry, err)
	}
	f.requireRestorable(t, id)
}

func TestImportCleansUnpublishedReadOnlyContent(t *testing.T) {
	f := newImportFixtureWithSource(t, nil, nil, func(root string) {
		dir := filepath.Join(root, "read-only")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "note"), []byte("snapshot fixture\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
	})
	a := f.h.agent
	for _, name := range []string{"record promotion fails", "channel context ends"} {
		t.Run(name, func(t *testing.T) {
			id, _ := uuidv7.NewString()
			cmd := f.stage(t, id, false).GetImportSnapshot()
			dir, err := f.h.st.SnapshotDir(id)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a.beforeSnapshotPublishHook = func() {
				ro := filepath.Join(dir, "content", "disk", "read-only")
				info, err := os.Stat(ro)
				if err != nil {
					t.Fatal(err)
				}
				if got := info.Mode().Perm(); got != 0o555 {
					t.Errorf("renamed directory: mode %04o, want 0555", got)
				}
				if _, err := os.Stat(filepath.Join(ro, "note")); err != nil {
					t.Fatal(err)
				}
				if name == "channel context ends" {
					cancel()
				} else if err := os.Mkdir(filepath.Join(dir, "record.json"), 0o700); err != nil {
					// The ready record cannot replace a directory.
					t.Fatal(err)
				}
			}
			defer func() { a.beforeSnapshotPublishHook = nil }()
			_, err = a.importSnapshot(ctx, cmd)
			if name == "channel context ends" {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("import error = %v, want context.Canceled", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "publish imported snapshot") {
				t.Fatalf("import error = %v, want a record promotion failure", err)
			}
			if _, _, ok := a.Sandboxes.SnapshotContent(id); ok {
				t.Error("an aborted import left a ready snapshot")
			}
			if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unpublished snapshot directory remains: %v", err)
			}
			a.beforeSnapshotPublishHook = nil
			if entry, err := a.importSnapshot(context.Background(), cmd); err != nil || entry.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
				t.Fatalf("retry import = (%v, %v), want a ready snapshot", entry, err)
			}
			content, _, ok := a.Sandboxes.SnapshotContent(id)
			if !ok {
				t.Fatal("the retry did not publish the snapshot")
			}
			if _, err := os.Stat(filepath.Join(dir, "record.json")); err != nil {
				t.Fatalf("ready snapshot record: %v", err)
			}
			if got, err := os.ReadFile(filepath.Join(content, "disk", "read-only", "note")); err != nil || string(got) != "snapshot fixture\n" {
				t.Fatalf("retried snapshot content = %q, %v", got, err)
			}
		})
	}
}

// TestImportReportsDiskExhaustionDuringPublication fails the promotion of the
// ready record with a full disk and an exceeded quota and checks that the
// command ends with RESOURCE_EXHAUSTED and a message without the state path,
// that the failed publication leaves no usable snapshot and no directory, and
// that a failure of another kind keeps the INTERNAL status.
func TestImportReportsDiskExhaustionDuringPublication(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cause   error
		code    ownsandv1.ErrorCode
		message string
	}{
		{"disk full", syscall.ENOSPC, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "snapshot import ran out of local disk space"},
		{"quota exceeded", syscall.EDQUOT, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "snapshot import ran out of local disk space"},
		{"other filesystem failure", syscall.EIO, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newImportFixture(t, nil)
			a := f.h.agent
			id, _ := uuidv7.NewString()
			cmd := f.stage(t, id, false)
			cmd.CommandId, _ = uuidv7.NewString()
			dir, err := f.h.st.SnapshotDir(id)
			if err != nil {
				t.Fatal(err)
			}
			restore := store.SetReplaceFileForTest(func(_ context.Context, oldPath, newPath string) error {
				return &os.LinkError{Op: "rename", Old: oldPath, New: newPath, Err: tc.cause}
			})
			defer restore()
			a.handleCommand(context.Background(), context.Background(), cmd, 0)
			res := f.h.result(cmd.GetCommandId())
			if res.GetError().GetCode() != tc.code || res.GetImportSnapshot() != nil {
				t.Fatalf("import at promotion = %v, want %v and no snapshot", res, tc.code)
			}
			if tc.message != "" && res.GetError().GetMessage() != tc.message {
				t.Fatalf("import error message = %q, want %q", res.GetError().GetMessage(), tc.message)
			}
			if tc.code == ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED && strings.Contains(res.GetError().GetMessage(), dir) {
				t.Fatalf("import error message names the state path: %q", res.GetError().GetMessage())
			}
			if _, _, ok := a.Sandboxes.SnapshotContent(id); ok || a.Sandboxes.HasSnapshot(id) {
				t.Fatal("a failed publication left a usable snapshot")
			}
			if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("snapshot directory after a failed publication: %v", err)
			}
			restore()
			if res := f.h.command(f.command(id, false)); res.GetError() != nil {
				t.Fatalf("import after the failed publication = %v", res)
			}
			f.requireRestorable(t, id)
		})
	}
}

// TestSnapshotPublishFailure checks the classification of the errors that
// staging and promotion of an imported record wrap, without a state path.
func TestSnapshotPublishFailure(t *testing.T) {
	pathErr := func(cause error) error {
		return fmt.Errorf("sandboxes: stage imported snapshot: %w", &fs.PathError{Op: "write", Path: "/state/snapshots/id/.record.staged", Err: cause})
	}
	for _, tc := range []struct {
		name string
		err  error
		want ownsandv1.ErrorCode
	}{
		{"staging disk full", pathErr(syscall.ENOSPC), ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED},
		{"staging quota exceeded", pathErr(syscall.EDQUOT), ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED},
		{"unrelated failure", pathErr(syscall.EIO), ownsandv1.ErrorCode_ERROR_CODE_UNSPECIFIED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := snapshotPublishFailure(tc.err)
			if tc.want == ownsandv1.ErrorCode_ERROR_CODE_UNSPECIFIED {
				if got != nil {
					t.Fatalf("snapshotPublishFailure = %v, want nil", got)
				}
				return
			}
			if got == nil || got.Code != tc.want || strings.Contains(got.Message, "/state") {
				t.Fatalf("snapshotPublishFailure = %v, want %v without a path", got, tc.want)
			}
		})
	}
}

// TestImportWithCanceledContextAbortsEvenWithFreeLockAndReadyCopy checks that
// an import whose channel context ended before the lock was free to take
// returns ABORTED and not the ready entry, whether or not a ready copy of the
// snapshot exists, and that the aborted imports leave no lock token behind, so
// a later import with a live context reuses the ready copy.
func TestImportWithCanceledContextAbortsEvenWithFreeLockAndReadyCopy(t *testing.T) {
	id, _ := uuidv7.NewString()
	f := newImportFixture(t, nil)
	cmd := f.stage(t, id, false).GetImportSnapshot()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	abortedBefore := func(label string) {
		t.Helper()
		// A free lock and a canceled context are both ready; the lock case
		// must not win, whatever the random choice of select is.
		for i := 0; i < 100; i++ {
			_, err := f.h.agent.importSnapshot(ctx, cmd)
			var ce *sandboxes.CommandError
			if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
				t.Fatalf("%s, iteration %d: canceled import = %v, want ABORTED", label, i, err)
			}
		}
	}
	// No ready copy: the canceled import publishes nothing and downloads nothing.
	abortedBefore("without a ready copy")
	if _, _, ok := f.h.agent.Sandboxes.SnapshotContent(id); ok {
		t.Fatal("a canceled import published a ready snapshot")
	}
	dir, err := f.h.st.SnapshotDir(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot directory after canceled imports: %v", err)
	}
	// A live import publishes the copy; a canceled one must still abort and
	// leave the copy alone.
	if res := f.h.command(f.command(id, false)); res.GetError() != nil {
		t.Fatalf("import with a live context = %v", res)
	}
	abortedBefore("with a ready copy")
	f.requireRestorable(t, id)
	// The aborted imports left no token: a live import reuses the ready copy,
	// even one that would fail its hash check.
	if res := f.h.command(f.command(id, true)); res.GetError() != nil || res.GetImportSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("later import = %v", res)
	}
	f.requireRestorable(t, id)
}

// TestImportsOfDifferentSnapshotsStayConcurrent checks that an import that
// waits on its download does not block the import of another snapshot.
func TestImportsOfDifferentSnapshotsStayConcurrent(t *testing.T) {
	slow, _ := uuidv7.NewString()
	fast, _ := uuidv7.NewString()
	gate, f := newGatedImportFixture(t, slow, nil)
	slowID := f.h.sendCommand(f.stage(t, slow, false))
	waitClosed(t, gate.started, "the first download")
	fastCmd := f.stage(t, fast, false)
	// The fast import finishes while the slow one still waits.
	if res := f.h.command(fastCmd); res.GetError() != nil || res.GetImportSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("fast import = %v", res)
	}
	gate.Release()
	if res := f.h.result(slowID); res.GetError() != nil {
		t.Fatalf("slow import = %v", res)
	}
	f.requireRestorable(t, fast)
	f.requireRestorable(t, slow)
}

// TestEnrollRetriesAfterOriginWriteFailure checks that a failed agent.json
// write leaves only the pending-key identity, so a retry with the same token
// and key completes the enrollment.
func TestEnrollRetriesAfterOriginWriteFailure(t *testing.T) {
	cp := testcp.New(t)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	client, err := cpclient.New(cp.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A directory at agent.json makes the completion write fail. It appears
	// during the Enroll call, because an unreadable agent.json that exists
	// before the call ends enrollment earlier (see
	// TestEnrollRejectsUnreadableAgentStateBeforeRPC).
	blocker := st.Path(store.AgentFile)
	realAgent := client.Agent
	client.Agent = lateReplyAgent{realAgent, func(context.Context) {
		if err := os.MkdirAll(filepath.Join(blocker, "keep"), 0o700); err != nil {
			t.Error(err)
		}
	}}
	if _, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger()); err == nil {
		t.Fatal("enroll succeeded with a blocked agent.json")
	}
	client.Agent = realAgent
	pending, err := st.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if pending.DeviceID != "" || pending.PrivateKeySeed == nil {
		t.Fatalf("pending identity: %+v", pending)
	}
	if err := os.RemoveAll(blocker); err != nil {
		t.Fatal(err)
	}
	id, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger())
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if id.DeviceID == "" || string(id.PrivateKeySeed) != string(pending.PrivateKeySeed) {
		t.Fatalf("retry identity: %+v", id)
	}
	loaded, err := st.LoadIdentity()
	if err != nil || loaded.DeviceID != id.DeviceID {
		t.Fatalf("loaded identity: %+v, %v", loaded, err)
	}
	a, err := st.LoadAgent()
	if err != nil || a.APIURL != client.APIURL {
		t.Fatalf("agent state: %+v, %v", a, err)
	}
	if _, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger()); !errors.Is(err, ErrAlreadyEnrolled) {
		t.Fatalf("third enroll: %v", err)
	}
}

// TestWithdrawAgentUpdateCommand checks that the agent answers the withdrawal
// command with success when no update is queued, and keeps reporting the
// UP_TO_DATE update state.
func TestNewRemovesAbandonedUpdateDownload(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	artifact := st.Path(store.UpdateDir, "ownsand-agent-1.1.0-1")
	if err := os.WriteFile(artifact, []byte("abandoned update"), 0o600); err != nil {
		t.Fatal(err)
	}
	newAgent(t, cp, st, id, nil)
	if _, err := os.Lstat(artifact); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat abandoned download: %v, want not exist", err)
	}
}

func TestWithdrawAgentUpdateCommand(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	h := start(t, cp, st, id)
	h.wait(0, "capability report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil })
	res := h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_WithdrawAgentUpdate{WithdrawAgentUpdate: &ownsandv1.WithdrawAgentUpdateCommand{}}})
	if res.GetError() != nil {
		t.Fatalf("withdrawal failed: %v", res.GetError())
	}
	if state, target := h.agent.updater.State(); state != ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE || target != "" {
		t.Fatalf("update state %v %q", state, target)
	}
}

// updateEnv serves a signed release and counts installer calls, so that a test
// can stage a verified update on the agent. The installer blocks in Install
// until unblock is closed when block is set.
type updateEnv struct {
	installs atomic.Int32
	entered  chan struct{}
	unblock  chan struct{}
	block    bool
	keys     []ed25519.PublicKey
	manifest string
	install  func(string) error
}

func (e *updateEnv) Install(path string) error {
	if e.installs.Add(1) == 1 {
		close(e.entered)
	}
	if e.block {
		<-e.unblock
	}
	if e.install != nil {
		return e.install(path)
	}
	return nil
}

func newUpdateEnv(t *testing.T, block bool, revokedVersions ...string) *updateEnv {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	e := &updateEnv{entered: make(chan struct{}), unblock: make(chan struct{}), block: block, keys: []ed25519.PublicKey{pub}}
	artifact := []byte("new agent binary")
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(artifact)
	manifest, _ := json.Marshal(update.Manifest{Schema: 1, Sequence: 1, RevokedVersions: revokedVersions, Releases: []update.Release{{Version: "1.1.0", Default: true, Artifacts: []update.Artifact{{Platform: "linux-amd64", URL: srv.URL + "/agent", SHA256: hex.EncodeToString(sum[:])}}}}})
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, manifest))
	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, _ *http.Request) { w.Write(manifest) })
	mux.HandleFunc("/manifest.json.sig", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(sig)) })
	mux.HandleFunc("/agent", func(w http.ResponseWriter, _ *http.Request) { w.Write(artifact) })
	e.manifest = srv.URL + "/manifest.json"
	return e
}

func (e *updateEnv) tweak(o *Options) {
	o.Update.Keys = e.keys
	o.Update.ManifestURL = e.manifest
	o.Update.Installer = e
}

// queueUpdate sends an update command, so the agent holds a verified
// artifact. The fixture sandbox still runs, so the installation stays
// pending until deleteFixtureSandbox makes the device idle.
func (f *importFixture) queueUpdate(t *testing.T) {
	t.Helper()
	if res := f.h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_UpdateAgent{UpdateAgent: &ownsandv1.UpdateAgentCommand{TargetVersion: "1.1.0"}}}); res.GetError() != nil {
		t.Fatalf("update command: %v", res.GetError())
	}
}

// deleteFixtureSandbox deletes the fixture sandbox, so that only transfers
// and the installer decide whether the device is idle.
func (f *importFixture) deleteFixtureSandbox(t *testing.T) {
	t.Helper()
	if res := f.h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSandbox{DeleteSandbox: &ownsandv1.DeleteSandboxCommand{SandboxId: f.sandboxID}}}); res.GetError() != nil {
		t.Fatalf("delete sandbox: %v", res.GetError())
	}
}

// stageUpdate queues the update and deletes the fixture sandbox right away.
// Use it for tests where the installation may start first. A test that needs
// an import to hold its transfer reservation before the device turns idle
// calls queueUpdate, starts the import, waits until the import holds the
// reservation and only then calls deleteFixtureSandbox. Otherwise the
// installer can win the race and the import fails with ErrInstalling.
func (f *importFixture) stageUpdate(t *testing.T) {
	t.Helper()
	f.queueUpdate(t)
	f.deleteFixtureSandbox(t)
}

func waitInstalls(t *testing.T, e *updateEnv, want int32) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for e.installs.Load() != want {
		if time.Now().After(deadline) {
			t.Fatalf("installer calls = %d, want %d", e.installs.Load(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *updateEnv) requireDeferredInstall(t *testing.T, h *harness, during string) {
	t.Helper()
	checked := make(chan error, 1)
	go func() {
		ok, err := h.agent.updater.TryInstall()
		if ok || err != nil {
			checked <- fmt.Errorf("TryInstall returned %v, %v", ok, err)
			return
		}
		checked <- nil
	}()
	// An installer called too early blocks until cleanup releases it.
	select {
	case <-e.entered:
		t.Fatalf("installer calls during %s = %d", during, e.installs.Load())
	case err := <-checked:
		if err != nil {
			t.Fatalf("install during %s: %v", during, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out checking installation during %s", during)
	}
	settle()
	if n := e.installs.Load(); n != 0 {
		t.Fatalf("installer calls during %s = %d", during, n)
	}
}

// TestUpdateWaitsForRunningImport checks that a pending verified update does
// not call the installer while an import holds its reservation and installs
// once after the import ended.
func TestUpdateWaitsForRunningImport(t *testing.T) {
	id, _ := uuidv7.NewString()
	env := newUpdateEnv(t, true)
	gate, f := newGatedImportFixture(t, id, env.tweak)
	// Keep the agent channel open until the test reads the import result.
	releaseInstaller := sync.OnceFunc(func() { close(env.unblock) })
	t.Cleanup(releaseInstaller)
	f.queueUpdate(t)
	cmdID := f.h.sendCommand(f.stage(t, id, false))
	waitClosed(t, gate.started, "the import download")
	// The import holds its reservation; only now may the device turn idle.
	f.deleteFixtureSandbox(t)
	env.requireDeferredInstall(t, f.h, "an import")
	gate.Release()
	if res := f.h.result(cmdID); res.GetError() != nil {
		t.Fatalf("import = %v", res)
	}
	waitClosed(t, env.entered, "the installation after the import")
	releaseInstaller()
	waitInstalls(t, env, 1)
	f.h.requireRunResult(ErrRestart)
}

// TestFailedImportReleasesTransferReservation checks that an import that
// fails its hash check does not keep the update from installing.
func TestFailedImportReleasesTransferReservation(t *testing.T) {
	id, _ := uuidv7.NewString()
	env := newUpdateEnv(t, true)
	gate, f := newGatedImportFixture(t, id, env.tweak)
	releaseInstaller := sync.OnceFunc(func() { close(env.unblock) })
	t.Cleanup(releaseInstaller)
	f.queueUpdate(t)
	cmdID := f.h.sendCommand(f.stage(t, id, true))
	waitClosed(t, gate.started, "the import download")
	// The import holds its reservation; only now may the device turn idle.
	f.deleteFixtureSandbox(t)
	env.requireDeferredInstall(t, f.h, "an import")
	gate.Release()
	if res := f.h.result(cmdID); res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_DATA_LOSS {
		t.Fatalf("bad import = %v", res)
	}
	waitClosed(t, env.entered, "the installation after the import")
	releaseInstaller()
	waitInstalls(t, env, 1)
	f.h.requireRunResult(ErrRestart)
}

func TestUpdateWaitsForSnapshotExportCleanup(t *testing.T) {
	for _, scenario := range []struct {
		name         string
		uploadStatus int
		cancel       bool
	}{
		{name: "success"},
		{name: "upload failure", uploadStatus: http.StatusForbidden},
		{name: "channel cancellation", cancel: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			env := newUpdateEnv(t, true)
			uploadStarted, uploadResume := make(chan struct{}), make(chan struct{})
			resumeUpload := sync.OnceFunc(func() { close(uploadResume) })
			firstUpload := sync.OnceFunc(func() { close(uploadStarted) })
			var gateUpload atomic.Bool
			f := newImportFixtureWith(t, func(r *http.Request) int {
				if r.Method == http.MethodPut && gateUpload.Load() {
					firstUpload()
					select {
					case <-uploadResume:
					case <-r.Context().Done():
					}
					return scenario.uploadStatus
				}
				return 0
			}, env.tweak)
			t.Cleanup(resumeUpload)
			resumeInstall := sync.OnceFunc(func() { close(env.unblock) })
			t.Cleanup(resumeInstall)

			snapshotID := f.snap.GetSnapshotId()
			dir, err := f.h.st.SnapshotDir(snapshotID)
			if err != nil {
				t.Fatal(err)
			}
			removal := newRemovalScript()
			removal.set(false, true)
			f.h.agent.Sandboxes.SetSnapshotRemovalHookForTest(removal.hook)
			resumeRemoval := sync.OnceFunc(func() { close(removal.release) })
			t.Cleanup(resumeRemoval)

			gateUpload.Store(true)
			exportID := f.h.sendCommand(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ExportSnapshot{
				ExportSnapshot: &ownsandv1.ExportSnapshotCommand{SnapshotId: snapshotID, PartSizeBytes: 512},
			}})
			waitClosed(t, uploadStarted, "the snapshot upload")
			if res := f.h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSnapshot{
				DeleteSnapshot: &ownsandv1.DeleteSnapshotCommand{SnapshotId: snapshotID},
			}}); res.GetError() != nil {
				t.Fatalf("delete snapshot: %v", res.GetError())
			}
			f.stageUpdate(t)

			if scenario.cancel {
				from := f.h.cp.Received()
				f.h.cp.Current().Close()
				f.h.wait(from, "state report after channel cancellation", func(e *ownsandv1.AgentEnvelope) bool {
					return e.GetStateReport() != nil
				})
			} else {
				resumeUpload()
			}
			waitClosed(t, removal.entered, "the deferred snapshot deletion")
			env.requireDeferredInstall(t, f.h, "snapshot export cleanup")
			if state, _ := f.h.agent.updater.State(); state != ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE {
				t.Fatalf("update state during cleanup = %v, want PENDING_IDLE", state)
			}
			resumeRemoval()

			res := f.h.result(exportID)
			if scenario.cancel || scenario.uploadStatus != 0 {
				if res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
					t.Fatalf("interrupted snapshot export = %v, want UNAVAILABLE", res)
				}
			} else if res.GetError() != nil || len(res.GetExportSnapshot().GetParts()) == 0 {
				t.Fatalf("snapshot export = %v, want uploaded parts", res)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) || f.h.agent.Sandboxes.HasSnapshot(snapshotID) {
				t.Fatalf("snapshot remained after cleanup: stat = %v", err)
			}
			if got := removal.count(); got != 1 {
				t.Fatalf("snapshot removal attempts = %d, want 1", got)
			}
			waitClosed(t, env.entered, "the installation after snapshot export cleanup")
			resumeInstall()
			f.h.requireRunResult(ErrRestart)
			waitInstalls(t, env, 1)
		})
	}
}

// TestTransfersRefusedWhileUpdateInstalls checks that export and uncached
// import commands fail with UNAVAILABLE before any transfer I/O once the
// installation reserved the device, and that an import of a ready copy still
// returns it.
func TestTransfersRefusedWhileUpdateInstalls(t *testing.T) {
	ready, _ := uuidv7.NewString()
	fresh, _ := uuidv7.NewString()
	env := newUpdateEnv(t, true)
	gate := newGetGate(fresh)
	var uploads atomic.Int32
	f := newImportFixtureWith(t, func(r *http.Request) int {
		if r.Method == http.MethodPut {
			uploads.Add(1)
		}
		return gate.hook(r)
	}, env.tweak)
	t.Cleanup(gate.Release)
	// Cleanups run last in, first out: release the installer before the agent
	// cleanup waits for Run to end.
	t.Cleanup(func() { close(env.unblock) })
	// A copy that exists before the installation starts.
	if res := f.h.command(f.stage(t, ready, false)); res.GetError() != nil {
		t.Fatalf("import = %v", res)
	}
	staged := f.stage(t, fresh, false)
	f.stageUpdate(t)
	// The installation loop only ticks every 10 seconds; start it now. The
	// blocked installer keeps the installing flag set.
	go f.h.agent.updater.TryInstall()
	waitClosed(t, env.entered, "the installer")
	snapshotID := f.snap.GetSnapshotId()
	uploadCount := uploads.Load()
	export := &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ExportSnapshot{ExportSnapshot: &ownsandv1.ExportSnapshotCommand{SnapshotId: snapshotID, PartSizeBytes: 512}}}
	if res := f.h.command(export); res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("export during the installation = %v", res)
	}
	if n := uploads.Load() - uploadCount; n != 0 {
		t.Fatalf("part uploads of the refused export = %d, want 0", n)
	}
	if res := f.h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSnapshot{
		DeleteSnapshot: &ownsandv1.DeleteSnapshotCommand{SnapshotId: snapshotID},
	}}); res.GetError() != nil || f.h.agent.Sandboxes.HasSnapshot(snapshotID) {
		t.Fatalf("refused export kept a snapshot reader: delete result = %v", res)
	}
	if res := f.h.command(staged); res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("import during the installation = %v", res)
	}
	if n := gate.count(); n != 0 {
		t.Fatalf("part downloads of the refused import = %d", n)
	}
	dir, err := f.h.st.SnapshotDir(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused import changed the snapshot directory: %v", err)
	}
	if res := f.h.command(f.command(ready, false)); res.GetError() != nil || res.GetImportSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("cached import during the installation = %v", res)
	}
	if n := env.installs.Load(); n != 1 {
		t.Fatalf("installer calls = %d, want 1", n)
	}
}

// getCounter counts the part downloads of one snapshot ID and never blocks.
type getCounter struct {
	id string
	n  atomic.Int32
}

func (c *getCounter) hook(r *http.Request) int {
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/"+c.id+"/") {
		c.n.Add(1)
	}
	return 0
}

// removalScript scripts the removal of stored snapshot copies through the
// removal hook of the sandbox manager: it fails the removal, holds it until
// the test releases it, fails it after holding it, or lets it run.
type removalScript struct {
	mu      sync.Mutex
	fail    bool
	pause   bool
	calls   int
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newRemovalScript() *removalScript {
	return &removalScript{entered: make(chan struct{}), release: make(chan struct{})}
}

func (r *removalScript) set(fail, pause bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fail, r.pause = fail, pause
}

func (r *removalScript) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *removalScript) hook(string) error {
	r.mu.Lock()
	r.calls++
	fail, pause := r.fail, r.pause
	r.mu.Unlock()
	// A paused removal that also fails holds first and fails once released.
	if pause {
		r.once.Do(func() { close(r.entered) })
		<-r.release
	}
	if fail {
		return errors.New("injected removal failure")
	}
	return nil
}

// markedCopy imports id, then deletes it while a reader holds it and lets the
// last reader fail the removal, so the device keeps a marked copy without a
// reader. It returns the command that imports the copy again. The removal
// keeps failing until the test calls script.set.
func (f *importFixture) markedCopy(t *testing.T, id string, script *removalScript) *ownsandv1.AgentCommand {
	t.Helper()
	f.h.agent.Sandboxes.SetSnapshotRemovalHookForTest(script.hook)
	t.Cleanup(func() { f.h.agent.Sandboxes.SetSnapshotRemovalHookForTest(nil) })
	staged := f.stage(t, id, false)
	if res := f.h.command(staged); res.GetError() != nil {
		t.Fatalf("import = %v", res)
	}
	script.set(true, false)
	_, release, ok := f.h.agent.Sandboxes.AcquireSnapshot(id)
	if !ok {
		t.Fatal("imported copy is not readable")
	}
	del := &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSnapshot{DeleteSnapshot: &ownsandv1.DeleteSnapshotCommand{SnapshotId: id}}}
	if res := f.h.command(del); res.GetError() != nil {
		t.Fatalf("delete = %v", res)
	}
	release() // The removal fails here; the entry stays, marked.
	if !f.h.agent.Sandboxes.HasSnapshot(id) {
		t.Fatal("marked copy left the manager")
	}
	if _, _, ok := f.h.agent.Sandboxes.SnapshotContent(id); ok {
		t.Fatal("marked copy is still usable")
	}
	if script.count() != 1 {
		t.Fatalf("removal attempts after the mark = %d, want 1", script.count())
	}
	return staged
}

// TestMarkedImportRefusedWhileUpdateInstalls checks that an import of a copy
// that a delete marked returns UNAVAILABLE once the installation started,
// before it removes the copy, touches its directory or downloads a part.
func TestMarkedImportRefusedWhileUpdateInstalls(t *testing.T) {
	id, _ := uuidv7.NewString()
	counter := &getCounter{id: id}
	script := newRemovalScript()
	env := newUpdateEnv(t, true)
	f := newImportFixtureWith(t, counter.hook, env.tweak)
	t.Cleanup(func() { close(env.unblock) })
	staged := f.markedCopy(t, id, script)
	// Let a removal that the import wrongly started succeed, so that the
	// assertions below see its effect.
	script.set(false, false)
	downloads := counter.n.Load()
	f.stageUpdate(t)
	go f.h.agent.updater.TryInstall()
	waitClosed(t, env.entered, "the installer")
	if res := f.h.command(staged); res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("import of a marked copy during the installation = %v", res)
	}
	if n := script.count(); n != 1 {
		t.Fatalf("removal attempts = %d, want only the one of the mark", n)
	}
	if n := counter.n.Load(); n != downloads {
		t.Fatalf("part downloads of the refused import = %d", n-downloads)
	}
	if !f.h.agent.Sandboxes.HasSnapshot(id) {
		t.Fatal("refused import removed the manager entry")
	}
	dir, err := f.h.st.SnapshotDir(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("refused import changed the snapshot directory: %v", err)
	}
}

// TestUpdateWaitsForStaleCopyRemovalOfImport checks that an import that took
// the reservation first holds the installation back through the removal of
// the marked copy and through the import itself.
func TestUpdateWaitsForStaleCopyRemovalOfImport(t *testing.T) {
	id, _ := uuidv7.NewString()
	script := newRemovalScript()
	env := newUpdateEnv(t, true)
	f := newImportFixtureWith(t, nil, env.tweak)
	releaseInstaller := sync.OnceFunc(func() { close(env.unblock) })
	t.Cleanup(releaseInstaller)
	staged := f.markedCopy(t, id, script)
	script.set(false, true)
	// A failed assertion must not leave the removal blocked: the agent
	// cleanup waits for its commands.
	t.Cleanup(func() {
		select {
		case <-script.release:
		default:
			close(script.release)
		}
	})
	f.queueUpdate(t)
	cmdID := f.h.sendCommand(staged)
	waitClosed(t, script.entered, "the removal of the marked copy")
	// The import holds its reservation; only now may the device turn idle.
	f.deleteFixtureSandbox(t)
	env.requireDeferredInstall(t, f.h, "the removal")
	close(script.release)
	res := f.h.result(cmdID)
	if res.GetError() != nil || res.GetImportSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("import = %v", res)
	}
	waitClosed(t, env.entered, "the installation after the import")
	releaseInstaller()
	waitInstalls(t, env, 1)
	f.h.requireRunResult(ErrRestart)
}

// TestImportStopsWhenStaleCopyRemovalFails checks that a failed removal of
// the marked copy still stops the import, with the copy left in place, and
// that the import releases its reservation.
func TestImportStopsWhenStaleCopyRemovalFails(t *testing.T) {
	id, _ := uuidv7.NewString()
	counter := &getCounter{id: id}
	script := newRemovalScript()
	// Hold the installer behind a gate so that the update cannot install and
	// restart before the import result is delivered and checked.
	env := newUpdateEnv(t, true)
	f := newImportFixtureWith(t, counter.hook, env.tweak)
	releaseInstaller := sync.OnceFunc(func() { close(env.unblock) })
	t.Cleanup(releaseInstaller)
	staged := f.markedCopy(t, id, script)
	downloads := counter.n.Load()
	// Hold the failing removal, so that the import keeps its reservation
	// while the device turns idle.
	script.set(true, true)
	t.Cleanup(func() {
		select {
		case <-script.release:
		default:
			close(script.release)
		}
	})
	f.queueUpdate(t)
	cmdID := f.h.sendCommand(staged)
	waitClosed(t, script.entered, "the removal of the marked copy")
	// The import holds its reservation; only now may the device turn idle.
	f.deleteFixtureSandbox(t)
	env.requireDeferredInstall(t, f.h, "the failing removal")
	close(script.release)
	if res := f.h.result(cmdID); res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("import with a failing removal = %v", res)
	}
	if n := counter.n.Load(); n != downloads {
		t.Fatalf("part downloads after the failed removal = %d", n-downloads)
	}
	if !f.h.agent.Sandboxes.HasSnapshot(id) {
		t.Fatal("failed removal dropped the manager entry")
	}
	// The import released its reservation, so the update installs once the
	// gate opens.
	waitClosed(t, env.entered, "the installation after the failed import")
	releaseInstaller()
	waitInstalls(t, env, 1)
	f.h.requireRunResult(ErrRestart)
}

// TestUpdateDefersToSandboxDuringTransfers checks that a live sandbox still
// defers the installation after the transfers ended.
func TestUpdateDefersToSandboxDuringTransfers(t *testing.T) {
	env := newUpdateEnv(t, false)
	f := newImportFixtureWith(t, nil, env.tweak)
	if res := f.h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_UpdateAgent{UpdateAgent: &ownsandv1.UpdateAgentCommand{TargetVersion: "1.1.0"}}}); res.GetError() != nil {
		t.Fatalf("update command: %v", res.GetError())
	}
	id, _ := uuidv7.NewString()
	if res := f.h.command(f.stage(t, id, false)); res.GetError() != nil {
		t.Fatalf("import = %v", res)
	}
	if ok, err := f.h.agent.updater.TryInstall(); ok || err != nil || env.installs.Load() != 0 {
		t.Fatalf("installed with a running sandbox: %v %v", ok, err)
	}
}

type pauseResumeGateRuntime struct {
	vmruntime.Runtime
	started   chan struct{}
	release   chan struct{}
	gatePause bool
}

func (r *pauseResumeGateRuntime) Resume(ctx context.Context, vm vmruntime.VM) error {
	if !r.gatePause {
		if err := r.wait(ctx); err != nil {
			return err
		}
	}
	return r.Runtime.Resume(ctx, vm)
}

func (r *pauseResumeGateRuntime) Pause(ctx context.Context, vm vmruntime.VM) error {
	if r.gatePause {
		if err := r.wait(ctx); err != nil {
			return err
		}
	}
	return r.Runtime.Pause(ctx, vm)
}

func (r *pauseResumeGateRuntime) wait(ctx context.Context) error {
	close(r.started)
	select {
	case <-r.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestResumeFenceWaitsAcrossAgentChannels(t *testing.T) {
	testSandboxFenceAcrossAgentChannels(t, false)
}

func TestPauseFenceWaitsAcrossAgentChannels(t *testing.T) {
	testSandboxFenceAcrossAgentChannels(t, true)
}

func testSandboxFenceAcrossAgentChannels(t *testing.T, pause bool) {
	t.Helper()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	var gate *pauseResumeGateRuntime
	h := startWith(t, cp, st, id, func(o *Options) {
		gate = &pauseResumeGateRuntime{Runtime: o.Runtime, started: make(chan struct{}), release: make(chan struct{}), gatePause: pause}
		o.Runtime = gate
	})
	h.wait(0, "sandbox fence capabilities", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCapabilityReport().GetResumeFenceSupported() && e.GetCapabilityReport().GetPauseFenceSupported()
	})
	sandboxID, _ := uuidv7.NewString()
	if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
		t.Fatalf("create: %v", res.GetError())
	}
	commandID, _ := uuidv7.NewString()
	pauseCommand := &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_PauseSandbox{
		PauseSandbox: &ownsandv1.PauseSandboxCommand{SandboxId: sandboxID},
	}}
	running, paused := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
	before, after := running, paused
	cmd := pauseCommand
	if !pause {
		if res := h.command(pauseCommand); res.GetSandbox().GetSandbox().GetState() != paused {
			t.Fatalf("pause: %v", res)
		}
		cmd = &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ResumeSandbox{
			ResumeSandbox: &ownsandv1.ResumeSandboxCommand{SandboxId: sandboxID},
		}}
		before, after = paused, running
	}
	cmd.CommandId = commandID
	if !cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: cmd}}) {
		t.Fatal("no original channel")
	}
	select {
	case <-gate.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the command did not reach the runtime")
	}
	from := cp.Received()
	cp.Current().Close()
	h.wait(from, "replacement channel's pre-command state report", func(e *ownsandv1.AgentEnvelope) bool {
		for _, entry := range e.GetStateReport().GetSandboxes() {
			if entry.GetSandboxId() == sandboxID && entry.GetState() == before {
				return true
			}
		}
		return false
	})

	fence := &ownsandv1.FenceResumeCommand{SandboxId: sandboxID, ResumeCommandId: commandID}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if res, err := h.agent.fenceResume(ctx, fence); res != nil || err == nil || errorDetail(err).GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("fence while the command is blocked = %v, %v", res, err)
	}
	close(gate.release)
	res := h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_FenceResume{FenceResume: fence}})
	if ack := res.GetFenceResume(); res.GetError() != nil || ack.GetResumeCommandId() != commandID ||
		ack.GetSandbox().GetSandboxId() != sandboxID || ack.GetSandbox().GetState() != after {
		t.Fatalf("fence after releasing the command = %v", res)
	}
}

// gateRuntime holds Create until the test releases it, and reports whether
// the context of Create ended first.
type gateRuntime struct {
	vmruntime.Runtime
	started  chan struct{}
	release  chan struct{}
	canceled chan struct{}
	once     sync.Once
	// holdAfterCancel, when a test sets it before it cancels the create,
	// keeps Create from returning after it reported the cancellation until
	// the test closes it.
	holdAfterCancel chan struct{}
}

func newGateRuntime(r vmruntime.Runtime) *gateRuntime {
	return &gateRuntime{Runtime: r, started: make(chan struct{}), release: make(chan struct{}), canceled: make(chan struct{})}
}

func (g *gateRuntime) Create(ctx context.Context, spec vmruntime.Spec) (vmruntime.VM, error) {
	g.once.Do(func() { close(g.started) })
	select {
	case <-g.release:
		return g.Runtime.Create(ctx, spec)
	case <-ctx.Done():
		close(g.canceled)
		if g.holdAfterCancel != nil {
			<-g.holdAfterCancel
		}
		return nil, ctx.Err()
	}
}

func (g *gateRuntime) isCanceled() bool {
	select {
	case <-g.canceled:
		return true
	default:
		return false
	}
}

// startGated starts an agent with a gated runtime, waits for its first state
// report and sends a create command that blocks in the runtime.
func startGated(t *testing.T) (*harness, *gateRuntime, string, *testcp.Server) {
	t.Helper()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	var gate *gateRuntime
	h := startWith(t, cp, st, id, func(o *Options) {
		gate = newGateRuntime(o.Runtime)
		o.Runtime = gate
	})
	h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{Limits: limits}}})

	sandboxID, _ := uuidv7.NewString()
	cmd := createCommand(sandboxID)
	cmd.CommandId, _ = uuidv7.NewString()
	if !cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: cmd}}) {
		t.Fatal("no channel")
	}
	select {
	case <-gate.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the create did not reach the runtime")
	}
	return h, gate, sandboxID, cp
}

// startBlockedCreate extends startGated: it closes the agent channel and
// waits until the agent reconnected and reported the sandbox as creating.
func startBlockedCreate(t *testing.T) (*harness, *gateRuntime, string, *testcp.Server) {
	t.Helper()
	h, gate, sandboxID, cp := startGated(t)
	channels := cp.Channels()
	from := cp.Received()
	cp.Current().Close()
	deadline := time.Now().Add(10 * time.Second)
	for cp.Channels() == channels {
		if time.Now().After(deadline) {
			t.Fatal("agent did not reconnect")
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.wait(from, "state report listing the create", func(e *ownsandv1.AgentEnvelope) bool {
		for _, s := range e.GetStateReport().GetSandboxes() {
			if s.GetSandboxId() == sandboxID && s.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
				return true
			}
		}
		return false
	})
	return h, gate, sandboxID, cp
}

func reportsSandboxState(e *ownsandv1.AgentEnvelope, sandboxID string, match func(*ownsandv1.SandboxStateEntry) bool) bool {
	if u := e.GetSandboxUpdate().GetSandbox(); u != nil && u.GetSandboxId() == sandboxID && match(u) {
		return true
	}
	for _, s := range e.GetStateReport().GetSandboxes() {
		if s.GetSandboxId() == sandboxID && match(s) {
			return true
		}
	}
	return false
}

func TestCreateSurvivesAgentChannelLoss(t *testing.T) {
	h, gate, sandboxID, cp := startBlockedCreate(t)
	close(gate.release)

	deadline := time.Now().Add(10 * time.Second)
	for {
		if state, _ := h.agent.Sandboxes.State(sandboxID); state == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the sandbox did not reach RUNNING")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if gate.isCanceled() {
		t.Fatal("the channel loss canceled the create")
	}
	h.wait(0, "running report", func(e *ownsandv1.AgentEnvelope) bool {
		return reportsSandboxState(e, sandboxID, func(s *ownsandv1.SandboxStateEntry) bool {
			return s.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
		})
	})
	if env, _ := cp.WaitFor(300*time.Millisecond, 0, func(e *ownsandv1.AgentEnvelope) bool {
		return reportsSandboxState(e, sandboxID, func(s *ownsandv1.SandboxStateEntry) bool {
			return s.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_FAILED || s.GetEndReason() == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED
		})
	}); env != nil {
		t.Fatalf("the agent reported a failed create: %v", env)
	}
}

func TestReconnectReportsCreateBeforeRegistration(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	h := start(t, cp, st, id)
	h.wait(0, "initial state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })

	gate := createAdmissionGate{entered: make(chan struct{}), resume: make(chan struct{}), finished: make(chan struct{})}
	h.agent.Sandboxes.SetCreateGate(gate)
	resumeCreate := sync.OnceFunc(func() { close(gate.resume) })
	t.Cleanup(resumeCreate)
	sandboxID, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	commandID := h.sendCommand(createCommand(sandboxID))
	select {
	case <-gate.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("create did not reach its admission gate")
	}
	if entries := h.agent.Sandboxes.Entries(); len(entries) != 0 {
		t.Fatalf("registered sandboxes before admission = %v, want none", entries)
	}

	from := cp.Received()
	cp.Current().Close()
	env, _ := h.wait(from, "replacement state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	report := env.GetStateReport()
	if entries := report.GetSandboxes(); len(entries) != 1 ||
		entries[0].GetSandboxId() != sandboxID || entries[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_CREATING ||
		entries[0].GetRevision().GetEpoch() != report.GetStateEpoch() || entries[0].GetRevision().GetCounter() != 0 {
		t.Fatalf("replacement report = %v, want only the create receipt", report)
	}

	resumeCreate()
	result := cp.CommandResult(10*time.Second, commandID)
	entry := result.GetCreateSandbox().GetSandbox()
	if result.GetError() != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || entry.GetRevision().GetCounter() == 0 {
		t.Fatalf("create result = %v, want a saved RUNNING revision", result)
	}
}

func TestDeleteAfterChannelLossStillCancelsCreate(t *testing.T) {
	h, gate, sandboxID, cp := startBlockedCreate(t)
	res := h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSandbox{DeleteSandbox: &ownsandv1.DeleteSandboxCommand{SandboxId: sandboxID}}})
	if res.GetSandbox().GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("delete result %v", res)
	}
	select {
	case <-gate.canceled:
	case <-time.After(10 * time.Second):
		t.Fatal("the delete did not cancel the create")
	}
	if env, _ := cp.WaitFor(300*time.Millisecond, 0, func(e *ownsandv1.AgentEnvelope) bool {
		return reportsSandboxState(e, sandboxID, func(s *ownsandv1.SandboxStateEntry) bool {
			return s.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
		})
	}); env != nil {
		t.Fatalf("the agent reported the canceled sandbox as running: %v", env)
	}
}

func TestShutdownCancelsRunningCreate(t *testing.T) {
	h, gate, _, _ := startGated(t)
	h.stop()
	select {
	case <-gate.canceled:
	case <-time.After(10 * time.Second):
		t.Fatal("agent shutdown did not cancel the create")
	}
}

// TestShutdownWaitsForRunningCommandWorker pins that Run returns only after
// the worker of a create command ended: after the runtime reports the cancel,
// the worker still saves the failed create record, and the caller of Run may
// delete the state directory as soon as Run returns.
func TestShutdownWaitsForRunningCommandWorker(t *testing.T) {
	h, gate, _, _ := startGated(t)
	hold := make(chan struct{})
	var release sync.Once
	releaseWorker := func() { release.Do(func() { close(hold) }) }
	t.Cleanup(releaseWorker)
	gate.holdAfterCancel = hold
	h.stop()
	select {
	case <-gate.canceled:
	case <-time.After(10 * time.Second):
		t.Fatal("agent shutdown did not cancel the create")
	}
	select {
	case err := <-h.errc:
		t.Fatalf("Run returned %v while the create worker was still running", err)
	case <-time.After(200 * time.Millisecond):
	}
	releaseWorker()
	select {
	case <-h.errc:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after the create worker ended")
	}
}

// recordingHandler keeps every log record, with the attributes of
// Logger.With, for assertions.
type recordingHandler struct {
	mu      *sync.Mutex
	records *[]slog.Record
	attrs   []slog.Attr
}

func newRecordingHandler() *recordingHandler {
	return &recordingHandler{mu: &sync.Mutex{}, records: &[]slog.Record{}}
}

func (h *recordingHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *recordingHandler) Handle(_ context.Context, r slog.Record) error {
	r = r.Clone()
	r.AddAttrs(h.attrs...)
	h.mu.Lock()
	*h.records = append(*h.records, r)
	h.mu.Unlock()
	return nil
}
func (h *recordingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &recordingHandler{mu: h.mu, records: h.records, attrs: append(append([]slog.Attr{}, h.attrs...), attrs...)}
}
func (h *recordingHandler) WithGroup(string) slog.Handler { return h }

func TestCommandResultWithoutChannelIsLogged(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	rec := newRecordingHandler()
	rt, err := processrt.New(guestBinary, quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	client, _ := cpclient.New(cp.URL, nil)
	a, err := New(context.Background(), Options{
		Store: st, Identity: id, Control: client, Runtime: rt, Logger: slog.New(rec),
		Update: update.Options{Platform: "linux-amd64", Running: "1.0.0", Installer: update.ExecutableInstaller{Path: filepath.Join(t.TempDir(), "exe")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.shutdown)

	commandID, _ := uuidv7.NewString()
	snapshotID, _ := uuidv7.NewString()
	ctx := context.Background()
	a.handleCommand(ctx, ctx, &ownsandv1.AgentCommand{CommandId: commandID, Command: &ownsandv1.AgentCommand_DeleteSnapshot{DeleteSnapshot: &ownsandv1.DeleteSnapshotCommand{SnapshotId: snapshotID}}}, 0)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	var found int
	for _, r := range *rec.records {
		if r.Message != "command result not sent" {
			continue
		}
		found++
		attrs := map[string]string{}
		r.Attrs(func(a slog.Attr) bool { attrs[a.Key] = a.Value.String(); return true })
		if r.Level != slog.LevelWarn || attrs["command_id"] != commandID || attrs["command"] != "delete_snapshot" {
			t.Fatalf("record %v attrs %v", r, attrs)
		}
	}
	if found != 1 {
		t.Fatalf("got %d records, want 1", found)
	}
}

type countingSnapshotRuntime struct {
	vmruntime.Runtime
	captures atomic.Int32
}

func (r *countingSnapshotRuntime) Snapshot(ctx context.Context, vm vmruntime.VM, dir string) (vmruntime.SnapshotInfo, error) {
	r.captures.Add(1)
	return r.Runtime.Snapshot(ctx, vm, dir)
}

func TestSnapshotCanceledBeforeCapture(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	rt := &countingSnapshotRuntime{}
	h := startWith(t, cp, st, id, func(o *Options) {
		rt.Runtime = o.Runtime
		o.Runtime = rt
	})
	h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{Limits: limits}}})
	sandboxID, err := uuidv7.NewString()
	if err != nil {
		t.Fatalf("generate sandbox ID: %v", err)
	}
	if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
		t.Fatalf("create %v", res)
	}
	snapID, _ := uuidv7.NewString()
	dir, err := st.SnapshotDir(snapID)
	if err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(dir, "partial")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sentinel, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	create := &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}
	cmd := &ownsandv1.AgentCommand{CommandId: snapID, Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: create}}
	chanCtx, cancel := context.WithCancel(context.Background())
	cancel()
	h.agent.handleCommand(chanCtx, context.Background(), cmd, 0)
	if res := h.result(snapID); res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || res.GetCreateSnapshot() != nil {
		t.Fatalf("canceled capture = %v, want ABORTED and no snapshot", res)
	}
	if got := rt.captures.Load(); got != 0 {
		t.Fatalf("runtime captures = %d, want 0", got)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("canceled capture touched an existing directory: %v", err)
	}
	if h.agent.Sandboxes.HasSnapshot(snapID) {
		t.Fatal("canceled capture is known to the manager")
	}
	res := h.command(cmd)
	ready := res.GetCreateSnapshot().GetSnapshot()
	if res.GetError() != nil || ready.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("live capture = %v, want a ready snapshot", res)
	}
	if entry, err := h.agent.Sandboxes.CreateSnapshot(chanCtx, create); err != nil || !proto.Equal(ready, entry) {
		t.Fatalf("canceled retry = %v, %v, want the published snapshot", entry, err)
	}
	if got := rt.captures.Load(); got != 1 {
		t.Fatalf("runtime captures after the retry = %d, want 1", got)
	}
}

func TestSnapshotRemovalFencesCapturesAfterLookup(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	rt := &countingSnapshotRuntime{}
	h := startWith(t, cp, st, id, func(o *Options) {
		rt.Runtime = o.Runtime
		o.Runtime = rt
	})
	h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	sandboxID, _ := uuidv7.NewString()
	if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
		t.Fatalf("create sandbox: %v", res)
	}

	lookedUp := make(chan struct{}, 2)
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	h.agent.Sandboxes.SetSnapshotLookupHookForTest(func(string) {
		lookedUp <- struct{}{}
		<-resume
	})
	startCapture := func(ctx context.Context) <-chan error {
		snapID, _ := uuidv7.NewString()
		done := make(chan error, 1)
		go func() {
			entry, err := h.agent.Sandboxes.CreateSnapshot(ctx, &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID})
			if entry != nil {
				err = fmt.Errorf("unexpected snapshot entry: %v (error %v)", entry, err)
			}
			done <- err
		}()
		waitClosed(t, lookedUp, "source sandbox lookup")
		return done
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	canceled := startCapture(ctx)
	live := startCapture(t.Context())
	cancel()
	h.requestDeviceRemoval(false)
	h.requireRunResult(ErrRemoved)
	requireEmptyStateDir(t, st)
	release()
	check := func(done <-chan error, want ownsandv1.ErrorCode) {
		t.Helper()
		select {
		case err := <-done:
			var ce *sandboxes.CommandError
			if !errors.As(err, &ce) || ce.Code != want {
				t.Errorf("capture after removal = %v, want %s", err, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("capture did not return after removal")
		}
	}
	check(canceled, ownsandv1.ErrorCode_ERROR_CODE_ABORTED)
	check(live, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION)
	if got := rt.captures.Load(); got != 0 {
		t.Errorf("runtime captures after removal = %d, want 0", got)
	}
	requireEmptyStateDir(t, st)
}

// snapshotCtxRuntime records the context error that Snapshot sees.
type snapshotCtxRuntime struct {
	vmruntime.Runtime
	cancel context.CancelFunc
	ctxErr chan error
}

func (r *snapshotCtxRuntime) Snapshot(ctx context.Context, vm vmruntime.VM, dir string) (vmruntime.SnapshotInfo, error) {
	r.cancel()
	r.ctxErr <- ctx.Err()
	return r.Runtime.Snapshot(context.WithoutCancel(ctx), vm, dir)
}

// TestSnapshotCaptureEndsWithItsChannel checks that a snapshot already in
// progress stays bound to the channel context: a pending capture is not in the state report,
// so the control plane fails it after a reconnect, and nothing reports a late
// completion. Remove this test together with that limit.
func TestSnapshotCaptureEndsWithItsChannel(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	chanCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rt := &snapshotCtxRuntime{cancel: cancel, ctxErr: make(chan error, 1)}
	h := startWith(t, cp, st, id, func(o *Options) {
		rt.Runtime = o.Runtime
		o.Runtime = rt
	})
	h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{Limits: limits}}})
	sandboxID, err := uuidv7.NewString()
	if err != nil {
		t.Fatalf("generate sandbox ID: %v", err)
	}
	if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
		t.Fatalf("create %v", res)
	}
	snapID, err := uuidv7.NewString()
	if err != nil {
		t.Fatalf("generate snapshot ID: %v", err)
	}
	h.agent.handleCommand(chanCtx, context.Background(), &ownsandv1.AgentCommand{CommandId: snapID, Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}}}, 0)
	select {
	case err := <-rt.ctxErr:
		if err != context.Canceled {
			t.Fatalf("snapshot runtime context error = %v, want %v", err, context.Canceled)
		}
	default:
		t.Fatal("snapshot command returned without calling the runtime's Snapshot method")
	}
	// The runtime completed the capture although its channel ended. The
	// snapshot must not become known or ready.
	if h.agent.Sandboxes.HasSnapshot(snapID) {
		t.Fatal("snapshot captured after its channel ended is known to the manager")
	}
	for _, s := range h.agent.Sandboxes.StateReport(2, nil).GetSnapshots() {
		t.Fatalf("state report holds the snapshot %v after its channel ended", s)
	}
}

// processSnapshotCopy waits for channel cancellation after the file copy
// has written its first chunk.
type processSnapshotCopy struct {
	context.Context
	path    string
	started chan struct{}
}

func (c *processSnapshotCopy) Err() error {
	if err := c.Context.Err(); err != nil {
		return err
	}
	if st, err := os.Stat(c.path); err == nil && st.Size() > 0 {
		close(c.started)
		<-c.Done()
	}
	return c.Context.Err()
}

type processSnapshotGate struct {
	vmruntime.Runtime
	contentDir string
	started    chan struct{}
	copied     chan error
	release    chan struct{}
}

func (r *processSnapshotGate) Snapshot(ctx context.Context, vm vmruntime.VM, dir string) (vmruntime.SnapshotInfo, error) {
	if dir != r.contentDir {
		return r.Runtime.Snapshot(ctx, vm, dir)
	}
	copyCtx := &processSnapshotCopy{Context: ctx, path: filepath.Join(dir, "disk", "note"), started: r.started}
	info, err := r.Runtime.Snapshot(copyCtx, vm, dir)
	r.copied <- err
	<-r.release
	return info, err
}

func TestProcessSnapshotCopyCanceledByChannelClose(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	snapID, _ := uuidv7.NewString()
	snapDir, err := st.SnapshotDir(snapID)
	if err != nil {
		t.Fatal(err)
	}
	gate := &processSnapshotGate{
		contentDir: filepath.Join(snapDir, "content"),
		started:    make(chan struct{}),
		copied:     make(chan error, 1),
		release:    make(chan struct{}),
	}
	h := startWith(t, cp, st, id, func(o *Options) {
		gate.Runtime = o.Runtime
		o.Runtime = gate
	})
	release := sync.OnceFunc(func() { close(gate.release) })
	defer release()
	isStateReport := func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil }
	h.wait(0, "initial state report", isStateReport)
	sandboxID, _ := uuidv7.NewString()
	if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
		t.Fatalf("create: %v", res)
	}
	data := bytes.Repeat([]byte("snapshot data\n"), 1<<17)
	if err := os.WriteFile(st.Path(store.VMsDir, sandboxID, "root", "note"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	snapshotCommand := func(id string) *ownsandv1.AgentCommand {
		return &ownsandv1.AgentCommand{
			CommandId: id,
			Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{
				SandboxId: sandboxID, SnapshotId: id,
			}},
		}
	}
	channel := cp.Current()
	if !cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: snapshotCommand(snapID)}}) {
		t.Fatal("no channel for the snapshot command")
	}
	select {
	case <-gate.started:
	case err := <-gate.copied:
		t.Fatalf("capture completed without a cancellation checkpoint during the copy: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the snapshot did not start copying the disk")
	}
	from := cp.Received()
	channel.Close()
	select {
	case err := <-gate.copied:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("process snapshot: %v, want context cancellation", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("closing the channel did not interrupt the disk copy")
	}
	path := filepath.Join(gate.contentDir, "disk", "note")
	partial, err := os.Stat(path)
	if err != nil || partial.Size() == 0 || partial.Size() >= int64(len(data)) {
		t.Fatalf("expected a partial disk copy at cancellation, got %v, %v", partial, err)
	}
	reconnected, _ := h.wait(from, "state report after reconnect", isStateReport)
	if snapshots := reconnected.GetStateReport().GetSnapshots(); len(snapshots) != 0 {
		t.Fatalf("reconnect reported the in-flight snapshot: %v", snapshots)
	}
	release()
	if res := cp.CommandResult(10*time.Second, snapID); res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || res.GetCreateSnapshot() != nil {
		t.Fatalf("canceled capture result: %v", res)
	}
	if h.agent.Sandboxes.HasSnapshot(snapID) {
		t.Fatal("canceled capture is known to the manager")
	}
	if _, err := os.Lstat(snapDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("canceled capture directory: %v, want it removed", err)
	}

	readyID, _ := uuidv7.NewString()
	res := h.command(snapshotCommand(readyID))
	if res.GetError() != nil || res.GetCreateSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("uncanceled capture result: %v", res)
	}
	from = cp.Received()
	cp.Current().Close()
	report, _ := h.wait(from, "state report with the ready snapshot", isStateReport)
	snapshots := report.GetStateReport().GetSnapshots()
	if len(snapshots) != 1 || snapshots[0].GetSnapshotId() != readyID {
		t.Fatalf("reported snapshots: %v, want only %s", snapshots, readyID)
	}
	readyContent, unlock, ok := h.agent.Sandboxes.AcquireSnapshot(readyID)
	if !ok {
		t.Fatal("could not acquire the ready snapshot")
	}
	defer unlock()
	if got, err := os.ReadFile(filepath.Join(readyContent, "disk", "note")); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("ready snapshot file: %d bytes, %v", len(got), err)
	}
}

func TestSnapshotCanceledAfterStagingWithFailedCleanup(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	h := start(t, cp, st, id)
	isReport := func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil }
	h.wait(0, "initial state report", isReport)

	sandboxID, _ := uuidv7.NewString()
	if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
		t.Fatalf("create sandbox: %v", res)
	}
	const note = "snapshot content"
	if err := os.WriteFile(st.Path(store.VMsDir, sandboxID, "root", "note"), []byte(note), 0o600); err != nil {
		t.Fatal(err)
	}
	create := func(id string) *ownsandv1.AgentCommand {
		return &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{
			CreateSnapshot: &ownsandv1.CreateSnapshotCommand{SnapshotId: id, SandboxId: sandboxID},
		}}
	}
	readyID, _ := uuidv7.NewString()
	if res := h.command(create(readyID)); res.GetError() != nil || res.GetCreateSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("uncanceled capture: %v, want READY", res)
	}

	canceledID, _ := uuidv7.NewString()
	dir, err := st.SnapshotDir(canceledID)
	if err != nil {
		t.Fatal(err)
	}
	staged, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	h.agent.Sandboxes.SetSnapshotPublishHookForTest(func(id string) {
		if id == canceledID {
			close(staged)
			<-resume
		}
	})
	var removals atomic.Int32
	h.agent.Sandboxes.SetSnapshotRemovalHookForTest(func(id string) error {
		if id == canceledID && removals.Add(1) == 1 {
			return errors.New("injected cancellation cleanup failure")
		}
		return nil
	})

	channel := cp.Current()
	commandID := h.sendCommand(create(canceledID))
	select {
	case <-staged:
	case <-time.After(10 * time.Second):
		t.Fatal("capture did not stage its record")
	}
	from := cp.Received()
	channel.Close()
	reconnected, _ := h.wait(from, "state report after reconnect", isReport)
	checkReport := func(report *ownsandv1.StateReport, cleanupPending bool) {
		t.Helper()
		snapshots := report.GetSnapshots()
		wantCount := 1
		if cleanupPending {
			wantCount++
		}
		if len(snapshots) != wantCount {
			t.Fatalf("reported snapshots: %v, want %d snapshots", snapshots, wantCount)
		}
		states := make(map[string]ownsandv1.SnapshotState, len(snapshots))
		for _, snapshot := range snapshots {
			states[snapshot.GetSnapshotId()] = snapshot.GetState()
		}
		if states[readyID] != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
			t.Fatalf("uncanceled snapshot state = %s, want READY", states[readyID])
		}
		if cleanupPending && states[canceledID] != ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED {
			t.Fatalf("canceled snapshot state = %s, want FAILED", states[canceledID])
		}
		if !cleanupPending {
			if _, ok := states[canceledID]; ok {
				t.Fatalf("canceled snapshot remains after restart: %v", snapshots)
			}
		}
	}
	checkReport(reconnected.GetStateReport(), false)
	// The replacement channel is open and the capture context has ended.
	release()
	if res := h.result(commandID); res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || res.GetCreateSnapshot() != nil {
		t.Fatalf("canceled capture: %v, want ABORTED and no snapshot", res)
	}
	if attempts := removals.Load(); attempts != 1 {
		t.Fatalf("cancellation cleanup attempts = %d, want 1", attempts)
	}
	if _, err := os.Stat(filepath.Join(dir, "record.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("canonical record after cancellation: %v, want absent", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".record.pending")); err != nil {
		t.Fatalf("staged record after failed cleanup: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "content", "disk", "note")); err != nil || string(got) != note {
		t.Fatalf("capture content after failed cleanup: %q, %v", got, err)
	}
	checkUnavailable := func(h *harness) {
		t.Helper()
		if _, release, ok := h.agent.Sandboxes.AcquireSnapshot(canceledID); ok {
			release()
			t.Fatal("canceled snapshot was acquirable")
		}
	}
	checkReport(h.agent.Sandboxes.StateReport(0, nil), true)
	checkUnavailable(h)

	h.stop()
	select {
	case err := <-h.errc:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("stop agent: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("agent did not stop")
	}
	from = cp.Received()
	restarted := start(t, cp, st, id)
	report, _ := restarted.wait(from, "first state report after restart", isReport)
	checkReport(report.GetStateReport(), false)
	checkUnavailable(restarted)
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("canceled capture directory after restart: %v, want absent", err)
	}
	content, unlock, ok := restarted.agent.Sandboxes.AcquireSnapshot(readyID)
	if !ok {
		t.Fatal("uncanceled snapshot was unavailable after restart")
	}
	defer unlock()
	if got, err := os.ReadFile(filepath.Join(content, "disk", "note")); err != nil || string(got) != note {
		t.Fatalf("uncanceled capture content after restart: %q, %v", got, err)
	}
}

// retainedCreateRuntime models a runtime whose create failed and whose stop
// of the failed create failed too: Create starts a real VM through the
// wrapped runtime and then fails without stopping it, and the first
// failDeletes Delete calls fail before the wrapped Delete stops the VM and
// removes its files.
type retainedCreateRuntime struct {
	vmruntime.Runtime
	mu          sync.Mutex
	failDeletes int
	deleteCalls int
	firstDelete func()
	thirdDelete func()
}

func (r *retainedCreateRuntime) Create(ctx context.Context, spec vmruntime.Spec) (vmruntime.VM, error) {
	if _, err := r.Runtime.Create(ctx, spec); err != nil {
		return nil, err
	}
	return nil, errors.New("injected create failure after the VM started")
}

func (r *retainedCreateRuntime) Delete(ctx context.Context, id string) error {
	r.mu.Lock()
	r.deleteCalls++
	attempt := r.deleteCalls
	r.mu.Unlock()
	if attempt == 1 && r.firstDelete != nil {
		r.firstDelete()
	}
	if attempt <= r.failDeletes {
		return errors.New("injected stop failure")
	}
	if attempt == 3 && r.thirdDelete != nil {
		r.thirdDelete()
	}
	return r.Runtime.Delete(ctx, id)
}

func (r *retainedCreateRuntime) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.deleteCalls
}

func TestRemovalRetriesRetainedFailedCreate(t *testing.T) {
	testRemovalRetriesRetainedFailedCreate(t, func(_ *store.Store, o *Options) vmruntime.Runtime {
		return o.Runtime
	}, nil)
}

func testRemovalRetriesRetainedFailedCreate(t *testing.T, runtimeForStore func(*store.Store, *Options) vmruntime.Runtime, configureCreate func(*ownsandv1.CreateSandboxCommand)) {
	t.Helper()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	confirm := confirmRemovalGate{entered: make(chan struct{}), resume: make(chan struct{})}
	var rt *retainedCreateRuntime
	a := newAgent(t, cp, st, id, func(o *Options) {
		rt = &retainedCreateRuntime{Runtime: runtimeForStore(st, o), failDeletes: 1}
		o.Runtime = rt
		confirm.AgentServiceClient = o.Control.Agent
		o.Control.Agent = &confirm
	})
	t.Cleanup(a.shutdown)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	sandboxID, _ := uuidv7.NewString()
	cmd := createCommand(sandboxID).GetCreateSandbox()
	if configureCreate != nil {
		configureCreate(cmd)
	}
	a.Sandboxes.SetLimits(limits)
	entry, err := a.Sandboxes.Create(ctx, cmd)
	if err == nil || entry.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("create result %v, %v, want a failed create", entry, err)
	}
	a.Sandboxes.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: sandboxID, Revision: entry.GetRevision()})
	if _, ok := a.Sandboxes.State(sandboxID); ok {
		t.Fatal("terminal acknowledgement kept the sandbox record")
	}

	vmDir := st.Path(store.VMsDir, sandboxID)
	localImage := st.Path(store.ImagesDir, "keep-until-wipe")
	if err := os.WriteFile(localImage, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cp.MarkRemoved(id.DeviceID)
	remove := func() <-chan error {
		done := make(chan error, 1)
		go func() {
			defer close(done)
			done <- a.removeDevice(ctx)
		}()
		t.Cleanup(func() { <-done })
		return done
	}
	select {
	case err := <-remove():
		if err == nil || errors.Is(err, ErrRemoved) || rt.calls() != 1 {
			t.Fatalf("first removal = %v, Delete calls = %d, want an injected stop failure", err, rt.calls())
		}
	case <-confirm.entered:
		t.Fatal("removal attempted confirmation with the retained VM still running")
	case <-ctx.Done():
		t.Fatal("first removal did not return")
	}
	if state := loadAgentState(t, st, "state after the failed stop"); !state.Removal.NoticeReceived || state.Removal.CleanupDone {
		t.Fatalf("state after the failed stop: %+v", state.Removal)
	}
	if running, err := rt.Running(ctx); err != nil || len(running) != 1 || running[0] != sandboxID {
		t.Fatalf("VMs after the failed stop = %v, %v, want the retained VM", running, err)
	}
	for _, path := range []string{vmDir, localImage} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("local data after the failed stop: %v", err)
		}
	}
	t.Log("Failed deletion left the acknowledged VM running and preserved local data. Removal did not attempt confirmation.")

	retried := remove()
	select {
	case <-confirm.entered:
	case err := <-retried:
		t.Fatalf("removal retry failed before confirmation: %v", err)
	case <-ctx.Done():
		t.Fatal("removal retry did not reach confirmation")
	}
	if state := loadAgentState(t, st, "state at confirmation"); !state.Removal.CleanupDone {
		t.Fatalf("state at confirmation: %+v", state.Removal)
	}
	if running, err := rt.Running(ctx); err != nil || len(running) != 0 || rt.calls() != 2 {
		t.Fatalf("VMs at confirmation = %v, %v, Delete calls = %d", running, err, rt.calls())
	}
	for _, path := range []string{vmDir, localImage} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stat at confirmation: %v, want %s absent", err, path)
		}
	}
	close(confirm.resume)
	select {
	case err := <-retried:
		if !errors.Is(err, ErrRemoved) {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("removal retry did not finish")
	}
	if cp.Confirms() != 1 {
		t.Fatalf("removal confirmations = %d, want 1", cp.Confirms())
	}
	requireEmptyStateDir(t, st)
	t.Log("The retry stopped the retained VM and wiped local data before the control plane accepted confirmation.")
}

// TestFailedCreateRetainedVMIsStoppedByRunningAgent checks that a running
// agent stops the VM that a failed create kept after a failed stop, without
// a restart: the VM and its directory stay while the stop fails, and the
// retry that succeeds stops the VM and removes the directory.
func TestFailedCreateRetainedVMIsStoppedByRunningAgent(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	thirdDeleteEntered := make(chan struct{})
	resumeDelete := make(chan struct{})
	var rt *retainedCreateRuntime
	h := startWith(t, cp, st, id, func(o *Options) {
		rt = &retainedCreateRuntime{
			Runtime:     o.Runtime,
			failDeletes: 2,
			thirdDelete: func() {
				close(thirdDeleteEntered)
				<-resumeDelete
			},
		}
		o.Runtime = rt
	})
	release := sync.OnceFunc(func() { close(resumeDelete) })
	// Release the blocked Delete before the harness waits for the agent to exit.
	t.Cleanup(release)

	h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{Limits: limits}}})
	sandboxID, _ := uuidv7.NewString()
	res := h.command(createCommand(sandboxID))
	if res.GetError() == nil {
		t.Fatalf("create result %v, want a failure", res)
	}
	waitClosed(t, thirdDeleteEntered, "the agent to enter the third Delete")
	vmDir := st.Path(store.VMsDir, sandboxID)
	running, err := rt.Runtime.Running(context.Background())
	if err != nil || len(running) != 1 || running[0] != sandboxID {
		t.Fatalf("VMs before the third Delete proceeds = %v, %v, want [%s]", running, err, sandboxID)
	}
	info, err := os.Stat(vmDir)
	if err != nil {
		t.Fatalf("stat retained VM directory: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("retained VM path %q is not a directory", vmDir)
	}
	release()

	deadline := time.Now().Add(20 * time.Second)
	for {
		running, err = rt.Runtime.Running(context.Background())
		_, statErr := os.Stat(vmDir)
		if err == nil && len(running) == 0 && os.IsNotExist(statErr) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("retained VM not released after the successful stop: running %v, dir stat %v", running, statErr)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := rt.calls(); got != 3 {
		t.Fatalf("Delete calls after cleanup = %d, want 3", got)
	}
	time.Sleep(2500 * time.Millisecond)
	if got := rt.calls(); got != 3 {
		t.Fatalf("the agent kept stopping after success: %d Delete calls, want 3", got)
	}
}

// TestSnapshotImportFailureClassifiesLocalErrors checks that a local
// filesystem failure of an import is not reported as DATA_LOSS and that its
// message does not leak the error text.
func TestSnapshotImportFailureClassifiesLocalErrors(t *testing.T) {
	t.Parallel()
	signed := "https://bucket.example/snap/1?X-Amz-Signature=secret"
	cases := []struct {
		name string
		err  error
		want ownsandv1.ErrorCode
	}{
		{"out of space", fmt.Errorf("download part 1: %w", &snapxfer.LocalError{Err: &os.PathError{Op: "write", Path: "/tmp/a.tar", Err: syscall.ENOSPC}}), ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED},
		{"quota", &snapxfer.LocalError{Err: syscall.EDQUOT}, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED},
		{"other local", &snapxfer.LocalError{Err: &os.PathError{Op: "open", Path: "/tmp/a.tar", Err: syscall.EACCES}}, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{"hash mismatch", errors.New("download part 1: part 1 does not match its size and SHA-256"), ownsandv1.ErrorCode_ERROR_CODE_DATA_LOSS},
		{"http status", errors.New("download returned HTTP 403 for " + signed), ownsandv1.ErrorCode_ERROR_CODE_DATA_LOSS},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := snapshotImportFailure(tc.err)
			if got.Code != tc.want {
				t.Fatalf("code %v, want %v", got.Code, tc.want)
			}
			if tc.want != ownsandv1.ErrorCode_ERROR_CODE_DATA_LOSS && strings.Contains(got.Message, "hash check") {
				t.Fatalf("local failure message %q mentions the hash check", got.Message)
			}
			if strings.Contains(got.Message, "secret") || strings.Contains(got.Message, "/tmp") {
				t.Fatalf("message %q leaks error text", got.Message)
			}
		})
	}
}
