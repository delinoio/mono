// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmacl"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/hcsrt"
	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Environment of the opt-in integration test. It boots real Hyper-V VMs,
// so the test binary must run elevated on a host with Hyper-V enabled:
//
//	go test -c -o hcsrt.test.exe ./cmds/ownsand-agent/internal/vmruntime/hcsrt
//	$env:OWNSAND_HV_TEST_KERNEL = "...\vmlinux"
//	$env:OWNSAND_HV_TEST_ROOTFS = "...\rootfs.ext4"
//	.\hcsrt.test.exe -test.v -test.run TestHyperVIntegration
//
// The kernel and the root file system come from
// cmds/ownsand-agent/images/linux/build-image.sh for amd64.
// TestHyperVLinuxBaseDiskSizing reads its own base image from
// OWNSAND_HV_TEST_DISK_SIZING_ROOTFS: a bootable ext4 image of exactly 2 GiB.
// It skips when that variable is unset, so the lifecycle image alone never
// runs it.
// OWNSAND_HV_TEST_OUTBOUND=1 also runs the OUTBOUND network policy checks,
// which need internet access. OWNSAND_HV_TEST_LAN_ADDR names the host LAN
// address to probe (default: the first non-loopback IPv4 address).
// OWNSAND_HV_TEST_STATE_DIR is a parent directory for the fixture state: each
// fixture invocation creates its own state directory below it and keeps the
// console log of each VM in <parent>/console-logs after the VM is deleted
// (see keepConsoleLogs). Each invocation uses its own HCS owner, so its
// compute systems stay outside the inventory of an installed agent and of
// other fixtures on the same host.
const (
	envKernel           = "OWNSAND_HV_TEST_KERNEL"
	envLifecycleRootfs  = "OWNSAND_HV_TEST_ROOTFS"
	envDiskSizingRootfs = "OWNSAND_HV_TEST_DISK_SIZING_ROOTFS"
	envOutbound         = "OWNSAND_HV_TEST_OUTBOUND"
	envLANAddr          = "OWNSAND_HV_TEST_LAN_ADDR"
	envStateDir         = "OWNSAND_HV_TEST_STATE_DIR"
)

// outboundEnabled reports whether the OUTBOUND network policy checks are
// opted in. Only the exact value 1 enables them, so an unset variable, 0 and
// any other value skip them.
func outboundEnabled() bool {
	return os.Getenv(envOutbound) == "1"
}

const orgID = "0192f4b6-7c3a-7def-8abc-0123456789ab"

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

type env struct {
	t *testing.T
	m *sandboxes.Manager
	d *ops.Dispatcher
}

func (e *env) create(snapshotID string, memMiB int64, network ownsandv1.NetworkMode) *ownsandv1.SandboxStateEntry {
	e.t.Helper()
	entry, err := e.m.Create(context.Background(), createCommand(snapshotID, memMiB, 2, network))
	if err != nil {
		e.t.Fatalf("create: %v", err)
	}
	if entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		e.t.Fatalf("create: sandbox %v", entry)
	}
	return entry
}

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

// exec runs cmd in the guest under the default 60-second bound and fails the
// test when the guest reports an error.
func (e *env) exec(sandboxID string, cmd ...string) (string, *ownsandv1.ExecExited) {
	e.t.Helper()
	return e.execContext(context.Background(), sandboxID, cmd...)
}

// execContext is exec bounded by parent as well as by the 60-second default,
// so a caller that polls under a deadline never runs a command past it.
func (e *env) execContext(parent context.Context, sandboxID string, cmd ...string) (string, *ownsandv1.ExecExited) {
	e.t.Helper()
	out, exited, err := e.tryExec(parent, sandboxID, cmd...)
	if err != nil {
		e.t.Fatalf("exec error %v", err)
	}
	return out, exited
}

// tryExec runs cmd in the guest and returns the first guest error frame as an
// error instead of failing the test, for a caller that retries.
func (e *env) tryExec(parent context.Context, sandboxID string, cmd ...string) (string, *ownsandv1.ExecExited, error) {
	e.t.Helper()
	id, _ := uuidv7.NewString()
	salt := make([]byte, 32)
	rand.Read(salt)
	s := &sink{}
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	e.d.Handle(ctx, ops.Request{Frame: datapath.MustNewFrame(1, sandboxID, &ownsandv1.ExecRequest{
		OrganizationId: orgID, SandboxId: sandboxID, ExecId: id, Command: cmd, BindingSalt: salt,
	}), SandboxID: sandboxID}, s)
	var out strings.Builder
	var exited *ownsandv1.ExecExited
	for _, f := range s.frames {
		out.Write(f.GetExecEvent().GetStdout().GetData())
		out.Write(f.GetExecEvent().GetStderr().GetData())
		if ex := f.GetExecEvent().GetExited(); ex != nil {
			exited = ex
		}
		if f.GetError() != nil {
			return out.String(), exited, fmt.Errorf("guest error frame: %v", f.GetError())
		}
	}
	return out.String(), exited, nil
}

// writeFile writes data to the absolute guest path through the guest file
// write RPC (one WriteFile call with the finish message) and fails the test
// unless the guest reports the exact finished size.
func (e *env) writeFile(sandboxID, path string, data []byte) {
	e.t.Helper()
	id, _ := uuidv7.NewString()
	salt := make([]byte, 32)
	rand.Read(salt)
	s := &sink{}
	ctx, cancel := context.WithTimeout(e.t.Context(), 60*time.Second)
	defer cancel()
	e.d.Handle(ctx, ops.Request{Frame: datapath.MustNewFrame(1, sandboxID, &ownsandv1.WriteFileRequest{
		OrganizationId: orgID, SandboxId: sandboxID, WriteId: id, Path: path, BindingSalt: salt,
		Data: data, Finish: &ownsandv1.WriteFileFinish{SizeBytes: int64(len(data))},
	}), SandboxID: sandboxID}, s)
	var finished *ownsandv1.WriteFileResponse
	for _, f := range s.frames {
		if f.GetError() != nil {
			e.t.Fatalf("write file error %v", f.GetError())
		}
		if r := f.GetFileWriteResult(); r != nil && r.GetFinished() {
			finished = r
		}
	}
	if finished == nil || finished.GetSizeBytes() != int64(len(data)) {
		e.t.Fatalf("write file: finished result %v, want %d bytes", finished, len(data))
	}
}

// readFile reads the absolute guest path through the guest file read RPC and
// returns its bytes. It fails the test on a guest error, a missing end
// message or an end size that differs from the bytes it received.
func (e *env) readFile(sandboxID, path string) []byte {
	e.t.Helper()
	id, _ := uuidv7.NewString()
	salt := make([]byte, 32)
	rand.Read(salt)
	s := &sink{}
	ctx, cancel := context.WithTimeout(e.t.Context(), 60*time.Second)
	defer cancel()
	e.d.Handle(ctx, ops.Request{Frame: datapath.MustNewFrame(1, sandboxID, &ownsandv1.ReadFileRequest{
		OrganizationId: orgID, SandboxId: sandboxID, ReadId: id, Path: path, BindingSalt: salt,
	}), SandboxID: sandboxID}, s)
	var data []byte
	var end *ownsandv1.FileReadEnd
	for _, f := range s.frames {
		if f.GetError() != nil {
			e.t.Fatalf("read file error %v", f.GetError())
		}
		if chunk := f.GetFileReadEvent().GetChunk(); chunk != nil {
			if chunk.GetOffset() != int64(len(data)) {
				e.t.Fatalf("read file: chunk at offset %d after %d bytes", chunk.GetOffset(), len(data))
			}
			data = append(data, chunk.GetData()...)
		}
		if fe := f.GetFileReadEvent().GetEnd(); fe != nil {
			end = fe
		}
	}
	if end == nil || end.GetSizeBytes() != int64(len(data)) {
		e.t.Fatalf("read file: end message %v after %d bytes", end, len(data))
	}
	return data
}

func execSucceeded(exited *ownsandv1.ExecExited) bool {
	code, ok := exited.GetStatus().(*ownsandv1.ExecExited_ExitCode)
	return ok && code != nil && code.ExitCode == 0
}

// hostLANAddress returns the host LAN address that the OUTBOUND policy must
// block (the override, or the first eligible interface address). When there is
// none, the address is empty and reason says why.
func hostLANAddress() (addr, reason string) {
	addrs, err := net.InterfaceAddrs()
	return pickHostLANAddress(os.Getenv(envLANAddr), addrs, err)
}

// consoleTail returns the last 4096 bytes of a console log, for diagnostics.
func consoleTail(b []byte) []byte {
	return b[max(len(b)-4096, 0):]
}

// consoleMarkerWait bounds the wait for a marker in console.log, and
// consoleLogPoll is the pause between two looks at the console logs.
const (
	consoleMarkerWait = 30 * time.Second
	consoleLogPoll    = 100 * time.Millisecond
)

// waitForConsoleMarker reads the console log at path until it contains marker
// or ctx ends. The runtime copies the COM1 output on its own goroutine, so the
// log can be behind a guest that already answers exec requests.
func waitForConsoleMarker(ctx context.Context, path, marker string) error {
	for {
		b, err := os.ReadFile(path)
		if bytes.Contains(b, []byte(marker)) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s has no %q (%d bytes, last read error %v, tail %q): %w", path, marker, len(b), err, consoleTail(b), ctx.Err())
		case <-time.After(consoleLogPoll):
		}
	}
}

// logFailedVMConsoles logs the end of each VM console after a test failure.
// Register it after the runtime close cleanup, or defer it so it runs before
// the resource cleanups, because Runtime.Close removes the VM directories.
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

func TestHyperVIntegration(t *testing.T) {
	t.Parallel()
	testHyperVIntegration(t, envLifecycleRootfs, false)
}

func TestHyperVLinuxBaseDiskSizing(t *testing.T) {
	t.Parallel()
	testHyperVIntegration(t, envDiskSizingRootfs, true)
}

func TestHyperVOutboundGate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		value  string
		unset  bool
		expect bool
	}{
		{name: "unset", unset: true},
		{name: "empty", value: ""},
		{name: "zero", value: "0"},
		{name: "false", value: "false"},
		{name: "whitespace", value: " "},
		{name: "padded one", value: " 1 "},
		{name: "one", value: "1", expect: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envOutbound, tc.value)
			if tc.unset {
				if err := os.Unsetenv(envOutbound); err != nil {
					t.Fatal(err)
				}
			}
			if got := outboundEnabled(); got != tc.expect {
				t.Fatalf("outboundEnabled() with %s=%q (unset=%t) = %t, want %t", envOutbound, tc.value, tc.unset, got, tc.expect)
			}
		})
	}
}

// newLinuxFixture opens the state, scoped runtime and manager of a Linux
// lifecycle fixture. rootfsEnv selects the root file system variable of the
// test. newRuntime replaces hcsrt.New in tests; the fixtures pass nil.
func newLinuxFixture(t *testing.T, rootfsEnv string, newRuntime func(hcsrt.Options) (vmruntime.Runtime, error)) *fixtureSetup {
	t.Helper()
	kernel, rootfs := os.Getenv(envKernel), os.Getenv(rootfsEnv)
	if kernel == "" || rootfs == "" {
		t.Skipf("set %s and %s and run the test binary elevated to boot real VMs", envKernel, rootfsEnv)
	}
	return newFixtureSetup(t, fixtureSetupOptions{
		Logger:     fixtureLogger(),
		Runtime:    hcsrt.Options{Kernel: kernel, Rootfs: rootfs},
		NewRuntime: newRuntime,
	})
}

// checkExplicitSnapshot changes the post-flush marker again so a stale
// copy of the temporary snapshot cannot satisfy this test.
func (e *env) checkExplicitSnapshot(rt vmruntime.Runtime, source string, windowsGuest bool, restore func(string) string) {
	t := e.t
	t.Helper()
	path, want := "/root/late", "explicit\n"
	command := []string{"/bin/sh", "-c", "echo explicit > /root/late"}
	if windowsGuest {
		path, want = `C:\late.txt`, "explicit\r\n"
		command = []string{"cmd.exe", "/c", `echo explicit>C:\late.txt`}
	}
	checkWrite := hcsrt.InjectBufferedWrite(t, rt, command)
	if _, err := e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: source}); err != nil {
		t.Fatal(err)
	}
	checkWrite()
	id, _ := uuidv7.NewString()
	if _, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: id, SandboxId: source}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Resume(t.Context(), &ownsandv1.ResumeSandboxCommand{SandboxId: source}); err != nil {
		t.Fatal(err)
	}
	cold := restore(id)
	if got := string(e.readFile(cold, path)); got != want {
		t.Fatalf("explicit pause marker = %q, want %q", got, want)
	}
	if _, err := e.m.Delete(t.Context(), &ownsandv1.DeleteSandboxCommand{SandboxId: cold}); err != nil {
		t.Fatal(err)
	}
}

func testHyperVIntegration(t *testing.T, rootfsEnv string, diskSizing bool) {
	setup := newLinuxFixture(t, rootfsEnv, nil)
	kernel, rootfs := os.Getenv(envKernel), os.Getenv(rootfsEnv)
	logger, st, vmsDir, rt, m := setup.Logger, setup.Store, setup.VMsDir, setup.Runtime, setup.Manager
	caps := rt.Capabilities(context.Background())
	for _, c := range caps.Checks {
		t.Logf("check %s passed=%v: %s", c.GetCheckId(), c.GetPassed(), c.GetDetail())
	}
	if len(caps.BaseImages) != 1 || caps.BaseImages[0] != ownsandv1.BaseImage_BASE_IMAGE_LINUX || len(caps.GuestOSes) != 2 {
		t.Fatalf("capabilities %+v", caps.Checks)
	}
	d, err := ops.New(m, st, ops.Options{Logger: logger})
	// A persistence failure can return both a dispatcher and an error.
	if d != nil {
		t.Cleanup(d.Close)
	}
	if err != nil {
		t.Fatal(err)
	}
	m.SetExecTracker(d)
	e := &env{t: t, m: m, d: d}
	if diskSizing {
		e.checkBaseDiskSizing(rt, rootfs, vmsDir)
		return
	}
	checkDiskSize := func(sandboxID string) {
		t.Helper()
		out, ex := e.exec(sandboxID, "/bin/cat", "/sys/block/sda/size")
		sectors, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
		if !execSucceeded(ex) || err != nil || sectors != (2<<30)/512 {
			t.Fatalf("sandbox %s disk sectors = %q, terminal event %v, want %d", sandboxID, out, ex, (2<<30)/512)
		}
	}

	start := time.Now()
	sb := e.create("", 512, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	t.Logf("cold boot took %v", time.Since(start))
	if sb.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE {
		t.Fatalf("sandbox %v", sb)
	}
	checkDiskSize(sb.GetSandboxId())
	worker := checkSandboxDiskACL(t, filepath.Join(vmsDir, sb.GetSandboxId()), "disk.vhd")
	aces := vmACEs(t, kernel)
	if len(aces) != 1 || aces[0].kind != vmacl.WorkerGroup || aces[0].mask != vmacl.ReadExecute {
		t.Fatalf("shared kernel must have only the VM group read/execute grant: %+v", aces)
	}
	out, ex := e.exec(sb.GetSandboxId(), "/bin/sh", "-c", "echo hello; uname -sm; echo state > /root/marker; df -k / | tail -1; ls /sys/class/net")
	if !execSucceeded(ex) || !strings.Contains(out, "hello\nLinux x86_64\n") {
		t.Fatalf("exec output %q exited %q", out, ex)
	}
	t.Logf("guest: %s", strings.TrimSpace(out))
	// The runtime copies the COM1 output (the kernel console) of the VM to
	// console.log as a client of the port's named pipe.
	consoleCtx, cancelConsole := context.WithTimeout(t.Context(), consoleMarkerWait)
	defer cancelConsole()
	if err := waitForConsoleMarker(consoleCtx, filepath.Join(vmsDir, sb.GetSandboxId(), "console.log"), "Linux version"); err != nil {
		t.Fatalf("console.log has no kernel output: %v", err)
	}
	// The root file system grew to the 2 GiB disk at boot (the base image
	// is 512 MiB): more than 1.5 GiB in 1 KiB blocks.
	fields := strings.Fields(strings.Split(out, "\n")[2])
	if len(fields) < 2 {
		t.Fatalf("df output %q", out)
	}
	if blocks, err := strconv.ParseInt(fields[1], 10, 64); err != nil || blocks < 1536*1024 {
		t.Fatalf("root file system did not grow: %q", out)
	}
	// A NONE sandbox has no network device.
	if strings.Contains(out, "eth0") {
		t.Fatalf("NONE sandbox has a network device: %q", out)
	}
	start = time.Now()
	if _, err := m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: sb.GetSandboxId()}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: sb.GetSandboxId()}); err != nil {
		t.Fatal(err)
	}
	t.Logf("pause and resume took %v", time.Since(start))
	if out, ex := e.exec(sb.GetSandboxId(), "/bin/cat", "/root/marker"); !execSucceeded(ex) || out != "state\n" {
		t.Fatalf("after resume: marker %q, terminal event %v", out, ex)
	}
	checkWrite := hcsrt.InjectBufferedWrite(t, rt, []string{"/bin/sh", "-c", "echo temporary > /root/late"})
	snapID, _ := uuidv7.NewString()
	start = time.Now()
	snap, err := m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sb.GetSandboxId()})
	if err != nil {
		t.Fatalf("snapshot %v %v", snap, err)
	}
	checkWrite()
	t.Logf("snapshot took %v (memory state: %v)", time.Since(start), snap.GetHasMemoryState())
	if snap.GetHasMemoryState() {
		t.Fatal("Hyper-V snapshots are disk-only in this version")
	}
	// The source sandbox still runs after the snapshot.
	if out, ex := e.exec(sb.GetSandboxId(), "/bin/cat", "/root/marker"); !execSucceeded(ex) || out != "state\n" {
		t.Fatalf("after snapshot: marker %q, terminal event %v", out, ex)
	}
	start = time.Now()
	cold := e.create(snapID, 1024, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	t.Logf("create from snapshot took %v (%v)", time.Since(start), cold.GetRestorePath())
	if cold.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT {
		t.Fatalf("restore path %v", cold.GetRestorePath())
	}
	checkDiskSize(cold.GetSandboxId())
	if got := checkSandboxDiskACL(t, filepath.Join(vmsDir, cold.GetSandboxId()), "disk.vhd"); got == worker {
		t.Fatalf("source and restored disk grant the same worker SID %s", got)
	}
	if out, ex := e.exec(cold.GetSandboxId(), "/bin/cat", "/root/marker"); !execSucceeded(ex) || out != "state\n" {
		t.Fatalf("sandbox from snapshot: marker %q, terminal event %v", out, ex)
	}
	if got := string(e.readFile(cold.GetSandboxId(), "/root/late")); got != "temporary\n" {
		t.Fatalf("temporary pause marker = %q", got)
	}
	e.checkExplicitSnapshot(rt, sb.GetSandboxId(), false, func(snapshotID string) string {
		return e.create(snapshotID, 512, ownsandv1.NetworkMode_NETWORK_MODE_NONE).GetSandboxId()
	})
	ids := []string{sb.GetSandboxId(), cold.GetSandboxId()}

	if outboundEnabled() {
		// A host HTTP server on every interface: a probe that reaches it
		// prints REACHED, so BLOCKED shows the policy, not a closed port.
		ln, err := net.Listen("tcp4", "0.0.0.0:0")
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "host") })}
		go srv.Serve(ln)
		t.Cleanup(func() { srv.Close() })
		port := ln.Addr().(*net.TCPAddr).Port
		lan, lanReason := hostLANAddress()
		if lan == "" {
			// The test cannot reach a LAN address of the host, so the host LAN
			// case does not run. Name it, so the result does not read as a
			// pass that covers it. The other cases keep running.
			t.Logf("NOT PERFORMED: host LAN case (host-to-server reachability check and the OUTBOUND guest block of the host LAN address): %s; set %s to run it", lanReason, envLANAddr)
		} else {
			if c, err := net.DialTimeout("tcp", net.JoinHostPort(lan, strconv.Itoa(port)), 3*time.Second); err != nil {
				t.Fatalf("the host itself cannot reach its server on %s: %v", lan, err)
			} else {
				c.Close()
			}
		}
		start = time.Now()
		ob := e.create("", 512, ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND)
		t.Logf("OUTBOUND cold boot took %v", time.Since(start))
		ids = append(ids, ob.GetSandboxId())
		out, ex := e.exec(ob.GetSandboxId(), "/bin/sh", "-c", "ls /sys/class/net; cat /etc/resolv.conf; wget -q -T 10 -O /dev/null http://example.com/ && echo INTERNET_OK")
		if !strings.Contains(out, "INTERNET_OK") {
			t.Fatalf("OUTBOUND sandbox cannot reach the internet: %q %v", out, ex)
		}
		t.Logf("OUTBOUND guest: %s", strings.TrimSpace(out))
		for _, target := range []string{
			net.JoinHostPort(lan, strconv.Itoa(port)),
			net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
			"169.254.169.254:80",
			"10.0.0.1:80",
		} {
			if lan == "" && strings.HasPrefix(target, ":") {
				continue // The host LAN case, reported above.
			}
			out, _ := e.exec(ob.GetSandboxId(), "/bin/sh", "-c", fmt.Sprintf("wget -q -T 3 -O /dev/null http://%s/ && echo REACHED || echo BLOCKED", target))
			if !strings.Contains(out, "BLOCKED") {
				t.Fatalf("OUTBOUND sandbox reached %s: %q", target, out)
			}
			t.Logf("OUTBOUND sandbox is blocked from %s", target)
		}
	}

	for _, id := range ids {
		if en, err := m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
			t.Fatalf("delete %v %v", en, err)
		}
	}
	// The inventory must succeed: a failed enumeration is not proof that no VM runs.
	ids, err = rt.Running(context.Background())
	if err != nil {
		t.Fatalf("list running VMs: %v", err)
	}
	if len(ids) != 0 {
		t.Fatalf("VMs still run: %v", ids)
	}
}

func (e *env) checkBaseDiskSizing(rt vmruntime.Runtime, rootfs, vmsDir string) {
	e.t.Helper()
	digest := func() [sha256.Size]byte {
		file, err := os.Open(rootfs)
		if err != nil {
			e.t.Fatal(err)
		}
		defer file.Close()
		hash := sha256.New()
		n, err := io.Copy(hash, file)
		if err != nil || n != 2<<30 {
			e.t.Fatalf("read base image: %d bytes, want 2 GiB, error %v", n, err)
		}
		return [sha256.Size]byte(hash.Sum(nil))
	}
	original := digest()
	ctx := e.t.Context()
	cmd := createCommand("", 512, 1, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	cmd.Limits.DiskGib = 1
	entry, err := e.m.Create(ctx, cmd)
	var commandErr *sandboxes.CommandError
	if !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION ||
		entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED ||
		entry.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		e.t.Fatalf("undersized create: entry %v, error %v", entry, err)
	}
	if ids, err := rt.Running(ctx); err != nil || len(ids) != 0 {
		e.t.Fatalf("running VMs after undersized create: %v, error %v", ids, err)
	}
	if _, err := os.Stat(filepath.Join(vmsDir, cmd.GetSandboxId())); !errors.Is(err, os.ErrNotExist) {
		e.t.Fatalf("undersized create left a VM directory: %v", err)
	}
	// A failed runtime create records pending cleanup, and Busy reports it
	// until it finishes. Tick starts the cleanup in the background, so wait
	// for it within a bound before the check for an idle manager.
	e.m.Tick(ctx, false)
	cleanupDeadline := time.Now().Add(5 * time.Second)
	for e.m.Busy() && time.Now().Before(cleanupDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if e.m.Busy() {
		e.t.Fatal("undersized create left an active sandbox")
	}
	for _, diskGiB := range []int64{2, 3} {
		cmd := createCommand("", 512, diskGiB, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
		cmd.Limits.DiskGib = diskGiB
		entry, err := e.m.Create(ctx, cmd)
		if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			e.t.Fatalf("create with %d GiB: entry %v, error %v", diskGiB, entry, err)
		}
		id := cmd.GetSandboxId()
		out, ex := e.exec(id, "/bin/cat", "/sys/block/sda/size")
		want := strconv.FormatInt((diskGiB<<30)/512, 10)
		if !execSucceeded(ex) || strings.TrimSpace(out) != want {
			e.t.Fatalf("guest disk sectors = %q, want %s, exit %v", out, want, ex)
		}
		if entry, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil ||
			entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
			e.t.Fatalf("delete: entry %v, error %v", entry, err)
		}
	}
	if digest() != original {
		e.t.Fatal("the base image changed")
	}
}
