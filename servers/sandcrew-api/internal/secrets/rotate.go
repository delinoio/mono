// SPDX-License-Identifier: FSL-1.1-ALv2

package secrets

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/jackc/pgx/v5"
)

// ReencryptOldKeys is the daily lease-holder task. Each transaction locks
// one row so rotation never overwrites a concurrent user or agent edit.
func (r *Keyring) ReencryptOldKeys(ctx context.Context, d *db.DB) (int, error) {
	count := 0
	for _, s := range []struct {
		kind                  Kind
		table, id, org, owner string
	}{
		{VendorCredential, "vendor_credentials", "vendor_credential_id", "organization_id::text", "coalesce(owner_user_id,'')"},
		{SessionSecret, "session_secrets", "session_secret_id", "organization_id::text", "owner_user_id"},
		{PushSubscription, "push_subscriptions", "push_subscription_id", "''", "user_id"},
	} {
		// Identifiers and expressions are constants from the table above.
		query := fmt.Sprintf(`SELECT %s::text,%s,%s,key_id,ciphertext FROM %s
 WHERE key_id<>$1 AND %s>$2 ORDER BY %s LIMIT 1 FOR UPDATE`, s.id, s.org, s.owner, s.table, s.id, s.id)
		update := fmt.Sprintf("UPDATE %s SET key_id=$1,ciphertext=$2 WHERE %s=$3", s.table, s.id)
		cursor := "00000000-0000-0000-0000-000000000000"
		for {
			err := d.InTx(ctx, func(tx pgx.Tx) error {
				b := Binding{Kind: s.kind}
				var old Sealed
				if err := tx.QueryRow(ctx, query, r.primary, cursor).Scan(&b.EntityID, &b.OrganizationID, &b.OwnerUserID, &old.KeyID, &old.Ciphertext); err != nil {
					return err
				}
				plain, err := r.Open(old, b)
				if err != nil {
					return err
				}
				defer clear(plain)
				next := r.Seal(plain, b)
				cursor = b.EntityID
				_, err = tx.Exec(ctx, update, next.KeyID, next.Ciphertext, cursor)
				return err
			})
			if errors.Is(err, pgx.ErrNoRows) {
				break
			}
			if err != nil {
				return count, err
			}
			count++
		}
	}
	slog.InfoContext(ctx, "secrets_reencrypted", "count", count)
	return count, nil
}
