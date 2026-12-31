// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestCreateLimits(t *testing.T) {
	t.Parallel()
	// The bubble waits for all VM watchers to exit after fixture cleanup.
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		for _, c := range []struct {
			vcpu int32
			code ownsandv1.ErrorCode
		}{
			{5, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION},
		} {
			_, err := e.m.Create(context.Background(), e.createCmd(c.vcpu, time.Hour, time.Hour))
			var ce *CommandError
			if !errors.As(err, &ce) || ce.Code != c.code {
				t.Fatalf("vcpu %d: %v", c.vcpu, err)
			}
		}
		for range 4 {
			if _, err := e.m.Create(context.Background(), e.createCmd(1, time.Hour, time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
		_, err := e.m.Create(context.Background(), e.createCmd(1, time.Hour, time.Hour))
		var ce *CommandError
		if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED {
			t.Fatalf("fifth vCPU: %v", err)
		}
		// Overcommit 200% doubles the vCPU limit, from the stricter limits.
		e.m.SetLimits(&ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: 20, VcpuOvercommitPercent: 200})
		cmd := e.createCmd(1, time.Hour, time.Hour)
		cmd.Limits = &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: 20, VcpuOvercommitPercent: 200}
		if _, err := e.m.Create(context.Background(), cmd); err != nil {
			t.Fatalf("overcommit: %v", err)
		}
	})
	cpuLimits := func(count, percent int32) *ownsandv1.DeviceLimits {
		snapshot := proto.CloneOf(limits)
		snapshot.VcpuCount = count
		snapshot.VcpuOvercommitPercent = percent
		return snapshot
	}
	for _, tc := range []struct {
		name        string
		first       *ownsandv1.DeviceLimits
		second      *ownsandv1.DeviceLimits
		reserved    int32
		requested   int32
		wantCode    ownsandv1.ErrorCode
		wantMessage string
	}{
		{name: "aggregate 16", first: cpuLimits(4, 400), second: cpuLimits(8, 200), reserved: 8, requested: 1},
		{name: "aggregate 32", first: cpuLimits(16, 200), second: cpuLimits(8, 400), reserved: 16, requested: 1},
		{name: "lower aggregate exceeded", first: cpuLimits(4, 400), second: cpuLimits(8, 225), reserved: 16, requested: 1,
			wantCode: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, wantMessage: "device vCPU limit reached"},
		{name: "lower raw count exceeded", first: cpuLimits(4, 400), second: cpuLimits(8, 200), requested: 5,
			wantCode: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, wantMessage: "sandbox vCPU count exceeds the device vCPU limit"},
		{name: "one snapshot", first: cpuLimits(4, 400), reserved: 8, requested: 1},
		{name: "no snapshots", requested: 1,
			wantCode: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, wantMessage: "device limits are unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, order := range []struct {
				name    string
				command *ownsandv1.DeviceLimits
				current *ownsandv1.DeviceLimits
			}{
				{"first snapshot in command", tc.first, tc.second},
				{"second snapshot in command", tc.second, tc.first},
			} {
				t.Run(order.name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						e := newEnv(t)
						for remaining := tc.reserved; remaining > 0; {
							count := min(remaining, tc.first.GetVcpuCount())
							cmd := e.createCmd(count, time.Hour, time.Hour)
							cmd.Limits = tc.first
							if _, err := e.m.Create(t.Context(), cmd); err != nil {
								t.Fatalf("reserve %d vCPUs: %v", count, err)
							}
							remaining -= count
						}
						e.m.SetLimits(order.current)
						cmd := e.createCmd(tc.requested, time.Hour, time.Hour)
						cmd.Limits = order.command
						entry, err := e.m.Create(t.Context(), cmd)
						if tc.wantCode == ownsandv1.ErrorCode_ERROR_CODE_UNSPECIFIED {
							if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
								t.Fatalf("create: entry %v, error %v, want RUNNING", entry, err)
							}
							return
						}
						var ce *CommandError
						if !errors.As(err, &ce) || ce.Code != tc.wantCode || ce.Error() != tc.wantMessage {
							t.Fatalf("create: %v, want %v (%s)", err, tc.wantCode, tc.wantMessage)
						}
					})
				})
			}
		})
	}
}

func TestCreateRejectsThirdMacOSGuest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for range 2 {
		cmd := e.createCmd(1, time.Hour, time.Hour)
		cmd.GuestOs = ownsandv1.GuestOs_GUEST_OS_MACOS
		if entry, err := e.m.Create(context.Background(), cmd); err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatalf("create macOS guest: entry %v, error %v, want RUNNING", entry, err)
		}
	}
	cmd := e.createCmd(1, time.Hour, time.Hour)
	cmd.GuestOs = ownsandv1.GuestOs_GUEST_OS_MACOS
	starts := e.rt.startCount()
	entry, err := e.m.Create(context.Background(), cmd)
	var commandErr *CommandError
	if entry != nil || !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED || commandErr.Message != "two macOS guests are already running" {
		t.Fatalf("third macOS guest create = entry %v, error %v; want RESOURCE_EXHAUSTED %q", entry, err, "two macOS guests are already running")
	}
	if got := e.rt.startCount(); got != starts {
		t.Fatalf("runtime creates = %d, want %d", got, starts)
	}
}

func TestCreateMemoryLimits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		existing  int64
		request   int64
		scheduled int64
		current   int64
		state     ownsandv1.SandboxState
		windows   bool
		process   bool
		reject    bool
	}{
		{name: "existing odd", existing: 511, request: 512, scheduled: 1024, current: 1023, reject: true},
		{name: "incoming odd", existing: 512, request: 511, scheduled: 1024, current: 1023, reject: true},
		{name: "both odd", existing: 511, request: 511, scheduled: 1024, current: 1023, reject: true},
		{name: "Windows guest", existing: 2047, request: 2049, scheduled: 4098, current: 4097, windows: true, reject: true},
		{name: "odd boundary", existing: 511, request: 511, scheduled: 1024, current: 1024},
		{name: "even boundary", existing: 512, request: 512, scheduled: 1024, current: 1024},
		{name: "scheduled limit is stricter", existing: 511, request: 511, scheduled: 1023, current: 1024, reject: true},
		{name: "process uses raw sizes", existing: 511, request: 512, scheduled: 1024, current: 1023, process: true},
		{name: "rounded request overflow", request: math.MaxInt64, scheduled: math.MaxInt64, current: math.MaxInt64, reject: true},
		{name: "total overflow", existing: math.MaxInt64 - 1, request: 2, scheduled: math.MaxInt64, current: math.MaxInt64, reject: true},
		{name: "creating", existing: 511, request: 512, scheduled: 1024, current: 1023, state: ownsandv1.SandboxState_SANDBOX_STATE_CREATING, reject: true},
		{name: "paused", existing: 511, request: 512, scheduled: 1024, current: 1023, state: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, reject: true},
		{name: "deleting", existing: 511, request: 512, scheduled: 1024, current: 1023, state: ownsandv1.SandboxState_SANDBOX_STATE_DELETING, reject: true},
		{name: "deleted", existing: 511, request: 512, scheduled: 1024, current: 1023, state: ownsandv1.SandboxState_SANDBOX_STATE_DELETED},
		{name: "failed", existing: 511, request: 512, scheduled: 1024, current: 1023, state: ownsandv1.SandboxState_SANDBOX_STATE_FAILED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Set up the fixture directories directly so it also runs on
			// Windows under an account that cannot apply the service ACL.
			st, err := store.OpenForRead(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for _, dir := range []string{store.SandboxesDir, store.SnapshotsDir} {
				if err := os.Mkdir(st.Path(dir), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			rt := newFakeRuntime(t)
			if !tc.process {
				rt.kind = config.RuntimeKindHyperV
			}
			e := &env{t: t, st: st, rt: rt, clk: &clock{now: time.Now()}, out: &outbox{}, ex: &execs{running: map[string]bool{}, ended: map[string]ownsandv1.SandboxEndReason{}}}
			e.restart()

			scheduled := proto.CloneOf(limits)
			scheduled.MemoryMib = tc.scheduled
			current := proto.CloneOf(scheduled)
			current.MemoryMib = tc.current
			lastSpec := vmruntime.Spec{}
			rt.onCreate = func(spec vmruntime.Spec) { lastSpec = spec }
			newCommand := func(memory int64) *ownsandv1.CreateSandboxCommand {
				cmd := e.createCmd(1, time.Hour, time.Hour)
				cmd.Limits = scheduled
				cmd.Resources.MemoryMib = memory
				if tc.windows {
					cmd.GuestOs = ownsandv1.GuestOs_GUEST_OS_WINDOWS
					cmd.Source = &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_WINDOWS}
				}
				return cmd
			}
			checkAdmitted := func(cmd *ownsandv1.CreateSandboxCommand, entry *ownsandv1.SandboxStateEntry, err error, wantMemory int64) {
				t.Helper()
				id := cmd.GetSandboxId()
				if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
					t.Fatalf("create requested %d MiB: entry = %v, error = %v", wantMemory, entry, err)
				}
				stored := persistedRecord(t, st, id)
				if cmd.GetResources().GetMemoryMib() != wantMemory || stored.MemoryMiB != wantMemory ||
					lastSpec.SandboxID != id || lastSpec.Resources.GetMemoryMib() != wantMemory {
					t.Fatalf("memory MiB in command, record, runtime spec = %d, %d, %d, want %d in each",
						cmd.GetResources().GetMemoryMib(), stored.MemoryMiB, lastSpec.Resources.GetMemoryMib(), wantMemory)
				}
			}
			if tc.existing != 0 {
				cmd := newCommand(tc.existing)
				entry, err := e.m.Create(t.Context(), cmd)
				checkAdmitted(cmd, entry, err, tc.existing)
				if tc.state != ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED {
					e.m.mu.Lock()
					e.m.sandboxes[cmd.GetSandboxId()].rec.State = tc.state
					e.m.mu.Unlock()
				}
			}
			e.m.SetLimits(current)
			starts, diskProbes := rt.startCount(), e.freeDiskCalls.Load()
			cmd := newCommand(tc.request)
			entry, err := e.m.Create(t.Context(), cmd)
			if !tc.reject {
				checkAdmitted(cmd, entry, err, tc.request)
				if got := rt.startCount() - starts; got != 1 {
					t.Fatalf("runtime create calls = %d, want 1", got)
				}
				return
			}
			var ce *CommandError
			if entry != nil || !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED || ce.Message != "device memory limit reached" {
				t.Fatalf("entry = %v, error = %v, want RESOURCE_EXHAUSTED (device memory limit reached)", entry, err)
			}
			if got := rt.startCount() - starts; got != 0 {
				t.Fatalf("runtime create calls = %d, want 0", got)
			}
			if got := e.freeDiskCalls.Load() - diskProbes; got != 0 {
				t.Fatalf("free disk probes = %d, want 0", got)
			}
			if state, found := e.m.State(cmd.GetSandboxId()); found {
				t.Errorf("rejected create has an in-memory record in state %s", state)
			}
			if _, err := os.Stat(st.Path(store.SandboxesDir, cmd.GetSandboxId()+".json")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("stat rejected record: %v, want file not found", err)
			}
		})
	}
}

// TestCreateRejectsDiskThatOverflowsBytes sends a disk_gib whose byte count
// does not fit in a signed 64-bit integer. The agent rejects it as
// INVALID_ARGUMENT that names resources.disk_gib, before the limit check, the
// free disk probe and the runtime see it, and keeps no record.
func TestCreateRejectsDiskThatOverflowsBytes(t *testing.T) {
	t.Parallel()
	for _, disk := range []int64{validate.MaxDiskGiB + 1, math.MaxInt64} {
		t.Run(fmt.Sprintf("disk_gib=%d", disk), func(t *testing.T) {
			e := newEnv(t)
			cmd := e.createCmd(1, time.Hour, time.Hour)
			cmd.Resources.DiskGib = disk
			// A permissive device limit isolates resource validation from capacity checks.
			cmd.Limits = &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: math.MaxInt64, VcpuOvercommitPercent: 100}
			_, err := e.m.Create(t.Context(), cmd)
			var ce *CommandError
			if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT || !strings.Contains(ce.Error(), "resources.disk_gib") {
				t.Fatalf("err = %v, want INVALID_ARGUMENT naming resources.disk_gib", err)
			}
			if n := e.freeDiskCalls.Load(); n != 0 {
				t.Fatalf("free disk probes = %d, want 0", n)
			}
			if n := e.rt.startCount(); n != 0 {
				t.Fatalf("runtime starts = %d, want 0", n)
			}
			if n := len(e.m.Entries()); n != 0 {
				t.Fatalf("entries = %d, want 0", n)
			}
		})
	}

	t.Run("valid_disk", func(t *testing.T) {
		e := newEnv(t)
		entry := e.create(time.Hour, time.Hour)
		if n := e.freeDiskCalls.Load(); n != 1 {
			t.Fatalf("free disk probes = %d, want 1", n)
		}
		if n := e.rt.startCount(); n != 1 {
			t.Fatalf("runtime starts = %d, want 1", n)
		}
		if state := entry.GetState(); state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatalf("sandbox state = %v, want RUNNING", state)
		}
	})
}

// TestCreateDiskLimitWithoutIntegerOverflow seeds stored allocations near the
// signed 64-bit maximum and checks the disk capacity admission around the
// boundary. The sum of the allocation and the request, or of two allocations,
// can exceed the range and wrap negative. Such a sum must not pass as free
// capacity, and an exact fit must still pass.
func TestCreateDiskLimitWithoutIntegerOverflow(t *testing.T) {
	t.Parallel()
	const (
		message = "device disk limit reached"
		free    = "the state directory does not have enough free disk space for the sandbox disk"
	)
	for _, tc := range []struct {
		name      string
		limit     int64
		allocated []int64
		requested int64
		freeBytes int64
		wantError string
	}{
		{name: "wrapping sum rejected", limit: math.MaxInt64, allocated: []int64{math.MaxInt64 - 1}, requested: 2, wantError: message},
		{name: "exact fit near the maximum", limit: math.MaxInt64, allocated: []int64{math.MaxInt64 - 2}, requested: 2},
		{name: "one below the maximum", limit: math.MaxInt64, allocated: []int64{math.MaxInt64 - 2}, requested: 1},
		{name: "full device rejected", limit: math.MaxInt64, allocated: []int64{math.MaxInt64}, requested: 1, wantError: message},
		{name: "wrapping sum of allocations rejected", limit: math.MaxInt64, allocated: []int64{math.MaxInt64 - 1, math.MaxInt64 - 1}, requested: 1, wantError: message},
		{name: "ordinary over the limit rejected", limit: 20, allocated: []int64{19}, requested: 2, wantError: message},
		{name: "ordinary exact fit", limit: 20, allocated: []int64{19}, requested: 1},
		{name: "request above the limit rejected", limit: 1, requested: 2, wantError: message},
		{name: "free disk too small", limit: math.MaxInt64, allocated: []int64{math.MaxInt64 - 2}, requested: 2, freeBytes: 2<<30 - 1, wantError: free},
		{name: "free disk fits exactly", limit: math.MaxInt64, allocated: []int64{math.MaxInt64 - 2}, requested: 2, freeBytes: 2 << 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				if tc.freeBytes != 0 {
					e.freeDisk = &atomic.Int64{}
					e.freeDisk.Store(tc.freeBytes)
				}
				e.m.mu.Lock()
				for i, gib := range tc.allocated {
					e.m.retained[fmt.Sprintf("synthetic-%d", i)] = allocation{DiskGiB: gib}
				}
				e.m.mu.Unlock()
				cmd := e.createCmd(1, time.Hour, time.Hour)
				cmd.Resources.DiskGib = tc.requested
				cmd.Limits = &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: tc.limit, VcpuOvercommitPercent: 100}
				entry, err := e.m.Create(t.Context(), cmd)
				if tc.wantError == "" {
					if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
						t.Fatalf("create: entry %v, error %v, want RUNNING", entry, err)
					}
					return
				}
				var ce *CommandError
				if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED || ce.Error() != tc.wantError {
					t.Fatalf("create: %v, want RESOURCE_EXHAUSTED (%s)", err, tc.wantError)
				}
				if n := e.rt.startCount(); n != 0 {
					t.Fatalf("runtime starts = %d, want 0", n)
				}
				if n := len(e.m.Entries()); n != 0 {
					t.Fatalf("entries = %d, want 0", n)
				}
			})
		})
	}
}
