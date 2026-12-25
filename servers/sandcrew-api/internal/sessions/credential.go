// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/internal/backoff"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
)

// MaxAuthJSON is the largest Codex sign-in file.
const MaxAuthJSON = 64 << 10

var errAuthJSON = errors.New("invalid auth.json")

// ValidAuthJSON reports whether data is a JSON object of at most 64 KiB.
func ValidAuthJSON(data []byte) bool {
	data = bytes.TrimSpace(data)
	return len(data) <= MaxAuthJSON && len(data) > 0 && data[0] == '{' && json.Valid(data)
}

type skipReason string

const (
	userReplaced skipReason = "USER_REPLACED"
	deleted      skipReason = "DELETED"
)

// RefreshCredential replaces the stored Codex sign-in with the file that the
// agent refreshed in the guest, unless a user replaced or deleted the
// credential after the session recorded it. A failure is counted and logged
// here, because the session continues.
func (s *Service) RefreshCredential(ctx context.Context, cur *Session) {
	attrs := func() []any { return append(cur.Attrs(), "kind", "CODEX_AUTH_JSON") }
	delay := backoff.Backoff{Min: s.Timing.BackoffMin, Max: s.Timing.BackoffMax}
	for attempt := 1; ; attempt++ {
		skipped, err := s.refreshOnce(ctx, cur)
		switch {
		case ctx.Err() != nil:
			return
		case err == nil && skipped != "":
			s.Log.InfoContext(ctx, "credential_update_skipped", append(attrs(), "reason", string(skipped))...)
			return
		case err == nil:
			s.Log.InfoContext(ctx, "credential_updated", attrs()...)
			return
		case attempt == 3 || errors.Is(err, errAuthJSON):
			s.Metrics.CredentialUpdateFailure(ctx)
			s.Log.WarnContext(ctx, "credential_update_failed", attrs()...)
			return
		}
		if backoff.Sleep(ctx, delay.Next()) != nil {
			return
		}
	}
}

func (s *Service) refreshOnce(ctx context.Context, cur *Session) (skipReason, error) {
	var data []byte
	defer func() { clear(data) }()
	err := sandrun.ReadFile(ctx, s.SandRun, cur.Dev(), cur.statePath("codex-home", "auth.json"), 0, func(chunk []byte) error {
		if len(data)+len(chunk) > MaxAuthJSON {
			return errAuthJSON
		}
		data = append(data, chunk...)
		return nil
	})
	if err != nil {
		return "", err
	}
	if !ValidAuthJSON(data) {
		return "", errAuthJSON
	}
	binding := secrets.Binding{OrganizationID: cur.OrganizationID, Kind: secrets.VendorCredential, EntityID: cur.CredentialID}
	var owner *string
	var kind pb.VendorCredentialKind
	var generation int64
	const read = "SELECT owner_user_id,kind,user_generation FROM vendor_credentials WHERE vendor_credential_id=$1"
	err = s.DB.Pool.QueryRow(ctx, read, cur.CredentialID).Scan(&owner, &kind, &generation)
	if errors.Is(err, pgx.ErrNoRows) {
		return deleted, nil
	}
	if err != nil {
		return "", err
	}
	if owner != nil {
		binding.OwnerUserID = *owner
	}
	sealed := s.Keys.Seal(data, binding)
	// The condition is part of the statement, so a user who replaces the value
	// at the same time always wins.
	tag, err := s.DB.Pool.Exec(ctx, `UPDATE vendor_credentials SET ciphertext=$3,key_id=$4,value_set_at=clock_timestamp(),update_source=2
 WHERE vendor_credential_id=$1 AND user_generation=$2 AND kind=3`, cur.CredentialID, cur.UserGeneration, sealed.Ciphertext, sealed.KeyID)
	if err != nil || tag.RowsAffected() == 1 {
		return "", err
	}
	err = s.DB.Pool.QueryRow(ctx, read, cur.CredentialID).Scan(&owner, &kind, &generation)
	if errors.Is(err, pgx.ErrNoRows) {
		return deleted, nil
	}
	return userReplaced, err
}
