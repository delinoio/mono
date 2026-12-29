// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func savedStateSpec() Spec {
	return Spec{SandboxID: "sandbox", GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX, NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE,
		Resources: &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 1024, DiskGib: 4}}
}

func stagedState(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "memory-state")
	if err := ResetSavedStateDir(dir); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"memory": "guest memory", "vm.state": "devices"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	size, err := StageSavedState(dir, NewSavedState(savedStateSpec()), "memory", "vm.state")
	if err != nil || size != 19 {
		t.Fatalf("stage = %d, %v", size, err)
	}
	return dir
}

// blockRecord makes the completion of the state in dir fail until the returned
// function runs: a file cannot replace a directory that is not empty.
func blockRecord(t *testing.T, dir string) (repair func()) {
	t.Helper()
	record := filepath.Join(dir, savedStateRecordFile)
	if err := os.MkdirAll(filepath.Join(record, "block"), 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.RemoveAll(record); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSavedStateIsCompleteOnlyAfterTheStop(t *testing.T) {
	dir := stagedState(t)
	if _, _, err := ReadSavedState(dir); !errors.Is(err, ErrIncompleteSavedState) {
		t.Fatalf("a staged state reads as complete: %v", err)
	}
	if err := CompleteSavedState(dir); err != nil {
		t.Fatal(err)
	}
	s, size, err := ReadSavedState(dir)
	if err != nil || size != 19 {
		t.Fatalf("read = %d, %v", size, err)
	}
	if err := s.CheckSpec(savedStateSpec()); err != nil {
		t.Fatal(err)
	}
	if err := InvalidateSavedState(dir); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadSavedState(dir); !errors.Is(err, ErrIncompleteSavedState) {
		t.Fatalf("an invalidated state reads as complete: %v", err)
	}
}

// A failed file operation keeps the staged state for a repeated finish. A missing
// or damaged state is lost.
func TestFinishSavedState(t *testing.T) {
	dir := stagedState(t)
	repair := blockRecord(t, dir)
	if _, err := FinishSavedState(dir); !errors.Is(err, ErrSaveUnfinished) || !errors.Is(err, ErrStateUncertain) {
		t.Fatalf("blocked finish = %v, want an unfinished save", err)
	}
	repair()
	for range 2 {
		if size, err := FinishSavedState(dir); err != nil || size != 19 {
			t.Fatalf("finish = %d, %v", size, err)
		}
	}
	for name, damage := range map[string]func(dir string) error{
		"no record":      InvalidateSavedState,
		"no directory":   os.RemoveAll,
		"missing file":   func(dir string) error { return os.Remove(filepath.Join(dir, "memory")) },
		"truncated file": func(dir string) error { return os.Truncate(filepath.Join(dir, "memory"), 3) },
	} {
		dir := stagedState(t)
		if err := damage(dir); err != nil {
			t.Fatal(err)
		}
		if _, err := FinishSavedState(dir); err == nil || errors.Is(err, ErrStateUncertain) {
			t.Errorf("%s: finish = %v, want a lost state", name, err)
		}
	}
}

func TestSavedStateRejectsDamage(t *testing.T) {
	for name, damage := range map[string]func(dir string) error{
		"missing file":   func(dir string) error { return os.Remove(filepath.Join(dir, "memory")) },
		"truncated file": func(dir string) error { return os.Truncate(filepath.Join(dir, "memory"), 3) },
		"non-regular record": func(dir string) error {
			path := filepath.Join(dir, savedStateRecordFile)
			if err := os.Remove(path); err != nil {
				return err
			}
			return os.Mkdir(path, 0o700)
		},
		"damaged record": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, savedStateRecordFile), []byte("{"), 0o600)
		},
		"other version": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, savedStateRecordFile), []byte(`{"version":2,"files":[{"name":"memory","size_bytes":12}]}`), 0o600)
		},
		"no files": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, savedStateRecordFile), []byte(`{"version":1}`), 0o600)
		},
		"file outside the directory": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, savedStateRecordFile), []byte(`{"version":1,"files":[{"name":"../memory","size_bytes":12}]}`), 0o600)
		},
		"file name contains NUL": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, savedStateRecordFile), []byte(`{"version":1,"files":[{"name":"mem\u0000ory","size_bytes":12}]}`), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := stagedState(t)
			if err := CompleteSavedState(dir); err != nil {
				t.Fatal(err)
			}
			if err := damage(dir); err != nil {
				t.Fatal(err)
			}
			if _, _, err := ReadSavedState(dir); !errors.Is(err, ErrIncompleteSavedState) {
				t.Fatalf("read = %v, want an incomplete state", err)
			}
		})
	}
}

func TestSavedStateReadPermission(t *testing.T) {
	for _, name := range []string{savedStateRecordFile, "memory"} {
		t.Run(name, func(t *testing.T) {
			dir := stagedState(t)
			if err := CompleteSavedState(dir); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, name)
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			if _, err := os.ReadFile(path); err == nil {
				t.Skip("the test process can read a mode 0000 file")
			} else if !errors.Is(err, fs.ErrPermission) {
				t.Fatal(err)
			}
			state, _, err := ReadSavedState(dir)
			if !errors.Is(err, ErrUnreadableSavedState) || !errors.Is(err, fs.ErrPermission) || errors.Is(err, ErrIncompleteSavedState) {
				t.Fatalf("read = %v, want an unreadable state wrapping the permission error", err)
			}
			if got, want := len(state.Files) != 0, name != savedStateRecordFile; got != want {
				t.Fatalf("read returned a valid record = %v, want %v", got, want)
			}
			if _, err := FinishSavedState(dir); !errors.Is(err, ErrSaveUnfinished) || !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("finish = %v, want an unfinished save wrapping the permission error", err)
			}
		})
	}
}

func TestSavedStateDamageTakesPrecedenceOverUnreadableFile(t *testing.T) {
	for _, tc := range []struct {
		name   string
		damage func(string) error
	}{
		{name: "missing", damage: os.Remove},
		{name: "resized", damage: func(path string) error { return os.Truncate(path, 1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := stagedState(t)
			if err := CompleteSavedState(dir); err != nil {
				t.Fatal(err)
			}
			memory := filepath.Join(dir, "memory")
			if err := os.Chmod(memory, 0); err != nil {
				t.Fatal(err)
			}
			if _, err := os.ReadFile(memory); err == nil {
				t.Skip("the test process can read a mode 0000 file")
			} else if !errors.Is(err, fs.ErrPermission) {
				t.Fatal(err)
			}
			if err := tc.damage(filepath.Join(dir, "vm.state")); err != nil {
				t.Fatal(err)
			}
			if _, _, err := ReadSavedState(dir); !errors.Is(err, ErrIncompleteSavedState) || errors.Is(err, ErrUnreadableSavedState) {
				t.Fatalf("read = %v, want an incomplete state", err)
			}
		})
	}
}

func TestSavedStateCheckSpec(t *testing.T) {
	s := NewSavedState(savedStateSpec())
	for name, change := range map[string]func(*Spec){
		"sandbox": func(s *Spec) { s.SandboxID = "other" },
		"guest":   func(s *Spec) { s.GuestOS = ownsandv1.GuestOs_GUEST_OS_MACOS },
		"network": func(s *Spec) { s.NetworkMode = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND },
		"vcpus":   func(s *Spec) { s.Resources.VcpuCount++ },
		"memory":  func(s *Spec) { s.Resources.MemoryMib++ },
	} {
		spec := savedStateSpec()
		change(&spec)
		if err := s.CheckSpec(spec); err == nil {
			t.Errorf("a changed %s was accepted", name)
		}
	}
}

func TestOffersMemoryStatePause(t *testing.T) {
	check := func(id string, passed bool) *ownsandv1.HypervisorCheck {
		return &ownsandv1.HypervisorCheck{CheckId: id, Passed: passed}
	}
	if OffersMemoryStatePause([]*ownsandv1.HypervisorCheck{check("kvm-access", true)}) ||
		OffersMemoryStatePause([]*ownsandv1.HypervisorCheck{check(CheckMemoryStatePause, false)}) {
		t.Fatal("a runtime without the passing check offers the memory-state pause")
	}
	if !OffersMemoryStatePause([]*ownsandv1.HypervisorCheck{check("kvm-access", false), check(CheckMemoryStatePause, true)}) {
		t.Fatal("the passing check was not found")
	}
}
