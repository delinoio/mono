// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"errors"
	"strings"
	"testing"
)

// The machine check runs on every host: only the probe is Windows-specific.
func TestCheckWindowsHostMachine(t *testing.T) {
	t.Parallel()
	probeErr := errors.New("probe broke")
	for _, tc := range []struct {
		name        string
		machine     uint16
		probeErr    error
		wantErr     bool
		unsupported bool
		diagnostic  string
	}{
		{name: "native amd64", machine: 0x8664},
		{name: "native Arm64", machine: 0xAA64, wantErr: true, unsupported: true, diagnostic: "Arm64"},
		{name: "unknown machine", machine: 0x14c, wantErr: true, unsupported: true, diagnostic: "0x014c"},
		{name: "probe failure", probeErr: probeErr, wantErr: true, diagnostic: "detect the native architecture"},
		// A failed probe reports no machine; its error wins over a stale value.
		{name: "probe failure with a machine", machine: 0x8664, probeErr: probeErr, wantErr: true, diagnostic: "probe broke"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := checkWindowsHostMachine(tc.machine, tc.probeErr)
			if (err != nil) != tc.wantErr {
				t.Fatalf("checkWindowsHostMachine(%#x, %v) = %v, want error %t", tc.machine, tc.probeErr, err, tc.wantErr)
			}
			if err == nil {
				return
			}
			if got := errors.Is(err, ErrUnsupported); got != tc.unsupported {
				t.Errorf("errors.Is(%v, ErrUnsupported) = %t, want %t", err, got, tc.unsupported)
			}
			if !strings.Contains(err.Error(), tc.diagnostic) {
				t.Errorf("error %q does not contain %q", err, tc.diagnostic)
			}
			if tc.unsupported && !strings.Contains(err.Error(), "native x64 Windows Hyper-V host") {
				t.Errorf("error %q does not name the required host", err)
			}
			if tc.probeErr != nil && !errors.Is(err, tc.probeErr) {
				t.Errorf("error %v does not wrap the probe error", err)
			}
		})
	}
}

func TestSetWindowsNativeMachineForTestRestoresTheProbe(t *testing.T) {
	// Not parallel: it replaces the package-level probe.
	const stub = 0x1234
	restore := SetWindowsNativeMachineForTest(func() (uint16, error) { return stub, nil })
	if machine, err := windowsNativeMachine(); machine != stub || err != nil {
		t.Fatalf("stubbed probe = %#x, %v", machine, err)
	}
	restore()
	if machine, _ := windowsNativeMachine(); machine == stub {
		t.Fatal("the probe was not restored")
	}
}
