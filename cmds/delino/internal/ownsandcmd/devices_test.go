// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestDeviceLiveLoadOutput(t *testing.T) {
	t.Parallel()
	r := newRunner(t)
	for _, tc := range []struct{ args, want []string }{
		{[]string{"device", "get", r.f.dev}, []string{"host_load.cpu_busy_per_mille: 324", "host_load.available_memory_mib: 8123", "new_work_paused: true"}},
		{[]string{"device", "list"}, []string{"CPU_BUSY", "32.4%", "AVAILABLE_MEMORY", "8123 MiB", "NEW_WORK_PAUSED", "true"}},
	} {
		res := r.run(append(tc.args, "--no-color")...)
		for _, s := range tc.want {
			if res.code != ExitOK || !strings.Contains(res.stdout, s) {
				t.Fatalf("missing %s: %+v", s, res)
			}
		}
	}
}

func TestDeviceEffectiveVCPULimitOutput(t *testing.T) {
	t.Parallel()
	r := newRunner(t)

	t.Run("get text", func(t *testing.T) {
		res := r.run("device", "get", r.f.dev, "--no-color")
		if res.code != ExitOK || res.stderr != "" {
			t.Fatalf("device get: %+v", res)
		}
		lines := strings.Split(res.stdout, "\n")
		if !slices.Contains(lines, "effective_vcpu_limit_count: 6") || strings.Contains(res.stdout, "effective_vcpu_limit:") {
			t.Errorf("unexpected effective limit in stdout:\n%s", res.stdout)
		}
	})

	for _, tc := range []struct {
		name      string
		args      []string
		wantCount string
	}{
		{
			name:      "get JSON",
			args:      []string{"device", "get", r.f.dev},
			wantCount: `"6"`,
		},
		{
			name:      "set limits JSON",
			args:      []string{"device", "set-limits", r.f.dev, "--vcpu", "4", "--memory", "1", "--disk", "1", "--vcpu-overcommit", "150"},
			wantCount: `"6"`,
		},
		{
			name:      "set limits above int32 JSON",
			args:      []string{"device", "set-limits", r.f.dev, "--vcpu", "536870912", "--memory", "1", "--disk", "1", "--vcpu-overcommit", "400"},
			wantCount: `"2147483648"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := r.run(append(tc.args, "--output", "json")...)
			if res.code != ExitOK || res.stderr != "" {
				t.Fatalf("%+v", res)
			}
			var device struct {
				Limit json.RawMessage `json:"effective_vcpu_limit"`
				Count json.RawMessage `json:"effective_vcpu_limit_count"`
			}
			if err := json.Unmarshal([]byte(res.stdout), &device); err != nil {
				t.Fatalf("decode device JSON: %v", err)
			}
			if device.Limit != nil {
				t.Errorf("unexpected obsolete effective_vcpu_limit = %s", device.Limit)
			}
			if got := string(device.Count); got != tc.wantCount {
				t.Errorf("effective_vcpu_limit_count = %q, want %q", got, tc.wantCount)
			}
		})
	}
}

func TestDeviceRowsEffectiveVCPULimit(t *testing.T) {
	t.Parallel()
	limits := func(vcpu, percent int32) *ownsandv1.DeviceLimits {
		return &ownsandv1.DeviceLimits{VcpuCount: vcpu, MemoryMib: 1024, DiskGib: 10, VcpuOvercommitPercent: percent}
	}
	for _, tc := range []struct {
		name   string
		device *ownsandv1.Device
		want   string
	}{
		{
			name:   "exact value above the int32 range",
			device: &ownsandv1.Device{Limits: limits(536870912, 400), EffectiveVcpuLimitCount: 2147483648},
			want:   "0/2147483648 vCPU",
		},
		{
			name:   "in-range value",
			device: &ownsandv1.Device{Limits: limits(5, 150), EffectiveVcpuLimitCount: 7},
			want:   "0/7 vCPU",
		},
		{
			name:   "zero limits",
			device: &ownsandv1.Device{Limits: limits(0, 100)},
			want:   "0/0 vCPU",
		},
		{
			name:   "no limits",
			device: &ownsandv1.Device{},
			want:   "0/0 vCPU",
		},
	} {
		rows := deviceRows([]*ownsandv1.Device{tc.device})
		if len(rows) != 1 || !strings.HasPrefix(rows[0][4], tc.want) {
			t.Errorf("%s: allocation column = %v, want prefix %q", tc.name, rows, tc.want)
		}
	}
}

func TestDeviceRowsAllocatedVCPU(t *testing.T) {
	t.Parallel()
	total := func(n int64) *int64 { return &n }
	for _, tc := range []struct {
		name  string
		alloc *ownsandv1.DeviceAllocation
		want  string
	}{
		{
			name:  "exact total above the int32 range",
			alloc: &ownsandv1.DeviceAllocation{VcpuTotalCount: total(4294967294)},
			want:  "4294967294/0 vCPU",
		},
		{
			name:  "in-range total",
			alloc: &ownsandv1.DeviceAllocation{VcpuTotalCount: total(3)},
			want:  "3/0 vCPU",
		},
		{
			name:  "present zero total",
			alloc: &ownsandv1.DeviceAllocation{VcpuTotalCount: total(0)},
			want:  "0/0 vCPU",
		},
		{
			name: "no allocation",
			want: "0/0 vCPU",
		},
	} {
		rows := deviceRows([]*ownsandv1.Device{{Allocation: tc.alloc}})
		if len(rows) != 1 || !strings.HasPrefix(rows[0][4], tc.want) {
			t.Errorf("%s: allocation column = %v, want prefix %q", tc.name, rows, tc.want)
		}
	}
}
