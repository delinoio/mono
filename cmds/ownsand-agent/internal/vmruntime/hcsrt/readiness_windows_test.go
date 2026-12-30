// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
)

// The shared boot wait is tested in guestclient. This test checks the errors
// that this runtime gives to it. Every guest dial fails, so no guest helper can
// answer.
func TestWaitGuestReadyReportsHyperVErrors(t *testing.T) {
	t.Parallel()

	vmWithExit := func(exited chan struct{}) *vm {
		return &vm{exited: exited, hvDial: func(context.Context, *winio.HvsockAddr) (net.Conn, error) {
			return nil, errors.New("no guest")
		}}
	}

	t.Run("exit during boot", func(t *testing.T) {
		t.Parallel()
		exited := make(chan struct{})
		close(exited)
		err := (&Runtime{}).waitGuestReady(context.Background(), vmWithExit(exited), time.Minute)
		if err == nil || err.Error() != "hcsrt: the VM stopped during boot" {
			t.Errorf("waitGuestReady() = %v, want %q", err, "hcsrt: the VM stopped during boot")
		}
	})

	t.Run("guest not ready", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := (&Runtime{}).waitGuestReady(ctx, vmWithExit(make(chan struct{})), time.Minute)
		if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "hcsrt: guest helper not ready: ") {
			t.Errorf("waitGuestReady() = %v, want the not-ready error that wraps %v", err, context.Canceled)
		}
	})
}
