// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/guestdisk"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// The manager serializes pause, resume and capture per sandbox. Pending
// includes a request whose reply was lost. Held requires a successful reply
// and a confirmed HCS pause before the guest can release the freeze.
type diskFreeze struct {
	Generation uint64 `json:"generation"`
	Pending    bool   `json:"pending"`
	Held       bool   `json:"held"`
}

type diskCommand int

const (
	freezeDisk diskCommand = iota
	thawDisk
)

func (r *Runtime) diskControl(ctx context.Context, v *vm, op diskCommand) error {
	if r.diskControlFn != nil {
		return r.diskControlFn(ctx, v, op)
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return v.dialPort(ctx, guestdisk.Port) }}
	defer transport.CloseIdleConnections()
	client := ownsandv1connect.NewGuestDiskServiceClient(&http.Client{Transport: transport}, "http://ownsand-guest-disk", connect.WithReadMaxBytes(1024))
	generation := v.freeze.Generation
	if op == thawDisk {
		_, err := client.ThawRootFilesystem(ctx, connect.NewRequest(&ownsandv1.ThawRootFilesystemRequest{Generation: generation}))
		return err
	}
	// With an older image the listener is absent. Only a request that
	// acquired a connection can require rollback.
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})
	_, err := client.FreezeRootFilesystem(ctx, connect.NewRequest(&ownsandv1.FreezeRootFilesystemRequest{Generation: generation}))
	if err != nil && !connected.Load() {
		v.freeze.Pending = false
	}
	return err
}

func (r *Runtime) thaw(ctx context.Context, v *vm) error {
	if !v.freeze.Pending {
		return nil
	}
	// A lost thaw reply can mean writes have already resumed.
	v.freeze.Held = false
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := r.diskControl(ctx, v, thawDisk); err != nil {
		err = fmt.Errorf("%w: thaw guest disk: %w", vmruntime.ErrStateUncertain, err)
		v.recordTransitionError(err)
		return err
	}
	v.freeze.Pending = false
	return nil
}

// Windows VSS holds writes only briefly. Count from before the request,
// including transport, guest preparation and the HCS wait. Once paused,
// guest timers cannot let a writer run during the disk copy.
func (r *Runtime) freezeBeforePause(ctx context.Context, v *vm) (time.Time, error) {
	var expires time.Time
	if v.guestOS == ownsandv1.GuestOs_GUEST_OS_WINDOWS {
		expires = time.Now().Add(guestdisk.WindowsPauseBudget)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	v.freeze = diskFreeze{Generation: v.freeze.Generation + 1, Pending: true}
	if err := r.diskControl(ctx, v, freezeDisk); err != nil {
		r.logger.Warn("guest disk freeze failed", "sandbox_id", v.id, "error", err)
		return time.Time{}, r.thaw(context.WithoutCancel(ctx), v)
	}
	return expires, nil
}

func (f *diskFreeze) confirmPause(expires, now time.Time) {
	f.Held = f.Pending && (expires.IsZero() || now.Before(expires))
}

// A restored guest may need time to re-establish the Hyper-V socket.
// The ordinary guest probe can block on the frozen root file system.
func (r *Runtime) thawRestored(ctx context.Context, v *vm) error {
	if !v.freeze.Pending {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	for {
		err := r.thaw(ctx, v)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-v.exited:
			return err
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Keep the freeze receipt separate from the HCS memory format. Bind it to
// the unique state file so a new save cannot use an earlier confirmation.
func (f diskFreeze) save(dir string, s savedState) error {
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(filepath.Join(dir, s.StateFile+".freeze"), data, 0600)
}

func savedDiskFreeze(dir string, s savedState) (diskFreeze, error) {
	var f diskFreeze
	data, err := os.ReadFile(filepath.Join(dir, s.StateFile+".freeze"))
	if errors.Is(err, os.ErrNotExist) {
		// A legacy pause has no proof for a cold snapshot.
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return f, err
	}
	if f.Held && !f.Pending || f.Pending && f.Generation == 0 {
		return f, errors.New("invalid disk freeze receipt")
	}
	return f, nil
}
