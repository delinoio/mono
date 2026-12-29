// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"testing"
)

func TestSessionRecoveryCannotConfirmRestrictedInventory(t *testing.T) {
	t.Parallel()
	err := scanGuestSession(t.Context(), func(context.Context) ([]int, error) {
		return nil, checkProcMount("29", "29 1 0:1 / /proc rw - proc proc rw,hidepid=invisible")
	}, func() (uint64, error) {
		return 10, nil
	}, func() error { return nil }, func(int) (bool, error) {
		t.Error("recovery signaled a process with an incomplete inventory")
		return false, nil
	})
	if !errors.Is(err, errIncompleteProc) {
		t.Fatalf("recovery = %v; want an incomplete inventory", err)
	}
}

func TestProcMountMustExposePIDDirectoryEntries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		opts string
		ok   bool
	}{
		{name: "default", opts: "rw", ok: true},
		{name: "stat access restricted", opts: "rw,hidepid=noaccess", ok: true},
		{name: "stat access restricted numeric", opts: "rw,hidepid=1", ok: true},
		{name: "invisible", opts: "rw,hidepid=invisible"},
		{name: "invisible numeric", opts: "rw,hidepid=2"},
		{name: "ptraceable", opts: "rw,hidepid=ptraceable"},
		{name: "ptraceable numeric", opts: "rw,hidepid=4"},
		{name: "unknown", opts: "rw,hidepid=unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			info := "28 1 0:1 / /proc-other rw - proc proc rw\n" +
				"29 1 0:1 / /proc rw - proc proc " + tc.opts + "\n"
			err := checkProcMount("29", info)
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, errIncompleteProc) {
				t.Errorf("checkProcMount(%q) = %v; want success = %v", tc.opts, err, tc.ok)
			}
		})
	}
}
