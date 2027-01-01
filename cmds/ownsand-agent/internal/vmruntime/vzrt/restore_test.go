// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFailedRestoreAfterTerminalNotification(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		cancelBefore bool
		cancelOnStop bool
	}{
		{name: "active create"},
		{name: "canceled before readiness returns", cancelBefore: true},
		{name: "canceled during stop", cancelOnStop: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancelBefore {
				cancel()
			}

			stopped, discarded := false, false
			err := finishFailedRestore(ctx, nil, func() error {
				if tc.cancelOnStop {
					cancel()
				}
				stopped = true
				return nil
			}, func() {
				if !stopped {
					t.Fatal("discard ran before confirmed stop")
				}
				discarded = true
			})
			if !errors.Is(err, ctx.Err()) {
				t.Fatalf("failed restore result = %v, want %v", err, ctx.Err())
			}
			if want := tc.cancelBefore || tc.cancelOnStop; !stopped || discarded != want {
				t.Fatalf("stop ran = %t, discard ran = %t, want stop = true and discard = %t", stopped, discarded, want)
			}
		})
	}
}

// unconfirmedStopVM is a fake VM lifecycle for the unconfirmed-stop tests. It
// tracks one VM and counts stop calls, so a test can check that the failed
// restore keeps the handle and that a later cleanup removes it.
type unconfirmedStopVM struct {
	mu       sync.Mutex
	tracked  map[string]*unconfirmedStopVM
	id       string
	stopErr  error
	stops    int
	released bool
}

func newUnconfirmedStopVM(stopErr error) *unconfirmedStopVM {
	v := &unconfirmedStopVM{id: "sandbox", stopErr: stopErr}
	v.tracked = map[string]*unconfirmedStopVM{v.id: v}
	return v
}

func (v *unconfirmedStopVM) stop() error {
	v.stops++
	return v.stopErr
}

// cleanup mirrors the later cleanup path (Delete, Close and the next agent
// start): it releases the VM only after the stop is confirmed.
func (v *unconfirmedStopVM) cleanup() error {
	return releaseAfterStop(&v.mu, v.tracked, v.id, v, v.stop, func() error {
		v.released = true
		return nil
	})
}

func TestUnconfirmedStopKeepsVMAndSkipsDiscard(t *testing.T) {
	t.Parallel()

	restoreFailure := errors.New("restore failed")
	stopFailure := errors.New("stop request failed")
	for _, tc := range []struct {
		name         string
		cancelBefore bool
		cancelOnStop bool
		wantCtxErr   error
	}{
		{name: "active create"},
		{name: "canceled before stop", cancelBefore: true, wantCtxErr: context.Canceled},
		{name: "canceled during stop", cancelOnStop: true, wantCtxErr: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancelBefore {
				cancel()
			}
			vm := newUnconfirmedStopVM(stopFailure)
			err := finishFailedRestore(ctx, restoreFailure, func() error {
				if tc.cancelOnStop {
					cancel()
				}
				return vm.stop()
			}, func() {
				t.Error("discard ran with an unconfirmed stop")
			})
			if err == nil {
				t.Fatal("failed restore result = nil, want an error so the caller does not fall back to the disk")
			}
			for _, want := range []error{restoreFailure, stopFailure, ErrVMMayRun} {
				if !errors.Is(err, want) {
					t.Errorf("failed restore result = %v, want %v", err, want)
				}
			}
			for _, ctxErr := range []error{context.Canceled, context.DeadlineExceeded} {
				if got, want := errors.Is(err, ctxErr), ctxErr == tc.wantCtxErr; got != want {
					t.Errorf("errors.Is(%v, %v) = %t, want %t", err, ctxErr, got, want)
				}
			}
			if vm.stops != 1 {
				t.Errorf("stop calls = %d, want exactly one stop window", vm.stops)
			}
			if vm.tracked[vm.id] != vm || vm.released {
				t.Fatalf("tracked = %t, released = %t, want the VM tracked and its files kept", vm.tracked[vm.id] == vm, vm.released)
			}

			// A later cleanup retries the stop: an unconfirmed retry keeps the
			// VM, and a confirmed one removes it.
			if err := vm.cleanup(); !errors.Is(err, stopFailure) || vm.tracked[vm.id] != vm || vm.released {
				t.Fatalf("cleanup with an unconfirmed stop = %v (tracked = %t, released = %t), want the stop failure and the VM kept", err, vm.tracked[vm.id] == vm, vm.released)
			}
			vm.stopErr = nil
			if err := vm.cleanup(); err != nil {
				t.Fatalf("cleanup after a confirmed stop = %v, want nil", err)
			}
			if _, ok := vm.tracked[vm.id]; ok || !vm.released {
				t.Errorf("tracked = %t, released = %t, want the VM untracked and released", ok, vm.released)
			}
		})
	}
}

func TestUnconfirmedStopMatchesDeadlineExceeded(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	stopFailure := errors.New("stop request failed")
	err := finishFailedRestore(ctx, nil, func() error { return stopFailure }, func() {
		t.Error("discard ran with an unconfirmed stop")
	})
	for _, want := range []error{context.DeadlineExceeded, stopFailure, ErrVMMayRun} {
		if !errors.Is(err, want) {
			t.Errorf("failed restore result = %v, want %v", err, want)
		}
	}
}

func TestLiveRestoreAllowsColdBootAfterConfirmedStop(t *testing.T) {
	t.Parallel()

	discarded := false
	err := finishFailedRestore(context.Background(), errors.New("restore failed"), func() error { return nil }, func() { discarded = true })
	if err != nil {
		t.Fatalf("failed restore result = %v, want nil so the caller can boot cold", err)
	}
	if discarded {
		t.Error("discard ran although the stop was confirmed and the restore may fall back")
	}
}

func TestFinishRestoreClock(t *testing.T) {
	t.Parallel()
	live := make(chan struct{})
	exited := make(chan struct{})
	close(exited)
	restoreFailure := errors.New("restore failed")
	for _, tc := range []struct {
		name       string
		restoreErr error
		exited     <-chan struct{}
		want       error
	}{
		{name: "live VM after clock warning", exited: live, want: nil},
		{name: "no exit signal", exited: nil, want: nil},
		{name: "exit during clock update", exited: exited, want: errRestoreVMExited},
		{name: "restore error wins over exit", restoreErr: restoreFailure, exited: exited, want: restoreFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := finishRestoreClock(tc.restoreErr, tc.exited); !errors.Is(err, tc.want) {
				t.Fatalf("finishRestoreClock(%v) = %v, want %v", tc.restoreErr, err, tc.want)
			}
		})
	}
}

func TestCheckRestoreMachineID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		id      []byte
		wantErr bool
	}{
		{name: "nil", id: nil, wantErr: true},
		{name: "empty", id: []byte{}, wantErr: true},
		{name: "valid", id: []byte("machine-id")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkRestoreMachineID(tc.id, "machine-id")
			if (err != nil) != tc.wantErr {
				t.Fatalf("checkRestoreMachineID error = %v, want error: %v", err, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "machine-id") {
				t.Fatalf("error %q does not name the file", err)
			}
		})
	}
}
