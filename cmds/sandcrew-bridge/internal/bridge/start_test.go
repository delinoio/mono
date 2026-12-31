// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/install"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/pins"
	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func TestRunMissingStateDir(t *testing.T) {
	t.Parallel()

	t.Run("nil logger", func(t *testing.T) {
		if code := Run(context.Background(), Config{}); code != ExitUsage {
			t.Fatalf("Run returned %v, want %v", code, ExitUsage)
		}
	})

	t.Run("supplied logger", func(t *testing.T) {
		var logs bytes.Buffer
		cfg := Config{
			Logger: slog.New(slog.NewTextHandler(&logs, nil)),
			OpenEventLog: func(string) (eventlog.File, error) {
				t.Fatal("Run opened the event log without a state directory")
				return nil, nil
			},
		}
		if code := Run(context.Background(), cfg); code != ExitUsage {
			t.Fatalf("Run returned %v, want %v", code, ExitUsage)
		}
		got := logs.String()
		if strings.Count(got, "\n") != 1 ||
			!strings.Contains(got, `level=ERROR msg="bridge configuration failed" error="bridge: no state directory"`) {
			t.Fatalf("log output = %q, want one missing state directory error", got)
		}
	})
}

func TestDefaultInstallerFiltersSubprocessEnvironment(t *testing.T) { //nolint:paralleltest // The runtime lookup uses the process PATH.
	// Not parallel: The default runtime lookup reads the process PATH.
	if runtime.GOOS == "windows" {
		t.Skip("the fake Node executable is a POSIX shell script")
	}

	h := newHarness(t)
	runtimeDir := t.TempDir()
	node := filepath.Join(runtimeDir, "bin", "node")
	npm := filepath.Join(runtimeDir, "lib", "node_modules", "npm", "bin", "npm-cli.js")
	for _, path := range []string{node, npm} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(npm, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(runtimeDir, "probe")
	install := filepath.Join(runtimeDir, "install")
	// A successful `npm ci` must leave the pinned adapter entry script; the
	// installer rejects an installation without it. The fake runs in the
	// installation directory with only the
	// runtime directory on PATH, so the script uses an absolute mkdir.
	pinnedVendor, _ := h.cfg.Pins.Vendor(sandcrewv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE)
	adapterEntry := filepath.ToSlash(filepath.Join("node_modules", filepath.FromSlash(pinnedVendor.Adapter.Name), filepath.FromSlash(pinnedVendor.Adapter.Entry)))
	// The installer also needs the native agent package of the target, which
	// npm installs as an optional dependency of the pinned agent.
	_, packageLock, err := pins.NpmFiles(pinnedVendor.PackageDir)
	if err != nil {
		t.Fatal(err)
	}
	natives, err := pins.NativePackages(packageLock, h.cfg.Target)
	if err != nil || len(natives) == 0 {
		t.Fatalf("native packages for %s: %v, %v", h.cfg.Target, natives, err)
	}
	nativeDir := path.Join("node_modules", natives[0].Name)
	script := `#!/bin/sh
if [ "$1" = --version ]; then
  printf '%s\n' '` + h.cfg.Pins.Runtimes[pins.RuntimeNode].ReportedVersion + `'
  report=$FIXTURE_DIR/probe
elif [ "$2" = ci ]; then
  report=$FIXTURE_DIR/install
  /bin/mkdir -p '` + path.Dir(adapterEntry) + `' && : > '` + adapterEntry + `'
  /bin/mkdir -p '` + nativeDir + `' && printf '{"version":"` + natives[0].Version + `"}' > '` + nativeDir + `/package.json'
else
  exit 1
fi
if [ "${SANDCREW_VENDOR_CREDENTIAL+x}${sAnDcReW_private+x}${AnThRoPiC_ApI_KeY+x}${codex_home+x}" ]; then
  printf 'reserved name present\n' > "$report"
elif [ "$ORDINARY_SENTINEL" != kept ] || ! command -v node >/dev/null; then
  printf 'ordinary environment missing\n' > "$report"
else
  printf 'filtered\n' > "$report"
fi
`
	if err := os.WriteFile(node, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(node))
	t.Setenv("FIXTURE_DIR", runtimeDir)
	t.Setenv("SANDCREW_VENDOR_CREDENTIAL", testCredential)
	t.Setenv("sAnDcReW_private", "stand-in")
	t.Setenv("AnThRoPiC_ApI_KeY", "stand-in")
	t.Setenv("codex_home", "stand-in")
	h.cfg.Environ = append(h.cfg.Environ[1:],
		"PATH="+filepath.Dir(node),
		"FIXTURE_DIR="+runtimeDir,
		"ORDINARY_SENTINEL=kept",
		"sAnDcReW_private=stand-in",
		"AnThRoPiC_ApI_KeY=stand-in",
		"codex_home=stand-in",
	)
	h.cfg.Install = nil
	h.run()
	h.waitIdle()
	for _, report := range []string{probe, install} {
		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "filtered\n" {
			t.Errorf("%s: %s", filepath.Base(report), data)
		}
	}
}

func TestStartWritesHelloFirstAndAppliesAutoApprove(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	events := h.events()

	hello := events[0].GetHello()
	if hello == nil {
		t.Fatalf("first event is %s, want hello", kind(events[0]))
	}
	pinned, _ := h.cfg.Pins.Vendor(sandcrewv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE)
	want := &sandcrewv1.BridgeHello{
		BridgeVersion:   "1.2.3+abc",
		ProtocolVersion: &sandcrewv1.ProtocolVersion{Major: 1, Minor: ProtocolMinor},
		Vendor:          sandcrewv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE,
		AgentVersion:    pinned.Agent.Version,
		AdapterVersion:  pinned.Adapter.Version,
		GuestOs:         sandcrewv1.GuestOs_GUEST_OS_LINUX,
	}
	if !proto.Equal(hello, want) {
		t.Fatalf("hello = %v, want %v", hello, want)
	}
	// The Claude fake advertises "default" and the start permission mode
	// switches it to "bypassPermissions", so both modes are published in order.
	wantKinds := []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "mode_changed", "session_state"}
	if got := kinds(events[:idle+1]); !slices.Equal(got, wantKinds) {
		t.Fatalf("start events %v, want %v", got, wantKinds)
	}
	if events[1].GetSessionState().GetState() != sandcrewv1.AgentActivity_AGENT_ACTIVITY_STARTING {
		t.Fatalf("second event %v, want STARTING", events[1])
	}
	ready := events[2].GetAgentReady()
	if !ready.GetAgentCapabilities().GetLoadSession() || !ready.GetAgentCapabilities().GetResumeSession() || ready.GetAgentSessionId() != "fake-session" || ready.GetAgentReportedVersion() != "9.9.9" {
		t.Fatalf("agent_ready = %v", ready)
	}
	options := events[3].GetConfigOptions().GetOptions()
	if len(options) != 2 || options[0].GetCurrentValueId() != "sonnet" || len(options[0].GetValues()) != 2 ||
		options[1].GetCategory() != sandcrewv1.ConfigOptionCategory_CONFIG_OPTION_CATEGORY_SPEED || options[1].GetCurrentValueId() != "false" {
		t.Fatalf("config_options = %v", options)
	}
	advertised := events[4].GetModeChanged()
	if advertised.GetCurrentModeId() != "default" || len(advertised.GetAvailableModes()) != 3 {
		t.Fatalf("advertised mode_changed = %v", advertised)
	}
	mode := events[5].GetModeChanged()
	if mode.GetCurrentModeId() != "bypassPermissions" || mode.GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE || len(mode.GetAvailableModes()) != 3 {
		t.Fatalf("mode_changed = %v", mode)
	}
	methods, authIDs, setModes, _, _ := h.agent.snapshot()
	if !slices.Equal(methods[:2], []string{"initialize", "session/new"}) || len(authIDs) != 0 || !slices.Equal(setModes, []string{"bypassPermissions"}) {
		t.Fatalf("agent calls %v, auth %v, modes %v", methods, authIDs, setModes)
	}

	// The agent environment: no SANDCREW_* names, the credential under the
	// vendor name, session secrets unchanged, IS_SANDBOX for the
	// bypassPermissions mode of root guests.
	launch := h.launches[0]
	if launch.Name != "/agents/node/bin/node" || !slices.Equal(launch.Args, []string{"/agents/adapter/dist/index.js"}) || launch.Dir != filepath.Dir(h.stateDir) {
		t.Fatalf("launch = %+v", launch)
	}
	for _, entry := range launch.Env {
		if strings.HasPrefix(entry, "SANDCREW_") {
			t.Fatalf("agent environment contains %s", entry)
		}
	}
	for _, entry := range []string{"CLAUDE_CODE_OAUTH_TOKEN=" + testCredential, "MY_SECRET=kept", "IS_SANDBOX=1"} {
		if !slices.Contains(launch.Env, entry) {
			t.Fatalf("agent environment lacks %s: %v", entry, launch.Env)
		}
	}
	if strings.Contains(h.stdout.String(), testCredential) {
		t.Fatal("stdout contains the credential")
	}
	h.checkLog()
}

func TestStopDuringAdapterInstall(t *testing.T) {
	t.Parallel()

	for _, cached := range []bool{false, true} {
		name := "canceled install"
		if cached {
			name = "cached success"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			installing := make(chan struct{})
			h.cfg.Install = func(ctx context.Context, _ sandcrewv1.AgentVendor) (install.Result, error) {
				close(installing)
				<-ctx.Done()
				if cached {
					return install.Result{RuntimePath: "cached runtime"}, nil
				}
				return install.Result{}, ctx.Err()
			}
			h.run()
			select {
			case <-installing:
			case <-time.After(5 * time.Second):
				t.Fatal("the bridge did not enter the installer")
			}
			if code := h.stop(); code != ExitAgentExited || len(h.launches) != 0 {
				t.Fatalf("exit code = %d, adapter launches = %d, want 0 and 0", code, len(h.launches))
			}
			if got := kinds(h.events()); !slices.Equal(got, []string{"hello", "session_state"}) {
				t.Fatalf("events during pre-launch stop: %v", got)
			}
			h.checkLog()
		})
	}
}

func TestAdapterInstallFailureStillFailsStartup(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.cfg.Install = func(context.Context, sandcrewv1.AgentVendor) (install.Result, error) {
		return install.Result{}, errors.New("installer failed")
	}
	h.run()
	if code := h.wait(); code != ExitStartFailed || len(h.launches) != 0 {
		t.Fatalf("exit code = %d, adapter launches = %d, want %d and 0", code, len(h.launches), ExitStartFailed)
	}
	events := h.events()
	if got := kinds(events); !slices.Equal(got, []string{"hello", "session_state", "bridge_error"}) {
		t.Fatalf("events after install failure: %v", got)
	}
	if got := events[2].GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
		t.Fatalf("error kind = %s, want AGENT_INSTALL_FAILED", got)
	}
	h.checkLog()
}

func TestStopDuringStartupRPC(t *testing.T) {
	t.Parallel()

	for _, method := range []string{acp.MethodInitialize, acp.MethodAuthenticate, acp.MethodSessionNew} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
				start.Vendor = sandcrewv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
				start.CredentialKind = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_API_KEY
			})
			h.agent.holdMethod = method
			h.agent.methodHeld = make(chan struct{})
			h.agent.killDelay = 10 * time.Millisecond
			h.run()
			select {
			case <-h.agent.methodHeld:
			case <-time.After(5 * time.Second):
				t.Fatalf("the agent did not receive %s", method)
			}
			if code := h.stop(); code != ExitAgentExited {
				t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
			}
			select {
			case <-h.agent.exited:
			default:
				t.Fatal("Run returned before the agent process ended")
			}
			events := h.events()
			if got := kinds(events); !slices.Equal(got, []string{"hello", "session_state", "agent_exited"}) {
				t.Fatalf("events %v", got)
			}
			if signal := events[2].GetAgentExited().GetSignal(); signal != "killed" {
				t.Fatalf("agent_exited signal %q, want killed", signal)
			}
			h.checkLog()
		})
	}
}

// TestStopDuringStartOptionChange stops the bridge while the adapter holds
// the reply to a start configuration call. The canceled call is no rejection
// by the agent: the bridge takes the normal stop path with no OPTION_REJECTED
// and no IDLE.
func TestStopDuringStartOptionChange(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		method string
		setup  func(h *harness, start *sandcrewv1.BridgeStartConfig)
		want   []string
	}{
		{
			name:   "vendor mode of the permission mode",
			method: acp.MethodSessionSetMode,
			// AUTO_APPROVE switches the fake from "default" to the vendor
			// auto-approve mode with session/set_mode, after the bridge
			// published the advertised "default" mode.
			setup: func(*harness, *sandcrewv1.BridgeStartConfig) {},
			want:  []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "agent_exited"},
		},
		{
			name:   "requested mode",
			method: acp.MethodSessionSetMode,
			setup: func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
				// ASK keeps the initial mode, so only the requested mode switches.
				start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
				start.ModeId = "plan"
			},
			want: []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "agent_exited"},
		},
		{
			name:   "requested mode through the mode option",
			method: acp.MethodSessionSetConfig,
			setup: func(h *harness, start *sandcrewv1.BridgeStartConfig) {
				h.agent.withoutModes = true
				h.agent.modeOption = "default"
				h.agent.modeValues = []string{"default", "plan"}
				start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
				start.ModeId = "plan"
			},
			want: []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "agent_exited"},
		},
		{
			name:   "configuration option",
			method: acp.MethodSessionSetConfig,
			setup: func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
				start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
				start.ConfigOptions = []*sandcrewv1.ConfigOptionSelection{{ConfigOptionId: "model", ValueId: "opus"}}
			},
			want: []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "agent_exited"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, func(h *harness, start *sandcrewv1.BridgeStartConfig) { tt.setup(h, start) })
			h.agent.holdMethod = tt.method
			h.agent.methodHeld = make(chan struct{})
			h.agent.killDelay = 10 * time.Millisecond
			h.run()
			select {
			case <-h.agent.methodHeld:
			case <-time.After(5 * time.Second):
				t.Fatalf("the agent did not receive %s", tt.method)
			}
			if code := h.stop(); code != ExitAgentExited {
				t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
			}
			select {
			case <-h.agent.exited:
			default:
				t.Fatal("Run returned before the agent process ended")
			}
			events := h.events()
			if got := kinds(events); !slices.Equal(got, tt.want) {
				t.Fatalf("events %v, want %v", got, tt.want)
			}
			if signal := events[len(events)-1].GetAgentExited().GetSignal(); signal != "killed" {
				t.Fatalf("agent_exited signal %q, want killed", signal)
			}
			h.checkLog()
		})
	}
}

func TestVendorCredentialNameCase(t *testing.T) {
	t.Parallel()
	const (
		apiKey = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_API_KEY
		oauth  = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CLAUDE_OAUTH_TOKEN
		linux  = sandcrewv1.GuestOs_GUEST_OS_LINUX
		macos  = sandcrewv1.GuestOs_GUEST_OS_MACOS
		win    = sandcrewv1.GuestOs_GUEST_OS_WINDOWS
	)
	cases := []struct {
		name    string
		guestOS sandcrewv1.GuestOs
		kind    sandcrewv1.VendorCredentialKind
		entries []string
		// want is the credential that the agent receives. Empty means
		// CREDENTIAL_MISSING.
		want string
	}{
		{"windows lower-case API key", win, apiKey, []string{"sandcrew_vendor_credential=fixture"}, "fixture"},
		{"windows mixed-case OAuth token", win, oauth, []string{"SandCrew_Vendor_Credential=fixture"}, "fixture"},
		{"windows last entry wins", win, apiKey, []string{"SANDCREW_VENDOR_CREDENTIAL=first", "sandcrew_vendor_credential=last"}, "last"},
		{"windows absent", win, apiKey, nil, ""},
		{"windows empty", win, oauth, []string{"sandcrew_vendor_credential="}, ""},
		{"linux upper-case", linux, apiKey, []string{"SANDCREW_VENDOR_CREDENTIAL=fixture"}, "fixture"},
		{"linux lower-case", linux, apiKey, []string{"sandcrew_vendor_credential=fixture"}, ""},
		{"macos lower-case", macos, oauth, []string{"sandcrew_vendor_credential=fixture"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(h *harness, start *sandcrewv1.BridgeStartConfig) {
				h.cfg.GuestOS = tc.guestOS
				h.cfg.Environ = append([]string{"PATH=/usr/bin"}, tc.entries...)
				start.CredentialKind = tc.kind
			})
			h.run()
			if tc.want == "" {
				if code := h.wait(); code != ExitStartFailed {
					t.Fatalf("exit code %d, want %d", code, ExitStartFailed)
				}
				events := h.events()
				if got := events[len(events)-1].GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_MISSING {
					t.Fatalf("error kind %s, want CREDENTIAL_MISSING; events: %v", got, kinds(events))
				}
				if len(h.launches) != 0 {
					t.Fatalf("the agent started %d times, want 0", len(h.launches))
				}
				return
			}
			h.waitIdle()
			name := "ANTHROPIC_API_KEY"
			if tc.kind == oauth {
				name = "CLAUDE_CODE_OAUTH_TOKEN"
			}
			env := h.launches[0].Env
			if !slices.Contains(env, name+"="+tc.want) {
				t.Fatalf("the agent environment has no %s with the expected value", name)
			}
			if slices.ContainsFunc(env, func(entry string) bool {
				return strings.HasPrefix(strings.ToUpper(entry), "SANDCREW_VENDOR_CREDENTIAL=")
			}) {
				t.Fatal("the agent inherited the bridge credential variable")
			}
		})
	}
}

func TestStartFailures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		option harnessOption
		kind   sandcrewv1.BridgeErrorKind
	}{
		{"missing credential", func(h *harness, _ *sandcrewv1.BridgeStartConfig) {
			h.cfg.Environ = []string{"PATH=/usr/bin"}
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_MISSING},
		{"credential kind of another vendor", func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
			start.CredentialKind = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_MISSING},
		{"missing codex auth.json", func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
			start.Vendor = sandcrewv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
			start.CredentialKind = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_MISSING},
		{"directory at codex auth.json", func(h *harness, start *sandcrewv1.BridgeStartConfig) {
			start.Vendor = sandcrewv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
			start.CredentialKind = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON
			if err := os.MkdirAll(filepath.Join(h.stateDir, "codex-home", "auth.json"), 0o700); err != nil {
				h.t.Fatal(err)
			}
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_MISSING},
		{"checksum mismatch", func(h *harness, _ *sandcrewv1.BridgeStartConfig) {
			h.cfg.Install = func(context.Context, sandcrewv1.AgentVendor) (install.Result, error) {
				return install.Result{}, &install.Error{Kind: sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CHECKSUM_MISMATCH, Err: errors.New("digest differs")}
			}
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CHECKSUM_MISMATCH},
		{"download failure", func(h *harness, _ *sandcrewv1.BridgeStartConfig) {
			h.cfg.Install = func(context.Context, sandcrewv1.AgentVendor) (install.Result, error) {
				return install.Result{}, &install.Error{Kind: sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED, Err: errors.New("HTTP status 503")}
			}
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED},
		{"process start failure", func(h *harness, _ *sandcrewv1.BridgeStartConfig) {
			h.cfg.StartAgent = func(context.Context, Launch) (agent.Agent, error) { return nil, errors.New("exec format error") }
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED},
		{"session/new failure", func(h *harness, _ *sandcrewv1.BridgeStartConfig) {
			h.agent.sessionNewError = "Authentication required"
			h.agent.killDelay = 100 * time.Millisecond
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED},
		{"unreadable start.json", nil, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var options []harnessOption
			if tc.option != nil {
				options = append(options, tc.option)
			}
			var h *harness
			// Register this check first so it runs after the fixture cleanup.
			t.Cleanup(func() {
				if h == nil {
					return
				}
				select {
				case <-h.agent.scannerDone:
				case <-time.After(5 * time.Second):
					t.Error("the fake agent scanner did not stop after cleanup")
				}
			})
			h = newHarness(t, options...)
			var installs atomic.Int32
			inner := h.cfg.Install
			h.cfg.Install = func(ctx context.Context, vendor sandcrewv1.AgentVendor) (install.Result, error) {
				installs.Add(1)
				return inner(ctx, vendor)
			}
			if tc.option == nil {
				if err := os.WriteFile(filepath.Join(h.stateDir, StartFileName), []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			h.run()
			if code := h.wait(); code != ExitStartFailed {
				t.Fatalf("exit code %d, want %d", code, ExitStartFailed)
			}
			// A started agent has ended when Run returns.
			if len(h.launches) > 0 {
				select {
				case <-h.agent.exited:
				default:
					t.Fatal("Run returned before the agent process ended")
				}
			}
			events := h.events()
			got := kinds(events)
			if !slices.Equal(got, []string{"hello", "session_state", "bridge_error"}) {
				t.Fatalf("events %v", got)
			}
			if k := events[2].GetBridgeError().GetKind(); k != tc.kind {
				t.Fatalf("bridge_error kind %s, want %s", k, tc.kind)
			}
			if strings.Contains(h.stdout.String(), testCredential) {
				t.Fatal("stdout contains the credential")
			}
			if tc.kind == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_MISSING {
				// A credential failure comes before the installer and the adapter launcher.
				if n := installs.Load(); n != 0 {
					t.Fatalf("installer called %d times, want 0", n)
				}
				if len(h.launches) != 0 {
					t.Fatalf("adapter launched %d times, want 0", len(h.launches))
				}
			}
			h.checkLog()
		})
	}
}

// TestStartupErrorOmitsAgentText covers a failed initialize or session/new:
// the adapter controls the error, so none of its text may reach the bridge log,
// the event log or stdout.
func TestStartupErrorOmitsAgentText(t *testing.T) {
	t.Parallel()

	const secret = "424242424242"
	for _, tc := range []struct {
		name  string
		agent func(*fakeAgent)
		want  string
	}{
		{
			name:  "JSON-RPC error",
			agent: func(f *fakeAgent) { f.sessionNewError = "rejected token sk-" + secret },
			want:  "the agent did not start its session: JSON-RPC error -32000",
		},
		{
			name:  "unsupported protocol version",
			agent: func(f *fakeAgent) { f.protocolVersion = json.Number(secret) },
			want:  "the agent did not start its session: the request failed",
		},
		{
			name:  "reply that does not decode",
			agent: func(f *fakeAgent) { f.protocolVersion = json.Number(secret + ".5") },
			want:  "the agent did not start its session: the request failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			var diagnostics syncBuffer
			h.cfg.Logger = slog.New(slog.NewJSONHandler(&diagnostics, nil))
			tc.agent(h.agent)
			h.run()
			if code := h.wait(); code != ExitStartFailed {
				t.Fatalf("exit code %d, want %d", code, ExitStartFailed)
			}
			events := h.events()
			if got := kinds(events); !slices.Equal(got, []string{"hello", "session_state", "bridge_error"}) {
				t.Fatalf("events %v", got)
			}
			startError := events[2].GetBridgeError()
			if got := startError.GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED {
				t.Fatalf("bridge_error kind %s, want AGENT_START_FAILED", got)
			}
			if got := startError.GetMessage(); got != tc.want {
				t.Fatalf("bridge_error message %q, want %q", got, tc.want)
			}
			h.checkLog()
			eventsFile, err := os.ReadFile(filepath.Join(h.stateDir, EventsFileName))
			if err != nil {
				t.Fatal(err)
			}
			for output, content := range map[string]string{"stdout": h.stdout.String(), EventsFileName: string(eventsFile), "bridge log": diagnostics.String()} {
				if strings.Contains(content, secret) {
					t.Errorf("%s holds text of the agent: %s", output, content)
				}
			}
		})
	}
}

func TestAgentReadyResumeCapabilityRequiresObject(t *testing.T) {
	t.Parallel()
	for name, value := range map[string]any{"true": true, "string": "yes", "array": []any{}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.agent.resumeCapability = value
			h.run()
			h.waitIdle()
			ready := h.events()[2].GetAgentReady()
			if ready == nil || ready.GetAgentCapabilities().GetResumeSession() || !ready.GetAgentCapabilities().GetLoadSession() {
				t.Fatalf("agent_ready = %v, want load_session without resume_session", ready)
			}
		})
	}
}
