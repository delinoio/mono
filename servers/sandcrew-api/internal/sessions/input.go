// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

// MaxInputBytes is the largest inbox file that the bridge reads.
const MaxInputBytes = 1 << 20

var errPromptSize = invalid("The message is too large. Send a shorter message.")

// PreviousSessionPath is the workspace path of the transcript that a
// restarted session gets.
const PreviousSessionPath = ".sandcrew/previous-session.md"

const restartIntro = "The transcript of the previous session is in the file `" + PreviousSessionPath +
	"` in the workspace. Read it to continue the work. The workspace is otherwise empty.\n\n"

// compact encodes a message as protobuf JSON without the whitespace that the
// encoder adds at random, so that equal messages have equal bytes.
func compact(m proto.Message) ([]byte, error) {
	raw, err := protojson.Marshal(m)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.Grow(len(raw))
	if err := json.Compact(&out, raw); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// newInput completes an input with its ID and time and encodes its inbox file.
// The time has whole seconds, so that the size does not depend on the clock.
func newInput(in *pb.BridgeInput) (encoded []byte, err error) {
	if in.InputId, err = uuidv7.NewString(); err != nil {
		return nil, err
	}
	in.CreateTime = timestamppb.New(time.Now().Truncate(time.Second))
	return compact(in)
}

// encodePrompt checks the persisted prompt before adding optional delivery metadata.
func encodePrompt(text string, restart bool) (id string, encoded []byte, err error) {
	if text == "" {
		return "", nil, invalid("The message is empty.")
	}
	prompt := &pb.PromptInput{Text: text}
	if restart {
		prompt.Text = restartIntro + text
		prompt.AttachmentPath = proto.String(PreviousSessionPath)
	}
	in := &pb.BridgeInput{Input: &pb.BridgeInput_Prompt{Prompt: prompt}}
	if encoded, err = newInput(in); err != nil {
		return "", nil, err
	}
	if len(encoded) > MaxInputBytes {
		return "", nil, errPromptSize
	}
	return in.InputId, encoded, nil
}

func insertInput(ctx context.Context, tx pgx.Tx, session, id string, encoded []byte, promptClientMessageID *string) error {
	_, err := tx.Exec(ctx, "INSERT INTO pending_inputs(input_id,session_id,encoded_input,created_at,prompt_client_message_id) VALUES($1,$2,$3,clock_timestamp(),$4)", id, session, encoded, promptClientMessageID)
	return err
}

// Input is one input RPC.
type Input struct {
	SessionID, ClientMessageID string
	Message                    *pb.BridgeInput
}

// Submit stores the input with its idempotency record and, on a paused
// session, starts the resume. A repeated ID returns the first result. New
// reports whether this call stored the input, and resumed whether it started a
// resume.
func (s *Service) Submit(ctx context.Context, in Input) (result *pb.Session, created, resumed bool, err error) {
	result, outstanding, err := s.firstResult(ctx, s.DB.Pool, in)
	if err != nil {
		return nil, false, false, err
	}
	if result != nil {
		return result, false, false, nil
	}
	var encoded []byte
	if !outstanding {
		if prompt := in.Message.GetPrompt(); prompt != nil {
			in.Message.InputId, encoded, err = encodePrompt(prompt.Text, false)
		} else {
			encoded, err = newInput(in.Message)
		}
		if err != nil {
			return nil, false, false, err
		}
	}
	cur, err := s.Mutate(ctx, in.SessionID, func(t *Tx) error {
		if result, outstanding, err = s.firstResult(ctx, t, in); err != nil || result != nil || outstanding {
			return err
		}
		if err := t.accept(ctx, in, encoded); err != nil {
			return err
		}
		created = true
		return nil
	})
	if err != nil {
		return nil, false, false, err
	}
	if result != nil {
		return result, created, false, nil
	}
	if cur.DevState == sandrunv1.RequestState_REQUEST_STATE_PAUSED && !cur.Ended() {
		// The input stays pending when SandRun does not accept the resume. A
		// retry of the client with the same ID, or ResumeSession, asks again.
		if cur, err = s.Resume(ctx, cur); err != nil {
			return nil, created, false, resumeError(err)
		}
		resumed = true
	}
	result = cur.Proto(cur.OwnerUserID)
	raw, err := proto.Marshal(result)
	if err != nil {
		return nil, created, resumed, err
	}
	_, err = s.DB.Pool.Exec(ctx, "UPDATE input_idempotency SET result=$3 WHERE session_id=$1 AND client_message_id=$2 AND result=''", in.SessionID, in.ClientMessageID, raw)
	return result, created, resumed, err
}

func resumeError(err error) error {
	switch sandrun.Code(err).String() {
	case "failed_precondition", "not_found":
		return precondition("The session cannot be resumed right now. Try again in a moment.")
	case "resource_exhausted":
		return unavailable("SandRun is busy. Try again in a moment.")
	}
	return unavailable("SandRun is unavailable. Try again in a moment.")
}

// firstResult returns the result of an earlier call with the same ID. An
// outstanding record belongs to a call that stored its input and did not
// return yet, or whose resume failed.
func (s *Service) firstResult(ctx context.Context, q querier, in Input) (result *pb.Session, outstanding bool, err error) {
	var raw []byte
	err = q.QueryRow(ctx, "SELECT result FROM input_idempotency WHERE session_id=$1 AND client_message_id=$2", in.SessionID, in.ClientMessageID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil || len(raw) == 0 {
		return nil, err == nil, err
	}
	result = new(pb.Session)
	return result, false, proto.Unmarshal(raw, result)
}

// accept checks the input against the locked session and stores it.
func (t *Tx) accept(ctx context.Context, in Input, encoded []byte) error {
	if t.Ended() {
		return precondition("The session has ended.")
	}
	if t.PermissionMode == pb.PermissionMode_PERMISSION_MODE_READ_ONLY && in.Message.GetPrompt() == nil && in.Message.GetCancelTurn() == nil {
		return precondition("A read-only session accepts only messages and turn cancellation.")
	}
	keep := in.Message.GetPrompt() != nil
	var promptClientMessageID *string
	if keep {
		promptClientMessageID = &in.ClientMessageID
	}
	if answer := in.Message.GetPermissionAnswer(); answer != nil {
		keep = true
		p, ok := t.Runtime.Permissions[answer.PermissionRequestId]
		if !ok || p.Answer != "" {
			return precondition("The permission request has already been answered or closed.")
		}
		offered := false
		for _, id := range p.Options {
			offered = offered || id == answer.OptionId
		}
		if !offered {
			return invalid("The permission request does not offer this option.")
		}
		p.Answer = in.Message.InputId
		t.Runtime.Permissions[answer.PermissionRequestId] = p
	}
	switch {
	case t.Pausing():
		if keep {
			t.Runtime.ResumeAfterPause = true
			break
		}
		fallthrough
	case t.DevState == sandrunv1.RequestState_REQUEST_STATE_PAUSED,
		t.DevState == sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED,
		t.DevState == sandrunv1.RequestState_REQUEST_STATE_RESUMING:
		if !keep {
			return precondition("The session is paused. Resume it first.")
		}
	}
	if err := insertInput(ctx, t, t.ID, in.Message.InputId, encoded, promptClientMessageID); err != nil {
		return err
	}
	t.Pending++
	t.Wake()
	// An empty result marks the call as outstanding until it returns.
	_, err := t.Exec(ctx, "INSERT INTO input_idempotency(session_id,client_message_id,result) VALUES($1,$2,'')", t.ID, in.ClientMessageID)
	return err
}

// ResumeSession starts the resume of a paused session without an input.
func (s *Service) ResumeSession(ctx context.Context, cur *Session) (next *Session, resumed bool, err error) {
	switch {
	case cur.Ended():
		return nil, false, precondition("The session has ended.")
	case cur.Pausing():
		return nil, false, precondition("The session is pausing. Try again when it is paused.")
	case cur.DevState == sandrunv1.RequestState_REQUEST_STATE_PAUSED:
		if next, err = s.Resume(ctx, cur); err != nil {
			return nil, false, resumeError(err)
		}
		return next, true, nil
	case cur.DevState == sandrunv1.RequestState_REQUEST_STATE_QUEUED, cur.DevState == sandrunv1.RequestState_REQUEST_STATE_STARTING:
		return nil, false, precondition("The session is not paused.")
	}
	// A repeated call finds the resume in progress or done.
	return cur, false, nil
}

// Deliver writes the pending inputs to the guest inbox in their order. The
// caller is the worker of the session, so no second delivery runs.
func (s *Service) Deliver(ctx context.Context, id string) error {
	rows, err := s.DB.Pool.Query(ctx, "SELECT input_id::text FROM pending_inputs WHERE session_id=$1 AND written_at IS NULL ORDER BY input_id", id)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, input := range ids {
		cur, err := s.Load(ctx, id)
		if err != nil {
			return err
		}
		if !cur.Deliverable() {
			return nil
		}
		var encoded []byte
		var promptClientMessageID *string
		err = s.DB.Pool.QueryRow(ctx, "SELECT encoded_input,prompt_client_message_id::text FROM pending_inputs WHERE input_id=$1", input).Scan(&encoded, &promptClientMessageID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		name := input + ".json"
		var message pb.BridgeInput
		if err := protojson.Unmarshal(encoded, &message); err != nil {
			return err
		}
		// Older API workers decode the stored bytes strictly. Enrich only
		// the file sent to a bridge that can report prompt client IDs.
		if prompt := message.GetPrompt(); prompt != nil && promptClientMessageID != nil &&
			cur.ProtocolMinor != nil && *cur.ProtocolMinor >= pb.BridgePromptCorrelationMinor {
			prompt.ClientMessageId = *promptClientMessageID
			enriched, err := compact(&message)
			if err != nil {
				return err
			}
			// The unchanged prompt still fits when the optional ID does not.
			if len(enriched) <= MaxInputBytes {
				encoded = enriched
			}
		}
		if message.RequiresControlSignature() {
			key, err := s.bridgeControlKey(ctx, cur)
			if err != nil {
				return err
			}
			name = input + "." + pb.BridgeControlSignature(key, encoded) + ".json"
			clear(key)
		}
		if err := sandrun.WriteFile(ctx, s.SandRun, cur.Dev(), cur.statePath("inbox", name), encoded, 0o600); err != nil {
			return err
		}
		// Serialize with exec replacement so a write for the previous exec
		// cannot mark the new exec's delivery complete.
		if _, err := s.DB.Pool.Exec(ctx, `WITH active_exec AS (
  SELECT session_id FROM sessions WHERE session_id=$2 AND bridge_exec_id IS NOT DISTINCT FROM $3::uuid FOR UPDATE
)
UPDATE pending_inputs SET written_at=now() FROM active_exec
WHERE pending_inputs.session_id=active_exec.session_id AND input_id=$1`, input, id, cur.BridgeExecID); err != nil {
			return err
		}
	}
	return nil
}

// Deliverable reports whether the bridge accepts inbox files now.
func (s *Session) Deliverable() bool {
	return !s.UnsupportedBridge() && (s.State == pb.SessionState_SESSION_STATE_RUNNING || s.State == pb.SessionState_SESSION_STATE_WAITING_FOR_INPUT)
}

// HasUndelivered reports whether an input waits for its first write.
func (s *Service) HasUndelivered(ctx context.Context, id string) (ok bool, err error) {
	err = s.DB.Pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pending_inputs WHERE session_id=$1 AND written_at IS NULL)", id).Scan(&ok)
	return ok, err
}
