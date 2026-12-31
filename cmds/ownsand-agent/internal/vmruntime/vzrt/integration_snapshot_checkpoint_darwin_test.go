// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

type snapshotCheckpointKey struct{}

type snapshotCheckpoint struct {
	cancel  context.CancelFunc
	watch   string
	next    string
	reached bool
	nextErr error
}

type snapshotCheckpointRuntime struct {
	vmruntime.Runtime
}

func (r snapshotCheckpointRuntime) Snapshot(ctx context.Context, vm vmruntime.VM, dir string) (vmruntime.SnapshotInfo, error) {
	if checkpoint, ok := ctx.Value(snapshotCheckpointKey{}).(*snapshotCheckpoint); ok {
		// The manager derives its capture context to handle command and TTL
		// cancellation. Install the file check on that context, where the
		// runtime polls Err, and cancel the command when the file appears.
		ctx = snapshotCheckpointContext{Context: ctx, checkpoint: checkpoint}
	}
	return r.Runtime.Snapshot(ctx, vm, dir)
}

type snapshotCheckpointContext struct {
	context.Context
	checkpoint *snapshotCheckpoint
}

func (c snapshotCheckpointContext) Err() error {
	if err := c.Context.Err(); err != nil {
		return err
	}
	checkpoint := c.checkpoint
	if _, err := os.Stat(checkpoint.watch); err == nil {
		checkpoint.reached = true
		if checkpoint.next != "" {
			_, checkpoint.nextErr = os.Stat(checkpoint.next)
		}
		checkpoint.cancel()
	}
	return c.Context.Err()
}

type snapshotProbeRuntime struct {
	vmruntime.Runtime
	snapshot func(context.Context, string) (vmruntime.SnapshotInfo, error)
}

func (r snapshotProbeRuntime) Snapshot(ctx context.Context, _ vmruntime.VM, dir string) (vmruntime.SnapshotInfo, error) {
	return r.snapshot(ctx, dir)
}

func TestSnapshotCheckpointRuntime(t *testing.T) {
	t.Parallel()
	t.Run("cancels the command at the artifact checkpoint", func(t *testing.T) {
		dir := t.TempDir()
		command, cancelCommand := context.WithCancel(t.Context())
		defer cancelCommand()
		checkpoint := &snapshotCheckpoint{
			cancel: cancelCommand,
			watch:  filepath.Join(dir, "disk.img"),
			next:   filepath.Join(dir, "aux.img"),
		}
		capture, cancelCapture := context.WithCancel(context.WithValue(command, snapshotCheckpointKey{}, checkpoint))
		defer cancelCapture()
		probe := snapshotProbeRuntime{snapshot: func(ctx context.Context, dst string) (vmruntime.SnapshotInfo, error) {
			if err := ctx.Err(); err != nil || checkpoint.reached {
				t.Fatalf("before writing the artifact: reached = %v, error = %v", checkpoint.reached, err)
			}
			if err := os.WriteFile(filepath.Join(dst, "disk.img"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return vmruntime.SnapshotInfo{}, ctx.Err()
		}}
		rt := snapshotCheckpointRuntime{Runtime: probe}
		_, err := rt.Snapshot(capture, nil, dir)
		if err != context.Canceled || !checkpoint.reached || !errors.Is(checkpoint.nextErr, os.ErrNotExist) {
			t.Fatalf("after writing the artifact: reached = %v, next file error = %v, capture error = %v",
				checkpoint.reached, checkpoint.nextErr, err)
		}
		if command.Err() != context.Canceled || capture.Err() != context.Canceled {
			t.Fatalf("cancellation did not propagate: command error = %v, capture error = %v", command.Err(), capture.Err())
		}
	})

	t.Run("forwards an ordinary capture unchanged", func(t *testing.T) {
		capture, cancelCapture := context.WithCancel(t.Context())
		defer cancelCapture()
		dir := t.TempDir()
		probe := snapshotProbeRuntime{snapshot: func(ctx context.Context, dst string) (vmruntime.SnapshotInfo, error) {
			if ctx != capture || dst != dir {
				t.Fatal("ordinary capture received a different context or destination")
			}
			return vmruntime.SnapshotInfo{SizeBytes: 42}, nil
		}}
		rt := snapshotCheckpointRuntime{Runtime: probe}
		info, err := rt.Snapshot(capture, nil, dir)
		if err != nil || info.SizeBytes != 42 {
			t.Fatalf("ordinary capture = %+v, %v", info, err)
		}
	})

	t.Run("honors cancellation of the capture context", func(t *testing.T) {
		dir := t.TempDir()
		command, cancelCommand := context.WithCancel(t.Context())
		defer cancelCommand()
		checkpoint := &snapshotCheckpoint{cancel: cancelCommand, watch: filepath.Join(dir, "vm.state")}
		capture, cancelCapture := context.WithCancel(context.WithValue(command, snapshotCheckpointKey{}, checkpoint))
		defer cancelCapture()
		if err := os.WriteFile(checkpoint.watch, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		cancelCapture()
		probe := snapshotProbeRuntime{snapshot: func(ctx context.Context, _ string) (vmruntime.SnapshotInfo, error) {
			return vmruntime.SnapshotInfo{}, ctx.Err()
		}}
		rt := snapshotCheckpointRuntime{Runtime: probe}
		_, err := rt.Snapshot(capture, nil, dir)
		if err != context.Canceled || checkpoint.reached || command.Err() != nil {
			t.Fatalf("capture canceled independently: reached = %v, command error = %v, capture error = %v",
				checkpoint.reached, command.Err(), err)
		}
	})
}
