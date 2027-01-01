// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/uuidv7"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

const (
	// The settle delay is twice the deadline, so that a call that was cut off
	// cannot commit any more when the resolver reads SandRun.
	createDeadline = 30 * time.Second
	settleSeconds  = 60
)

var (
	errCreating     = unavailable("The session is still being created. Try again in a moment.")
	errFingerprint  = invalid("invalid client_request_id: it was used for a different request")
	errSessionLimit = connect.NewError(connect.CodeResourceExhausted, errors.New("You have reached the session limit of this organization. Delete a session or ask an administrator."))
	errCreateFailed = connect.NewError(connect.CodeInternal, errors.New("The session could not be created."))
	// errAgain restarts the creation, because another call used the ID.
	errAgain = errors.New("creation state changed")
)

// Creation is one CreateSession or RestartSessionFromTranscript call.
type Creation struct {
	SandboxSpec                                        *pb.SandboxSpec
	ExistingSandboxID, WorkspacePath, OutputSchemaJSON string
	FallbackVendors                                    []pb.AgentVendor
	MembershipID                                       string
	DelegateClientID                                   string
	PermissionMode                                     pb.PermissionMode
	OrganizationID, UserID, ClientRequestID            string
	Vendor                                             pb.AgentVendor
	RunnerProfileID, Message, Label, ModeID            string
	SecretIDs                                          []string
	Options                                            []Option
	// PreviousSessionID is set for a restart. The other fields except Message
	// then come from that session.
	PreviousSessionID string
}

// creationRequest is the validated request of an intent. The first message is
// only in the encoded input.
type creationRequest struct {
	SandboxSpecJSON   json.RawMessage   `json:"sandbox_spec,omitempty"`
	ExistingSandboxID string            `json:"existing_sandbox_id,omitempty"`
	OutputSchemaJSON  string            `json:"output_schema_json,omitempty"`
	FallbackVendors   []pb.AgentVendor  `json:"fallback_vendors,omitempty"`
	MembershipID      string            `json:"membership_id,omitempty"`
	OriginClientID    string            `json:"origin_client_id,omitempty"`
	DelegateClientID  string            `json:"delegate_client_id,omitempty"`
	PermissionMode    pb.PermissionMode `json:"permission_mode"`
	Vendor            pb.AgentVendor    `json:"vendor"`
	RunnerProfileID   string            `json:"runner_profile_id"`
	GuestOS           pb.GuestOs        `json:"guest_os"`
	WorkspacePath     string            `json:"workspace_path"`
	Label             string            `json:"label"`
	ModeID            string            `json:"mode_id"`
	Options           []Option          `json:"options"`
	CredentialID      string            `json:"credential_id"`
	UserGeneration    int64             `json:"user_generation"`
	SecretIDs         []string          `json:"secret_ids"`
	PreviousSessionID string            `json:"previous_session_id"`
	InputID           string            `json:"input_id"`
}

type phase string

const (
	phaseCleanup phase = "CLEANUP"
)

type intent struct {
	// Retired is true when the membership of the intent ended. The intent only
	// waits for the cleanup of its dev session and is never adopted.
	Retired                                            bool
	SessionID, OrganizationID, UserID, ClientRequestID string
	Fingerprint                                        []byte
	Request                                            creationRequest
	Input                                              []byte
	Phase                                              phase
	Attempted                                          bool
	Settled                                            bool
	DevSessionID                                       *string
	CreatedAt                                          time.Time
}

const intentColumns = `session_id::text,organization_id::text,owner_user_id,client_request_id::text,request_fingerprint,validated_request,first_input,phase,
 attempted_at IS NOT NULL,coalesce(attempted_at<=clock_timestamp()-make_interval(secs=>60),false),dev_session_id::text,created_at,retired`

func (s *Service) loadIntent(ctx context.Context, where string, args ...any) (*intent, error) {
	i := &intent{}
	var request []byte
	err := s.DB.Pool.QueryRow(ctx, "SELECT "+intentColumns+" FROM session_creation_intents WHERE "+where, args...).
		Scan(&i.SessionID, &i.OrganizationID, &i.UserID, &i.ClientRequestID, &i.Fingerprint, &request, &i.Input, &i.Phase, &i.Attempted, &i.Settled, &i.DevSessionID, &i.CreatedAt, &i.Retired)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return i, json.Unmarshal(request, &i.Request)
}

// fingerprint identifies the request, so that a reused ID with other content
// is rejected. It is a digest, never the message itself.
func (c *Creation) fingerprint() ([]byte, error) {
	ids := slices.Clone(c.SecretIDs)
	slices.Sort(ids)
	message := sha256.Sum256([]byte(c.Message))
	fields := []any{1, c.PreviousSessionID, c.Vendor, c.RunnerProfileID, message[:], c.Label, slices.Compact(ids), c.ModeID, c.Options, c.PermissionMode}
	// Keep the fingerprint of every pre-existing SandRun request stable.
	if c.SandboxSpec != nil || c.ExistingSandboxID != "" || c.OutputSchemaJSON != "" || len(c.FallbackVendors) > 0 {
		spec, err := proto.MarshalOptions{Deterministic: true}.Marshal(c.SandboxSpec)
		if err != nil {
			return nil, err
		}
		fields = append(fields, spec, c.ExistingSandboxID, c.WorkspacePath, c.OutputSchemaJSON, c.FallbackVendors)
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	return sum[:], nil
}

// ValidText checks a display text or an identifier of a request.
func ValidText(text string, runes int) bool {
	return utf8.RuneCountInString(text) <= runes && !strings.ContainsFunc(text, unicode.IsControl)
}

func (c *Creation) validate() error {
	if !uuidv7.Valid(c.ClientRequestID) {
		return invalid("invalid client_request_id: must be a UUID v7")
	}
	c.ClientRequestID = strings.ToLower(c.ClientRequestID)
	if c.PreviousSessionID != "" {
		return nil
	}
	switch c.PermissionMode {
	case pb.PermissionMode_PERMISSION_MODE_UNSPECIFIED:
		c.PermissionMode = pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	case pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE, pb.PermissionMode_PERMISSION_MODE_ASK:
	case pb.PermissionMode_PERMISSION_MODE_READ_ONLY:
		if c.ModeID != "" || len(c.Options) != 0 || len(c.SecretIDs) != 0 {
			return invalid("A read-only session cannot use a mode override, configuration choices or session secrets.")
		}
	default:
		return invalid("invalid permission_mode")
	}
	if c.Vendor != pb.AgentVendor_AGENT_VENDOR_CLAUDE_CODE && c.Vendor != pb.AgentVendor_AGENT_VENDOR_OPENAI_CODEX {
		return invalid("invalid vendor: must be a supported AgentVendor value")
	}
	if err := c.validateOptions(); err != nil {
		return err
	}
	if c.RunnerProfileID != "" && !uuidv7.Valid(c.RunnerProfileID) {
		return invalid("invalid runner_profile_id: must be a UUID v7")
	}
	c.RunnerProfileID = strings.ToLower(c.RunnerProfileID)
	if !ValidText(c.Label, 100) {
		return invalid("invalid label: must have at most 100 characters and no control characters")
	}
	if !ValidText(c.ModeID, 200) {
		return invalid("invalid mode_id")
	}
	if len(c.Options) > 100 {
		return invalid("invalid config_options: must have at most 100 entries")
	}
	for _, o := range c.Options {
		if o.ID == "" || !ValidText(o.ID, 200) || !ValidText(o.Value, 200) {
			return invalid("invalid config_options")
		}
	}
	if len(c.SecretIDs) > 100 {
		return errSecretUnknown
	}
	for i, id := range c.SecretIDs {
		if !uuidv7.Valid(id) {
			return errSecretUnknown
		}
		c.SecretIDs[i] = strings.ToLower(id)
	}
	slices.Sort(c.SecretIDs)
	c.SecretIDs = slices.Compact(c.SecretIDs)
	return nil
}

// Create creates a session once for each client request ID. Created is false
// when an earlier call created the session.
func (s *Service) Create(ctx context.Context, c Creation) (session *Session, created bool, err error) {
	c.SecretIDs = slices.Clone(c.SecretIDs)
	if err := c.validate(); err != nil {
		return nil, false, err
	}
	print, err := c.fingerprint()
	if err != nil {
		return nil, false, err
	}
	for range 4 {
		session, adopted, err := s.existing(ctx, &c, print)
		if err != nil || session != nil {
			return session, adopted, err
		}
		id, err := uuidv7.NewString()
		if err != nil {
			return nil, false, err
		}
		request, input, err := s.prepare(ctx, &c, id)
		if err != nil {
			return nil, false, err
		}
		// The call takes the lock before the intent is visible. It finishes also
		// when the client goes away, so that the session does not need recovery.
		live := context.WithoutCancel(ctx)
		acquired, err := s.DB.WithSessionLock(live, id, func(*pgx.Conn) error {
			if err := s.insertIntent(live, &c, print, id, request, input); err != nil {
				return err
			}
			var err error
			session, err = s.attempt(live, id)
			return err
		})
		if errors.Is(err, errAgain) {
			continue
		}
		if err == nil && !acquired {
			err = errCreating
		}
		return session, err == nil, err
	}
	return nil, false, errCreating
}

// existing returns the first result of the client request ID, or resolves its
// intent. It returns no session when the creation must start.
func (s *Service) existing(ctx context.Context, c *Creation, print []byte) (*Session, bool, error) {
	const key = "organization_id=$1 AND owner_user_id=$2 AND client_request_id=$3"
	for range 4 {
		// Read the intent first: a commit replaces it with the session.
		i, err := s.loadIntent(ctx, key, c.OrganizationID, c.UserID, c.ClientRequestID)
		if err != nil {
			return nil, false, err
		}
		found, err := s.Query(ctx, key, c.OrganizationID, c.UserID, c.ClientRequestID)
		if err != nil {
			return nil, false, err
		}
		if len(found) > 0 {
			if found[0].DelegateClientID != c.DelegateClientID || !bytes.Equal(found[0].RequestFingerprint, print) {
				return nil, false, errFingerprint
			}
			return found[0], false, nil
		}
		if i == nil {
			return nil, false, nil
		}
		if i.Request.DelegateClientID != c.DelegateClientID || !bytes.Equal(i.Fingerprint, print) {
			return nil, false, errFingerprint
		}
		var session *Session
		acquired, err := s.DB.WithSessionLock(ctx, i.SessionID, func(*pgx.Conn) error {
			var err error
			session, err = s.resolve(ctx, i.SessionID)
			return err
		})
		if err != nil {
			return nil, false, err
		}
		if !acquired {
			return nil, false, errCreating
		}
		if session != nil {
			return session, true, nil
		}
	}
	return nil, false, errCreating
}

// prepare runs every check of the request before step 1. It writes nothing.
func (s *Service) prepare(ctx context.Context, c *Creation, id string) (*creationRequest, []byte, error) {
	restart := c.PreviousSessionID != ""
	r := &creationRequest{
		DelegateClientID: c.DelegateClientID, PermissionMode: c.PermissionMode, Vendor: c.Vendor,
		RunnerProfileID: c.RunnerProfileID, Label: c.Label, ModeID: c.ModeID, Options: c.Options, SecretIDs: c.SecretIDs,
		ExistingSandboxID: c.ExistingSandboxID, WorkspacePath: c.WorkspacePath,
		OutputSchemaJSON: c.OutputSchemaJSON, FallbackVendors: c.FallbackVendors,
	}
	r.MembershipID, r.OriginClientID = c.MembershipID, sandrun.Origin(ctx)
	if restart {
		prev, err := s.Load(ctx, c.PreviousSessionID)
		if err != nil {
			return nil, nil, err
		}
		if prev.OrganizationID != c.OrganizationID || prev.OwnerUserID != c.UserID {
			return nil, nil, ErrGone
		}
		if !prev.Ended() {
			return nil, nil, precondition("The session has not ended.")
		}
		if prev.Runtime.StartPermission == pb.PermissionMode_PERMISSION_MODE_UNSPECIFIED {
			return nil, nil, precondition("The original permission mode is missing. Start a new session.")
		}
		r.Vendor, r.RunnerProfileID, r.Label = prev.Vendor, prev.RunnerProfileID, prev.Label
		r.OutputSchemaJSON, r.FallbackVendors = prev.OutputSchemaJSON, prev.FallbackVendors
		r.SandboxSpecJSON, r.WorkspacePath = prev.SandboxSpecJSON, prev.WorkspacePath
		if prev.ExecutorKind == attach {
			r.ExistingSandboxID = prev.DevSessionID
		}
		r.PermissionMode = prev.Runtime.StartPermission
		r.ModeID, r.Options, r.PreviousSessionID = prev.Runtime.StartMode, prev.Runtime.StartOptions, prev.ID
		if r.SecretIDs, err = s.selections(ctx, prev.ID); err != nil {
			return nil, nil, err
		}
	}
	inputID, input, err := r.firstPrompt(c.Message, id, restart)
	if err != nil {
		return nil, nil, err
	}
	r.InputID = inputID
	if err := s.prepareExecutor(ctx, c, r, id); err != nil {
		return nil, nil, err
	}
	for _, v := range r.FallbackVendors {
		fallback, err := s.loadCredential(ctx, c.OrganizationID, c.UserID, v, "")
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, errNoCredential
		}
		if err != nil {
			return nil, nil, err
		}
		if err := fallback.open(s.Keys, c.OrganizationID); err != nil {
			return nil, nil, err
		}
		clear(fallback.value)
	}
	cred, err := s.loadCredential(ctx, c.OrganizationID, c.UserID, r.Vendor, "")
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, errNoCredential
	}
	if err != nil {
		return nil, nil, err
	}
	if err := cred.open(s.Keys, c.OrganizationID); err != nil {
		return nil, nil, err
	}
	defer clear(cred.value)
	r.CredentialID, r.UserGeneration = cred.id, cred.generation
	selected, err := s.openSecrets(ctx, c.OrganizationID, c.UserID, r.SecretIDs)
	if err != nil {
		return nil, nil, err
	}
	if !restart && len(selected) != len(r.SecretIDs) {
		return nil, nil, errSecretUnknown
	}
	r.SecretIDs = secretIDs(selected)
	if secretsSize(selected) > MaxSecretsBytes {
		return nil, nil, errSecretsSize
	}
	if size := execSize(bridgeExec(r.GuestOS, r.WorkspacePath, id, cred, selected, r.kind())); size > MaxExecBytes {
		s.tooLarge(ctx, []any{"organization_id", c.OrganizationID, "user_id", c.UserID, "session_id", id}, metrics.ExecCreate, size, cred, selected)
		return nil, nil, errExecSize
	}
	return r, input, nil
}

func (s *Service) selections(ctx context.Context, session string) ([]string, error) {
	rows, err := s.DB.Pool.Query(ctx, "SELECT session_secret_id::text FROM session_secret_selections WHERE session_id=$1", session)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Ineligibility returns why SandCrew cannot use a runner profile. SandRun
// offers only the OUTBOUND network mode, so its profiles carry no mode.
func Ineligibility(p *sandrunv1.DevSessionProfile) []pb.ProfileIneligibility {
	var out []pb.ProfileIneligibility
	if p.MaxTtl != nil {
		out = append(out, pb.ProfileIneligibility_PROFILE_INELIGIBILITY_HAS_MAXIMUM_LIFETIME)
	}
	if p.GuestOs != sandrunv1.GuestOs_GUEST_OS_LINUX && p.GuestOs != sandrunv1.GuestOs_GUEST_OS_MACOS {
		out = append(out, pb.ProfileIneligibility_PROFILE_INELIGIBILITY_GUEST_OS_UNSUPPORTED)
	}
	return out
}

func (s *Service) checkProfile(ctx context.Context, c *Creation, r *creationRequest) error {
	var allowed bool
	err := s.DB.Pool.QueryRow(ctx, "SELECT $2::uuid=ANY(allowed_runner_profile_ids) FROM organization_settings WHERE organization_id=$1", c.OrganizationID, r.RunnerProfileID).Scan(&allowed)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if !allowed {
		return invalid("invalid runner_profile_id: the organization does not allow this runner profile")
	}
	profiles, err := sandrun.Profiles(ctx, s.SandRun, c.UserID, c.OrganizationID)
	if err != nil {
		return Upstream(err)
	}
	i := slices.IndexFunc(profiles, func(p *sandrunv1.DevSessionProfile) bool {
		return strings.EqualFold(p.RunnerProfileId, r.RunnerProfileID)
	})
	if i < 0 || len(Ineligibility(profiles[i])) > 0 {
		return invalid("invalid runner_profile_id: SandCrew can no longer use this runner profile")
	}
	// The guest OS numbers of both schemas are equal copies.
	r.GuestOS, r.WorkspacePath = pb.GuestOs(profiles[i].GuestOs), profiles[i].WorkspacePath
	return nil
}

// Upstream maps a failed SandRun read of an RPC to its public error.
func Upstream(err error) error {
	switch sandrun.Code(err) {
	case connect.CodeNotFound:
		return connect.NewError(connect.CodeNotFound, errors.New("organization not found"))
	case connect.CodeCanceled:
		return connect.NewError(connect.CodeCanceled, errors.New("request canceled"))
	}
	return unavailable("SandRun is unavailable. Try again in a moment.")
}

// insertIntent is step 1. It inserts nothing when a session or an intent of
// the same client request ID exists.
func (s *Service) insertIntent(ctx context.Context, c *Creation, print []byte, id string, r *creationRequest, input []byte) error {
	request, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := membership.Lock(ctx, tx, c.MembershipID); err != nil {
			return err
		}
		if c.DelegateClientID != "" && c.PermissionMode == pb.PermissionMode_PERMISSION_MODE_READ_ONLY {
			canceled, err := canceledCreation(ctx, tx, c.OrganizationID, c.UserID, c.DelegateClientID, c.ClientRequestID)
			if err != nil {
				return err
			}
			if canceled {
				return precondition("The creation request was canceled.")
			}
		}
		tag, err := tx.Exec(ctx, `INSERT INTO session_creation_intents(session_id,organization_id,owner_user_id,client_request_id,request_fingerprint,validated_request,first_input)
 VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`, id, c.OrganizationID, c.UserID, c.ClientRequestID, print, request, input)
		if err != nil {
			return err
		}
		// This statement sees a session whose commit removed the earlier intent.
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE organization_id=$1 AND owner_user_id=$2 AND client_request_id=$3)", c.OrganizationID, c.UserID, c.ClientRequestID).Scan(&exists); err != nil {
			return err
		}
		if exists || tag.RowsAffected() == 0 {
			return errAgain
		}
		return nil
	})
}

// definitive reports whether SandRun certainly created no dev session.
func definitive(err error) bool {
	if !connect.IsWireError(err) {
		return false
	}
	switch connect.CodeOf(err) {
	case connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodePermissionDenied, connect.CodeFailedPrecondition, connect.CodeResourceExhausted:
		return true
	}
	return false
}

func createError(err error) error {
	switch connect.CodeOf(err) {
	case connect.CodeResourceExhausted:
		var ce *connect.Error
		if errors.As(err, &ce) && strings.HasPrefix(ce.Message(), "rate limit exceeded") {
			return connect.NewError(connect.CodeResourceExhausted, errors.New("SandRun is busy. Try again in a moment."))
		}
		return errSessionLimit
	case connect.CodeNotFound:
		return connect.NewError(connect.CodeNotFound, errors.New("The organization or the runner profile no longer exists."))
	case connect.CodePermissionDenied:
		return connect.NewError(connect.CodePermissionDenied, errors.New("SandRun does not permit this session."))
	case connect.CodeInvalidArgument:
		return invalid("SandRun rejected the session's runner profile.")
	}
	return precondition("SandRun cannot start a session for this organization right now.")
}

// attempt is step 2 and step 3 of a new intent. The caller holds its lock.
func (s *Service) attempt(ctx context.Context, id string) (*Session, error) {
	i, err := s.loadIntent(ctx, "session_id=$1", id)
	if err != nil {
		return nil, err
	}
	tag, err := s.DB.Pool.Exec(ctx, "UPDATE session_creation_intents SET attempted_at=clock_timestamp() WHERE session_id=$1 AND phase='PENDING' AND attempted_at IS NULL AND NOT retired", id)
	if err != nil || tag.RowsAffected() != 1 || i == nil {
		return nil, errCreating
	}
	call, cancel := context.WithTimeout(ctx, createDeadline)
	defer cancel()
	dev, err := s.createExecutor(call, i)
	if err != nil {
		if !definitive(err) && i.Request.kind() != attach {
			return nil, errCreating
		}
		if _, dbErr := s.DB.Pool.Exec(ctx, "DELETE FROM session_creation_intents WHERE session_id=$1 AND phase='PENDING'", id); dbErr != nil {
			s.Log.WarnContext(ctx, "session_intent_delete_failed", "session_id", id)
		}
		if i.Request.kind() != legacy {
			return nil, ownError(err)
		}
		return nil, createError(err)
	}
	return s.commit(ctx, i, dev)
}

func devLabel(session string) string { return "sandcrew " + session }

// commit is step 3: the session replaces its intent in one transaction.
func (s *Service) commit(ctx context.Context, i *intent, dev *sandrunv1.DevSession) (*Session, error) {
	r := i.Request
	state := &Session{
		ID: i.SessionID, OrganizationID: i.OrganizationID, OwnerUserID: i.UserID, Vendor: r.Vendor, DevSessionID: dev.GetDevSessionId(),
		Runtime: Runtime{MembershipID: r.MembershipID, OriginClientID: r.OriginClientID, StartPermission: r.PermissionMode, StartMode: r.ModeID, StartOptions: r.Options},
	}
	runtime, err := json.Marshal(state.Runtime)
	if err != nil {
		return nil, err
	}
	var previous *string
	if r.PreviousSessionID != "" {
		previous = &r.PreviousSessionID
	}
	gone, canceled := false, false
	var t *Tx
	var before *Session
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := membership.Lock(ctx, tx, r.MembershipID); err != nil {
			return err
		}
		if r.DelegateClientID != "" && r.PermissionMode == pb.PermissionMode_PERMISSION_MODE_READ_ONLY {
			var err error
			canceled, err = canceledCreation(ctx, tx, i.OrganizationID, i.UserID, r.DelegateClientID, i.ClientRequestID)
			if err != nil {
				return err
			}
			if canceled {
				_, err = tx.Exec(ctx, "UPDATE session_creation_intents SET phase='CLEANUP',dev_session_id=$2 WHERE session_id=$1 AND phase='PENDING'", i.SessionID, dev.GetDevSessionId())
				return err
			}
		}
		// A retired intent stays for its cleanup, so its dev session is deleted
		// below instead of becoming a session of the ended membership.
		tag, err := tx.Exec(ctx, "DELETE FROM session_creation_intents WHERE session_id=$1 AND phase='PENDING' AND NOT retired", i.SessionID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			gone = true
			return pgx.ErrNoRows
		}
		if _, err = tx.Exec(ctx, `INSERT INTO sessions(session_id,organization_id,owner_user_id,label,vendor,runner_profile_id,guest_os,dev_session_id,state,vendor_credential_id,
 user_generation,previous_session_id,client_request_id,request_fingerprint,created_at,dev_state,workspace_path,runtime,permission_mode,delegate_client_id,
 executor_kind,ownsand_sandbox_id,sandbox_owned,sandbox_spec_json,output_schema_json,fallback_vendors)
 VALUES($1,$2,$3,$4,$5,nullif($6,'')::uuid,$7,CASE WHEN $19=1 THEN $8::uuid END,1,$9,$10,$11,$12,$13,$14,1,$15,$16,$17,$18,
 $19,CASE WHEN $19<>1 THEN $8::uuid END,$20,$21,$22,coalesce($23::int[],'{}'))`, i.SessionID, i.OrganizationID, i.UserID, r.Label, r.Vendor, r.RunnerProfileID, r.GuestOS, dev.GetDevSessionId(),
			r.CredentialID, r.UserGeneration, previous, i.ClientRequestID, i.Fingerprint, i.CreatedAt, r.WorkspacePath, runtime, r.PermissionMode, r.DelegateClientID, r.kind(), r.kind() != attach, r.SandboxSpecJSON, r.OutputSchemaJSON, r.FallbackVendors); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO session_secret_selections(session_id,session_secret_id) SELECT $1,session_secret_id FROM session_secrets
 WHERE session_secret_id=ANY($2::uuid[]) AND organization_id=$3 AND owner_user_id=$4 FOR KEY SHARE`, i.SessionID, r.SecretIDs, i.OrganizationID, i.UserID); err != nil {
			return err
		}
		if err = insertInput(ctx, tx, i.SessionID, r.InputID, i.Input); err != nil {
			return err
		}
		if r.DelegateClientID == "" {
			if err := membership.QueueActivation(ctx, tx, r.MembershipID); err != nil {
				return err
			}
		}
		// The row starts as QUEUED and gets the state of the dev session here.
		t, before, err = s.change(ctx, tx, i.SessionID, func(t *Tx) error { t.Wake(); return t.applyDev(ctx, dev) })
		return err
	})
	if err == nil && canceled {
		// A late result must be cleaned up without ever dispatching its prompt.
		id := dev.GetDevSessionId()
		i.Phase, i.DevSessionID = phaseCleanup, &id
		if err := s.cleanup(ctx, i); err != nil {
			return nil, errCreating
		}
		return nil, precondition("The creation request was canceled.")
	}
	if err == nil {
		s.committed(ctx, before, t)
		return t.Session, nil
	}
	if gone {
		// The membership reconciliation retired the intent. This deletion removes
		// the dev session that the call created, and the recovery settles the row.
		_ = s.deleteDev(ctx, i.Request.kind(), i.UserID, i.OrganizationID, dev.GetDevSessionId())
		return nil, ErrGone
	}
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || !strings.HasPrefix(pg.Code, "22") && !strings.HasPrefix(pg.Code, "23") {
		// The outcome is unknown or a retry can succeed, so the recovery adopts
		// the dev session.
		s.Log.WarnContext(ctx, "session_commit_failed", state.Attrs()...)
		return nil, errCreating
	}
	s.Log.ErrorContext(ctx, "session_commit_rejected", append(state.Attrs(), "sqlstate", pg.Code)...)
	if _, err := s.DB.Pool.Exec(ctx, "UPDATE session_creation_intents SET phase='CLEANUP',dev_session_id=$2 WHERE session_id=$1 AND phase='PENDING'", i.SessionID, dev.GetDevSessionId()); err != nil {
		return nil, errCreating
	}
	id := dev.GetDevSessionId()
	i.Phase, i.DevSessionID = phaseCleanup, &id
	// The recovery job repeats a failed cleanup.
	_ = s.cleanup(ctx, i)
	return nil, errCreateFailed
}

// Lock on the request key before inserting either an intent or a cancellation.
// The session ID lock cannot serialize these operations before the ID is known.
func lockCreation(ctx context.Context, tx pgx.Tx, requestID string) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 1))", requestID)
	return err
}

func canceledCreation(ctx context.Context, tx pgx.Tx, org, user, client, requestID string) (bool, error) {
	if err := lockCreation(ctx, tx, requestID); err != nil {
		return false, err
	}
	var canceled bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM delegated_cancellations
 WHERE organization_id=$1 AND owner_user_id=$2 AND delegate_client_id=$3 AND client_request_id=$4)`,
		org, user, client, requestID).Scan(&canceled)
	return canceled, err
}

// CancelCreation prevents a delayed create from starting after cleanup. Read
// the intent before the session because a commit replaces one with the other.
// The normal recovery job settles an interrupted intent without a new create.
func (s *Service) CancelCreation(ctx context.Context, org, user, member, client, requestID string) (*Session, error) {
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := membership.Lock(ctx, tx, member); err != nil {
			return err
		}
		if err := lockCreation(ctx, tx, requestID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO delegated_cancellations
 (organization_id,owner_user_id,delegate_client_id,client_request_id) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`,
			org, user, client, requestID)
		return err
	})
	if err != nil {
		return nil, err
	}
	const key = "organization_id=$1 AND owner_user_id=$2 AND client_request_id=$3"
	i, err := s.loadIntent(ctx, key, org, user, requestID)
	if err != nil {
		return nil, err
	}
	if i != nil && i.Request.MembershipID == member && i.Request.DelegateClientID == client && i.Request.PermissionMode == pb.PermissionMode_PERMISSION_MODE_READ_ONLY {
		return nil, errCreating
	}
	found, err := s.Query(ctx, key+" AND delegate_client_id=$4 AND permission_mode=$5 AND runtime->>'membership_id'=$6",
		org, user, requestID, client, pb.PermissionMode_PERMISSION_MODE_READ_ONLY, member)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return found[0], nil
}
