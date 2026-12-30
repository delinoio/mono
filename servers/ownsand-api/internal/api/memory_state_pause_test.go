// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// pauseFixture is one device with 4 vCPUs, 8192 MiB and 100 GiB.
type pauseFixture struct {
	env   *testenv.Env
	org   *testenv.Org
	dev   *testenv.Device
	agent *testenv.FakeAgent
}

func newPauseFixture(t *testing.T, saves bool, opts ...testenv.Option) *pauseFixture {
	t.Helper()
	return newPauseFixtureOn(t, saves, ownsandv1.HostOs_HOST_OS_LINUX, opts...)
}

func newPauseFixtureOn(t *testing.T, saves bool, hostOS ownsandv1.HostOs, opts ...testenv.Option) *pauseFixture {
	t.Helper()
	env := testenv.New(t, opts...)
	f := &pauseFixture{env: env, org: env.NewOrg("alice")}
	f.dev = env.EnrollDeviceT(t, f.org.ID, f.org.OwnerClient, hostOS, ownsandv1.Arch_ARCH_AMD64)
	f.setLimits(t, &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 100})
	f.agent = env.NewFakeAgentT(t, f.dev)
	f.agent.HostOS = hostOS
	if saves {
		f.agent.EnableMemoryStatePause()
	}
	f.agent.Connect()
	return f
}

func (f *pauseFixture) setLimits(t *testing.T, limits *ownsandv1.DeviceLimits) {
	t.Helper()
	if _, err := f.org.OwnerClient.Device.ReplaceDeviceLimits(t.Context(), connect.NewRequest(&ownsandv1.ReplaceDeviceLimitsRequest{
		OrganizationId: f.org.ID, DeviceId: f.dev.ID, Limits: limitsInput(limits)})); err != nil {
		t.Fatal(err)
	}
}

func (f *pauseFixture) create(ctx context.Context, vcpus int32, memoryMiB int64) (string, error) {
	req := createReq(f.org.ID)
	req.Resources = &ownsandv1.Resources{VcpuCount: vcpus, MemoryMib: memoryMiB, DiskGib: 10}
	res, err := f.org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
	if err != nil {
		return "", err
	}
	return res.Msg.GetSandbox().GetSandboxId(), nil
}

func (f *pauseFixture) mustCreate(t *testing.T, vcpus int32, memoryMiB int64) string {
	t.Helper()
	id, err := f.create(t.Context(), vcpus, memoryMiB)
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	return id
}

func (f *pauseFixture) mustPause(t *testing.T, id string) {
	t.Helper()
	res, err := f.org.OwnerClient.Sandbox.PauseSandbox(t.Context(), connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: f.org.ID, SandboxId: id}))
	if err != nil || res.Msg.GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("pause = %v, %v", res, err)
	}
}

func (f *pauseFixture) resume(ctx context.Context, id string) error {
	_, err := f.org.OwnerClient.Sandbox.ResumeSandbox(ctx, connect.NewRequest(&ownsandv1.ResumeSandboxRequest{OrganizationId: f.org.ID, SandboxId: id}))
	return err
}

func (f *pauseFixture) state(t *testing.T, id string) ownsandv1.SandboxState {
	t.Helper()
	return getSandbox(t, f.org.OwnerClient, f.org.ID, id).GetState()
}

// requireAllocation checks GetDevice and ListDevices.
func (f *pauseFixture) requireAllocation(t *testing.T, vcpus, memoryMiB, diskGiB int64) {
	t.Helper()
	got, err := f.org.OwnerClient.Device.GetDevice(t.Context(), connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: f.org.ID, DeviceId: f.dev.ID}))
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.org.OwnerClient.Device.ListDevices(t.Context(), connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: f.org.ID}))
	if err != nil || len(list.Msg.GetDevices()) != 1 {
		t.Fatalf("ListDevices = %v, %v", list, err)
	}
	for _, d := range []*ownsandv1.Device{got.Msg.GetDevice(), list.Msg.GetDevices()[0]} {
		if a := d.GetAllocation(); a.GetVcpuTotalCount() != vcpus || a.GetMemoryMib() != memoryMiB || a.GetDiskGib() != diskGiB {
			t.Fatalf("allocation = %v, want %d vCPUs, %d MiB, %d GiB", a, vcpus, memoryMiB, diskGiB)
		}
	}
}

// reservation returns the commands that hold the resume reservation, separated by
// commas, or "".
func (f *pauseFixture) reservation(t *testing.T, id string) string {
	t.Helper()
	var command string
	if err := f.env.DB.Pool.QueryRow(t.Context(), "SELECT array_to_string(resume_reservation_command_ids, ',') FROM sandboxes WHERE sandbox_id = $1", id).Scan(&command); err != nil {
		t.Fatal(err)
	}
	return command
}

func requireConnectCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	if got := testenv.Code(err); got != want {
		t.Fatalf("code = %v (%v), want %v", got, err, want)
	}
}

func onResume(answer func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult) func(*testenv.FakeAgent, *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
	return func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetResumeSandbox() != nil {
			return answer(a, cmd)
		}
		return a.DefaultAnswer(cmd)
	}
}

// A sandbox paused to disk frees its vCPUs and memory, and a resume needs them
// again.
func TestPausedSandboxReleasesComputeAndResumeReservesIt(t *testing.T) {
	t.Parallel()
	f := newPauseFixture(t, true)
	first := f.mustCreate(t, 4, 5000)
	f.requireAllocation(t, 4, 5000, 10)
	_, err := f.create(t.Context(), 1, 512)
	requireConnectCode(t, err, connect.CodeUnavailable)

	f.mustPause(t, first)
	f.requireAllocation(t, 0, 0, 15) // 10 GiB of disk and 5000 MiB of memory state.
	second := f.mustCreate(t, 3, 1024)
	f.requireAllocation(t, 3, 1024, 25)

	commands := len(f.agent.Commands())
	requireConnectCode(t, f.resume(t.Context(), first), connect.CodeUnavailable)
	if s := f.state(t, first); s != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || f.reservation(t, first) != "" || len(f.agent.Commands()) != commands {
		t.Fatalf("a refused resume changed the sandbox: %v, reservation %q, %d new commands", s, f.reservation(t, first), len(f.agent.Commands())-commands)
	}
	f.requireAllocation(t, 3, 1024, 25)

	f.mustPause(t, second)
	// The reservation holds the capacity while the agent restores the sandbox.
	f.agent.SetOnCommand(onResume(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		f.requireAllocation(t, 4, 5000, 26)
		if f.reservation(t, first) != cmd.GetCommandId() {
			t.Errorf("reservation = %q, want the resume command %q", f.reservation(t, first), cmd.GetCommandId())
		}
		return a.DefaultAnswer(cmd)
	}))
	if err := f.resume(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	f.requireAllocation(t, 4, 5000, 21)
	if r := f.reservation(t, first); r != "" {
		t.Fatalf("the resumed sandbox keeps the reservation %q", r)
	}
	// Memory alone can also refuse a resume.
	f.setLimits(t, &ownsandv1.DeviceLimits{VcpuCount: 8, MemoryMib: 5500, DiskGib: 100, VcpuOvercommitPercent: 100})
	requireConnectCode(t, f.resume(t.Context(), second), connect.CodeUnavailable)
}

// The resume uses the free capacity rule of a create, including the vCPU
// overcommit and limits below the size of the sandbox.
func TestResumeFollowsTheOvercommit(t *testing.T) {
	t.Parallel()
	f := newPauseFixture(t, true)
	first := f.mustCreate(t, 4, 1024)
	f.mustPause(t, first)
	f.mustCreate(t, 3, 1024)
	requireConnectCode(t, f.resume(t.Context(), first), connect.CodeUnavailable)
	f.setLimits(t, &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 175})
	if err := f.resume(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	f.mustPause(t, first)
	f.setLimits(t, &ownsandv1.DeviceLimits{VcpuCount: 3, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 400})
	requireConnectCode(t, f.resume(t.Context(), first), connect.CodeUnavailable)
}

// An agent without the memory-state pause keeps the VM in memory, so the paused
// sandbox keeps its allocation and a resume needs no free capacity.
func TestLegacyPauseKeepsTheAllocation(t *testing.T) {
	t.Parallel()
	f := newPauseFixture(t, false)
	id := f.mustCreate(t, 4, 5000)
	f.mustPause(t, id)
	f.requireAllocation(t, 4, 5000, 10)
	_, err := f.create(t.Context(), 1, 512)
	requireConnectCode(t, err, connect.CodeUnavailable)
	f.setLimits(t, &ownsandv1.DeviceLimits{VcpuCount: 1, MemoryMib: 1024, DiskGib: 100, VcpuOvercommitPercent: 100})
	if err := f.resume(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	f.requireAllocation(t, 4, 5000, 10)
}

// The memory state of a Hyper-V sandbox has its rounded memory size.
func TestMemoryStateDiskUsesTheEffectiveMemory(t *testing.T) {
	t.Parallel()
	f := newPauseFixtureOn(t, true, ownsandv1.HostOs_HOST_OS_WINDOWS)
	even := f.mustCreate(t, 1, 2047)
	f.mustPause(t, even)
	f.requireAllocation(t, 0, 0, 12)
	odd := f.mustCreate(t, 1, 1025)
	f.requireAllocation(t, 1, 1026, 22)
	f.mustPause(t, odd)
	f.requireAllocation(t, 0, 0, 24)
	// The disk of the memory state also counts for the placement.
	f.setLimits(t, &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 8192, DiskGib: 33, VcpuOvercommitPercent: 100})
	_, err := f.create(t.Context(), 1, 512)
	requireConnectCode(t, err, connect.CodeUnavailable)
}

func TestFailedResumeReleasesTheReservation(t *testing.T) {
	t.Parallel()
	f := newPauseFixture(t, true)
	id := f.mustCreate(t, 4, 1024)
	f.mustPause(t, id)
	f.agent.SetOnCommand(onResume(func(a *testenv.FakeAgent, _ *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		return &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: "an update installs"},
			Result: &ownsandv1.AgentCommandResult_Sandbox{Sandbox: &ownsandv1.SandboxCommandResult{Sandbox: a.Sandbox(id)}}}
	}))
	requireConnectCode(t, f.resume(t.Context(), id), connect.CodeUnavailable)
	if r := f.reservation(t, id); r != "" {
		t.Fatalf("the failed resume keeps the reservation %q", r)
	}
	f.requireAllocation(t, 0, 0, 11)
	f.mustCreate(t, 4, 1024)
}

// A resume that never reaches the agent releases its reservation.
func TestUnsentResumeReleasesTheReservation(t *testing.T) {
	t.Parallel()
	f := newPauseFixture(t, true)
	f.env.App.Service.Hub.QueueFullWait = committedStateQueueFullWait
	id := f.mustCreate(t, 4, 1024)
	f.mustPause(t, id)
	saturate(t, f.env, f.agent)
	waits := observeQueueFullWait(t, f.env, f.agent)
	_, err := f.org.OwnerClient.Sandbox.ResumeSandbox(t.Context(), withServerDeadline(connect.NewRequest(&ownsandv1.ResumeSandboxRequest{OrganizationId: f.org.ID, SandboxId: id})))
	assertQueueFullWaitObserved(t, waits)
	requireConnectCode(t, err, connect.CodeDeadlineExceeded)
	assertChannelOpen(t, f.agent)
	if r := f.reservation(t, id); r != "" {
		t.Fatalf("the unsent resume keeps the reservation %q", r)
	}
}

// reserved returns the number of commands that hold the resume reservation.
func (f *pauseFixture) reserved(t *testing.T, id string) int {
	t.Helper()
	commands := f.reservation(t, id)
	if commands == "" {
		return 0
	}
	return strings.Count(commands, ",") + 1
}

// Resumes of one sandbox that overlap and never reach the agent release the
// reservation in every order.
func TestOverlappingUnsentResumesReleaseTheReservation(t *testing.T) {
	t.Parallel()
	for name, firstEndsFirst := range map[string]bool{"the first one ends first": true, "the second one ends first": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPauseFixture(t, true)
			f.env.App.Service.Hub.QueueFullWait = committedStateQueueFullWait
			id := f.mustCreate(t, 4, 1024)
			f.mustPause(t, id)
			saturate(t, f.env, f.agent)
			resume := func(reserved int) context.CancelFunc {
				ctx, cancel := context.WithCancel(t.Context())
				go func() { _ = f.resume(ctx, id) }()
				testenv.Eventually(t, "the reservation of the waiting resume", func() bool { return f.reserved(t, id) == reserved })
				return cancel
			}
			first, second := resume(1), resume(2)
			if !firstEndsFirst {
				first, second = second, first
			}
			first()
			testenv.Eventually(t, "the release of the first canceled resume", func() bool { return f.reserved(t, id) == 1 })
			f.requireAllocation(t, 4, 1024, 11)
			second()
			testenv.Eventually(t, "the release of the second canceled resume", func() bool { return f.reserved(t, id) == 0 })
			f.requireAllocation(t, 0, 0, 11)
			assertChannelOpen(t, f.agent)
		})
	}
}

// The result of one resume leaves the reservation of another resume that the
// agent has not answered yet.
func TestOverlappingResumeResultsSettleTheirOwnReservation(t *testing.T) {
	t.Parallel()
	f := newPauseFixture(t, true)
	id := f.mustCreate(t, 4, 1024)
	f.mustPause(t, id)
	commands := make(chan string, 2)
	f.agent.SetOnCommand(onResume(func(_ *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		commands <- cmd.GetCommandId()
		return nil
	}))
	done := make(chan error, 2)
	var sent []string
	for range 2 {
		go func() { done <- f.resume(t.Context(), id) }()
		sent = append(sent, <-commands)
	}
	for i, command := range sent {
		f.agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{CommandId: command,
			Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "device vCPU limit reached"}}}})
		f.agent.Eventually("the settled resume", func() bool { return f.reservation(t, id) == strings.Join(sent[i+1:], ",") })
		requireConnectCode(t, <-done, connect.CodeResourceExhausted)
	}
	f.requireAllocation(t, 0, 0, 11)
}

// A newer revision that still describes the saved pause, such as a delayed report
// of the idle deadline, arrives while the agent restores the sandbox. It is not
// the outcome of the resume, so the reservation stays until the outcome arrives.
func TestPausedRevisionKeepsTheResumeReservation(t *testing.T) {
	t.Parallel()
	for name, resumed := range map[string]bool{"the resume succeeds": true, "the resume fails": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPauseFixture(t, true)
			id := f.mustCreate(t, 4, 1024)
			f.mustPause(t, id)
			f.agent.SetOnCommand(onResume(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
				e := a.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED)
				if !e.GetMemoryStateSaved() {
					t.Error("the update does not describe a saved pause")
				}
				a.SendUpdate(e)
				a.Eventually("the applied paused revision", func() bool {
					var counter uint64
					err := f.env.DB.Pool.QueryRow(t.Context(), "SELECT revision_counter FROM sandboxes WHERE sandbox_id = $1", id).Scan(&counter)
					return err == nil && counter == e.GetRevision().GetCounter()
				})
				if r := f.reservation(t, id); r != cmd.GetCommandId() {
					t.Errorf("reservation = %q, want the resume command %q", r, cmd.GetCommandId())
				}
				_, err := f.create(t.Context(), 1, 512)
				if got := testenv.Code(err); got != connect.CodeUnavailable {
					t.Errorf("create during the resume = %v (%v), want unavailable", got, err)
				}
				if resumed {
					return a.DefaultAnswer(cmd)
				}
				return &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: "an update installs"},
					Result: &ownsandv1.AgentCommandResult_Sandbox{Sandbox: &ownsandv1.SandboxCommandResult{Sandbox: e}}}
			}))
			err := f.resume(t.Context(), id)
			if r := f.reservation(t, id); r != "" {
				t.Fatalf("the settled resume keeps the reservation %q", r)
			}
			if resumed {
				if err != nil {
					t.Fatal(err)
				}
				f.requireAllocation(t, 4, 1024, 10)
				return
			}
			requireConnectCode(t, err, connect.CodeUnavailable)
			f.requireAllocation(t, 0, 0, 11)
		})
	}
}

// A pause can run between two resumes that overlap. The RUNNING revision of the
// first resume and its result are not the outcome of the second one, so the
// paused sandbox stays in the allocation until the second resume ends.
func TestPauseBetweenOverlappingResumesKeepsTheReservation(t *testing.T) {
	t.Parallel()
	for name, resumed := range map[string]bool{"the second resume succeeds": true, "the second resume fails": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPauseFixture(t, true)
			id := f.mustCreate(t, 4, 1024)
			f.mustPause(t, id)
			commands := make(chan *ownsandv1.AgentCommand, 2)
			f.agent.SetOnCommand(onResume(func(_ *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
				commands <- cmd
				return nil
			}))
			answer := func(cmd *ownsandv1.AgentCommand, res *ownsandv1.AgentCommandResult) {
				res.CommandId = cmd.GetCommandId()
				f.agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: res}})
			}
			firstDone, secondDone := make(chan error, 1), make(chan error, 1)
			go func() { firstDone <- f.resume(t.Context(), id) }()
			first := <-commands
			go func() { secondDone <- f.resume(t.Context(), id) }()
			second := <-commands

			result := f.agent.DefaultAnswer(first)
			f.agent.SendUpdate(f.agent.Sandbox(id))
			waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
			if got, want := f.reservation(t, id), first.GetCommandId()+","+second.GetCommandId(); got != want {
				t.Fatalf("reservation after the running revision = %q, want %q", got, want)
			}
			f.requireAllocation(t, 4, 1024, 10)
			answer(first, result)
			if err := <-firstDone; err != nil {
				t.Fatal(err)
			}

			f.mustPause(t, id)
			if got := f.reservation(t, id); got != second.GetCommandId() {
				t.Fatalf("reservation after the pause = %q, want the second resume %q", got, second.GetCommandId())
			}
			f.requireAllocation(t, 4, 1024, 11)
			_, err := f.create(t.Context(), 1, 512)
			requireConnectCode(t, err, connect.CodeUnavailable)

			if resumed {
				answer(second, f.agent.DefaultAnswer(second))
				if err := <-secondDone; err != nil {
					t.Fatal(err)
				}
				f.requireAllocation(t, 4, 1024, 10)
			} else {
				answer(second, &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "device vCPU limit reached"}})
				requireConnectCode(t, <-secondDone, connect.CodeResourceExhausted)
				f.requireAllocation(t, 0, 0, 11)
			}
			if got := f.reservation(t, id); got != "" {
				t.Fatalf("the settled resumes keep the reservation %q", got)
			}
		})
	}
}

// A resume can arrive while the agent still saves the memory state, so the
// stored state is RUNNING. The agent then runs it after the pause, and the paused
// sandbox stays in the allocation until the resume ends. The tracked resume does
// not charge the running sandbox twice.
func TestResumeDuringThePauseKeepsTheAllocation(t *testing.T) {
	t.Parallel()
	for name, resumed := range map[string]bool{"the resume succeeds": true, "the resume fails": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPauseFixture(t, true)
			id := f.mustCreate(t, 4, 1024)
			pauses, resumes := make(chan *ownsandv1.AgentCommand, 1), make(chan *ownsandv1.AgentCommand, 1)
			f.agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
				switch {
				case cmd.GetPauseSandbox() != nil:
					pauses <- cmd
				case cmd.GetResumeSandbox() != nil:
					resumes <- cmd
				default:
					return a.DefaultAnswer(cmd)
				}
				return nil
			})
			answer := func(cmd *ownsandv1.AgentCommand, res *ownsandv1.AgentCommandResult) {
				res.CommandId = cmd.GetCommandId()
				f.agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: res}})
			}
			pauseDone, resumeDone := make(chan error, 1), make(chan error, 1)
			go func() {
				_, err := f.org.OwnerClient.Sandbox.PauseSandbox(t.Context(), connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: f.org.ID, SandboxId: id}))
				pauseDone <- err
			}()
			pause := <-pauses
			go func() { resumeDone <- f.resume(t.Context(), id) }()
			resume := <-resumes
			if got := f.reservation(t, id); got != resume.GetCommandId() {
				t.Fatalf("reservation during the pause = %q, want the resume %q", got, resume.GetCommandId())
			}
			f.requireAllocation(t, 4, 1024, 10)

			answer(pause, f.agent.DefaultAnswer(pause))
			if err := <-pauseDone; err != nil {
				t.Fatal(err)
			}
			f.requireAllocation(t, 4, 1024, 11)
			_, err := f.create(t.Context(), 1, 512)
			requireConnectCode(t, err, connect.CodeUnavailable)

			if resumed {
				answer(resume, f.agent.DefaultAnswer(resume))
				if err := <-resumeDone; err != nil {
					t.Fatal(err)
				}
				f.requireAllocation(t, 4, 1024, 10)
			} else {
				answer(resume, &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: "an update installs"}})
				requireConnectCode(t, <-resumeDone, connect.CodeUnavailable)
				f.requireAllocation(t, 0, 0, 11)
			}
			if got := f.reservation(t, id); got != "" {
				t.Fatalf("the settled resume keeps the reservation %q", got)
			}
		})
	}
}

// The resume of a sandbox that has a VM needs no free capacity, also when the
// server records its command, and its result removes the command. An agent without
// resume fences gets no record, because the server could not settle a lost result.
func TestResumeOfARunningSandboxNeedsNoCapacity(t *testing.T) {
	t.Parallel()
	for name, saves := range map[string]bool{"the agent has fences": true, "the agent has no fences": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPauseFixture(t, saves)
			id := f.mustCreate(t, 4, 5000)
			f.setLimits(t, &ownsandv1.DeviceLimits{VcpuCount: 1, MemoryMib: 1024, DiskGib: 100, VcpuOvercommitPercent: 100})
			f.agent.SetOnCommand(onResume(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
				want := ""
				if saves {
					want = cmd.GetCommandId()
				}
				if got := f.reservation(t, id); got != want {
					t.Errorf("reservation = %q, want %q", got, want)
				}
				return a.DefaultAnswer(cmd)
			}))
			if err := f.resume(t.Context(), id); err != nil {
				t.Fatal(err)
			}
			if got := f.reservation(t, id); got != "" {
				t.Fatalf("the settled resume keeps the reservation %q", got)
			}
			f.requireAllocation(t, 4, 5000, 10)
		})
	}
}

// A resume whose result is lost keeps its reservation. The report of the next
// channel fences the command, and the answer settles the reservation, also when
// the report describes the resumed sandbox.
func TestLostResumeResultIsFenced(t *testing.T) {
	t.Parallel()
	for name, resumed := range map[string]bool{"the agent resumed the sandbox": true, "the agent did not resume the sandbox": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPauseFixture(t, true)
			id := f.mustCreate(t, 4, 1024)
			f.mustPause(t, id)
			var command string
			f.agent.SetOnCommand(onResume(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
				command = cmd.GetCommandId()
				if resumed {
					a.DefaultAnswer(cmd)
				}
				a.Close()
				return nil
			}))
			requireConnectCode(t, f.resume(t.Context(), id), connect.CodeUnavailable)
			if got := f.reservation(t, id); got != command {
				t.Fatalf("reservation = %q, want the unsettled command %q", got, command)
			}
			fence := make(chan string, 1)
			f.agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
				if c := cmd.GetFenceResume(); c != nil {
					fence <- c.GetResumeCommandId()
				}
				return a.DefaultAnswer(cmd)
			})
			f.agent.Connect()
			select {
			case got := <-fence:
				if got != command {
					t.Fatalf("fence = %q, want %q", got, command)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the unsettled resume was not fenced")
			}
			f.agent.Eventually("the released reservation", func() bool { return f.reservation(t, id) == "" })
			if resumed {
				waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
				f.requireAllocation(t, 4, 1024, 10)
				return
			}
			f.requireAllocation(t, 0, 0, 11)
			if err := f.resume(t.Context(), id); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A resume that outlasts the wait of its RPC keeps the reservation until its
// late result arrives.
func TestLateResumeResultSettlesTheReservation(t *testing.T) {
	t.Parallel()
	f := newPauseFixture(t, true, func(o *app.Options) { o.Timing.CommandWait = 200 * time.Millisecond })
	id := f.mustCreate(t, 4, 1024)
	f.mustPause(t, id)
	release := make(chan struct{})
	f.agent.SetOnCommand(onResume(func(a *testenv.FakeAgent, _ *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		<-release
		return &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "device vCPU limit reached"}}
	}))
	requireConnectCode(t, f.resume(t.Context(), id), connect.CodeUnavailable)
	f.requireAllocation(t, 4, 1024, 11)
	close(release)
	f.agent.Eventually("the released reservation", func() bool { return f.reservation(t, id) == "" })
	if s := f.state(t, id); s != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("state = %v", s)
	}
}

func TestRestoreFailedEndsTheSandbox(t *testing.T) {
	t.Parallel()
	f := newPauseFixture(t, true)
	id := f.mustCreate(t, 4, 1024)
	f.mustPause(t, id)
	f.agent.SetOnCommand(onResume(func(a *testenv.FakeAgent, _ *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		e := a.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED)
		a.SendUpdate(e)
		return &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "not restored"},
			Result: &ownsandv1.AgentCommandResult_Sandbox{Sandbox: &ownsandv1.SandboxCommandResult{Sandbox: e}}}
	}))
	requireConnectCode(t, f.resume(t.Context(), id), connect.CodeInternal)
	sb := waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if sb.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED || f.reservation(t, id) != "" {
		t.Fatalf("sandbox = %v, reservation %q", sb, f.reservation(t, id))
	}
	f.requireAllocation(t, 0, 0, 0)
}

// The full report of a restarted agent keeps a paused sandbox that it lists and
// loses one that it does not list.
func TestAgentRestartKeepsPausedSandbox(t *testing.T) {
	t.Parallel()
	f := newPauseFixture(t, true)
	kept, lost := f.mustCreate(t, 2, 1024), f.mustCreate(t, 2, 1024)
	f.mustPause(t, kept)
	f.mustPause(t, lost)
	f.agent.Close()
	waitState(t, f.org.OwnerClient, f.org.ID, kept, ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE)
	requireConnectCode(t, f.resume(t.Context(), kept), connect.CodeUnavailable)
	if r := f.reservation(t, kept); r != "" {
		t.Fatalf("the resume on an offline device keeps the reservation %q", r)
	}
	f.agent.ForgetSandbox(lost)
	f.agent.Connect()
	if s := f.state(t, kept); s != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("listed paused sandbox = %v", s)
	}
	if sb := getSandbox(t, f.org.OwnerClient, f.org.ID, lost); sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED ||
		sb.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("missing paused sandbox = %v", sb)
	}
	f.requireAllocation(t, 0, 0, 11)
	if err := f.resume(t.Context(), kept); err != nil {
		t.Fatal(err)
	}
}

// A release without the column can store the pause without the saved state, or
// leave stale values. The next report of the same revision corrects them.
func TestStateReportCorrectsStaleMemoryState(t *testing.T) {
	t.Parallel()
	f := newPauseFixture(t, true)
	paused, running := f.mustCreate(t, 2, 1024), f.mustCreate(t, 1, 1024)
	f.mustPause(t, paused)
	if _, err := f.env.DB.Pool.Exec(t.Context(), "UPDATE sandboxes SET memory_state_saved = NOT memory_state_saved"); err != nil {
		t.Fatal(err)
	}
	// The stale value of a running sandbox has no effect.
	f.requireAllocation(t, 3, 2048, 20)
	f.agent.Close()
	waitState(t, f.org.OwnerClient, f.org.ID, running, ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE)
	f.agent.Connect()
	f.requireAllocation(t, 1, 1024, 21)
}

// The billing suspension frees the capacity of its sandboxes, and the recovery
// resumes each one only while the device has room for it.
func TestBillingPauseReleasesCompute(t *testing.T) {
	t.Parallel()
	f := newPauseFixture(t, true)
	first, second := f.mustCreate(t, 2, 1024), f.mustCreate(t, 2, 1024)
	setOrgPhase(t, f.env, f.org, billing.PhaseSuspended)
	enforceBilling(t, f.env)
	for _, id := range []string{first, second} {
		waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	}
	f.requireAllocation(t, 0, 0, 22)

	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
	f.setLimits(t, &ownsandv1.DeviceLimits{VcpuCount: 2, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 100})
	enforceBilling(t, f.env)
	states := map[ownsandv1.SandboxState]int{}
	for _, id := range []string{first, second} {
		states[f.state(t, id)]++
		if f.reservation(t, id) != "" {
			t.Fatalf("sandbox %s keeps a reservation", id)
		}
	}
	if states[ownsandv1.SandboxState_SANDBOX_STATE_RUNNING] != 1 || states[ownsandv1.SandboxState_SANDBOX_STATE_PAUSED] != 1 {
		t.Fatalf("states after the recovery = %v, want one sandbox of each", states)
	}
	f.setLimits(t, &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 100})
	enforceBilling(t, f.env)
	for _, id := range []string{first, second} {
		waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	}
	f.requireAllocation(t, 4, 2048, 20)
}

// Concurrent resumes and creates never use the same free capacity twice.
func TestConcurrentResumesShareTheCapacity(t *testing.T) {
	t.Parallel()
	f := newPauseFixture(t, true)
	var paused []string
	for range 4 {
		id := f.mustCreate(t, 2, 1024)
		f.mustPause(t, id)
		paused = append(paused, id)
	}
	f.agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetResumeSandbox() != nil || cmd.GetCreateSandbox() != nil {
			time.Sleep(50 * time.Millisecond)
		}
		return a.DefaultAnswer(cmd)
	})
	var wg sync.WaitGroup
	var mu sync.Mutex
	admitted := 0
	run := func(op func() error) {
		wg.Go(func() {
			err := op()
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				admitted++
			} else if got := testenv.Code(err); got != connect.CodeUnavailable {
				t.Errorf("code = %v (%v), want unavailable", got, err)
			}
		})
	}
	for _, id := range paused {
		run(func() error { return f.resume(t.Context(), id) })
	}
	for range 2 {
		run(func() error { _, err := f.create(t.Context(), 2, 1024); return err })
	}
	wg.Wait()
	if admitted != 2 {
		t.Fatalf("admitted = %d, want the 2 that fit 4 vCPUs", admitted)
	}
}

// A paused macOS sandbox without a VM keeps its machine identifier, because its
// saved state uses it.
func TestSavedPauseKeepsTheMacOSMachineIdentifier(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	devA, agentA := macAgent(t, env, org, macModelA)
	snapID := exportedMacSnapshot(t, org, devA.ID)
	devB, _ := macAgent(t, env, org, macModelA)
	created, err := macSnapshotCreate(org, snapID, devA.ID)
	if err != nil {
		t.Fatal(err)
	}
	id := created.GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	agentA.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		res := a.DefaultAnswer(cmd)
		if cmd.GetPauseSandbox() != nil {
			res.GetSandbox().GetSandbox().MemoryStateSaved = true
		}
		return res
	})
	if _, err := org.OwnerClient.Sandbox.PauseSandbox(t.Context(), connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: org.ID, SandboxId: id})); err != nil {
		t.Fatal(err)
	}
	if _, err := macSnapshotCreate(org, snapID, devB.ID); connect.CodeOf(err) != connect.CodeUnavailable || !strings.Contains(err.Error(), "uses the macOS machine identifier") {
		t.Fatalf("create with the identifier of a paused sandbox = %v", err)
	}
}
