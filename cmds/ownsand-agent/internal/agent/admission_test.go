// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestPauseNewWorkSurvivesRestartAndKeepsCurrentWork(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	start := func() *Agent {
		a := newAgent(t, cp, st, id, nil)
		a.Sandboxes.SetLimits(limits)
		return a
	}
	running, _ := uuidv7.NewString()
	next, _ := uuidv7.NewString()
	create := func(a *Agent, sandboxID string) error {
		_, err := a.Sandboxes.Create(t.Context(), createCommand(sandboxID).GetCreateSandbox())
		return err
	}
	func() {
		a := start()
		defer a.shutdown()
		if err := create(a, running); err != nil {
			t.Fatal(err)
		}
		if err := a.SetNewWorkPaused(true); err != nil {
			t.Fatal(err)
		}
		if entries := a.Sandboxes.Entries(); len(entries) != 1 || entries[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatalf("paused existing work: %v", entries)
		}
		var ce *sandboxes.CommandError
		if err := create(a, next); !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
			t.Fatalf("admitted work while paused: %v", err)
		}
		_, err := a.Sandboxes.ClaimWarmSandbox(&ownsandv1.ClaimWarmSandboxCommand{
			SandboxId: running, ExpectedRevision: a.Sandboxes.Entries()[0].Revision,
			CreateTime: timestamppb.Now(), IdleTtl: durationpb.New(time.Minute),
		})
		if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
			t.Fatalf("admitted a warm claim while paused: %v", err)
		}
	}()
	a := start()
	defer a.shutdown()
	if !a.NewWorkPaused() || create(a, next) == nil {
		t.Fatal("lost admission pause after restart")
	}
	if err := a.SetNewWorkPaused(false); err != nil {
		t.Fatal(err)
	}
	if err := create(a, next); err != nil {
		t.Fatal(err)
	}
}
