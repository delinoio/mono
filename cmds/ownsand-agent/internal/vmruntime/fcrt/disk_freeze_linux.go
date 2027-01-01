// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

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
	"slices"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/guestdisk"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

const diskFreezeFile = "rootfs-freeze.json"

type diskFreeze struct {
	generation uint64
	// pending means the agent must confirm thaw, even after a lost freeze reply.
	pending bool
	// held means the guest confirmed freeze and the agent has sent no thaw.
	held bool
}

// The agent stages this record with a saved memory pause. Firecracker restores
// the guest freeze and its generation from memory, so the agent must restore
// its side of the same boundary before it can publish a running sandbox.
type savedDiskFreeze struct {
	Generation uint64 `json:"generation"`
	Held       bool   `json:"held"`
}

func (f diskFreeze) save(dir string) error {
	b, err := json.Marshal(savedDiskFreeze{Generation: f.generation, Held: f.held})
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(filepath.Join(dir, diskFreezeFile), b, 0o600)
}

func readSavedDiskFreeze(dir string, state vmruntime.SavedState) (diskFreeze, error) {
	if !slices.ContainsFunc(state.Files, func(file vmruntime.SavedStateFile) bool { return file.Name == diskFreezeFile }) {
		return diskFreeze{}, nil
	}
	b, err := os.ReadFile(filepath.Join(dir, diskFreezeFile))
	if err != nil {
		return diskFreeze{}, fmt.Errorf("read the saved root file system freeze: %w", err)
	}
	var saved savedDiskFreeze
	if err := json.Unmarshal(b, &saved); err != nil {
		return diskFreeze{}, fmt.Errorf("decode the saved root file system freeze: %w", err)
	}
	if saved.Generation == 0 {
		return diskFreeze{}, errors.New("invalid saved root file system freeze generation")
	}
	return diskFreeze{generation: saved.Generation, pending: saved.Held, held: saved.Held}, nil
}

func (v *vm) diskClient() (ownsandv1connect.GuestDiskServiceClient, func()) {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return v.dialGuestPort(ctx, guestdisk.Port)
		},
	}
	return ownsandv1connect.NewGuestDiskServiceClient(&http.Client{Transport: transport}, "http://ownsand-guest-disk",
		connect.WithReadMaxBytes(1024)), transport.CloseIdleConnections
}

func (v *vm) freezeDisk(ctx context.Context) error {
	if v.diskFreeze.held {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	client, closeIdle := v.diskClient()
	defer closeIdle()
	// Connect can replace a dial error with a status code. Track whether HTTP
	// acquired a connection, which it must do before sending the request.
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) {
		connected.Store(true)
	}})
	v.diskFreeze.generation++
	v.diskFreeze.pending = true
	_, err := client.FreezeRootFilesystem(ctx, connect.NewRequest(&ownsandv1.FreezeRootFilesystemRequest{Generation: v.diskFreeze.generation}))
	if err != nil {
		if !connected.Load() {
			v.diskFreeze.pending = false
			return fmt.Errorf("reach guest disk control listener: %w", err)
		}
		return fmt.Errorf("freeze guest root file system: %w", err)
	}
	v.diskFreeze.held = true
	return nil
}

func (v *vm) thawDisk(ctx context.Context) error {
	return v.thawDiskAttempt(context.WithoutCancel(ctx))
}

func (v *vm) thawDiskAttempt(ctx context.Context) error {
	if !v.diskFreeze.pending || v.hasExited() {
		return nil
	}
	// A thaw may apply even when its reply is lost. Invalidate the boundary
	// before sending it and retain the generation until we get confirmation.
	v.diskFreeze.held = false
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client, closeIdle := v.diskClient()
	defer closeIdle()
	_, err := client.ThawRootFilesystem(ctx, connect.NewRequest(&ownsandv1.ThawRootFilesystemRequest{Generation: v.diskFreeze.generation}))
	if err != nil {
		return fmt.Errorf("%w: thaw guest root file system: %w", vmruntime.ErrStateUncertain, err)
	}
	v.diskFreeze.pending = false
	return nil
}

func (v *vm) waitRestoredDiskThaw(ctx context.Context) error {
	if !v.diskFreeze.pending {
		return nil
	}
	const retryInterval = 100 * time.Millisecond
	ticker := time.NewTicker(retryInterval)
	defer ticker.Stop()
	for {
		err := v.thawDiskAttempt(ctx)
		if err == nil {
			return checkGuestExit(v.Exited())
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-v.Exited():
			return errFirecrackerExitedDuringBoot
		case <-ticker.C:
		}
	}
}
