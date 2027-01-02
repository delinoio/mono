// SPDX-License-Identifier: FSL-1.1-ALv2

// Package api implements the Connect handlers of the control plane. The
// owning contracts are docs/servers-ownsand-api-foundation.md and
// docs/protos-ownsand-api-contract.md.
package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/ratelimit"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
)

// Durations of the contract.
const (
	invitationLifetime     = 7 * 24 * time.Hour
	deviceSessionLifetime  = 15 * time.Minute
	tombstoneLifetime      = 365 * 24 * time.Hour
	signedURLLifetime      = 15 * time.Minute
	maxNameLength          = 100
	organizationKeyPrefix  = "organizations/"
	snapshotObjectsSegment = "/snapshots/"
)

// DisplayNameSource reads member display names from the Delino Accounts
// API. A nil source, or an error, gives members without display names.
type DisplayNameSource interface {
	DisplayNames(ctx context.Context, userIDs []string) (map[string]string, error)
}

// Limits holds the rate limiters of the unauthenticated and secret-taking
// RPCs (see the Security section of the contract).
type Limits struct {
	// PerDevice limits Enroll by token prefix and failed Authenticate and
	// ConfirmRemoval proofs by device ID.
	PerDevice *ratelimit.Limiter
	// PerPrefix limits AcceptInvitation per invitation prefix and failed API
	// key validations per key prefix.
	PerPrefix *ratelimit.Limiter
	// PerClient holds one bucket per trusted client address. The device RPCs
	// (including CreateChallenge), AcceptInvitation and failed API key
	// validations share it.
	PerClient *ratelimit.Limiter
}

// DefaultLimits returns the recorded limits: 10 requests per device ID or
// prefix per minute with a burst of 10, and 120 per client address per
// minute with a burst of 60.
func DefaultLimits(now func() time.Time) Limits {
	return Limits{
		PerDevice: ratelimit.New(10.0/60, 10, now),
		PerPrefix: ratelimit.New(10.0/60, 10, now),
		PerClient: ratelimit.New(2, 60, now),
	}
}

// Service holds the dependencies of every handler.
type Service struct {
	enrollments         enrollmentSessions
	Fixture             *ProjectionFixture
	Directory           Directory
	SandRunClientID     string
	ActForUserClientIDs []string
	DB                  *db.DB
	Logger              *slog.Logger
	Now                 func() time.Time
	Nonces              *auth.NonceIssuer
	Limits              Limits
	DisplayNames        DisplayNameSource
	// Notify, when set, tells the lease holder's event processor that a
	// transaction wrote control events, so it does not wait for its next
	// poll.
	Notify  func()
	control *Control

	// Agent channel dependencies.
	Hub   *hub.Hub
	Lease LeaseHolder
	// BaselineReady, when set, reports whether the lease holder's control
	// event baseline (the cursor) is established for the current lease
	// period. Channel admission runs it inside Lease.WhileHeld and refuses a
	// channel while it reports false, so every channel observes the state
	// and the device limits after the baseline: an event at or before the
	// baseline is visible to what the channel reads, and an event after it
	// reaches the channel through the event processor. It must be in-memory
	// work that does not call the lease. NewControl installs it; nil admits
	// whenever the lease is held.
	BaselineReady func() bool
	// Objects signs snapshot part URLs and deletes R2 prefixes; nil when R2
	// is not configured.
	Objects objectstore.Store
	// STUNURLs are sent to agents in the configuration message and to
	// callers by GetIceServers.
	STUNURLs []string
	// RelayOrigin is sent to callers in AuthorizeRelayResponse.relay_origin
	// so that they send RelayService requests to the relay host, which is
	// not behind an HTTP proxy. Empty sends no origin: callers keep using
	// the origin that they called.
	RelayOrigin string
	// SnapshotPartSizeBytes is the export part size.
	SnapshotPartSizeBytes int64
	// AllowTestRuntimePlacement lets creates use devices that run the
	// nonisolating process test runtime. Only a test stack sets it.
	AllowTestRuntimePlacement bool
	// Timing of the contract; tests shorten them.
	Timing Timing
	// NewOrgQuotas limits cost-bearing resources (R2 snapshot exports and daily
	// relay egress) for newly created organizations.
	NewOrgQuotas NewOrgQuotas
	// relayEgress coordinates shared per-organization UTC-day relay egress
	// budgets across concurrent relay calls on this instance.
	relayEgress relayEgressTracker

	// CommandElapsed reports the elapsed (monotonic) time that measures the
	// retention window of unanswered commands (Timing.CommandGrace). Nil
	// selects the process monotonic clock, which ignores wall-clock
	// corrections; tests set it to step the wall clock without moving the
	// window.
	CommandElapsed func() time.Duration

	// DataPath handles the data path envelopes of the agent channel
	// (signaling answers, revocation and relay grant acknowledgements and
	// releases) and the revocation events. Nil until the data path exists.
	DataPath DataPathHooks

	// Usage records billable usage (RPC calls and relay egress); nil turns
	// metering off.
	Usage UsageRecorder
	// Billing is the billing status cache that the gated RPCs and
	// BillingService read; nil turns billing enforcement off.
	Billing *billing.Statuses
	// BillingUnlinkContext ends when the public HTTP drain returns. It
	// bounds only the post-commit unlink, independently of the request.
	BillingUnlinkContext context.Context

	// usageWriters counts the requests that can still record usage, so the
	// shutdown can wait for them before the final usage flush.
	usageWriters usageGate

	// afterConfigLimitsRead is a test hook that sendConfiguration calls after
	// it read the device limits and before it queues the message. It is nil in
	// production.
	afterConfigLimitsRead atomic.Pointer[func(deviceID string)]

	// afterInitialReportCommit is a test hook before the first report acknowledgement.
	afterInitialReportCommit atomic.Pointer[func(*hub.Conn)]

	// beforeCommandMarkClosed is a test hook that the channel teardown calls
	// after it closed the channel and before it marks the commands of the
	// channel for expiry. It lets a test stage a command of a replacement
	// channel before the mark runs. It is nil in production.
	beforeCommandMarkClosed atomic.Pointer[func(*hub.Conn)]

	// importContext is a test hook that startSnapshotImport calls to build the
	// context that bounds the whole import flow instead of the
	// Timing.ImportWait deadline. It lets a test decide when the deadline
	// expires without waiting on the wall clock. It is nil in production.
	importContext atomic.Pointer[func(parent context.Context) (context.Context, context.CancelFunc)]

	// nextCommandWait is a test hook that replaces Timing.CommandWait for the
	// result wait of the next PauseSandbox or ResumeSandbox command that
	// reaches it, and is consumed by that wait. It lets a test expire one
	// deliberately unanswered command quickly while every other command keeps
	// the normal wait. It is nil in production.
	nextCommandWait atomic.Pointer[time.Duration]

	// nextConfirmationWait is a test hook that replaces the clock of the next
	// PauseSandbox or ResumeSandbox confirmation wait and is consumed by it.
	// It is nil in production.
	nextConfirmationWait atomic.Pointer[commandConfirmationWait]

	// commandDeliveryGate is a test hook that receives the delivery of each
	// command result to its waiting call, so a test can decide when it runs.
	// It is nil in production.
	commandDeliveryGate atomic.Pointer[func(deliver func() bool)]

	// afterSandboxWaitRead is a test hook for the nonterminal read before a
	// sandbox waiter blocks. It is nil in production.
	afterSandboxWaitRead atomic.Pointer[func(context.Context, string)]

	watch    sandboxWatch
	commands commandStore // pending commands by command ID
	// imports holds the snapshot imports that finishSnapshotImport waits for;
	// only a channel with an entry gets download URLs for that snapshot.
	imports activeImports
	// orderSlots bounds the sandbox ordering locks (withSandboxOrder).
	orderSlots sandboxOrderSlots
	// undispatchedResumes holds the automatic resume attempts whose marker
	// write failed before dispatch (see enqueueBillingResume).
	undispatchedResumes undispatchedResumes
	// unownedCallerPauses holds the caller pause attempts that took no
	// ownership and whose marker clean-up failed (see
	// releaseUndispatchedCallerPause and settleCallerPause).
	unownedCallerPauses unownedCallerPauses
}

// LeaseHolder reports whether this instance holds the instance lease.
type LeaseHolder interface {
	Held() bool
	// ConfirmHolder reports whether the instance holds the lease and the
	// database still confirms it. It does database I/O.
	ConfirmHolder(ctx context.Context) (bool, error)
	// WhileHeld runs fn only while the instance holds the lease, with the
	// ownership lock held. It passes the current lease period and reports
	// whether fn ran. The transition that clears ownership takes the same
	// lock before it closes the agent channels. It closes channels that
	// fn already registered and prevents later admissions. fn must do no
	// I/O and must not call the lease.
	WhileHeld(fn func(*lease.Period)) bool
}

// DataPathHooks receives the data path parts of the agent channel.
type DataPathHooks interface {
	// ReceiveSignalingAnswer publishes an answer as soon as the reader
	// decodes it. It does no I/O and does not wait for the dispatch loop.
	ReceiveSignalingAnswer(conn *hub.Conn, answer *ownsandv1.SignalingAnswer)
	// HandleEnvelope handles other data path envelopes in dispatch order and
	// reports whether the envelope was one.
	HandleEnvelope(ctx context.Context, conn *hub.Conn, env *ownsandv1.AgentEnvelope) bool
	// HandleEvent applies a revocation event to the admitted channel generations.
	HandleEvent(ctx context.Context, e events.Event, channels channelGenerations)
	// SweepExpired deletes expired sessions and revocations and retries deferred enqueues.
	SweepExpired(ctx context.Context)
}

// Timing holds control plane durations.
type Timing struct {
	// HeartbeatTimeout closes a channel without a heartbeat (45 seconds).
	HeartbeatTimeout time.Duration
	// CommandWait bounds the wait of PauseSandbox, ResumeSandbox and
	// DeleteSandbox for the agent result (60 seconds).
	CommandWait time.Duration
	// EventPoll is the poll interval of the control event processor.
	EventPoll time.Duration
	// OfflineSweep is the interval of the check that marks devices offline
	// that are online without a channel on the lease holder.
	OfflineSweep time.Duration
	// CleanupPoll is the interval of the R2 clean-up worker.
	CleanupPoll time.Duration
	// ExportVerifyPoll is the interval of the export verifier (30 seconds);
	// zero means the default.
	ExportVerifyPoll time.Duration
	// ExportVerifyDelay is the wait between the completion of an export and
	// the first R2 listing of its attempt prefix (the signed URL lifetime, 15
	// minutes); zero means the default.
	ExportVerifyDelay time.Duration
	// ExportAttemptTimeout is how long a snapshot export can remain in
	// EXPORTING before the verifier fails it (7 days by default).
	ExportAttemptTimeout time.Duration
	// ImportWait bounds a snapshot import before the create.
	ImportWait time.Duration
	// CommandGrace is how long the server keeps the record of a command
	// whose channel closed before it was answered (2 minutes); zero means
	// the default. The sweep that removes expired records runs every
	// OfflineSweep.
	CommandGrace time.Duration
	// WriterDrainTimeout bounds the wait for the channel writer after a
	// channel closed; a writer that is still blocked in a send after it
	// loses its transport write (5 seconds); zero means the default.
	WriterDrainTimeout time.Duration
	// WriterDrainAfter lets tests control when the writer drain wait expires.
	// A nil function uses time.After.
	WriterDrainAfter func(time.Duration) <-chan time.Time
	// ExportApplyRetryWindow bounds how long the channel read loop retries
	// to apply an export result or a create-snapshot result after a
	// transient database error (15 seconds, below the heartbeat timeout
	// because the loop reads no heartbeat meanwhile); zero means the
	// default.
	ExportApplyRetryWindow time.Duration
	// ExportApplyRetryBackoff is the initial retry step (250 milliseconds by
	// default). The step doubles up to 2 seconds. Each wait is up to 20 percent
	// shorter than its step. Zero means the default.
	ExportApplyRetryBackoff time.Duration
	// ExportFailTimeout bounds how long ExportSnapshot retries the update
	// that ends an export attempt whose command send failed (5 seconds);
	// the retry uses ExportApplyRetryBackoff; zero means the default.
	ExportFailTimeout time.Duration
	// CreateFailTimeout bounds how long the end-of-record update of an
	// unsent or rejected create (a sandbox create, an import before a
	// create, or CreateSnapshot) is retried after a transient database
	// error (5 seconds, far below the heartbeat timeout because the channel
	// read loop also runs the update of an agent-rejected create); the retry
	// uses ExportApplyRetryBackoff; zero means the default.
	CreateFailTimeout time.Duration
	// UnaryBodyReadDeadline bounds the upload of the request body of a unary
	// RPC, counted from the start of the request (30 seconds); zero means the
	// default. See UnaryReadDeadline.
	UnaryBodyReadDeadline time.Duration
	// PostCommitUnlinkTimeout bounds the immediate billing unlink after an
	// ownership transfer or deletion. Zero selects the 10-second default.
	PostCommitUnlinkTimeout time.Duration
	// DeleteLookupTimeout bounds each sandbox lookup of a delete event on
	// the control event worker (10 seconds); zero means the default. A
	// lookup that exceeds it fails with a deadline error and takes the
	// retry path, so one stalled lookup cannot hold back the other deletes
	// and events.
	DeleteLookupTimeout time.Duration
	// InitialConfigurationWait bounds how long the clean-up of a removed
	// device waits for the first configuration send of its channel (10
	// seconds); zero means the default. When it ends first, the channel closes
	// and the event worker goes on with the next event.
	InitialConfigurationWait time.Duration
	// SandboxWaitPoll is the fallback poll interval of the wait that
	// PauseSandbox, ResumeSandbox and DeleteSandbox run for a terminal agent
	// state (1 second); zero means the default. It backs up the in-process
	// watcher notification, because other instances change sandboxes too.
	// Tests set a long value so that only a notification can end the wait.
	SandboxWaitPoll time.Duration
	// DirectoryPass bounds one recheck pass of the open sessions and relay
	// grants (10 seconds); zero means the default. When it ends, the affected
	// data paths are revoked and the loss record names the pass deadline.
	DirectoryPass time.Duration
}

// DefaultDeleteLookupTimeout is the default of Timing.DeleteLookupTimeout.
const DefaultDeleteLookupTimeout = 10 * time.Second

// deleteLookupTimeout returns the bound of one delete event sandbox lookup.
func (s *Service) deleteLookupTimeout() time.Duration {
	if s.Timing.DeleteLookupTimeout > 0 {
		return s.Timing.DeleteLookupTimeout
	}
	return DefaultDeleteLookupTimeout
}

// DefaultInitialConfigurationWait is the default of
// Timing.InitialConfigurationWait.
const DefaultInitialConfigurationWait = 10 * time.Second

// initialConfigurationWait returns the bound of the wait for the first
// configuration send of a channel before its clean-up command.
func (s *Service) initialConfigurationWait() time.Duration {
	if s.Timing.InitialConfigurationWait > 0 {
		return s.Timing.InitialConfigurationWait
	}
	return DefaultInitialConfigurationWait
}

// DefaultSandboxWaitPoll is the default of Timing.SandboxWaitPoll.
const DefaultSandboxWaitPoll = time.Second

// sandboxWaitPoll returns the fallback poll interval of waitSandbox.
func (s *Service) sandboxWaitPoll() time.Duration {
	if s.Timing.SandboxWaitPoll > 0 {
		return s.Timing.SandboxWaitPoll
	}
	return DefaultSandboxWaitPoll
}

// DefaultDirectoryPass is the default of Timing.DirectoryPass.
const DefaultDirectoryPass = 10 * time.Second

// directoryPass returns the bound of one data path directory recheck pass.
func (s *Service) directoryPass() time.Duration {
	if s.Timing.DirectoryPass > 0 {
		return s.Timing.DirectoryPass
	}
	return DefaultDirectoryPass
}

// DefaultTiming returns the contract values.
func DefaultTiming() Timing {
	return Timing{
		HeartbeatTimeout: 45 * time.Second,
		CommandWait:      60 * time.Second,
		EventPoll:        time.Second,
		OfflineSweep:     5 * time.Second,
		CleanupPoll:      30 * time.Second,
		ImportWait:       2 * time.Hour,
		CommandGrace:     DefaultCommandGrace,

		ExportVerifyPoll:  DefaultExportVerifyPoll,
		ExportVerifyDelay: signedURLLifetime,

		WriterDrainTimeout: DefaultWriterDrainTimeout,

		ExportApplyRetryWindow:  DefaultExportApplyRetryWindow,
		ExportApplyRetryBackoff: DefaultExportApplyRetryBackoff,
		ExportFailTimeout:       snapshotFailTimeout,
		CreateFailTimeout:       DefaultCreateFailTimeout,

		UnaryBodyReadDeadline: DefaultUnaryBodyReadDeadline,

		InitialConfigurationWait: DefaultInitialConfigurationWait,
	}
}

func (s *Service) writerDrainExpiry() <-chan time.Time {
	after := s.Timing.WriterDrainAfter
	if after == nil {
		after = time.After
	}
	return after(s.writerDrainTimeout())
}

// writerDrainTimeout returns the wait for the channel writer after a channel
// closed.
func (s *Service) writerDrainTimeout() time.Duration {
	if s.Timing.WriterDrainTimeout > 0 {
		return s.Timing.WriterDrainTimeout
	}
	return DefaultWriterDrainTimeout
}

// commandGrace returns the retention window of unanswered commands whose
// channel closed.
func (s *Service) commandGrace() time.Duration {
	if s.Timing.CommandGrace > 0 {
		return s.Timing.CommandGrace
	}
	return DefaultCommandGrace
}

// PendingCommands returns the number of command records that wait for a
// result, including the records that started to expire (tests).
func (s *Service) PendingCommands() int { return s.commands.len() }

func (s *Service) notify() {
	if s.Notify != nil {
		s.Notify()
	}
}

// afterDeviceRemoved runs after a device removal committed. The lease
// holder sends the clean-up command and closes the channel when it
// processes the KindDeviceRemoved event.
func (s *Service) afterDeviceRemoved(ctx context.Context, deviceID string) {
	s.Logger.InfoContext(ctx, "device_removed", slog.String("device_id", deviceID))
	s.notify()
}

func (s *Service) now() time.Time { return s.Now().UTC() }

// commandRetentionOrigin is the fixed instant that commandRetentionNow adds
// the elapsed reading to. It is not the zero time, so a reading never
// equals the zero value that pendingCommand.closedAt uses for "open".
var commandRetentionOrigin = time.Unix(0, 0).UTC()

// commandRetentionStart is the process start whose monotonic reading backs
// the default CommandElapsed.
var commandRetentionStart = time.Now()

// commandRetentionNow returns the reading that commandStore compares for the
// retention window of unanswered commands: the origin plus the elapsed time
// of CommandElapsed. It carries no wall clock, so a forward or backward
// correction of the wall clock neither expires a record early nor keeps it
// longer. Persisted timestamps, lease timing and every other time keep
// using now.
func (s *Service) commandRetentionNow() time.Time {
	if s.CommandElapsed != nil {
		return commandRetentionOrigin.Add(s.CommandElapsed())
	}
	return commandRetentionOrigin.Add(time.Since(commandRetentionStart))
}

// newID returns a new UUID v7 string.
func newID() string {
	id, err := uuidv7.NewString()
	if err != nil {
		// crypto/rand does not fail on supported platforms.
		panic(err)
	}
	return id
}

// Errors. Messages never contain secrets or sandbox content.

func errInvalid(err error) error { return connect.NewError(connect.CodeInvalidArgument, err) }

func errInvalidf(format string, args ...any) error {
	return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(format, args...))
}

func errNotFound(what string) error {
	return connect.NewError(connect.CodeNotFound, fmt.Errorf("%s not found", what))
}

func errPermission(msg string) error {
	return connect.NewError(connect.CodePermissionDenied, errors.New(msg))
}

func errPrecondition(msg string) error {
	return connect.NewError(connect.CodeFailedPrecondition, errors.New(msg))
}

func errUnavailable(msg string) error {
	return connect.NewError(connect.CodeUnavailable, errors.New(msg))
}

func errAlreadyExists(msg string) error {
	return connect.NewError(connect.CodeAlreadyExists, errors.New(msg))
}

func errUnauthenticated(msg string) error {
	return connect.NewError(connect.CodeUnauthenticated, errors.New(msg))
}

// errRateLimited returns resource_exhausted with the retry delay in an
// ErrorDetail.
func errRateLimited(retry time.Duration) error {
	e := connect.NewError(connect.CodeResourceExhausted, errors.New("rate limit exceeded"))
	if d, err := connect.NewErrorDetail(&ownsandv1.ErrorDetail{
		Code:       ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED,
		Message:    "rate limit exceeded",
		RetryAfter: durationProto(retry),
	}); err == nil {
		e.AddDetail(d)
	}
	return e
}

// internal wraps an unexpected error. The detail goes to the log, not to
// the caller.
func (s *Service) internal(ctx context.Context, op string, err error) error {
	if ce := new(connect.Error); errors.As(err, &ce) {
		return err
	}
	// A connection attempt that reached its own connect timeout carries
	// context.DeadlineExceeded as its cause, but the request deadline did not
	// run out. While the request context is live it is an internal failure
	// that operators must see in the log. Once the request context has ended,
	// that end is the status of the request, so fall through to the checks
	// below with the request context error.
	if isConnectTimeout(err) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		} else {
			s.Logger.ErrorContext(ctx, "internal_error", slog.String("op", op), slog.Any("error", err))
			return connect.NewError(connect.CodeInternal, errors.New("internal error"))
		}
	}
	// A deadline that ran out is not a cancellation: report it as
	// deadline_exceeded so callers can tell a slow request from an abandoned
	// one.
	if errors.Is(err, context.DeadlineExceeded) {
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("request deadline exceeded"))
	}
	if errors.Is(err, context.Canceled) {
		return connect.NewError(connect.CodeCanceled, errors.New("request canceled"))
	}
	s.Logger.ErrorContext(ctx, "internal_error", slog.String("op", op), slog.Any("error", err))
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

// validateID checks a required UUID v7 field.
func validateID(field, value string) error {
	if err := validate.UUIDv7(field, value); err != nil {
		return errInvalid(err)
	}
	return nil
}

// normalizeID validates a required UUID v7 field like validateID and returns
// its lowercase canonical text. The API accepts either hex case, but identity
// comparisons and rate-limit keys must use the value, not its spelling.
func normalizeID(field, value string) (string, error) {
	if err := validateID(field, value); err != nil {
		return "", err
	}
	id, err := uuidv7.Parse(value)
	if err != nil {
		return "", errInvalid(err)
	}
	return id.String(), nil
}

// canonicalID returns the lowercase text form of a UUID that validateID or
// validate.UUIDv7 already accepted. Use normalizeID when the value is not
// validated yet.
func canonicalID(value string) string {
	return strings.ToLower(value)
}

// validateName checks a display name: 1 to 100 bytes of valid UTF-8 without
// control characters (C0, DEL and C1). A name may contain the Unicode
// replacement character U+FFFD as ordinary text; malformed UTF-8 is a
// separate error.
func validateName(field, name string) error {
	if !utf8.ValidString(name) {
		return errInvalidf("invalid %s: must be valid UTF-8", field)
	}
	if strings.TrimSpace(name) == "" {
		return errInvalidf("invalid %s: is required", field)
	}
	if len(name) > maxNameLength {
		return errInvalidf("invalid %s: must be at most %d bytes", field, maxNameLength)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errInvalidf("invalid %s: must not contain control characters", field)
		}
	}
	return nil
}

// principal returns the authenticated principal of ctx.
func principal(ctx context.Context) (auth.Principal, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return auth.Principal{}, errUnauthenticated("missing credential")
	}
	return p, nil
}

// authorize applies the authorization matrix for an RPC that takes an
// organization_id. A user without a membership and an API key of another
// organization get not_found; a matrix rejection gets permission_denied.
// It returns the principal and, for users, the role.
func (s *Service) authorize(ctx context.Context, q db.Querier, orgID string, action authz.Action) (auth.Principal, ownsandv1.Role, error) {
	return s.authorizeOrganization(ctx, q, orgID, action, nil)
}

func (s *Service) authorizeDataPath(ctx context.Context, q db.Querier, orgID string) (auth.Principal, auth.MembershipSnapshot, error) {
	var membership auth.MembershipSnapshot
	p, _, err := s.authorizeOrganization(ctx, q, orgID, authz.ActionUseSandboxes, &membership)
	return p, membership, err
}

func (s *Service) authorizeOrganization(ctx context.Context, q db.Querier, orgID string, action authz.Action, membership *auth.MembershipSnapshot) (auth.Principal, ownsandv1.Role, error) {
	p, err := principal(ctx)
	if err != nil {
		return p, 0, err
	}
	orgID, err = normalizeID("organization_id", orgID)
	if err != nil {
		return p, 0, err
	}
	setRPCOrganization(ctx, orgID)
	if s.Fixture != nil {
		return s.Fixture.authorize(ctx, q, p, orgID, action, membership)
	}
	if s.Directory == nil {
		return p, 0, errUnavailable("organization directory unavailable")
	}
	return s.authorizeShared(ctx, q, p, orgID, action, membership)
}

func (s *Service) authorizeProjection(ctx context.Context, q db.Querier, p auth.Principal, orgID string, action authz.Action, membership *auth.MembershipSnapshot) (auth.Principal, ownsandv1.Role, error) {
	var err error
	switch p.Kind {
	case ownsandv1.PrincipalKind_PRINCIPAL_KIND_USER:
		var role int16
		if membership == nil {
			err = q.QueryRow(ctx, "SELECT role FROM memberships WHERE organization_id = $1 AND user_id = $2", orgID, p.ID).Scan(&role)
		} else {
			// The membership and commit-ordered event ID must come from one
			// statement snapshot. A replacement membership is visible only
			// after the event that ended the predecessor has committed.
			err = q.QueryRow(ctx, `SELECT membership_id::text, role, (SELECT COALESCE(max(delivery_id), 0) FROM control_events)
				FROM memberships WHERE organization_id = $1 AND user_id = $2`, orgID, p.ID).Scan(&membership.ID, &role, &membership.DeliveryID)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return p, 0, errNotFound("organization")
		}
		if err != nil {
			return p, 0, s.internal(ctx, "load membership", err)
		}
		r := ownsandv1.Role(role)
		if !authz.RoleAllowed(r, action) {
			return p, r, errPermission("the caller's role does not allow this action")
		}
		return p, r, nil
	case ownsandv1.PrincipalKind_PRINCIPAL_KIND_API_KEY:
		if p.OrganizationID != orgID {
			return p, 0, errNotFound("organization")
		}
		if !authz.APIKeyAllowed(action) {
			return p, 0, errPermission("API keys cannot perform this action")
		}
		return p, 0, nil
	}
	return p, 0, errPermission("this credential is not accepted here")
}

// reauthorizeDataPath checks the original membership or API key again after
// the session or grant is registered. A revocation processed before
// registration could have missed that work.
func (s *Service) reauthorizeDataPath(ctx context.Context, q db.Querier, orgID, membershipID string) error {
	p, membership, err := s.authorizeDataPath(ctx, q, orgID)
	if err != nil {
		return err
	}
	if p.IsUser() && membership.ID != membershipID {
		return errNotFound("organization")
	}
	if !p.IsAPIKey() || p.ManagedClient != "" {
		return nil
	}
	var live bool
	err = q.QueryRow(ctx, `SELECT true FROM api_keys k JOIN organizations o ON o.organization_id = k.organization_id
		WHERE k.api_key_id = $1 AND k.organization_id = $2 AND k.revoke_time IS NULL`, p.ID, p.OrganizationID).Scan(&live)
	if errors.Is(err, pgx.ErrNoRows) {
		return errUnauthenticated("invalid API key")
	}
	if err != nil {
		return s.internal(ctx, "reload api key", err)
	}
	return nil
}

// requireUser returns the principal of an RPC without organization_id,
// which accepts only Logto users.
func requireUser(ctx context.Context) (auth.Principal, error) {
	p, err := principal(ctx)
	if err != nil {
		return p, err
	}
	if !p.IsUser() {
		return p, errPermission("only signed-in users can call this RPC")
	}
	return p, nil
}

// Pagination. A page token is the unpadded base64url form of `v1:` and the
// last returned key; it is opaque to callers.

const pageTokenPrefix = "v1:"

func pageArgs(size int32, token string) (int32, string, error) {
	limit, err := validate.PageSize(size)
	if err != nil {
		return 0, "", errInvalid(err)
	}
	if token == "" {
		return limit, "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || !strings.HasPrefix(string(raw), pageTokenPrefix) {
		return 0, "", errInvalidf("invalid page_token")
	}
	after := strings.TrimPrefix(string(raw), pageTokenPrefix)
	if !uuidv7.Valid(after) {
		return 0, "", errInvalidf("invalid page_token")
	}
	return limit, after, nil
}

// nextPageToken returns the token after lastKey when the page is full.
func nextPageToken(count int, limit int32, lastKey string) string {
	if count < int(limit) || lastKey == "" {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(pageTokenPrefix + lastKey))
}

// afterKey returns the lower bound of a keyset page: the nil UUID when the
// page starts at the beginning.
func afterKey(after string) string {
	if after == "" {
		return "00000000-0000-0000-0000-000000000000"
	}
	return after
}

func principalProto(kind int16, id string) *ownsandv1.Principal {
	return &ownsandv1.Principal{Kind: ownsandv1.PrincipalKind(kind), Id: id}
}

// ProjectionFixture installs historical writers for transaction and migration
// tests. No configuration value or missing client can install these handlers.
type ProjectionFixture struct {
	Organizations ownsandv1connect.OrganizationServiceHandler
	Members       ownsandv1connect.MemberServiceHandler
	authorize     func(context.Context, db.Querier, auth.Principal, string, authz.Action, *auth.MembershipSnapshot) (auth.Principal, ownsandv1.Role, error)
}

func InstallProjectionFixture(s *Service) {
	s.Fixture = &ProjectionFixture{Organizations: FixtureOrganizations{OrganizationHandler{Service: s}}, Members: MemberHandler{Service: s}, authorize: s.authorizeProjection}
}
