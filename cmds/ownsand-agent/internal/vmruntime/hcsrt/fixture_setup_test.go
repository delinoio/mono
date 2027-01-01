// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/hcsrt"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const (
	// envStateDir names a diagnostic parent directory for the opt-in Hyper-V
	// fixtures. Each fixture invocation creates its own state directory under
	// it and hard-links its VM console logs into <parent>/console-logs.
	envStateDir = "OWNSAND_HV_TEST_STATE_DIR"
	// consoleLogPoll is the pause between two looks at the console logs.
	consoleLogPoll = 100 * time.Millisecond
)

// createCommand builds a Linux create command for the fixture tests.
func createCommand(snapshotID string, memMiB, diskGiB int64, network ownsandv1.NetworkMode) *ownsandv1.CreateSandboxCommand {
	id, _ := uuidv7.NewString()
	now := time.Now()
	cmd := &ownsandv1.CreateSandboxCommand{
		SandboxId:            id,
		Source:               &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX},
		Resources:            &ownsandv1.Resources{VcpuCount: 2, MemoryMib: memMiB, DiskGib: diskGiB},
		NetworkMode:          network,
		GuestOs:              ownsandv1.GuestOs_GUEST_OS_LINUX,
		IdleTtl:              durationpb.New(time.Hour),
		MaxTtl:               durationpb.New(time.Hour),
		CreateTime:           timestamppb.New(now),
		MaxDeadline:          timestamppb.New(now.Add(time.Hour)),
		Limits:               &ownsandv1.DeviceLimits{VcpuCount: 8, MemoryMib: 8192, DiskGib: 16, VcpuOvercommitPercent: 100},
		MemoryRestoreAllowed: true,
	}
	if snapshotID != "" {
		cmd.Source = &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: snapshotID}
	}
	return cmd
}

// fixtureOwner returns a fresh HCS owner for one opt-in Hyper-V fixture
// invocation. The owner separates the invocation from the regular agent and
// from every other fixture invocation on the same host.
func fixtureOwner(t *testing.T) string {
	t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return hcsrt.Owner + "-fixture-" + id
}

// fixtureStateDir returns the state directory of one fixture invocation and,
// when OWNSAND_HV_TEST_STATE_DIR is set, the directory for kept console logs.
// The configured directory is a parent: each invocation gets its own state
// directory under it, so two invocations never share sandbox records or VM
// directories even when they use the same configured parent.
func fixtureStateDir(t *testing.T, owner string) (stateDir, logDir string) {
	t.Helper()
	parent := os.Getenv(envStateDir)
	if parent == "" {
		return t.TempDir(), ""
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	stateDir = filepath.Join(parent, owner)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return stateDir, filepath.Join(parent, consoleLogsDir)
}

// consoleTail returns the last 4096 bytes of a console log, for diagnostics.
func consoleTail(b []byte) []byte {
	return b[max(len(b)-4096, 0):]
}

// logFailedVMConsoles logs the end of each VM console after a test failure.
func logFailedVMConsoles(t *testing.T, vmsDir string) {
	if !t.Failed() {
		return
	}
	logs, _ := filepath.Glob(filepath.Join(vmsDir, "*", "console.log"))
	for _, p := range logs {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		t.Logf("%s:\n%s", p, consoleTail(b))
	}
}

// fixtureRuntimeFactory creates the runtime of a fixture invocation.
type fixtureRuntimeFactory func(hcsrt.Options) (vmruntime.Runtime, error)

// fixtureSetup configures the shared startup of the opt-in Hyper-V fixtures.
type fixtureSetup struct {
	// runtimeOptions holds the base image paths. startFixture sets VMsDir,
	// Owner and Logger on a copy.
	runtimeOptions hcsrt.Options
	// newRuntime creates the runtime. nil selects hcsrt.New.
	newRuntime fixtureRuntimeFactory
	// openStore opens the fixture state directory. nil selects store.Open.
	openStore func(string) (*store.Store, error)
	// prepareStore runs after the store opens and before startup
	// reconciliation, so a test can seed persisted records.
	prepareStore func(*testing.T, *store.Store)
	// checkCapabilities fails the test when the fixture-specific facts of the
	// capability report are missing.
	checkCapabilities func(*testing.T, vmruntime.Capabilities)
}

// fixtureEnv is the running state of one opt-in Hyper-V fixture invocation.
type fixtureEnv struct {
	st       *store.Store
	stateDir string
	vmsDir   string
	owner    string
	rt       vmruntime.Runtime
	m        *sandboxes.Manager
	d        *ops.Dispatcher
}

// startFixture starts the sandbox manager and dispatcher of an opt-in
// Hyper-V fixture with its own HCS owner and state directory.
func startFixture(t *testing.T, setup fixtureSetup) *fixtureEnv {
	t.Helper()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	if os.Getenv("OWNSAND_TEST_VERBOSE") != "" {
		logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	owner := fixtureOwner(t)
	stateDir, logDir := fixtureStateDir(t, owner)
	openStore := setup.openStore
	if openStore == nil {
		openStore = store.Open
	}
	st, err := openStore(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	vmsDir := st.Path(store.VMsDir)
	if logDir != "" {
		keepConsoleLogs(t, vmsDir, logDir)
	}
	if setup.prepareStore != nil {
		setup.prepareStore(t, st)
	}
	opts := setup.runtimeOptions
	opts.VMsDir, opts.Owner, opts.Logger = vmsDir, owner, logger
	newRuntime := setup.newRuntime
	if newRuntime == nil {
		newRuntime = hcsrt.New
	}
	rt, err := newRuntime(opts)
	if err != nil {
		t.Fatal(err)
	}
	closeRuntimeAtCleanup(t, rt)
	t.Cleanup(func() { logFailedVMConsoles(t, vmsDir) })
	caps := rt.Capabilities(context.Background())
	for _, c := range caps.Checks {
		t.Logf("check %s passed=%v: %s", c.GetCheckId(), c.GetPassed(), c.GetDetail())
	}
	if setup.checkCapabilities != nil {
		setup.checkCapabilities(t, caps)
	}
	m, err := sandboxes.New(context.Background(), sandboxes.Options{Store: st, Runtime: rt, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	d, err := ops.New(m, st, ops.Options{Logger: logger})
	// A persistence failure can return both a dispatcher and an error.
	if d != nil {
		t.Cleanup(d.Close)
	}
	if err != nil {
		t.Fatal(err)
	}
	m.SetExecTracker(d)
	return &fixtureEnv{st: st, stateDir: stateDir, vmsDir: vmsDir, owner: owner, rt: rt, m: m, d: d}
}

// startLinuxHyperVFixture starts the fixture of TestHyperVIntegration and
// TestHyperVLinuxBaseDiskSizing.
func startLinuxHyperVFixture(t *testing.T, kernel, rootfs string, setup fixtureSetup) *fixtureEnv {
	t.Helper()
	setup.runtimeOptions = hcsrt.Options{Kernel: kernel, Rootfs: rootfs}
	setup.checkCapabilities = func(t *testing.T, caps vmruntime.Capabilities) {
		if len(caps.BaseImages) != 1 || caps.BaseImages[0] != ownsandv1.BaseImage_BASE_IMAGE_LINUX || len(caps.GuestOSes) != 2 {
			t.Fatalf("capabilities %+v", caps.Checks)
		}
	}
	return startFixture(t, setup)
}

// startWindowsHyperVFixture starts the fixture of TestHyperVWindowsIntegration.
func startWindowsHyperVFixture(t *testing.T, imageDir string, setup fixtureSetup) *fixtureEnv {
	t.Helper()
	setup.runtimeOptions = hcsrt.Options{WindowsImage: imageDir}
	setup.checkCapabilities = func(t *testing.T, caps vmruntime.Capabilities) {
		windowsCheck := false
		for _, c := range caps.Checks {
			if c.GetCheckId() == "windows-base-image" && c.GetPassed() {
				windowsCheck = true
			}
		}
		if !windowsCheck || len(caps.BaseImages) != 1 || caps.BaseImages[0] != ownsandv1.BaseImage_BASE_IMAGE_WINDOWS {
			t.Fatalf("capabilities %v %v", caps.BaseImages, caps.Checks)
		}
	}
	return startFixture(t, setup)
}
