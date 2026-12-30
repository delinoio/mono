// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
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
	errExecSize         = invalid("The selected secrets and the credential are too large to start a session. Remove a secret or shorten a value.")
	errSecretsSize      = invalid("The selected secrets are too large. Remove a secret or shorten a value.")
	errSecretUnknown    = invalid("invalid session_secret_ids: a session secret does not exist")
	errNoCredential     = precondition("Add a credential for this agent in the settings before you start a session.")
	errLegacyCredential = precondition("The organization Codex auth.json credential is no longer used. Add your own Codex credential in the settings before you start a session.")
	errCredentialGone   = errors.New("the credential of the session was deleted")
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
	scope      pb.CredentialScope
	owner      string
	kind       pb.VendorCredentialKind
	generation int64
	sealed     secrets.Sealed
	value      []byte
}

const credentialColumns = "vendor_credential_id::text,scope,coalesce(owner_user_id,''),kind,user_generation,key_id,ciphertext"

func (s *Service) loadCredential(ctx context.Context, where string, args ...any) (*credential, error) {
	c := &credential{}
	if err := s.DB.Pool.QueryRow(ctx, "SELECT "+credentialColumns+" FROM vendor_credentials WHERE "+where, args...).
		Scan(&c.id, &c.scope, &c.owner, &c.kind, &c.generation, &c.sealed.KeyID, &c.sealed.Ciphertext); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *credential) legacyOrganizationAuth() bool {
	return c.scope == pb.CredentialScope_CREDENTIAL_SCOPE_ORGANIZATION && c.kind == pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON
}

func (c *credential) open(keys *secrets.Keyring, org string) error {
	var err error
	c.value, err = keys.Open(c.sealed, secrets.Binding{OrganizationID: org, OwnerUserID: c.owner, Kind: secrets.VendorCredential, EntityID: c.id})
	return err
}

func (s *Service) bridgeControlKey(ctx context.Context, cur *Session) (ed25519.PrivateKey, error) {
	var sealed secrets.Sealed
	if cur.BridgeExecID == nil {
		return nil, errors.New("missing bridge exec ID")
	}
	execID := *cur.BridgeExecID
	if err := s.DB.Pool.QueryRow(ctx, "SELECT key_id,ciphertext FROM bridge_control_keys WHERE session_id=$1 AND exec_id=$2", cur.ID, execID).
		Scan(&sealed.KeyID, &sealed.Ciphertext); err != nil {
		return nil, err
	}
	seed, err := s.Keys.Open(sealed, secrets.Binding{Kind: secrets.BridgeControl, EntityID: execID})
	if err != nil {
		return nil, err
	}
	defer clear(seed)
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("invalid bridge approval input signing seed")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// selectCredential prefers the user's credential and reports a legacy
// organization sign-in file from metadata before opening its value.
func (s *Service) selectCredential(ctx context.Context, org, user string, vendor pb.AgentVendor) (*credential, error) {
	c, err := s.loadCredential(ctx, "organization_id=$1 AND vendor=$2 AND (owner_user_id=$3 OR owner_user_id IS NULL) ORDER BY scope DESC LIMIT 1", org, vendor, user)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoCredential
	}
	if err != nil {
		return nil, err
	}
	if c.legacyOrganizationAuth() {
		return nil, errLegacyCredential
	}
	return c, nil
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
	env := make(map[string]string, len(selected)+4)
	for _, v := range selected {
		env[v.name] = v.value
	}
	env[envSession] = session
	// Reserve the exact encoded sizes for the measurements at creation and
	// before provisioning. Starter replaces both values for the actual exec.
	env[pb.BridgeControlKeyEnv] = base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.PublicKeySize))
	env[pb.BridgeStartDigestEnv] = pb.BridgeStartDigest(nil)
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
