// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

const (
	testBuildVMID      = "ownsand-image-build-windows-017f22e2-79b0-7523-b87c-f602214f2aaa"
	testBuildRuntimeID = "3597a57e-60dd-45db-a4f8-2b13ee0a27e4"
)

func TestBuildVMStartupFailureStopsCreatedSystem(t *testing.T) {
	propertiesErr := errors.New("properties query failed")
	startErr := errors.New("start failed")
	terminateErr := errors.New("termination request failed")
	for _, tc := range []struct {
		name          string
		runtimeID     string
		propertiesErr error
		startErr      error
		terminateErr  error
	}{
		{name: "properties query", propertiesErr: propertiesErr},
		{name: "invalid runtime ID", runtimeID: "invalid"},
		{name: "start", runtimeID: testBuildRuntimeID, startErr: startErr},
		{name: "unconfirmed exit", runtimeID: testBuildRuntimeID, startErr: startErr, terminateErr: terminateErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.terminateErr != nil {
				shortStopTimeout(t)
			}
			sys := newSystem(testBuildVMID, 0)
			registerFakeCallback(t, sys)
			verify := make(chan error, 1)
			sys.verifyExitFn = func(id string, deadline time.Time) (bool, error) {
				var err error
				select {
				case <-sys.closed:
					err = errors.New("the handle closed before the exit query")
				default:
					if id != testBuildVMID || deadline.IsZero() {
						err = fmt.Errorf("unexpected exit query for %q with deadline %v", id, deadline)
					}
				}
				verify <- err
				return true, err
			}
			terminated := false
			sys.terminateFn = func() error {
				requireOpenSignal(t, sys.closed, "HCS handle close")
				terminated = true
				if tc.terminateErr == nil {
					notifySystem(sys, hcsEventServiceDisconnect)
				}
				return tc.terminateErr
			}
			vm, err := startBuildVM(BuildVMOptions{ID: testBuildVMID},
				func(id string, _ any) (*system, error) {
					if id != testBuildVMID {
						t.Fatalf("create ID = %q, want %q", id, testBuildVMID)
					}
					return sys, nil
				},
				func(got *system) (systemProperties, error) {
					if got != sys {
						t.Fatal("properties query did not use the returned handle")
					}
					return systemProperties{RuntimeID: tc.runtimeID}, tc.propertiesErr
				},
				func(got *system) error {
					if got != sys || tc.startErr == nil {
						t.Fatal("unexpected start call")
					}
					return tc.startErr
				},
			)
			if vm != nil || err == nil || !strings.Contains(err.Error(), testBuildVMID) {
				t.Fatalf("startBuildVM = %v, %v, want an error with the compute system ID", vm, err)
			}
			for _, cause := range []error{tc.propertiesErr, tc.startErr, tc.terminateErr} {
				if cause != nil && !errors.Is(err, cause) {
					t.Errorf("error %v did not preserve cause %v", err, cause)
				}
			}
			if tc.runtimeID == "invalid" && !strings.Contains(err.Error(), `invalid GUID "invalid"`) {
				t.Errorf("error %v did not preserve the GUID parse error", err)
			}
			if !terminated {
				t.Error("startup failure did not terminate the returned handle")
			}
			waitForSignal(t, sys.closed, "HCS handle close")
			if tc.terminateErr != nil {
				if !errors.Is(err, errStopUnconfirmed) || !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("error %v did not report unconfirmed exit after the deadline", err)
				}
				requireOpenSignal(t, sys.exited, "HCS exit")
				return
			}
			if errors.Is(err, errStopUnconfirmed) || !sys.exitConfirmed() {
				t.Errorf("the exit query did not confirm exit: %v", err)
			}
			select {
			case verifyErr := <-verify:
				if verifyErr != nil {
					t.Error(verifyErr)
				}
			default:
				t.Error("startup cleanup did not verify exit")
			}
		})
	}
}

func TestBuildVMCreateRejectionLeavesExistingSystemAlone(t *testing.T) {
	createErr := errors.New("HCS rejected creation")
	vm, err := startBuildVM(BuildVMOptions{ID: testBuildVMID},
		func(string, any) (*system, error) { return nil, createErr },
		func(*system) (systemProperties, error) {
			t.Fatal("a rejected create queried system properties")
			return systemProperties{}, nil
		},
		func(*system) error {
			t.Fatal("a rejected create started a system")
			return nil
		},
	)
	if vm != nil || !errors.Is(err, createErr) {
		t.Fatalf("startBuildVM = %v, %v, want the create error", vm, err)
	}
}

func TestBuildVMStartupTransfersOwnership(t *testing.T) {
	sys := newSystem(testBuildVMID, 0)
	terminated := false
	sys.terminateFn = func() error {
		terminated = true
		sys.markExited()
		return nil
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	vm, err := startBuildVM(BuildVMOptions{ID: testBuildVMID, Dir: t.TempDir(), Logger: logger},
		func(string, any) (*system, error) { return sys, nil },
		func(*system) (systemProperties, error) { return systemProperties{RuntimeID: testBuildRuntimeID}, nil },
		func(*system) error { return nil },
	)
	if err != nil || vm == nil {
		t.Fatalf("startBuildVM = %v, %v, want a build VM", vm, err)
	}
	t.Cleanup(vm.Close)
	if vm.sys != sys || vm.runtimeID.String() != testBuildRuntimeID || terminated {
		t.Fatal("startup did not transfer the initialized VM to the caller")
	}
	requireOpenSignal(t, sys.closed, "HCS handle close")
	vm.Close()
	if !terminated {
		t.Error("caller did not terminate the VM")
	}
	waitForSignal(t, sys.closed, "HCS handle close")
}
