// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/pion/webrtc/v4"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/processrt"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// logBuffer captures subprocess output. exec.Cmd copies a non-file Stderr
// from its own goroutine until Wait returns, so a plain strings.Builder
// races with any snapshot taken before Wait; every access holds one mutex.
type logBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

const logCaptureHelperEnv = "OWNSAND_AGENT_TEST_LOG_HELPER"

// TestLogCaptureHelperProcess is not a real test: TestLogCapture re-executes
// the test binary to run it as a subprocess that writes to stderr.
func TestLogCaptureHelperProcess(t *testing.T) {
	if os.Getenv(logCaptureHelperEnv) != "1" {
		t.Skip("helper subprocess only")
	}
	for i := 0; i < 2000; i++ {
		os.Stderr.WriteString("helper log line\n")
		time.Sleep(50 * time.Microsecond)
	}
	os.Stderr.WriteString("helper done\n")
}

// TestLogCapture takes log snapshots while a subprocess is still writing
// stderr, as the failure paths of TestBinaryWithProcessRuntime do. It must
// not report a race under go test -race.
func TestLogCapture(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestLogCaptureHelperProcess$")
	cmd.Env = append(os.Environ(), logCaptureHelperEnv+"=1")
	logs := &logBuffer{}
	cmd.Stderr = logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.After(30 * time.Second)
	for finished := false; !finished; {
		_ = logs.String()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("helper exit: %v\n%s", err, logs.String())
			}
			finished = true
		case <-deadline:
			cmd.Process.Kill()
			t.Fatalf("helper did not finish\n%s", logs.String())
		default:
		}
	}
	if !strings.Contains(logs.String(), "helper done") {
		t.Fatalf("captured logs miss the final line\n%s", logs.String())
	}
}

const binaryAgentTimeout = 20 * time.Second

// binaryBuildTargets are the packages that the process-runtime fixtures build.
var binaryBuildTargets = []string{"ownsand-agent", "ownsand-guest"}

func buildProcessRuntimeBinaries(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds binaries")
	}
	bin := t.TempDir()
	out, err := buildBinaryTargets(t.Context(), binaryBuildTargets, func() (time.Duration, error) {
		return binarySetupBudget(t, binaryBuildTimeout)
	}, binarySetupWaitDelay, nil, func(pkg string) (string, []string) {
		return "go", []string{"build", "-o", filepath.Join(bin, pkg), "github.com/delinoio/mono/cmds/" + pkg}
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return bin
}

// buildBinaryTargets builds each target with runBinarySetupCommand under stage
// "build <target>", so a stalled compiler or an output pipe that stays open
// returns an error instead of waiting for the package timeout. budget runs
// before each build and returns that build's deadline. It returns the combined
// output of the failed build with the error. env nil inherits the environment
// of the test process.
func buildBinaryTargets(ctx context.Context, targets []string, budget func() (time.Duration, error), waitDelay time.Duration, env []string, command func(target string) (string, []string)) ([]byte, error) {
	for _, target := range targets {
		stage := "build " + target
		timeout, err := budget()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", stage, err)
		}
		name, args := command(target)
		if out, err := runBinarySetupCommand(ctx, stage, timeout, waitDelay, env, nil, name, args...); err != nil {
			return out, err
		}
	}
	return nil, nil
}

func processRuntimeEnv(stateDir, guestBinary string) []string {
	// Inherited OWNSAND_AGENT_* variables could fail configuration
	// validation or replace the enrolled control plane URL.
	// An inherited OWNSAND_GUEST_LOG_LEVEL reaches the guest helper that the
	// agent starts and can stop it before it listens. An inherited
	// OWNSAND_GUEST_GROW_DISK=1 would make that helper grow a system disk on
	// the host.
	return append(withGuestGrowDiskDisabled(withKnownGuestLogLevel(withoutAgentEnv(os.Environ()))),
		"OWNSAND_AGENT_STATE_DIR="+stateDir,
		"OWNSAND_AGENT_RUNTIME=process",
		"OWNSAND_AGENT_GUEST_BINARY="+guestBinary,
		"NO_COLOR=1",
	)
}

func enrollProcessRuntimeAgent(t *testing.T, bin string, cp *testcp.Server, env []string) {
	t.Helper()
	deadline, ok := t.Deadline()
	timeout := binaryEnrollBudget(deadline, ok)
	if err := runBinaryEnrollment(t.Context(), timeout, binarySetupWaitDelay, env, cp.URL, filepath.Join(bin, "ownsand-agent")); err != nil {
		t.Fatal(err)
	}
}

// binaryEnrollBudget bounds enrollment by binaryEnrollTimeout and by what the
// test deadline leaves after the output drain and the test cleanups. A go test
// deadline panics without the stage name, so enrollment must stop before it.
func binaryEnrollBudget(deadline time.Time, hasDeadline bool) time.Duration {
	if !hasDeadline {
		return binaryEnrollTimeout
	}
	remaining := time.Until(deadline) - binaryEnrollCleanupAllowance - binarySetupWaitDelay
	return max(0, min(binaryEnrollTimeout, remaining))
}

// runBinaryEnrollment is the enrollment step of the binary fixtures. command is
// the agent binary; the tests of the step substitute a controlled subprocess.
// The error names the stage and carries the captured output.
func runBinaryEnrollment(ctx context.Context, timeout, waitDelay time.Duration, env []string, apiURL string, command ...string) error {
	args := append(append([]string{}, command[1:]...), "enroll", "--api-url", apiURL)
	out, err := runBinarySetupCommand(ctx, "enroll", timeout, waitDelay, env, strings.NewReader(testcp.Token), command[0], args...)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, out)
	}
	return nil
}

type processRuntimeAgent struct {
	cmd    *exec.Cmd
	logs   *logBuffer
	exited chan struct{}
	err    error // Set before exited is closed.
}

func startProcessRuntimeAgent(t *testing.T, bin string, env []string) *processRuntimeAgent {
	t.Helper()
	run := exec.Command(filepath.Join(bin, "ownsand-agent"), "run")
	run.Env = env
	agent := &processRuntimeAgent{cmd: run, logs: &logBuffer{}, exited: make(chan struct{})}
	run.Stderr = agent.logs
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		agent.err = run.Wait()
		close(agent.exited)
	}()
	t.Cleanup(func() {
		_ = run.Process.Kill()
		select {
		case <-agent.exited:
		case <-time.After(binaryAgentTimeout):
			t.Error("agent child wait did not finish after kill")
		}
	})
	return agent
}

func (a *processRuntimeAgent) wait(t *testing.T, deadline time.Time) error {
	t.Helper()
	select {
	case <-a.exited:
		return a.err
	case <-time.After(time.Until(deadline)):
		t.Fatalf("agent wait with captured stderr did not finish\n%s", a.logs.String())
		return nil
	}
}

func stopBinaryAgent(t *testing.T, agent *processRuntimeAgent) {
	t.Helper()
	if err := agent.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := agent.wait(t, time.Now().Add(binaryAgentTimeout)); err != nil {
		t.Fatalf("agent exit after SIGTERM: %v\n%s", err, agent.logs.String())
	}
}

func (a *processRuntimeAgent) waitForReport(t *testing.T, cp *testcp.Server, from int) *ownsandv1.StateReport {
	t.Helper()
	env, _ := cp.WaitFor(binaryAgentTimeout, from, func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	if env == nil {
		t.Fatalf("no state report\n%s", a.logs.String())
	}
	return env.GetStateReport()
}

func sendProcessRuntimeCreate(t *testing.T, cp *testcp.Server, id string) string {
	t.Helper()
	cmdID, _ := uuidv7.NewString()
	now := time.Now()
	// The process runtime runs only guests of the host OS.
	guestOS, baseImage := processrt.HostGuest()
	if !cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: &ownsandv1.AgentCommand{CommandId: cmdID, Command: &ownsandv1.AgentCommand_CreateSandbox{CreateSandbox: &ownsandv1.CreateSandboxCommand{
		SandboxId: id, Source: &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: baseImage},
		Resources: &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 128, DiskGib: 1}, NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE,
		GuestOs: guestOS, IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(time.Hour),
		CreateTime: timestamppb.New(now), MaxDeadline: timestamppb.New(now.Add(time.Hour)),
		Limits: &ownsandv1.DeviceLimits{VcpuCount: 2, MemoryMib: 1024, DiskGib: 2, VcpuOvercommitPercent: 100},
	}}}}}) {
		t.Fatal("send create command: agent channel is closed")
	}
	return cmdID
}

func processRuntimeSocketDir(t *testing.T, sandboxDir string) string {
	t.Helper()
	record, err := os.ReadFile(filepath.Join(sandboxDir, "socket-dir"))
	if err != nil {
		t.Fatal(err)
	}
	dir := string(record)
	if !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "osb-") {
		t.Fatalf("unexpected recorded socket directory %q", dir)
	}
	return dir
}

// processRuntimeSocketDirCleanup removes the socket directories that the
// process runtime creates outside the state tree (osb- prefix). Only a graceful
// delete, stop or restart removes them, so a failing test or a killed agent
// leaves them in the temporary directory.
//
// The runtime records each allocation in <stateDir>/vms/<id>/socket-dir before
// it starts the guest, so the cleanup finds the allocations itself. A readiness
// wait can expire after that record exists and before track saves the path;
// scanning the records covers that gap. track stays as the explicit path.
type processRuntimeSocketDirCleanup struct{ dir string }

// registerProcessRuntimeSocketDirCleanup must run before the test starts the
// agent or registers any guest-kill cleanup. t.Cleanup runs last in, first out,
// so the removal then runs after those cleanups have stopped the processes.
// stateDir must come from t.TempDir (or be removed by an earlier-registered
// cleanup) so that its allocation records are still readable at that point.
func registerProcessRuntimeSocketDirCleanup(t *testing.T, stateDir string) *processRuntimeSocketDirCleanup {
	t.Helper()
	c := &processRuntimeSocketDirCleanup{}
	t.Cleanup(func() {
		dirs := recordedProcessRuntimeSocketDirs(t, stateDir)
		if c.dir != "" {
			dirs = append(dirs, c.dir)
		}
		for _, dir := range dirs {
			// A graceful path already removed the directory; RemoveAll accepts that.
			if err := os.RemoveAll(dir); err != nil {
				t.Errorf("remove socket directory %s: %v", dir, err)
			}
		}
	})
	return c
}

// recordedProcessRuntimeSocketDirs returns the socket directories recorded
// under stateDir. It skips a record that does not name an absolute osb-
// directory, so a malformed record never makes the cleanup remove another path.
func recordedProcessRuntimeSocketDirs(t *testing.T, stateDir string) []string {
	t.Helper()
	records, err := filepath.Glob(filepath.Join(stateDir, "vms", "*", "socket-dir"))
	if err != nil {
		t.Errorf("list socket directory records under %s: %v", stateDir, err)
		return nil
	}
	var dirs []string
	for _, record := range records {
		data, err := os.ReadFile(record)
		if err != nil {
			t.Logf("read socket directory record %s: %v", record, err)
			continue
		}
		dir := string(data)
		if !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "osb-") {
			t.Logf("skip socket directory record %s: unexpected path %q", record, dir)
			continue
		}
		dirs = append(dirs, dir)
	}
	return dirs
}

// track records the directory read from the sandbox's socket-dir record, as
// soon as the record exists, so that a later failure still removes it.
func (c *processRuntimeSocketDirCleanup) track(t *testing.T, sandboxDir string) string {
	t.Helper()
	c.dir = processRuntimeSocketDir(t, sandboxDir)
	return c.dir
}

func requireProcessRuntimePathsRemoved(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s: want removed, got stat error %v", path, err)
		}
	}
}

// TestBinaryWithProcessRuntime runs the built agent and guest helper
// binaries with the process test runtime, configured only through
// environment variables, against the fake control plane.
func TestBinaryWithProcessRuntime(t *testing.T) {
	bin := buildProcessRuntimeBinaries(t)
	cp := testcp.New(t)
	stateDir := t.TempDir()
	env := processRuntimeEnv(stateDir, filepath.Join(bin, "ownsand-guest"))
	enrollProcessRuntimeAgent(t, bin, cp, env)
	socketDirCleanup := registerProcessRuntimeSocketDirCleanup(t, stateDir)
	agent := startProcessRuntimeAgent(t, bin, env)
	agent.waitForReport(t, cp, 0)
	logs := agent.logs

	id, _ := uuidv7.NewString()
	cmdID := sendProcessRuntimeCreate(t, cp, id)
	res := cp.CommandResult(30*time.Second, cmdID)
	if detail := res.GetError(); detail != nil {
		t.Fatalf("create result reported an error (code %v)\n%s", detail.GetCode(), logs.String())
	}
	if res.GetCreateSandbox().GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("create result %v\n%s", res, logs.String())
	}
	sandboxDir := filepath.Join(stateDir, "vms", id)
	paths := []string{sandboxDir}
	if runtime.GOOS == "darwin" {
		paths = append(paths, socketDirCleanup.track(t, sandboxDir))
	}
	// The data path is wired: an offer gets an SDP answer, and a relay
	// grant is acknowledged and opens a relay connection.
	relayOpened := make(chan string, 4)
	cp.SetRelayHandler(func(ctx context.Context, deviceID string, stream *connect.BidiStream[ownsandv1.ConnectRequest, ownsandv1.ConnectResponse]) error {
		req, err := stream.Receive()
		if err == nil && req.GetFrame().GetKind() == ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE {
			relayOpened <- deviceID
		}
		<-ctx.Done()
		return nil
	})
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	if _, err := pc.CreateDataChannel("ownsand-data", nil); err != nil {
		t.Fatal(err)
	}
	offerSDP, err := createLocalOffer(pionOfferPeer{pc}, 20*time.Second)
	if err != nil {
		t.Fatalf("local offer: %v", err)
	}
	sessionID, _ := uuidv7.NewString()
	cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Signaling{Signaling: &ownsandv1.SignalingMessage{Message: &ownsandv1.SignalingMessage_Offer{Offer: &ownsandv1.SignalingOffer{
		SessionId: sessionID, SandboxId: id, ExpiresIn: durationpb.New(time.Hour), Sdp: offerSDP,
	}}}}})
	answerEnvelope, _ := cp.WaitFor(20*time.Second, 0, func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSignaling().GetAnswer().GetSessionId() == sessionID
	})
	answer := answerEnvelope.GetSignaling().GetAnswer()
	if detail := answer.GetError(); detail != nil {
		t.Fatalf("signaling answer reported an error (code %v)\n%s", detail.GetCode(), logs.String())
	}
	if answer.GetSdp() == "" {
		t.Fatalf("signaling answer missing SDP\n%s", logs.String())
	}
	grantID, _ := uuidv7.NewString()
	execID, _ := uuidv7.NewString()
	cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RelayGrant{RelayGrant: &ownsandv1.RelayGrant{
		GrantId: grantID, SandboxId: id, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC, OperationId: execID,
		ExpiresIn: durationpb.New(15 * time.Minute), StreamDeadlineIn: durationpb.New(30 * time.Minute),
	}}})
	ack, _ := cp.WaitFor(20*time.Second, 0, func(e *ownsandv1.AgentEnvelope) bool { return e.GetRelayGrantAck().GetGrantId() == grantID })
	if ack.GetRelayGrantAck().GetResult() != ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED {
		t.Fatalf("relay grant ack %v", ack)
	}
	select {
	case <-relayOpened:
	case <-time.After(20 * time.Second):
		t.Fatalf("no relay connection\n%s", logs.String())
	}

	stopBinaryAgent(t, agent)
	requireProcessRuntimePathsRemoved(t, paths...)
	for _, secret := range []string{testcp.Token, "osd_"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("logs contain a secret prefix %q", secret)
		}
	}
}

func TestProcessRuntimeSocketDirCleanup(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"left behind", "already removed"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			sandboxDir := filepath.Join(root, "vms", "sandbox")
			socketDir := filepath.Join(root, "osb-fixture")
			var existedDuringKill bool
			t.Run("fixture", func(t *testing.T) {
				// Same order as the binary fixtures: register first, then the
				// kill cleanup of the agent and guest, then record the directory.
				cleanup := registerProcessRuntimeSocketDirCleanup(t, root)
				t.Cleanup(func() {
					_, err := os.Stat(socketDir)
					existedDuringKill = err == nil
				})
				if err := os.MkdirAll(sandboxDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(socketDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(socketDir, "g.sock"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(sandboxDir, "socket-dir"), []byte(socketDir), 0o600); err != nil {
					t.Fatal(err)
				}
				if got := cleanup.track(t, sandboxDir); got != socketDir {
					t.Fatalf("tracked %q; want %q", got, socketDir)
				}
				if name == "already removed" {
					if err := os.RemoveAll(socketDir); err != nil {
						t.Fatal(err)
					}
				}
			})
			if name == "left behind" && !existedDuringKill {
				t.Error("the socket directory was removed before the kill cleanups ran")
			}
			requireProcessRuntimePathsRemoved(t, socketDir)
		})
	}
}

// TestProcessRuntimeSocketDirCleanupUntracked covers a fixture that ends after
// the runtime records the allocation and before the fixture calls track, such
// as a readiness wait that expires. The cleanup must still remove the directory,
// and only after the kill cleanups have run.
func TestProcessRuntimeSocketDirCleanupUntracked(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	socketDir := filepath.Join(root, "osb-untracked")
	// A malformed record must never make the cleanup remove an unrelated path.
	unrelated := filepath.Join(root, "unrelated")
	var existedDuringKill bool
	t.Run("fixture", func(t *testing.T) {
		registerProcessRuntimeSocketDirCleanup(t, stateDir)
		t.Cleanup(func() {
			_, err := os.Stat(socketDir)
			existedDuringKill = err == nil
		})
		for _, dir := range []string{socketDir, unrelated} {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		for id, record := range map[string]string{"tracked-never": socketDir, "malformed": unrelated} {
			sandboxDir := filepath.Join(stateDir, "vms", id)
			if err := os.MkdirAll(sandboxDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sandboxDir, "socket-dir"), []byte(record), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		// The fixture ends here without calling track.
	})
	if !existedDuringKill {
		t.Error("the socket directory was removed before the kill cleanups ran")
	}
	requireProcessRuntimePathsRemoved(t, socketDir)
	if _, err := os.Stat(unrelated); err != nil {
		t.Errorf("unrelated directory: want kept, got %v", err)
	}
}
