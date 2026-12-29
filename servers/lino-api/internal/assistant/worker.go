// SPDX-License-Identifier: FSL-1.1-ALv2

package assistant

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"
	crew "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/lino-api/internal/memory"
)

// Worker runs one bounded tick for a leased owner. Update serializes each
// transition under a row lock and rolls back on error.
type Worker struct {
	Update     func(context.Context, string, func(*State, Documents) error) error
	Memory     Memories
	Token      func(context.Context) (string, error)
	Endpoint   string
	HTTPClient *http.Client
	Now        func() time.Time
}

type turnFailure struct {
	id    string
	cause error
}

func (e *turnFailure) Error() string { return e.cause.Error() }

func (e *turnFailure) Unwrap() error { return e.cause }

// FailedTurnID returns the turn associated with a failed tick transition.
func FailedTurnID(err error) string {
	if failure, ok := errors.AsType[*turnFailure](err); ok {
		return failure.id
	}
	return ""
}

func singleChangedTurn(before, after []turn) string {
	previous := make(map[string]int, len(before))
	for i, t := range before {
		previous[t.ID] = i
	}
	if len(previous) != len(before) {
		return ""
	}
	var changedID string
	changes := 0
	for _, t := range after {
		if i, exists := previous[t.ID]; !exists || !reflect.DeepEqual(before[i], t) {
			changedID = t.ID
			changes++
		}
		delete(previous, t.ID)
	}
	if changes+len(previous) != 1 {
		return ""
	}
	for removedID := range previous {
		return removedID
	}
	return changedID
}

// updateTickState associates a failed reservation or retry write with its only changed turn.
func (w *Worker) updateTickState(ctx context.Context, owner string, fn func(*State, Documents) error) error {
	var turnID string
	err := w.Update(ctx, owner, func(s *State, docs Documents) error {
		turnID = ""
		// These transitions only add or remove turns and edit their scalar fields.
		before := slices.Clone(s.Turns)
		cleanupBefore := slices.Clone(s.Cleanup)
		if err := fn(s, docs); err != nil {
			return err
		}
		if slices.Equal(cleanupBefore, s.Cleanup) {
			turnID = singleChangedTurn(before, s.Turns)
		}
		return nil
	})
	if err != nil && turnID != "" {
		return &turnFailure{id: turnID, cause: err}
	}
	return err
}

func (w *Worker) now() time.Time {
	if w.Now != nil {
		return w.Now().UTC()
	}
	return time.Now().UTC()
}

func (w *Worker) Tick(ctx context.Context, owner string) error {
	ctx, stop := context.WithTimeout(ctx, 40*time.Second)
	defer stop()
	now := w.now()
	var ready []turn
	var cleanupQueue []cleanup
	if err := w.updateTickState(ctx, owner, func(s *State, _ Documents) error {
		reserved, err := s.reserve(now)
		if err != nil {
			return err
		}
		ready = reserved
		for _, c := range s.Cleanup {
			if !c.Next.After(now) {
				cleanupQueue = append(cleanupQueue, c)
			}
			if len(cleanupQueue) >= 4 {
				break
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if len(ready) == 0 && len(cleanupQueue) == 0 {
		return nil
	}

	c, err := w.client(ctx, owner)
	if err != nil {
		slog.WarnContext(ctx, "lino_credential_unavailable")
		return w.updateTickState(ctx, owner, func(s *State, _ Documents) error {
			for _, v := range ready {
				if current := s.find(v.ID); current != nil {
					if err := s.blocked(now, current, "Model access is temporarily unavailable.", now.Add(retryInterval)); err != nil {
						return &turnFailure{id: v.ID, cause: err}
					}
				}
			}
			for i := range s.Cleanup {
				if !s.Cleanup[i].Next.After(now) {
					s.Cleanup[i].Next = now.Add(retryInterval)
				}
			}
			return nil
		})
	}
	var group sync.WaitGroup
	failures := make(chan error, len(ready)+len(cleanupQueue))
	for _, v := range ready {
		group.Go(func() {
			if err := w.advance(ctx, c, v); err != nil {
				failures <- &turnFailure{id: v.ID, cause: err}
			}
		})
	}
	for _, item := range cleanupQueue {
		group.Go(func() {
			err := c.remove(ctx, item)
			if err != nil {
				slog.WarnContext(ctx, "lino_session_cleanup_failed", "code", connect.CodeOf(err).String())
			}
			if updateErr := w.Update(ctx, owner, func(s *State, _ Documents) error {
				i := slices.Index(s.Cleanup, item)
				if i < 0 {
					return nil
				}
				if err != nil {
					s.Cleanup[i].Next = now.Add(retryInterval)
				} else {
					s.Cleanup = slices.Delete(s.Cleanup, i, i+1)
				}
				return nil
			}); updateErr != nil {
				if item.RequestID != "" {
					updateErr = &turnFailure{id: item.RequestID, cause: updateErr}
				}
				failures <- updateErr
			}
		})
	}
	group.Wait()
	close(failures)
	return <-failures
}

func (s *State) find(id string) *turn {
	for i := range s.Turns {
		if s.Turns[i].ID == id {
			return &s.Turns[i]
		}
	}
	return nil
}

func (w *Worker) advance(ctx context.Context, c client, v turn) error {
	if v.Prompt == "" && v.SessionID == "" {
		var items []memory.Evidence
		if v.Operation != plan {
			var err error
			items, err = w.evidence(ctx, c.owner, v)
			if errors.Is(err, memory.ErrNotFound) || errors.Is(err, memory.ErrInvalid) {
				return w.finish(ctx, c.owner, v, result{}, "I cannot access some of the saved material. Review the selected sources.")
			}
			if err != nil {
				return w.retry(ctx, c.owner, v, "Saved material is temporarily unavailable.")
			}
			if len(items) == 0 && v.Operation == research {
				return w.finish(ctx, c.owner, v, result{Outcome: "unchanged"}, "")
			}
		}
		var start bool
		err := w.Update(ctx, c.owner, func(s *State, docs Documents) error {
			current := s.find(v.ID)
			if current == nil {
				return nil
			}
			if len(items) != 0 {
				// Search runs outside the owner lock. A deletion before this
				// transaction could not cancel a turn that had no source IDs yet.
				ids := make([]string, len(items))
				for i, item := range items {
					ids[i] = item.ID
				}
				ok, err := docs.Exists(ctx, c.owner, ids)
				if err != nil {
					return err
				}
				if !ok {
					// Keep the reservation and search again on the next poll.
					return nil
				}
			}
			if err := s.prepare(current, w.now(), items); err != nil {
				return err
			}
			v = *current
			start = true
			return nil
		})
		if errors.Is(err, ErrInvalid) {
			return w.finish(ctx, c.owner, v, result{}, "Please narrow down the material for this request.")
		}
		if err != nil || !start {
			return err
		}
	}
	session, err := c.session(ctx, v)
	if err != nil {
		return w.handleError(ctx, c.owner, v, err)
	}
	if v.SessionID == "" {
		v.SessionID = session.GetSessionId()
		var current bool
		if err := w.Update(ctx, c.owner, func(s *State, _ Documents) error {
			run := s.find(v.ID)
			if run == nil {
				// Cancellation already queued cleanup by the creation key.
				return nil
			}
			current = true
			run.SessionID = v.SessionID
			run.Prompt = ""
			if t := s.task(v.TaskID); t != nil {
				t.SessionID = v.SessionID
				t.record(w.now(), "session", string(v.Operation))
			}
			return nil
		}); err != nil || !current {
			return err
		}
	}
	switch session.GetState() {
	case crew.SessionState_SESSION_STATE_ENDED:
		// A queue timeout never started a sandbox or produced a
		// transcript. Keep the request until capacity returns.
		if session.GetEndReason() == crew.SessionEndReason_SESSION_END_REASON_QUEUE_EXPIRED {
			return w.requeue(ctx, c.owner, v)
		}
	case crew.SessionState_SESSION_STATE_DISCONNECTED:
		return w.retry(ctx, c.owner, v, "The execution device is offline. I will continue when it reconnects.")
	case crew.SessionState_SESSION_STATE_QUEUED, crew.SessionState_SESSION_STATE_RESUME_QUEUED:
		return w.retry(ctx, c.owner, v, "Waiting for an available execution device.")
	case crew.SessionState_SESSION_STATE_STARTING, crew.SessionState_SESSION_STATE_RUNNING, crew.SessionState_SESSION_STATE_RESUMING:
		return w.Update(ctx, c.owner, func(s *State, _ Documents) error {
			if cur := s.find(v.ID); cur != nil {
				cur.LastProblem = ""
				if t := s.task(v.TaskID); t != nil {
					t.BlockedReason = ""
				}
			}
			return nil
		})
	}
	raw, err := c.transcript(ctx, v)
	if errors.Is(err, errIncomplete) {
		if session.GetState() == crew.SessionState_SESSION_STATE_ENDED {
			return w.finish(ctx, c.owner, v, result{}, "The sandbox ended before the check completed. Review the device and model setup.")
		}
		if w.now().Before(v.Started.Add(30 * time.Minute)) {
			return nil
		}
		return w.finish(ctx, c.owner, v, result{}, "I could not verify the result of this check.")
	}
	if err != nil {
		return w.handleError(ctx, c.owner, v, err)
	}
	r, err := decode(raw, v)
	if err != nil {
		return w.handleError(ctx, c.owner, v, err)
	}
	return w.finish(ctx, c.owner, v, r, "")
}

func (w *Worker) handleError(ctx context.Context, owner string, v turn, err error) error {
	slog.WarnContext(ctx, "lino_turn_failed", "turn_id", v.ID, "operation", v.Operation, "code", connect.CodeOf(err).String())
	if errors.Is(err, errDenied) {
		return w.Update(ctx, owner, func(s *State, _ Documents) error {
			if s.find(v.ID) == nil {
				return nil
			}
			const reason = "A specialist requested a tool outside its read-only permissions. The request was denied."
			now := w.now()
			s.cancel(func(t turn) bool { return t.ID == v.ID }, now)
			if t := s.task(v.TaskID); t != nil {
				t.Revision++
				t.Status = paused
				t.BlockedReason = reason
				t.record(now, "permission_denied", reason)
				return s.brief(now, Briefing{TaskID: t.ID, Text: reason, Evidence: t.Condition, MemoryIDs: t.MemoryIDs})
			}
			if v.Operation == research {
				return nil
			}
			return s.reply(now, reason, nil)
		})
	}
	if errors.Is(err, ErrInvalid) {
		return w.finish(ctx, owner, v, result{}, "I could not verify the specialist's result. No action was taken.")
	}
	switch connect.CodeOf(err) {
	case connect.CodeInvalidArgument, connect.CodePermissionDenied, connect.CodeNotFound, connect.CodeFailedPrecondition:
		return w.finish(ctx, owner, v, result{}, "Check the model credential, workspace and execution profile before retrying.")
	default:
		return w.retry(ctx, owner, v, "I could not reach the execution service. I will try again.")
	}
}

func (w *Worker) retry(ctx context.Context, owner string, v turn, why string) error {
	return w.Update(ctx, owner, func(s *State, _ Documents) error {
		if cur := s.find(v.ID); cur != nil {
			now := w.now()
			return s.blocked(now, cur, why, now.Add(retryInterval))
		}
		return nil
	})
}

func (w *Worker) finish(ctx context.Context, owner string, v turn, r result, problem string) error {
	return w.Update(ctx, owner, func(s *State, docs Documents) error {
		current := s.find(v.ID)
		if current == nil {
			return nil
		}
		now := w.now()
		if r.Document != nil {
			doc, err := docs.SaveGenerated(ctx, owner, memory.Input{RequestID: v.ID, Text: r.Document.Text, Title: r.Document.Title, RelatedIDs: r.MemoryIDs})
			switch {
			case err == nil:
				r.MemoryIDs = append(r.MemoryIDs, doc.ID)
			case errors.Is(err, memory.ErrInvalid), errors.Is(err, memory.ErrNotFound), errors.Is(err, memory.ErrConflict):
				problem = "I could not save the requested document."
			default:
				return s.blocked(now, current, "Saving the requested document is temporarily unavailable.", now.Add(retryInterval))
			}
		}
		s.cancel(func(t turn) bool { return t.ID == v.ID }, now)
		if problem != "" {
			return s.gap(now, v, problem)
		}
		err := s.apply(now, v, r)
		if errors.Is(err, ErrConflict) || errors.Is(err, ErrInvalid) {
			return s.gap(now, v, "I could not apply that change. Please review the current task and clarify what should change.")
		}
		return err
	})
}

// A new creation key is safe only for a known terminal session. The same
// authenticated owner, request and deadline still apply after a queue timeout.
func (w *Worker) requeue(ctx context.Context, owner string, v turn) error {
	return w.Update(ctx, owner, func(s *State, _ Documents) error {
		if s.find(v.ID) == nil {
			return nil
		}
		now := w.now()
		s.cancel(func(t turn) bool { return t.ID == v.ID }, now)
		if t := s.task(v.TaskID); t != nil {
			t.NextCheck = now.Add(retryInterval)
			t.BlockedReason = "The wait for an available device timed out. I will retry when capacity is available."
			t.record(now, "gap", t.BlockedReason)
			return s.deadline(now, t)
		}
		if v.Operation == research {
			return nil
		}
		return s.queue(turn{Operation: v.Operation, Next: now.Add(retryInterval), Text: v.Text, Query: v.Query, MemoryIDs: v.MemoryIDs, RequestedAt: v.RequestedAt, LastProblem: v.LastProblem})
	})
}
