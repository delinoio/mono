// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/transcripts"
)

// execReuse is how long a retry repeats an exec ID. OwnSand runs an exec ID at
// most once and admits an unknown one only until 15 minutes after the time in
// it. A new ID before that could start a second bridge next to a delayed exec.
const execReuse = 16 * time.Minute

// ErrExecKnown reports that SandRun already knows the exec, so the collector
// must attach to it.
var ErrExecKnown = errors.New("the bridge exec exists")

// Starter starts the bridge of one session. It remembers the files that it
// wrote, so that a retry of the exec does not write them again.
type Starter struct {
	Svc         *Service
	provisioned string
	startDigest string
	deadline    time.Time
}

// fatal is a failure that a retry cannot fix.
type fatal struct{ error }

// Start provisions the guest when the bridge never ran, checks the complete
// exec size and starts the bridge. It ends the session, and returns ErrGone,
// when the start failed for good. The caller retries other errors.
func (b *Starter) Start(ctx context.Context, cur *Session) (sandrun.ExecStream, error) {
	if b.deadline.IsZero() {
		b.deadline = time.Now().Add(b.Svc.Timing.Provision)
	}
	stream, err := b.start(ctx, cur)
	if err == nil || ctx.Err() != nil || errors.Is(err, ErrExecKnown) || errors.Is(err, ErrGone) {
		return stream, err
	}
	attrs := append(cur.Attrs(), "code", sandrun.Code(err).String())
	var f fatal
	if errors.As(err, &f) {
		// These errors are constants of this file.
		attrs = append(attrs, "reason", f.Error())
	} else {
		switch sandrun.Code(err) {
		case connect.CodeInvalidArgument, connect.CodePermissionDenied, connect.CodeUnimplemented:
		default:
			if time.Now().Before(b.deadline) {
				return nil, err
			}
		}
	}
	b.Svc.Log.WarnContext(ctx, "bridge_start_failed", attrs...)
	return nil, b.fail(ctx, cur)
}

// fail ends the session with the reason that a failed bridge start has.
func (b *Starter) fail(ctx context.Context, cur *Session) error {
	if err := b.Svc.EndBridge(ctx, cur.ID); err != nil {
		return err
	}
	return ErrGone
}

// EndBridge ends a session whose bridge exec is over: START_FAILED when the
// bridge never ran, otherwise AGENT_EXITED.
func (s *Service) EndBridge(ctx context.Context, id string) error {
	_, err := s.Mutate(ctx, id, func(t *Tx) error {
		if t.BridgeRan() {
			return t.End(ctx, pb.SessionEndReason_SESSION_END_REASON_AGENT_EXITED)
		}
		return t.End(ctx, pb.SessionEndReason_SESSION_END_REASON_START_FAILED)
	})
	return err
}

func (b *Starter) start(ctx context.Context, cur *Session) (sandrun.ExecStream, error) {
	s := b.Svc
	cred, err := s.loadCredential(ctx, "vendor_credential_id=$1", cur.CredentialID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fatal{errCredentialGone}
	}
	if err != nil {
		return nil, err
	}
	if !cur.BridgeRan() && cred.legacyOrganizationAuth() {
		return nil, fatal{errLegacyCredential}
	}
	if err := cred.open(s.Keys, cur.OrganizationID); err != nil {
		return nil, err
	}
	defer clear(cred.value)
	ids, err := s.selections(ctx, cur.ID)
	if err != nil {
		return nil, err
	}
	selected, err := s.openSecrets(ctx, cur.OrganizationID, cur.OwnerUserID, ids)
	if err != nil {
		return nil, err
	}
	phase := metrics.ExecStart
	if cur.BridgeRan() {
		phase = metrics.ExecResume
	}
	req := bridgeExec(cur.GuestOS, cur.WorkspacePath, cur.ID, cred, selected)
	retryID := unconfirmedExecID(cur)
	if retryID != "" && !cur.Runtime.AuthenticatedInputs {
		delete(req.Env, pb.BridgeControlKeyEnv)
		delete(req.Env, pb.BridgeStartDigestEnv)
	}
	oversized := func() (sandrun.ExecStream, error) {
		s.tooLarge(ctx, cur.Attrs(), phase, execSize(req), cred, selected)
		return nil, b.fail(ctx, cur)
	}
	if execSize(req) > MaxExecBytes {
		return oversized()
	}
	id, key, err := b.execID(ctx, cur, retryID)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	if key != nil {
		if b.provisioned != id {
			if err := b.provision(ctx, cur, cred, phase == metrics.ExecStart); err != nil {
				return nil, err
			}
			b.provisioned = id
		}
		req.Env[pb.BridgeControlKeyEnv] = base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
		req.Env[pb.BridgeStartDigestEnv] = b.startDigest
	}
	req.OrganizationId, req.DevSessionId, req.ExecId = cur.OrganizationID, cur.DevSessionID, id
	stream, err := s.SandRun.ExecDevSession(ctx, cur.OwnerUserID, req)
	if err != nil {
		return nil, err
	}
	// The status of a rejected exec comes in place of the first event. SandRun
	// can send keepalives before both, while it waits for the outcome.
	first, err := stream.Next()
	waited := false
	for err == nil && first.GetKeepalive() != nil {
		waited = true
		first, err = stream.Next()
	}
	if err == nil {
		return &peeked{ExecStream: stream, first: first}, nil
	}
	stream.Close()
	if waited && errors.Is(err, io.EOF) {
		// The stream rotated before the outcome. An attach finds it.
		return nil, ErrExecKnown
	}
	switch sandrun.Code(err) {
	case connect.CodeInvalidArgument:
		return oversized()
	case connect.CodeAlreadyExists:
		return nil, ErrExecKnown
	}
	return nil, err
}

// peeked returns an event again that the start already read.
type peeked struct {
	sandrun.ExecStream
	first *sandrunv1.DevSessionExecEvent
}

func (p *peeked) Next() (*sandrunv1.DevSessionExecEvent, error) {
	if ev := p.first; ev != nil {
		p.first = nil
		return ev, nil
	}
	return p.ExecStream.Next()
}

// unconfirmedExecID returns the recent ID that SandRun might still admit.
func unconfirmedExecID(cur *Session) string {
	if cur.BridgeExecID != nil && !cur.Runtime.BridgeStarted {
		if at, err := uuidv7.TimeOf(*cur.BridgeExecID); err == nil && time.Since(at) < execReuse {
			return *cur.BridgeExecID
		}
	}
	return ""
}

// execID stores the exec ID before the exec, so that a restarted server
// attaches to it. A retry keeps the input format of the original request.
func (b *Starter) execID(ctx context.Context, cur *Session, retryID string) (string, ed25519.PrivateKey, error) {
	if retryID != "" {
		if !cur.Runtime.AuthenticatedInputs {
			// Older servers provisioned the legacy bridge before recording its
			// exec ID. A delayed request can still launch those files.
			return retryID, nil, nil
		}
		key, err := b.Svc.bridgeControlKey(ctx, cur)
		return retryID, key, err
	}
	id, err := uuidv7.NewString()
	if err != nil {
		return "", nil, err
	}
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		return "", nil, err
	}
	seed := key.Seed()
	sealed := b.Svc.Keys.Seal(seed, secrets.Binding{Kind: secrets.BridgeControl, EntityID: id})
	clear(seed)
	_, err = b.Svc.Mutate(ctx, cur.ID, func(t *Tx) error {
		if t.Ended() {
			return ErrGone
		}
		t.BridgeExecID, t.StdoutOffset = &id, 0
		t.Runtime.BridgeStarted, t.Runtime.StdoutPartial = false, false
		t.Runtime.AuthenticatedInputs = true
		t.Runtime.AcceptedPermissionMode = nil
		if _, err := t.Exec(ctx, `INSERT INTO bridge_control_keys(exec_id,session_id,key_id,ciphertext) VALUES($1,$2,$3,$4)
ON CONFLICT (session_id) DO UPDATE SET exec_id=excluded.exec_id,key_id=excluded.key_id,ciphertext=excluded.ciphertext`, id, cur.ID, sealed.KeyID, sealed.Ciphertext); err != nil {
			return err
		}
		// A new bridge cannot use approval files for the previous exec. Rewrite
		// only the approval inputs that the collector has not settled yet.
		_, err := t.Exec(ctx, `UPDATE pending_inputs SET written_at=NULL
WHERE session_id=$1 AND written_at IS NOT NULL
AND convert_from(encoded_input, 'UTF8')::jsonb ?| ARRAY['setMode', 'permissionAnswer', 'setConfigOption']`, t.ID)
		return err
	})
	if err != nil {
		clear(key)
	}
	return id, key, err
}

// provision refreshes the bridge binary and start configuration for every
// exec. The credential file and previous transcript survive a resume.
func (b *Starter) provision(ctx context.Context, cur *Session, cred *credential, first bool) error {
	s := b.Svc
	write := func(data []byte, mode uint32, parts ...string) error {
		return sandrun.WriteFile(ctx, s.SandRun, cur.Dev(), cur.statePath(parts...), data, mode)
	}
	target, program, err := b.target(ctx, cur)
	if err != nil {
		return err
	}
	binary, err := s.Bridges.Binary(target)
	if err != nil {
		return fatal{fmt.Errorf("no bridge for %s", target)}
	}
	if err := write(binary, 0o755, "bin", program); err != nil {
		return err
	}
	if first {
		if cred.kind == pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON {
			if err := write(cred.value, 0o600, "codex-home", "auth.json"); err != nil {
				return err
			}
		}
		if cur.PreviousSessionID != nil {
			text, err := s.previousTranscript(ctx, cur)
			if err != nil {
				return err
			}
			if err := write([]byte(text), 0o644, "previous-session.md"); err != nil {
				return err
			}
		}
	}
	choices := cur.Runtime.Choices()
	if cur.PermissionMode == pb.PermissionMode_PERMISSION_MODE_READ_ONLY {
		// Never replay options advertised by the guest as policy overrides.
		choices = Choices{}
	}
	ask := cur.PermissionMode == pb.PermissionMode_PERMISSION_MODE_ASK
	if ask && !pb.BridgeModeAllowsAsk(cur.Vendor, choices.Mode) {
		choices.Mode = ""
	}
	config := &pb.BridgeStartConfig{SessionId: cur.ID, Vendor: cur.Vendor, CredentialKind: cred.kind, PermissionMode: cur.PermissionMode, ModeId: choices.Mode}
	for _, o := range choices.Options {
		if ask && !pb.BridgeModeAllowsAsk(cur.Vendor, o.Value) && slices.ContainsFunc(cur.Agent.GetConfigOptions(), func(option *pb.ConfigOption) bool {
			return option.GetConfigOptionId() == o.ID && option.GetCategory() == pb.ConfigOptionCategory_CONFIG_OPTION_CATEGORY_MODE
		}) {
			continue
		}
		config.ConfigOptions = append(config.ConfigOptions, &pb.ConfigOptionSelection{ConfigOptionId: o.ID, ValueId: o.Value})
	}
	data, err := compact(config)
	if err != nil {
		return err
	}
	b.startDigest = pb.BridgeStartDigest(data)
	return write(data, 0o600, "start.json")
}

// target probes the guest architecture with a short exec.
func (b *Starter) target(ctx context.Context, cur *Session) (target, program string, err error) {
	command, system, program := []string{"uname", "-m"}, "linux", "sandcrew-bridge"
	switch cur.GuestOS {
	case pb.GuestOs_GUEST_OS_MACOS:
		system = "darwin"
	case pb.GuestOs_GUEST_OS_WINDOWS:
		command, system, program = []string{"cmd", "/c", "echo %PROCESSOR_ARCHITECTURE%"}, "windows", "sandcrew-bridge.exe"
	}
	probe, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := b.probe(probe, cur, command)
	if err != nil {
		return "", "", err
	}
	switch strings.ToLower(strings.TrimSpace(out)) {
	case "x86_64", "amd64":
		return system + "-amd64", program, nil
	case "aarch64", "arm64":
		return system + "-arm64", program, nil
	}
	return "", "", fatal{errors.New("unsupported guest architecture")}
}

func (b *Starter) probe(ctx context.Context, cur *Session, command []string) (string, error) {
	id, err := uuidv7.NewString()
	if err != nil {
		return "", err
	}
	stream, err := b.Svc.SandRun.ExecDevSession(ctx, cur.OwnerUserID, &sandrunv1.ExecDevSessionRequest{
		OrganizationId: cur.OrganizationID, DevSessionId: cur.DevSessionID, ExecId: id, Command: command})
	if err != nil {
		return "", err
	}
	defer stream.Close()
	var out bytes.Buffer
	for {
		ev, err := stream.Next()
		if err != nil {
			// A rotation before the end of the command is a failed probe too.
			return "", connect.NewError(connect.CodeUnavailable, errors.New("the architecture probe did not finish"))
		}
		if data := ev.GetStdout().GetData(); out.Len()+len(data) <= 4096 {
			out.Write(data)
		}
		if e := ev.GetExited(); e != nil {
			if e.GetSignal() != 0 || e.GetExitCode() != 0 {
				return "", fatal{errors.New("the architecture probe failed")}
			}
			return out.String(), nil
		}
		if ev.GetFailed() != nil {
			return "", fatal{errors.New("the architecture probe failed")}
		}
		if ev.GetSandboxEnded() != nil {
			return "", connect.NewError(connect.CodeUnavailable, errors.New("the sandbox ended"))
		}
	}
}

// previousTranscript renders the transcript of the previous session. Its owner
// can have deleted that session after the creation.
func (s *Service) previousTranscript(ctx context.Context, cur *Session) (string, error) {
	const deleted = "# Previous session\n\nThe previous session was deleted, so its transcript is not available.\n"
	prev, err := s.Load(ctx, *cur.PreviousSessionID)
	if errors.Is(err, ErrGone) || err == nil && prev.OwnerUserID != cur.OwnerUserID {
		return deleted, nil
	}
	if err != nil {
		return "", err
	}
	var kept []*pb.TranscriptEvent
	for after := uint64(0); ; {
		page, more, err := s.Reader.Read(ctx, prev.ID, after, transcripts.FlushEvents)
		if err != nil {
			if _, gone := s.Load(ctx, prev.ID); errors.Is(gone, ErrGone) {
				return deleted, nil
			}
			return "", err
		}
		for _, e := range page {
			after = e.Sequence
			if e := rendered(e); e != nil {
				kept = append(kept, e)
			}
		}
		if !more || len(page) == 0 {
			return transcripts.Markdown(kept), nil
		}
	}
}

// rendered drops what the Markdown file omits, so that a long transcript does
// not keep its raw tool data in memory.
func rendered(e *pb.TranscriptEvent) *pb.TranscriptEvent {
	switch v := e.Event.(type) {
	case *pb.TranscriptEvent_UserMessageChunk, *pb.TranscriptEvent_AgentMessageChunk, *pb.TranscriptEvent_Plan,
		*pb.TranscriptEvent_PermissionRequest, *pb.TranscriptEvent_PermissionResponse:
	case *pb.TranscriptEvent_ToolCall:
		v.ToolCall.RawInput, v.ToolCall.RawOutput = "", ""
	case *pb.TranscriptEvent_ToolCallUpdate:
		v.ToolCallUpdate.RawInput, v.ToolCallUpdate.RawOutput = nil, nil
	default:
		return nil
	}
	return e
}
