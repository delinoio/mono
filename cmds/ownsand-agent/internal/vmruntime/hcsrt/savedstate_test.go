// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func testSavedState() savedState {
	return savedState{Version: savedStateVersion, SandboxID: "sb", GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX,
		NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE, VCPUs: 2, MemoryMiB: 512, StateFile: "memory-1.vmrs"}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadSavedStateAcceptsOnlyACompleteState(t *testing.T) {
	t.Parallel()
	record := func(change func(*savedState)) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			s := testSavedState()
			s.SizeBytes = 6
			change(&s)
			b, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(dir, savedStateRecordFile), string(b))
		}
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir string)
		want  bool
	}{
		{"committed", func(t *testing.T, dir string) {
			if err := reserveSavedState(dir, testSavedState()); err != nil {
				t.Fatal(err)
			}
			if size, err := commitSavedState(dir, testSavedState()); err != nil || size != 6 {
				t.Fatalf("commitSavedState = %d, %v, want 6", size, err)
			}
			if _, err := os.Stat(filepath.Join(dir, savedStateReserveFile)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the reserve file remains: %v", err)
			}
		}, true},
		{"missing thaw flag", func(t *testing.T, dir string) {
			record(func(*savedState) {})(t, dir)
			writeTestFile(t, filepath.Join(dir, "memory-1.vmrs.freeze"), `{"generation":1,"held":false}`)
		}, false},
		{"no record", func(*testing.T, string) {}, false},
		{"reserved only", func(t *testing.T, dir string) {
			if err := reserveSavedState(dir, testSavedState()); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"damaged record", func(t *testing.T, dir string) {
			writeTestFile(t, filepath.Join(dir, savedStateRecordFile), "{")
		}, false},
		{"null record", func(t *testing.T, dir string) {
			writeTestFile(t, filepath.Join(dir, savedStateRecordFile), "null")
		}, false},
		{"other version", record(func(s *savedState) { s.Version++ }), false},
		{"no size", record(func(s *savedState) { s.SizeBytes = 0 }), false},
		{"truncated state file", record(func(s *savedState) { s.SizeBytes = 7 }), false},
		{"missing state file", record(func(s *savedState) { s.StateFile = "other.vmrs" }), false},
		{"state file outside the directory", record(func(s *savedState) { s.StateFile = "../memory-1.vmrs" }), false},
		{"invalidated", func(t *testing.T, dir string) {
			record(func(*savedState) {})(t, dir)
			if err := invalidateSavedState(dir); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTestFile(t, filepath.Join(dir, "memory-1.vmrs"), "memory")
			writeTestFile(t, filepath.Join(dir, "memory-1.vmrs.freeze"), `{"generation":0,"pending":false,"held":false}`)
			tc.setup(t, dir)
			got, size, err := readSavedState(dir)
			if !tc.want {
				if !errors.Is(err, vmruntime.ErrIncompleteSavedState) || size != 0 {
					t.Fatalf("readSavedState = %d, %v, want vmruntime.ErrIncompleteSavedState", size, err)
				}
				return
			}
			want := testSavedState()
			want.SizeBytes = 6
			if err != nil || got != want || size != 6 {
				t.Fatalf("readSavedState = %+v, %d, %v, want %+v", got, size, err, want)
			}
		})
	}
	if _, _, err := readSavedState(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, vmruntime.ErrIncompleteSavedState) {
		t.Fatalf("missing directory: %v, want vmruntime.ErrIncompleteSavedState", err)
	}
}

func TestSavedStateRestoresOnlyIntoTheSameVM(t *testing.T) {
	t.Parallel()
	spec := func(change func(*vmruntime.Spec)) vmruntime.Spec {
		s := vmruntime.Spec{SandboxID: "sb", GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX,
			NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE,
			Resources:   &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 512, DiskGib: 1}}
		change(&s)
		return s
	}
	for _, tc := range []struct {
		name   string
		change func(*vmruntime.Spec)
		want   string
	}{
		{"same", func(*vmruntime.Spec) {}, ""},
		// Hyper-V gives a VM of 511 MiB 512 MiB.
		{"same effective memory", func(s *vmruntime.Spec) { s.Resources.MemoryMib = 511 }, ""},
		{"sandbox", func(s *vmruntime.Spec) { s.SandboxID = "other" }, "belongs to sandbox"},
		{"guest OS", func(s *vmruntime.Spec) { s.GuestOS = ownsandv1.GuestOs_GUEST_OS_WINDOWS }, "guest OS"},
		{"network", func(s *vmruntime.Spec) { s.NetworkMode = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND }, "network mode"},
		{"vCPUs", func(s *vmruntime.Spec) { s.Resources.VcpuCount = 1 }, "vCPUs"},
		{"memory", func(s *vmruntime.Spec) { s.Resources.MemoryMib = 1024 }, "vCPUs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := testSavedState().checkSpec(spec(tc.change))
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("checkSpec = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestRestoreDocument checks the RestoreState of the HCS schema, and that a
// restore otherwise describes the VM that was saved.
func TestRestoreDocument(t *testing.T) {
	t.Parallel()
	marshal := func(vs vmSpec) map[string]any {
		b, err := json.Marshal(newComputeSystemDoc(vs))
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		return doc["VirtualMachine"].(map[string]any)
	}
	for _, tc := range []struct {
		name    string
		guest   ownsandv1.GuestOs
		network ownsandv1.NetworkMode
		boot    vmSpec
	}{
		{"Linux", ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND,
			vmSpec{Kernel: "vmlinux", Disk: filepath.Join("vm", diskFile), Tunnel: testLink(t), VCPUs: 2, MemoryMiB: 512}},
		{"Windows", ownsandv1.GuestOs_GUEST_OS_WINDOWS, ownsandv1.NetworkMode_NETWORK_MODE_NONE,
			vmSpec{Windows: true, AllowReset: true, Disk: filepath.Join("vm", windowsDiskFile), VCPUs: 2, MemoryMiB: 512}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testSavedState()
			s.GuestOS, s.NetworkMode = tc.guest, tc.network
			doc := marshal(s.vmSpec(vmruntime.Spec{Dir: "vm", Resources: &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 512}},
				"state", "vmlinux", testLink(t)))
			restore, _ := doc["RestoreState"].(map[string]any)
			if len(restore) != 1 || restore["SaveStateFilePath"] != filepath.Join("state", s.StateFile) {
				t.Fatalf("RestoreState = %v", doc["RestoreState"])
			}
			delete(doc, "RestoreState")
			got, _ := json.Marshal(doc)
			boot := marshal(tc.boot)
			if _, ok := boot["RestoreState"]; ok {
				t.Fatal("a boot has a RestoreState")
			}
			if want, _ := json.Marshal(boot); string(got) != string(want) {
				t.Fatalf("restored VM %s\nwant the booted VM %s", got, want)
			}
		})
	}
}

// A failed write of the record can be repeated. A state without its file is lost.
func TestCommitSavedStateFailures(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := commitSavedState(dir, testSavedState()); err == nil || errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Fatalf("commit without the state file = %v, want a lost state", err)
	}
	writeTestFile(t, filepath.Join(dir, testSavedState().StateFile), "memory")
	record := filepath.Join(dir, savedStateRecordFile)
	if err := os.MkdirAll(filepath.Join(record, "block"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := commitSavedState(dir, testSavedState()); !errors.Is(err, vmruntime.ErrSaveUnfinished) {
		t.Fatalf("blocked commit = %v, want ErrSaveUnfinished", err)
	}
	if err := os.RemoveAll(record); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if size, err := commitSavedState(dir, testSavedState()); err != nil || size != 6 {
			t.Fatalf("commit = %d, %v, want 6", size, err)
		}
	}
}
