// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/events"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/notify"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/ownsand"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/transcripts"
)

// Bridges returns the verified bridge binary of a release target.
type Bridges interface {
	Binary(target string) ([]byte, error)
}

// Timing holds the intervals of the contract. Tests shorten them.
type Timing struct {
	// Poll and PausedPoll are the GetDevSession intervals.
	Poll, PausedPoll time.Duration
	// Evaluate is the longest time between two evaluations of a timer.
	Evaluate time.Duration
	// BackoffMin and BackoffMax bound every retry delay.
	BackoffMin, BackoffMax time.Duration
	// Provision is how long a bridge start is retried.
	Provision time.Duration
}

// DefaultTiming returns the values of the contract.
func DefaultTiming() Timing {
	return Timing{Poll: 30 * time.Second, PausedPoll: 5 * time.Minute, Evaluate: time.Minute,
		BackoffMin: time.Second, BackoffMax: time.Minute, Provision: 10 * time.Minute}
}

// Service runs session operations. Every field is required except Notify.
type Service struct {
	Directory             *membership.Directory
	DB                    *db.DB
	SandRun               sandrun.API
	OwnSand               *ownsand.Client
	EnableOwnSandSessions bool
	Keys                  *secrets.Keyring
	Metrics               *metrics.Metrics
	Uploader              *transcripts.ChunkUploader
	Reader                *transcripts.Reader
	Bridges               Bridges
	Log                   *slog.Logger
	Timing                Timing
	// Notify sends one Web Push notification without blocking.
	Notify func(ownerID, sessionID string, reason notify.Reason)
}

// ErrGone reports a session that does not exist any more.
var ErrGone = connect.NewError(connect.CodeNotFound, errors.New("session not found"))

func invalid(msg string) error { return connect.NewError(connect.CodeInvalidArgument, errors.New(msg)) }
func precondition(msg string) error {
	return connect.NewError(connect.CodeFailedPrecondition, errors.New(msg))
}
func unavailable(msg string) error {
	return connect.NewError(connect.CodeUnavailable, errors.New(msg))
}

// Load reads one session without a lock.
func (s *Service) Load(ctx context.Context, id string) (*Session, error) {
	row, err := scan(s.DB.Pool.QueryRow(ctx, "SELECT "+columns+" FROM sessions WHERE session_id=$1", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrGone
	}
	return row, err
}

// Query returns the sessions of a WHERE clause (and what follows it).
func (s *Service) Query(ctx context.Context, where string, args ...any) ([]*Session, error) {
	rows, err := s.DB.Pool.Query(ctx, "SELECT "+columns+" FROM sessions WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Session, error) { return scan(r) })
}

// Tx is one change of a session. The session row is locked until it commits.
type Tx struct {
	pgx.Tx
	*Session
	svc *Service
	// Now is the database time of the change.
	Now time.Time
	// Pending is the number of pending inputs. A function that inserts or
	// deletes an input keeps it current.
	Pending int
	wake    bool
	after   []func()
}

// Wake tells the watchers and the worker about a change outside of the row.
func (t *Tx) Wake() { t.wake = true }

// OnCommit runs fn after the transaction committed.
func (t *Tx) OnCommit(fn func()) { t.after = append(t.after, fn) }

// Mutate locks the session, applies fn to it, derives the state and stores the
// row with its notification in one transaction. The log record, the metrics
// and the Web Push notifications of a state change follow the commit.
func (s *Service) Mutate(ctx context.Context, id string, fn func(*Tx) error) (*Session, error) {
	var t *Tx
	var before *Session
	err := s.DB.InTx(ctx, func(tx pgx.Tx) (err error) {
		t, before, err = s.change(ctx, tx, id, fn)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.committed(ctx, before, t)
	return t.Session, nil
}

// change is Mutate inside the transaction of the caller, which calls committed
// after its commit.
func (s *Service) change(ctx context.Context, tx pgx.Tx, id string, fn func(*Tx) error) (*Tx, *Session, error) {
	row, err := scan(tx.QueryRow(ctx, "SELECT "+columns+" FROM sessions WHERE session_id=$1 FOR UPDATE", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrGone
	}
	if err != nil {
		return nil, nil, err
	}
	t := &Tx{Tx: tx, Session: row, svc: s}
	// A second statement, because the first one can count before it waits for
	// the lock.
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp(),(SELECT count(*) FROM pending_inputs WHERE session_id=$1)", id).Scan(&t.Now, &t.Pending); err != nil {
		return nil, nil, err
	}
	before, err := clone(row)
	if err != nil {
		return nil, nil, err
	}
	if err := fn(t); err != nil {
		return nil, nil, err
	}
	t.settle(before)
	return t, before, t.store(ctx, before)
}

// clone copies the fields that a change can modify in place.
func clone(s *Session) (*Session, error) {
	c := *s
	c.Agent = proto.CloneOf(s.Agent)
	raw, err := json.Marshal(s.Runtime)
	if err != nil {
		return nil, err
	}
	c.Runtime = Runtime{}
	return &c, json.Unmarshal(raw, &c.Runtime)
}

// settle derives the state and starts or stops the pause delay.
func (t *Tx) settle(before *Session) {
	t.State = t.derive(t.Pending)
	const waiting = pb.SessionState_SESSION_STATE_WAITING_FOR_INPUT
	if t.State != waiting {
		t.WaitingSince = nil
		return
	}
	if before.State != waiting || t.WaitingSince == nil {
		now := t.Now
		t.WaitingSince = &now
	}
	if t.Runtime.TurnNotice && t.Runtime.Activity == pb.AgentActivity_AGENT_ACTIVITY_IDLE {
		// One transaction can hold a whole turn, so the state before it does not
		// matter.
		t.Runtime.TurnNotice = false
		t.Notify(notify.TurnEnded)
	}
}

// Notify sends a Web Push notification to the owner after the commit.
func (t *Tx) Notify(reason notify.Reason) {
	if send := t.svc.Notify; send != nil {
		ownerID, sessionID := t.OwnerUserID, t.ID
		t.OnCommit(func() { send(ownerID, sessionID, reason) })
	}
}

func (t *Tx) store(ctx context.Context, before *Session) error {
	same := proto.Equal(before.Agent, t.Agent)
	a, b := *before, *t.Session
	a.Agent, b.Agent = nil, nil
	runtime, err := json.Marshal(t.Runtime)
	if err != nil {
		return err
	}
	old, err := json.Marshal(before.Runtime)
	if err != nil {
		return err
	}
	a.Runtime, b.Runtime = Runtime{}, Runtime{}
	if same && string(old) == string(runtime) && reflect.DeepEqual(a, b) {
		if t.wake {
			return events.Send(ctx, t, events.Change{SessionID: t.ID, OrganizationID: t.OrganizationID, Sequence: t.LastSequence, Metadata: true})
		}
		return nil
	}
	var agent []byte
	if t.Agent != nil {
		if agent, err = protojson.Marshal(t.Agent); err != nil {
			return err
		}
	}
	if _, err := t.Exec(ctx, `UPDATE sessions SET dev_state=$2,dev_cleanup=$3,state=$4,end_reason=$5,permission_mode=$6,bridge_version=$7,protocol_major=$8,
 protocol_minor=$9,agent_version=$10,last_sequence=$11,log_end_offset=$12,bridge_exec_id=$13,stdout_offset=$14,started_at=$15,paused_at=$16,
 scheduled_deletion_at=$17,ended_at=$18,waiting_since=$19,agent_options=$20,runtime=$21,workspace_path=$22 WHERE session_id=$1`,
		t.ID, t.DevState, t.DevCleanup, t.State, t.EndReason, t.PermissionMode, t.BridgeVersion, t.ProtocolMajor,
		t.ProtocolMinor, t.AgentVersion, t.LastSequence, t.LogEndOffset, t.BridgeExecID, t.StdoutOffset, t.StartedAt, t.PausedAt,
		t.ScheduledDeletion, t.EndedAt, t.WaitingSince, agent, runtime, t.WorkspacePath); err != nil {
		return err
	}
	// Offsets change with every line. They concern neither a watcher nor the
	// worker of the session.
	a.LastSequence, a.LogEndOffset, a.StdoutOffset = b.LastSequence, b.LogEndOffset, b.StdoutOffset
	metadata := t.wake || !same || string(old) != string(runtime) || !reflect.DeepEqual(a, b)
	if !metadata && before.LastSequence == t.LastSequence {
		return nil
	}
	return events.Send(ctx, t, events.Change{SessionID: t.ID, OrganizationID: t.OrganizationID, Sequence: t.LastSequence, Metadata: metadata})
}

// Attrs returns the identifiers that every record of a session carries.
func (s *Session) Attrs() []any {
	attrs := []any{"organization_id", s.OrganizationID, "user_id", s.OwnerUserID, "session_id", s.ID, "dev_session_id", s.DevSessionID,
		"vendor", enumName(s.Vendor.String(), "AGENT_VENDOR_")}
	if s.BridgeExecID != nil {
		attrs = append(attrs, "exec_id", *s.BridgeExecID)
	}
	if s.BridgeVersion != nil {
		attrs = append(attrs, "bridge_version", *s.BridgeVersion)
	}
	if s.ProtocolMajor != nil && s.ProtocolMinor != nil {
		attrs = append(attrs, "bridge_protocol_major", *s.ProtocolMajor, "bridge_protocol_minor", *s.ProtocolMinor)
	}
	if s.AgentVersion != nil {
		attrs = append(attrs, "agent_version", *s.AgentVersion)
	}
	return attrs
}

func (s *Service) committed(ctx context.Context, before *Session, t *Tx) {
	ctx = context.WithoutCancel(ctx)
	if before.State != t.State {
		attrs := append(t.Attrs(), "previous_state", enumName(before.State.String(), "SESSION_STATE_"), "state", enumName(t.State.String(), "SESSION_STATE_"))
		if t.EndReason != nil {
			attrs = append(attrs, "end_reason", enumName(t.EndReason.String(), "SESSION_END_REASON_"))
			s.Metrics.SessionEnd(ctx, *t.EndReason)
		}
		s.Log.InfoContext(ctx, "session_state_changed", attrs...)
	}
	for _, fn := range t.after {
		fn()
	}
}
