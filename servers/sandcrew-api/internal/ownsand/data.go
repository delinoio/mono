// SPDX-License-Identifier: FSL-1.1-ALv2

package ownsand

import (
	"bytes"
	"context"
	"io"

	sdk "github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/go/uuidv7"
	run "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

type chunkWriter func([]byte) error

func (write chunkWriter) Write(data []byte) (int, error) {
	if err := write(data); err != nil {
		return 0, err
	}
	return len(data), nil
}

func (c *Client) ReadFile(ctx context.Context, d sandrun.Dev, path string, offset int64, chunk func([]byte) error) error {
	sb, err := c.sdk.Sandbox(d.OrganizationID, d.ID)
	if err != nil {
		return err
	}
	defer sb.Close()
	id, err := uuidv7.NewString()
	if err != nil {
		return err
	}
	_, err = sb.ReadFileFrom(context.WithValue(ctx, actingUser{}, d.User), sdk.FileReadParams{Path: path, ReadID: id, Offset: offset}, chunkWriter(chunk))
	return err
}

func (c *Client) WriteFile(ctx context.Context, d sandrun.Dev, path string, data []byte, mode uint32) error {
	sb, err := c.sdk.Sandbox(d.OrganizationID, d.ID)
	if err != nil {
		return err
	}
	defer sb.Close()
	return sb.WriteFileBytes(context.WithValue(ctx, actingUser{}, d.User), path, data, sdk.WriteOptions{Mode: mode})
}

func (c *Client) ExecDevSession(ctx context.Context, user string, r *run.ExecDevSessionRequest) (sandrun.ExecStream, error) {
	return c.stream(ctx, user, r.OrganizationId, r.DevSessionId, func(ctx context.Context, sb *sdk.Sandbox, emit func(sdk.ExecEvent) error) (*sdk.ExecResult, error) {
		return sb.Exec(ctx, sdk.ExecParams{ExecID: r.ExecId, Command: r.Command, Env: r.Env, WorkingDirectory: r.WorkingDirectory, Timeout: r.Timeout.AsDuration(), OnEvent: emit})
	})
}

func (c *Client) AttachDevSessionExec(ctx context.Context, user string, r *run.AttachDevSessionExecRequest) (sandrun.ExecStream, error) {
	return c.stream(ctx, user, r.OrganizationId, r.DevSessionId, func(ctx context.Context, sb *sdk.Sandbox, emit func(sdk.ExecEvent) error) (*sdk.ExecResult, error) {
		return sb.AttachExec(ctx, r.ExecId, sdk.AttachParams{StdoutOffset: r.StdoutOffset, StderrOffset: r.StderrOffset, OnEvent: emit})
	})
}

type stream struct {
	events chan *run.DevSessionExecEvent
	cancel context.CancelFunc
	err    error // Published by closing events.
}

func (s *stream) Close() { s.cancel() }
func (s *stream) Next() (*run.DevSessionExecEvent, error) {
	ev, ok := <-s.events
	if ok {
		return ev, nil
	}
	if s.err != nil {
		return nil, s.err
	}
	return nil, io.EOF
}

// Backpressure the SDK at each event. Closing the collector cancels both a
// pending send and the SDK stream, leaving the exec available for reattach.
func (c *Client) stream(ctx context.Context, user, org, id string, exec func(context.Context, *sdk.Sandbox, func(sdk.ExecEvent) error) (*sdk.ExecResult, error)) (sandrun.ExecStream, error) {
	sb, err := c.sdk.Sandbox(org, id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.WithValue(ctx, actingUser{}, user))
	s := &stream{events: make(chan *run.DevSessionExecEvent), cancel: cancel}
	send := func(ev *run.DevSessionExecEvent) error {
		select {
		case s.events <- ev:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	go func() {
		defer close(s.events)
		defer cancel()
		defer sb.Close()
		result, err := exec(ctx, sb, func(e sdk.ExecEvent) error {
			ev := &run.DevSessionExecEvent{}
			switch e.Kind {
			case sdk.ExecEventStarted:
				ev.Event = &run.DevSessionExecEvent_Started{Started: &run.DevSessionExecStarted{ExecId: e.ExecID}}
			case sdk.ExecEventStdout:
				ev.Event = &run.DevSessionExecEvent_Stdout{Stdout: &run.DevSessionExecOutput{Offset: e.Offset, Data: bytes.Clone(e.Data)}}
			case sdk.ExecEventStderr:
				ev.Event = &run.DevSessionExecEvent_Stderr{Stderr: &run.DevSessionExecOutput{Offset: e.Offset, Data: bytes.Clone(e.Data)}}
			case sdk.ExecEventOutputTruncated:
				ev.Event = &run.DevSessionExecEvent_OutputTruncated{OutputTruncated: &run.DevSessionExecOutputTruncated{StdoutOffset: e.MissingStdout.To, StderrOffset: e.MissingStderr.To}}
			}
			return send(ev)
		})
		if err != nil {
			s.err = err
			return
		}
		ev := &run.DevSessionExecEvent{}
		switch result.Kind {
		case sdk.ExecResultExited:
			exit := &run.DevSessionExecExited{TimedOut: result.TimedOut}
			if result.Signal != nil {
				exit.Status = &run.DevSessionExecExited_Signal{Signal: *result.Signal}
			} else if result.ExitCode != nil {
				exit.Status = &run.DevSessionExecExited_ExitCode{ExitCode: *result.ExitCode}
			}
			ev.Event = &run.DevSessionExecEvent_Exited{Exited: exit}
		case sdk.ExecResultFailed:
			ev.Event = &run.DevSessionExecEvent_Failed{Failed: &run.DevSessionExecFailed{Reason: run.ExecFailureReason(result.FailureReason)}}
		case sdk.ExecResultSandboxEnded:
			ev.Event = &run.DevSessionExecEvent_SandboxEnded{SandboxEnded: &run.DevSessionExecSandboxEnded{Reason: result.EndReason.String()}}
		}
		s.err = send(ev)
	}()
	return s, nil
}
