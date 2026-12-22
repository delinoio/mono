// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// These tests replace the native call, so they never change the host clock.

func TestSetSystemClockReadsOnlyTheBOOL(t *testing.T) {
	t.Parallel()
	// A variable, so that the conversion to uintptr also compiles where
	// uintptr has 32 bits.
	upper := uint64(0xdeadbeef) << 32
	cases := []struct {
		name   string
		result uintptr
		fails  bool
	}{
		{"FALSE", 0, true},
		{"FALSE with upper bits", uintptr(upper), true},
		{"TRUE", 1, false},
		{"TRUE with upper bits", uintptr(upper | 1), false},
		{"non-zero high bit of the BOOL", uintptr(uint64(0x80000000)), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := setSystemClockWith(time.Now(),
				func() error { return nil },
				func(*windows.Systemtime) (uintptr, error) { return tc.result, windows.ERROR_PRIVILEGE_NOT_HELD })
			if !tc.fails {
				if err != nil {
					t.Fatalf("setSystemClockWith(result %#x) = %v, want nil", tc.result, err)
				}
				return
			}
			if !errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
				t.Fatalf("setSystemClockWith(result %#x) = %v, want the wrapped Windows error", tc.result, err)
			}
		})
	}
}

func TestSetSystemClockStopsWhenPrivilegeSetupFails(t *testing.T) {
	t.Parallel()
	err := setSystemClockWith(time.Now(),
		func() error { return windows.ERROR_NO_SYSTEM_RESOURCES },
		func(*windows.Systemtime) (uintptr, error) {
			t.Error("SetSystemTime ran after a failed privilege setup")
			return 1, nil
		})
	if !errors.Is(err, windows.ERROR_NO_SYSTEM_RESOURCES) {
		t.Fatalf("setSystemClockWith = %v, want the setup error", err)
	}
}

func TestRememberSuccessRetriesAFailure(t *testing.T) {
	t.Parallel()
	results := []error{windows.ERROR_NO_SYSTEM_RESOURCES, windows.ERROR_NO_SYSTEM_RESOURCES, nil}
	runs := 0
	setup := rememberSuccess(func() error {
		if runs >= len(results) {
			t.Fatal("setup ran again after it succeeded")
		}
		runs++
		return results[runs-1]
	})
	for call, want := range []error{results[0], results[1], nil, nil} {
		if err := setup(); !errors.Is(err, want) {
			t.Fatalf("call %d = %v, want %v", call+1, err, want)
		}
	}
	if runs != len(results) {
		t.Fatalf("setup ran %d times, want %d", runs, len(results))
	}
}

func TestRememberSuccessConcurrentCalls(t *testing.T) {
	t.Parallel()
	var runs atomic.Int32
	setup := rememberSuccess(func() error {
		if runs.Add(1) == 1 {
			return windows.ERROR_NO_SYSTEM_RESOURCES
		}
		return nil
	})
	var failures atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if setup() != nil {
				failures.Add(1)
			}
		})
	}
	wg.Wait()
	if runs.Load() != 2 || failures.Load() != 1 {
		t.Fatalf("setup ran %d times with %d failed calls, want 2 runs and 1 failed call", runs.Load(), failures.Load())
	}
}
