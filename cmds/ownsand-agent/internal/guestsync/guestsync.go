// SPDX-License-Identifier: FSL-1.1-ALv2

// Package guestsync flushes and quiesces the file system of a sandbox guest
// through its guest helper, for the pause and snapshot rules of the
// runtimes.
package guestsync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Sync flushes the guest page cache to the disk with `sync` through the
// guest helper of sandboxID, so a disk copy taken while the VM is paused
// holds every completed write. The GuestService has no flush RPC; the exec
// uses an agent-generated exec_id and never reaches a caller.
func Sync(ctx context.Context, sandboxID string, dial guestclient.Dialer) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	code, err := Run(ctx, sandboxID, dial, []string{"sync"})
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("sync exited with %d", code)
	}
	return nil
}

// FreezeCommand and ThawCommand are the guest commands that Freeze and Thaw
// run. The Linux base image provides them as busybox applets. The root file
// system holds the only disk of a guest, because every other mount of the
// base image is a kernel or memory file system.
var (
	FreezeCommand = []string{"fsfreeze", "--freeze", "/"}
	ThawCommand   = []string{"fsfreeze", "--unfreeze", "/"}
)

// freezeTimeout bounds one Freeze or Thaw. The guest helper answers an exec
// from memory, so a command that outlasts it means the guest is not running.
const freezeTimeout = 30 * time.Second

// Freeze flushes the root file system of the guest and blocks every later
// write to it until Thaw. The kernel flushes the page cache and the journal
// before `fsfreeze --freeze` returns, and a write that starts afterwards
// waits, so a disk copy taken while the file system stays frozen holds every
// write that completed before the freeze and a consistent journal. The freeze
// outlives the command, so the caller must thaw on every path that does not
// end the VM, also after a failed Freeze, which can leave the file system
// frozen when the reply is lost.
func Freeze(ctx context.Context, sandboxID string, dial guestclient.Dialer) error {
	return runChecked(ctx, sandboxID, dial, FreezeCommand)
}

// Thaw releases the freeze of Freeze. Thawing a file system that is not
// frozen fails, so a caller that is unsure whether a freeze applied ignores
// the error of that thaw. A running guest answers the exec without a write to
// the frozen disk: the guest helper keeps exec results in memory, and the
// command binary is in the page cache from the freeze.
func Thaw(ctx context.Context, sandboxID string, dial guestclient.Dialer) error {
	return runChecked(ctx, sandboxID, dial, ThawCommand)
}

func runChecked(ctx context.Context, sandboxID string, dial guestclient.Dialer, command []string) error {
	ctx, cancel := context.WithTimeout(ctx, freezeTimeout)
	defer cancel()
	code, err := Run(ctx, sandboxID, dial, command)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("%s exited with %d", command[0], code)
	}
	return nil
}

// Run runs an agent-owned command in the guest through its guest helper and
// returns its exit code. The output is discarded, and the exec never
// reaches a caller. The image builds use it to provision a guest.
func Run(ctx context.Context, sandboxID string, dial guestclient.Dialer, command []string) (int64, error) {
	id, err := uuidv7.NewString()
	if err != nil {
		return 0, err
	}
	client := guestclient.New(dial)
	defer client.Close()
	s := client.Serve(ctx)
	defer s.CloseResponse()
	// Connect can return EOF from Send and keep the underlying error for Receive.
	if err := s.Send(&ownsandv1.ServeRequest{Frame: datapath.MustNewFrame(1, sandboxID, &ownsandv1.ExecRequest{
		SandboxId: sandboxID, ExecId: id, Command: command,
	})}); err != nil && !errors.Is(err, io.EOF) {
		return 0, err
	}
	for {
		resp, err := s.Receive()
		if err != nil {
			return 0, err
		}
		ev := resp.GetFrame().GetExecEvent()
		switch {
		case resp.GetFrame().GetError() != nil:
			return 0, errors.New(resp.GetFrame().GetError().GetMessage())
		case ev.GetExited() != nil:
			return exitCode(ev.GetExited())
		case ev.GetFailed() != nil:
			return 0, errors.New(ev.GetFailed().GetMessage())
		case ev.GetSandboxEnded() != nil:
			return 0, errors.New("the guest ended during the command")
		}
	}
}

// exitCode returns the exit code of a command that exited normally. The
// status is a oneof, so GetExitCode alone would read a signaled or unset
// status as a zero exit; those and a timeout are errors.
func exitCode(exited *ownsandv1.ExecExited) (int64, error) {
	if exited.GetTimedOut() {
		return 0, errors.New("the command timed out")
	}
	switch status := exited.GetStatus().(type) {
	case *ownsandv1.ExecExited_ExitCode:
		return status.ExitCode, nil
	case *ownsandv1.ExecExited_Signal:
		return 0, fmt.Errorf("the command was killed by signal %d", status.Signal)
	default:
		return 0, errors.New("the command exited without a status")
	}
}
