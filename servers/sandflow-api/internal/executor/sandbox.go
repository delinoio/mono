// SPDX-License-Identifier: FSL-1.1-ALv2

package executor

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/uuidv7"
	run "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
	"github.com/delinoio/mono/servers/sandflow-api/internal/sje"
)

const (
	scriptPath    = "/tmp/workflow.ts"
	scriptLimit   = 4 << 20
	scriptTimeout = 30 * time.Second
)

// A worker can die between any two polls. Persist the session before it is
// used, the exec ID before submission, and the result before cleanup.
type execution struct {
	ExecID         string
	Attach         bool
	Stdout, Stderr []byte
	Finished       bool
	Output         json.RawMessage
	Error          string
}

func (x *execution) pending(res engine.Response) engine.Response {
	res.Pending = true
	res.State, _ = json.Marshal(x)
	return res
}

func (b *bound) sandbox(ctx context.Context, req engine.Request) engine.Response {
	res := engine.Response{SessionID: req.SessionID, DeviceID: req.DeviceID}
	x := execution{}
	if len(req.State) > 0 && (json.Unmarshal(req.State, &x) != nil || req.SessionID == "") {
		res.Error = "Invalid SandRun continuation."
		return res
	}
	dev := b.run.DevSessions()
	org := b.actor.OrganizationID
	if x.Finished {
		// A failed or repeated delete must never turn a recorded success into
		// a failed command that an automatic retry would execute again.
		_, err := dev.DeleteDevSession(ctx, connect.NewRequest(&run.DeleteDevSessionRequest{
			OrganizationId: org, DevSessionId: req.SessionID,
		}))
		if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
			slog.WarnContext(ctx, "sandflow_session_cleanup_failed", "attempt_id", req.AttemptID, "code", connect.CodeOf(err).String())
		}
		res.Error, res.Output = x.Error, x.Output
		return res
	}
	var session *run.DevSession
	if req.SessionID == "" {
		resp, err := dev.CreateDevSession(ctx, connect.NewRequest(&run.CreateDevSessionRequest{
			OrganizationId: org, RunnerProfileId: b.actor.RunnerProfileID, Label: "SandFlow " + req.AttemptID,
		}))
		if err != nil {
			return failed(res, "SandRun", err)
		}
		session = resp.Msg.GetDevSession()
	} else {
		resp, err := dev.GetDevSession(ctx, connect.NewRequest(&run.GetDevSessionRequest{OrganizationId: org, DevSessionId: req.SessionID}))
		if err != nil {
			return failed(res, "SandRun", err)
		}
		session = resp.Msg.GetDevSession()
	}
	if session.GetDevSessionId() == "" || req.SessionID != "" && req.SessionID != session.GetDevSessionId() ||
		session.GetOwnerUserId() != b.actor.OwnerUserID || session.GetRunnerProfileId() != b.actor.RunnerProfileID ||
		session.GetOrganizationId() != org {
		res.Error = "SandRun returned an unexpected dev session."
		return res
	}
	res.SessionID = session.GetDevSessionId()
	if id := session.GetOwnsandDeviceId(); id != "" {
		res.DeviceID = id
	}
	switch session.GetState() {
	case run.RequestState_REQUEST_STATE_QUEUED, run.RequestState_REQUEST_STATE_STARTING,
		run.RequestState_REQUEST_STATE_PAUSING, run.RequestState_REQUEST_STATE_PAUSED,
		run.RequestState_REQUEST_STATE_RESUME_QUEUED, run.RequestState_REQUEST_STATE_RESUMING:
		return x.pending(res)
	case run.RequestState_REQUEST_STATE_RUNNING:
		if session.GetDeviceState() == run.DeviceState_DEVICE_STATE_OFFLINE {
			return x.pending(res)
		}
	default:
		res.Error = "SandRun session ended before the operation completed."
		return res
	}
	if x.ExecID == "" {
		// The attempt may have queued for longer than the OwnSand admission
		// window. Allocate the exec ID only after the sandbox is running.
		id, err := uuidv7.NewString()
		if err != nil {
			return failed(res, "SandRun", err)
		}
		x.ExecID = id
		return x.pending(res)
	}
	if session.GetGuestOs() != run.GuestOs_GUEST_OS_LINUX {
		x.Error = "SandFlow requires a Linux dev session."
	} else if !b.execute(ctx, req, &x) {
		return x.pending(res)
	}
	x.Finished = true
	x.Stdout, x.Stderr = nil, nil
	return x.pending(res)
}

var errOutputIncomplete = errors.New("command output was truncated or exceeded its limit")

func (x *execution) capture(limit int) func(sandrun.ExecEvent) error {
	return func(event sandrun.ExecEvent) error {
		remaining := max(0, limit-len(x.Stdout)-len(x.Stderr))
		data := event.Data[:min(len(event.Data), remaining)]
		switch event.Kind {
		case sandrun.ExecEventStdout:
			x.Stdout = append(x.Stdout, data...)
		case sandrun.ExecEventStderr:
			x.Stderr = append(x.Stderr, data...)
		case sandrun.ExecEventOutputTruncated:
			return errOutputIncomplete
		}
		if len(data) < len(event.Data) {
			return errOutputIncomplete
		}
		return nil
	}
}

// execute reports whether the attempt has a terminal result.
func (b *bound) execute(ctx context.Context, req engine.Request, x *execution) bool {
	var script sje.Request
	var user struct{ Command []string }
	limit, timeout := maxOutput, time.Duration(0)
	if req.Kind == engine.KindScript {
		if json.Unmarshal(req.Payload, &script) != nil {
			x.Error = "Invalid workflow module."
			return true
		}
		if !x.Attach {
			program, err := sje.Program(script)
			if err != nil {
				x.Error = "Cannot prepare the SJE module. Check the async default export and replay history."
				return true
			}
			if err = b.upload(ctx, req.SessionID, program); err != nil {
				x.Error = "Could not upload the SJE module (" + connect.CodeOf(err).String() + ")."
				return true
			}
		}
		user.Command = []string{"/usr/local/bin/sje", "run", scriptPath}
		limit, timeout = scriptLimit, scriptTimeout
	} else if json.Unmarshal(req.Payload, &user) != nil || len(user.Command) == 0 || user.Command[0] == "" {
		x.Error = "A command step requires a nonempty argument array."
		return true
	}

	// Yield so that other branches can make progress and the service can
	// persist output even while a command keeps running.
	stream, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var result *sandrun.ExecResult
	var err error
	if !x.Attach {
		result, err = b.run.Exec(stream, sandrun.ExecParams{
			OrganizationID: b.actor.OrganizationID, DevSessionID: req.SessionID, ExecID: x.ExecID,
			Command: user.Command, Timeout: timeout, OnEvent: x.capture(limit),
		})
		// A process restart can lose the transition to Attach. A repeated
		// start with this ID and a new relay binding reports already_exists.
		if connect.CodeOf(err) == connect.CodeAlreadyExists {
			x.Attach = true
			return false
		}
	} else {
		result, err = b.run.AttachExec(stream, sandrun.AttachParams{
			OrganizationID: b.actor.OrganizationID, DevSessionID: req.SessionID, ExecID: x.ExecID,
			StdoutOffset: int64(len(x.Stdout)), StderrOffset: int64(len(x.Stderr)), OnEvent: x.capture(limit),
		})
	}
	switch {
	case errors.Is(err, errOutputIncomplete):
		x.Error = "SandRun output was truncated or exceeded its limit."
	case errors.Is(err, context.DeadlineExceeded) && stream.Err() != nil:
		x.Attach = true
		// A partial 4 MiB SJE journal in base64 can exceed the durable
		// state limit. Re-read it from offset zero on the next attach.
		if len(x.Stdout)+len(x.Stderr) > 3<<20 {
			x.Stdout, x.Stderr = nil, nil
		}
		return false
	case err != nil:
		x.Error = "SandRun could not confirm the command result (" + connect.CodeOf(err).String() + "). Check its effects before retrying."
	case result.Incomplete:
		x.Error = "Incomplete SandRun output."
	case result.TimedOut:
		x.Error = "The command exceeded its time limit."
	case result.Kind != sandrun.ExecResultExited || result.ExitCode == nil:
		x.Error = "The command did not exit normally."
	case *result.ExitCode != 0:
		x.Error = "The command exited with a nonzero status."
	}
	if req.Kind == engine.KindCommand {
		// A terminal stream error can leave evidence but no exit status.
		var exitCode *int64
		if result != nil {
			exitCode = result.ExitCode
		}
		x.Output, _ = json.Marshal(map[string]any{"stdout": string(x.Stdout), "stderr": string(x.Stderr), "exitCode": exitCode})
	} else if x.Error == "" {
		decoded, err := sje.Decode(script, x.Stdout)
		if err != nil {
			x.Error = "SJE replay failed. Check the recorded operations and workflow determinism."
		} else {
			x.Output, _ = json.Marshal(decoded)
		}
	}
	return true
}

func (b *bound) upload(ctx context.Context, session string, program []byte) error {
	id, err := uuidv7.NewString()
	if err != nil {
		return err
	}
	for offset := 0; offset < len(program); {
		end := min(offset+1<<20, len(program))
		req := &run.WriteDevSessionFileRequest{
			OrganizationId: b.actor.OrganizationID, DevSessionId: session, WriteId: id, Path: scriptPath,
			Offset: int64(offset), Data: program[offset:end], Mode: 0600, Final: end == len(program),
		}
		resp, err := b.run.DevSessions().WriteDevSessionFile(ctx, connect.NewRequest(req))
		if err != nil {
			return err
		}
		ack := resp.Msg
		if ack.GetWriteId() != id || ack.GetOffset() != req.Offset || ack.GetLength() != int64(end-offset) ||
			ack.GetFinished() != req.Final || req.Final && ack.GetSizeBytes() != int64(end) {
			return errors.New("invalid module upload acknowledgement")
		}
		offset = end
	}
	return nil
}
