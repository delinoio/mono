// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/hcsrt"
	"github.com/delinoio/mono/go/uuidv7"
)

// fixtureOwnerPrefix starts the HCS owner of an opt-in Hyper-V fixture. Each
// fixture invocation appends a fresh UUID so its compute systems stay outside
// the inventory of the device agent and of other fixtures on the same host.
const fixtureOwnerPrefix = "ownsand-agent-fixture-"

// fixtureScope is the isolated identity of one opt-in Hyper-V fixture
// invocation: its HCS owner and its state directory.
type fixtureScope struct {
	Owner    string
	StateDir string
}

// newFixtureScope returns a scope with a fresh owner and state directory. A
// set OWNSAND_HV_TEST_STATE_DIR is a parent directory: each invocation gets
// its own state directory below it, so two fixtures never share records and
// an earlier invocation's VMs stay outside the new owner's inventory.
func newFixtureScope(t *testing.T) fixtureScope {
	t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	scope := fixtureScope{Owner: fixtureOwnerPrefix + id}
	if parent := os.Getenv(envStateDir); parent != "" {
		scope.StateDir = filepath.Join(parent, id)
		if err := os.MkdirAll(scope.StateDir, 0o700); err != nil {
			t.Fatalf("create fixture state directory: %v", err)
		}
	} else {
		scope.StateDir = t.TempDir()
	}
	return scope
}

// requireTrustedStateDir skips a fixture test whose temporary state directory
// the Windows store rejects because the test process is not an elevated
// administrator.
func requireTrustedStateDir(t *testing.T) {
	t.Helper()
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	member, err := windows.Token(0).IsMember(admins)
	if err != nil {
		t.Fatalf("check the Administrators membership: %v", err)
	}
	if !member {
		t.Skip("the Windows state store needs an elevated test account")
	}
}

// fixtureLogger returns the logger of an opt-in Hyper-V fixture.
func fixtureLogger() *slog.Logger {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	if os.Getenv("OWNSAND_TEST_VERBOSE") != "" {
		logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return logger
}

// fixtureSetupOptions configure newFixtureSetup.
type fixtureSetupOptions struct {
	Logger *slog.Logger
	// Runtime carries the image options of the fixture; newFixtureSetup sets
	// VMsDir, Owner and Logger.
	Runtime hcsrt.Options
	// NewRuntime replaces hcsrt.New in tests; nil selects hcsrt.New.
	NewRuntime func(hcsrt.Options) (vmruntime.Runtime, error)
}

// fixtureSetup is the state, scoped runtime and sandbox manager of one
// opt-in Hyper-V fixture invocation.
type fixtureSetup struct {
	Logger  *slog.Logger
	Scope   fixtureScope
	Store   *store.Store
	VMsDir  string
	Runtime vmruntime.Runtime
	Manager *sandboxes.Manager
}

// newFixtureSetup opens the state of one fixture invocation, creates a runtime
// whose HCS owner is the fixture owner, and starts the sandbox manager with
// that runtime, so startup reconciliation sees only compute systems of the
// fixture owner.
func newFixtureSetup(t *testing.T, opts fixtureSetupOptions) *fixtureSetup {
	t.Helper()
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	scope := newFixtureScope(t)
	st, err := store.Open(scope.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	vmsDir := st.Path(store.VMsDir)
	if parent := os.Getenv(envStateDir); parent != "" {
		keepConsoleLogs(t, vmsDir, filepath.Join(parent, consoleLogsDir))
	}
	runtimeOpts := opts.Runtime
	runtimeOpts.VMsDir, runtimeOpts.Owner, runtimeOpts.Logger = vmsDir, scope.Owner, opts.Logger
	newRuntime := opts.NewRuntime
	if newRuntime == nil {
		newRuntime = hcsrt.New
	}
	rt, err := newRuntime(runtimeOpts)
	if err != nil {
		t.Fatal(err)
	}
	closeRuntimeAtCleanup(t, rt)
	m, err := sandboxes.New(context.Background(), sandboxes.Options{Store: st, Runtime: rt, Logger: opts.Logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	// Register the dump after the resource cleanups so it runs before
	// Runtime.Close removes the VM directories.
	t.Cleanup(func() { logFailedVMConsoles(t, vmsDir) })
	return &fixtureSetup{Logger: opts.Logger, Scope: scope, Store: st, VMsDir: vmsDir, Runtime: rt, Manager: m}
}
