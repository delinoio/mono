// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"errors"
	"testing"
)

func TestAwaitMacOSGuestReady(t *testing.T) {
	t.Parallel()
	failure := errors.New("no answer")
	tests := []struct {
		name   string
		ready  error
		sendOK bool
		exited bool
		want   error
	}{
		{name: "live success", sendOK: true},
		{name: "reply and exit both ready", sendOK: true, exited: true, want: errMacOSGuestStoppedDuringFirstBoot},
		{name: "exit only", exited: true, want: errMacOSGuestStoppedDuringFirstBoot},
		{name: "readiness failure", ready: failure, sendOK: true, want: failure},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// Both channels are ready before the select runs, so the old
			// random choice would pick the reply about half of the time.
			for range 200 {
				ready := make(chan error, 1)
				exited := make(chan struct{})
				if tt.sendOK {
					ready <- tt.ready
				}
				if tt.exited {
					close(exited)
				}
				if tt.name == "live success" {
					if err := awaitMacOSGuestReady(ready, exited); err != nil {
						t.Fatalf("error = %v, want nil", err)
					}
					continue
				}
				err := awaitMacOSGuestReady(ready, exited)
				if !errors.Is(err, tt.want) {
					t.Fatalf("error = %v, want %v", err, tt.want)
				}
			}
		})
	}
}
