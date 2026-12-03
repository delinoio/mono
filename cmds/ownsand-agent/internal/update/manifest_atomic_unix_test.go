// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package update

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

// hookHandler runs fn for every log record, so a test can act at the moment
// the updater reports that the checkpoint was accepted.
type hookHandler struct {
	slog.Handler
	fn func(msg string)
}

func (h hookHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h hookHandler) Handle(_ context.Context, r slog.Record) error {
	h.fn(r.Message)
	return nil
}

// The store becomes read-only as soon as the updater reports the accepted
// checkpoint, which simulates a failure between two separate writes. The
// checkpoint and the running-version decision must still agree in the store
// because they are one write.
func TestCheckpointNeverPersistsWithoutRevocation(t *testing.T) {
	r := newRelease(t, nil)
	u, _, _ := newUpdater(t, r, "0.9.0", &atomic.Bool{})
	dir := u.opts.Store.Dir()
	var chmodErr error
	u.opts.Logger = slog.New(hookHandler{fn: func(msg string) {
		if strings.Contains(msg, "release manifest accepted") {
			chmodErr = os.Chmod(dir, 0o500)
		}
	}})
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
	if err := update(u, "1.1.0", true); err != nil {
		t.Fatal(err)
	}
	if chmodErr != nil {
		t.Fatal(chmodErr)
	}
	a, err := u.opts.Store.LoadAgent()
	if err != nil || a == nil {
		t.Fatalf("load agent state: %+v %v", a, err)
	}
	if (a.ReleaseManifest == nil) != (a.RunningRevocation == nil) {
		t.Fatalf("partial decision: checkpoint %+v revocation %+v", a.ReleaseManifest, a.RunningRevocation)
	}
	if a.RunningRevocation == nil {
		t.Fatal("the revocation was not saved with the checkpoint")
	}
}

// A failed combined write saves neither part and still closes the create gate.
func TestCombinedWriteFailureSavesNothingAndClosesGate(t *testing.T) {
	r := newRelease(t, nil)
	u, _, _ := newUpdater(t, r, "0.9.0", &atomic.Bool{})
	dir := u.opts.Store.Dir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
	if f, err := os.CreateTemp(dir, ".permission-probe-*"); err == nil {
		f.Close()
		os.Remove(f.Name())
		t.Skip("test process can write to a read-only directory")
	}
	if err := update(u, "1.1.0", true); err == nil || !strings.Contains(err.Error(), "running-version revocation") {
		t.Fatalf("update error: %v", err)
	}
	requireRevokedCreate(t, u)
	a, err := u.opts.Store.LoadAgent()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if a != nil && (a.ReleaseManifest != nil || a.RunningRevocation != nil) {
		t.Fatalf("partial write: %+v %+v", a.ReleaseManifest, a.RunningRevocation)
	}
}
