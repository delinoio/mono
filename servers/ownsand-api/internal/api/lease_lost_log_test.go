// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// leaseLostHold writes every record to the wrapped handler and, for the
// lease_lost record, waits for release first, as a blocked log output does.
type leaseLostHold struct {
	slog.Handler
	release <-chan struct{}
	entered chan<- struct{}
}

func (h leaseLostHold) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "lease_lost" {
		h.entered <- struct{}{}
		<-h.release
	}
	return h.Handler.Handle(ctx, r)
}

// TestLeaseLostClosesChannelsWhileWarningBlocked checks that the registered
// agent channels close when the lease is lost, whether or not the output of
// the lease_lost warning accepts it.
func TestLeaseLostClosesChannelsWhileWarningBlocked(t *testing.T) {
	t.Parallel()
	for name, blocked := range map[string]bool{"blocked": true, "responsive": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			release := make(chan struct{})
			openOutput := sync.OnceFunc(func() { close(release) })
			if !blocked {
				openOutput()
			}
			entered := make(chan struct{}, 1)
			configureLease, _ := singleAcquisitionLease()
			env := testenv.New(t, configureLease, func(o *app.Options) {
				o.Logger = slog.New(leaseLostHold{Handler: o.Logger.Handler(), release: release, entered: entered})
			})
			org := env.NewOrg("alice")
			dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
			env.WaitForLease()
			agent := env.NewFakeAgent(dev)
			agent.Connect()
			conn := env.App.Service.Hub.Get(dev.ID)
			if conn == nil {
				t.Fatal("the holder has no channel for the device")
			}

			released := make(chan struct{})
			go func() {
				defer close(released)
				env.App.Lease.Release()
			}()
			// Cleanups run in reverse order, so this opens the output before
			// the environment stops its lease worker.
			t.Cleanup(func() {
				openOutput()
				<-released
			})

			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the loss was not logged")
			}
			select {
			case <-conn.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("the channel stayed open after the lease was lost")
			}
			select {
			case <-agent.Closed():
			case <-time.After(5 * time.Second):
				t.Fatal("the agent did not see the channel close")
			}

			openOutput()
			select {
			case <-released:
			case <-time.After(10 * time.Second):
				t.Fatal("the release did not finish")
			}
			if logs := env.Logs.String(); !strings.Contains(logs, `"msg":"lease_lost"`) || !strings.Contains(logs, `"reason":"released"`) {
				t.Fatalf("no lease_lost record of the release: %s", logs)
			}
		})
	}
}
