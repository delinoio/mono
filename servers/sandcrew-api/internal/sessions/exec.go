// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
)

// Limits of the contract, in bytes of the protobuf encoding that SandRun uses.
const (
	MaxExecBytes    = 256 << 10
	MaxSecretsBytes = 192 << 10
)

const (
	envSession    = "SANDCREW_SESSION_ID"
	envCredential = "SANDCREW_VENDOR_CREDENTIAL"
)

var (
	errExecSize       = invalid("The selected secrets and the credential are too large to start a session. Remove a secret or shorten a value.")
	errSecretsSize    = invalid("The selected secrets are too large. Remove a secret or shorten a value.")
	errSecretUnknown  = invalid("invalid session_secret_ids: a session secret does not exist")
	errNoCredential   = precondition("Add a credential for this agent in the settings before you start a session.")
	errCredentialGone = errors.New("the credential of the session was deleted")
)

// statePath joins the parts to the bridge state directory of the session with
// the separator of the guest OS.
func statePath(guest pb.GuestOs, workspace string, parts ...string) string {
	sep := "/"
	if guest == pb.GuestOs_GUEST_OS_WINDOWS {
		sep = `\`
	}
	return strings.Join(append([]string{strings.TrimSuffix(workspace, sep), ".sandcrew"}, parts...), sep)
}
func (s *Session) statePath(parts ...string) string {
	return statePath(s.GuestOS, s.WorkspacePath, parts...)
}

// StatePath returns the absolute guest path of a file of the bridge.
func (s *Session) StatePath(parts ...string) string { return s.statePath(parts...) }

type credential struct {
	id         string
	kind       pb.VendorCredentialKind
	generation int64
	value      []byte
}

const credentialColumns = "vendor_credential_id::text,coalesce(owner_user_id,''),kind,user_generation,key_id,ciphertext"

func (s *Service) credential(ctx context.Context, org, where string, args ...any) (*credential, error) {
	c := &credential{}
	var owner string
	var sealed secrets.Sealed
	if err := s.DB.Pool.QueryRow(ctx, "SELECT "+credentialColumns+" FROM vendor_credentials WHERE "+where, args...).
		Scan(&c.id, &owner, &c.kind, &c.generation, &sealed.KeyID, &sealed.Ciphertext); err != nil {
		return nil, err
	}
	var err error
	c.value, err = s.Keys.Open(sealed, secrets.Binding{OrganizationID: org, OwnerUserID: owner, Kind: secrets.VendorCredential, EntityID: c.id})
	return c, err
}

// selectCredential prefers the credential of the user over the organization's.
func (s *Service) selectCredential(ctx context.Context, org, user string, vendor pb.AgentVendor) (*credential, error) {
	c, err := s.credential(ctx, org, "organization_id=$1 AND vendor=$2 AND (owner_user_id=$3 OR owner_user_id IS NULL) ORDER BY scope DESC LIMIT 1", org, vendor, user)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoCredential
	}
	return c, err
}

type secret struct{ id, name, value string }

// openSecrets decrypts the listed secrets of the user. It skips deleted ones.
func (s *Service) openSecrets(ctx context.Context, org, user string, ids []string) ([]secret, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.DB.Pool.Query(ctx, `SELECT session_secret_id::text,name,key_id,ciphertext FROM session_secrets
 WHERE organization_id=$1 AND owner_user_id=$2 AND session_secret_id=ANY($3::uuid[]) ORDER BY name`, org, user, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (secret, error) {
		var v secret
		var sealed secrets.Sealed
		if err := r.Scan(&v.id, &v.name, &sealed.KeyID, &sealed.Ciphertext); err != nil {
			return v, err
		}
		raw, err := s.Keys.Open(sealed, secrets.Binding{OrganizationID: org, OwnerUserID: user, Kind: secrets.SessionSecret, EntityID: v.id})
		v.value = string(raw)
		clear(raw)
		return v, err
	})
}

// bridgeExec is the part of an ExecDevSession request that the limit covers.
func bridgeExec(guest pb.GuestOs, workspace, session string, c *credential, selected []secret) *sandrunv1.ExecDevSessionRequest {
	program := "sandcrew-bridge"
	if guest == pb.GuestOs_GUEST_OS_WINDOWS {
		program += ".exe"
	}
	env := make(map[string]string, len(selected)+2)
	for _, v := range selected {
		env[v.name] = v.value
	}
	env[envSession] = session
	if c.kind != pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON {
		env[envCredential] = string(c.value)
	}
	return &sandrunv1.ExecDevSessionRequest{
		Command:          []string{statePath(guest, workspace, "bin", program), "run", "--state-dir", statePath(guest, workspace)},
		Env:              env,
		WorkingDirectory: workspace,
	}
}

func secretsSize(selected []secret) int {
	env := make(map[string]string, len(selected))
	for _, v := range selected {
		env[v.name] = v.value
	}
	return proto.Size(&sandrunv1.ExecDevSessionRequest{Env: env})
}

func secretIDs(selected []secret) []string {
	ids := make([]string, 0, len(selected))
	for _, v := range selected {
		ids = append(ids, v.id)
	}
	return ids
}

// tooLarge records an oversized request. It names no secret and no value.
func (s *Service) tooLarge(ctx context.Context, attrs []any, phase metrics.ExecPhase, size int, c *credential, selected []secret) {
	attrs = append(attrs, "phase", [...]string{"CREATE", "START", "RESUME"}[phase], "size", size, "limit", MaxExecBytes, "vendor_credential_id", c.id, "session_secret_ids", secretIDs(selected))
	s.Log.WarnContext(ctx, "bridge_exec_too_large", attrs...)
	s.Metrics.BridgeExecTooLarge(ctx, phase)
}

func execSize(req *sandrunv1.ExecDevSessionRequest) int {
	return proto.Size(&sandrunv1.ExecDevSessionRequest{Command: req.Command, Env: req.Env, WorkingDirectory: req.WorkingDirectory})
}
