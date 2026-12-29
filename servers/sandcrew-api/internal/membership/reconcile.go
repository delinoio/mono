// SPDX-License-Identifier: FSL-1.1-ALv2

package membership

import (
	"context"
	"log/slog"
	"sync"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"

	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

const maxChecks = 20

// SessionDeleter deletes every session of a user in an organization.
type SessionDeleter interface {
	DeleteAll(ctx context.Context, org, user string) (int, error)
}

// Reconciler deletes the data of users who left an organization and of
// deleted organizations.
type Reconciler struct {
	Directory *Directory
	DB        *db.DB
	API       sandrun.API
	Sessions  SessionDeleter
	Log       *slog.Logger
}

// Every user that holds data in an organization, or that its settings or
// organization credentials name.
const pairs = `SELECT organization_id,owner_user_id AS user_id FROM sessions
 UNION SELECT organization_id,owner_user_id FROM session_creation_intents
 UNION SELECT organization_id,owner_user_id FROM delegated_cancellations
 UNION SELECT organization_id,owner_user_id FROM vendor_credentials WHERE owner_user_id IS NOT NULL
 UNION SELECT organization_id,owner_user_id FROM session_secrets
 UNION SELECT organization_id,updated_by FROM organization_settings
 UNION SELECT organization_id,updated_by_user_id FROM vendor_credentials WHERE owner_user_id IS NULL`

type pair struct{ Org, User string }

// LockCancellationPair serializes SandRun cancellation records with membership cleanup.
func LockCancellationPair(ctx context.Context, tx pgx.Tx, org, user string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text || ':' || $2::text, 2))`, org, user)
	return err
}

// Run checks every pair once. A pair that SandRun does not answer keeps its
// data until the next run.
func (r *Reconciler) Run(ctx context.Context) error {
	sources := pairs
	if r.Directory != nil {
		sources += " UNION SELECT organization_id,user_id FROM directory_members"
	}
	rows, err := r.DB.Pool.Query(ctx, "SELECT DISTINCT organization_id::text,user_id FROM ("+sources+") p ORDER BY 1,2")
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pair])
	if err != nil {
		return err
	}
	var mu sync.Mutex
	left := map[string][]string{} // organization to the users who left
	kept := map[string]bool{}     // organizations with a member or an unknown answer
	var group errgroup.Group
	group.SetLimit(maxChecks)
	for _, p := range list {
		if ctx.Err() != nil {
			break
		}
		group.Go(func() error {
			gone := r.check(ctx, p)
			mu.Lock()
			defer mu.Unlock()
			if gone {
				left[p.Org] = append(left[p.Org], p.User)
			} else {
				kept[p.Org] = true
			}
			return nil
		})
	}
	_ = group.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	for org, users := range left {
		if kept[org] {
			continue
		}
		if err := r.deleteOrganization(ctx, org, users); err != nil {
			r.Log.WarnContext(ctx, "membership_reconcile_failed", "organization_id", org)
		}
	}
	return nil
}

// check reports whether the user left and all of the user's data is deleted.
func (r *Reconciler) check(ctx context.Context, p pair) bool {
	if r.Directory != nil {
		deleted, err := r.reconcileDirectory(ctx, p)
		if err != nil {
			r.Log.WarnContext(ctx, "directory_reconcile_failed", "organization_id", p.Org, "user_id", p.User)
		}
		return err == nil && deleted
	}
	_, err := r.API.GetOrganization(ctx, p.User, p.Org)
	if err == nil || sandrun.Code(err) != connect.CodeNotFound {
		return false
	}
	deleted, err := r.deleteUser(ctx, p)
	if err != nil {
		r.Log.WarnContext(ctx, "membership_reconcile_failed", "organization_id", p.Org, "user_id", p.User)
		return false
	}
	return deleted
}

func (r *Reconciler) reconcileDirectory(ctx context.Context, subject pair) (bool, error) {
	var bound string
	if err := r.DB.Pool.QueryRow(ctx, `SELECT COALESCE((SELECT membership_id::text FROM directory_members WHERE organization_id=$1 AND user_id=$2),'')`, subject.Org, subject.User).Scan(&bound); err != nil {
		return false, err
	}
	current, err := r.Directory.Client.Membership(ctx, subject.User, subject.Org)
	if err != nil {
		return false, err
	}
	if bound != "" && current.ID != bound {
		if _, err := r.DB.Pool.Exec(ctx, `UPDATE directory_members SET retiring=true WHERE membership_id=$1`, bound); err != nil {
			return false, err
		}
		if _, err := r.deleteUser(ctx, subject); err != nil {
			return false, err
		}
		if _, err := r.DB.Pool.Exec(ctx, `DELETE FROM directory_members WHERE membership_id=$1 AND NOT EXISTS(SELECT 1 FROM sessions WHERE organization_id=$2 AND owner_user_id=$3)`, bound, subject.Org, subject.User); err != nil {
			return false, err
		}
	}
	return current.OrganizationDeleted, nil
}

func (r *Reconciler) deleteUser(ctx context.Context, p pair) (bool, error) {
	sessions, err := r.Sessions.DeleteAll(ctx, p.Org, p.User)
	if err != nil {
		return false, err
	}
	var intents, cancellations, credentials, secrets int64
	deleted := false
	err = r.DB.InTx(ctx, func(tx pgx.Tx) error {
		if r.Directory == nil {
			if err := LockCancellationPair(ctx, tx, p.Org, p.User); err != nil {
				return err
			}
			// Membership may have returned while this run waited for cleanup or a write.
			if err := CheckCurrentSandRun(ctx, r.API, p.User, p.Org); err != ErrNotMember {
				return err
			}
		}
		// An ended membership does not show that SandRun deleted the dev session
		// of an attempted creation whose reply was lost. Retire the intents so no
		// call or recovery can adopt them, and drop the first message. The first
		// statement also stops an attempt that has not called SandRun yet. The
		// recovery job deletes the dev session by its label and then the row.
		// A cleanup intent already names its dev session and stays as it is.
		tag, err := tx.Exec(ctx, `UPDATE session_creation_intents SET retired=true,first_input='\x00'
 WHERE organization_id=$1 AND owner_user_id=$2 AND phase='PENDING' AND NOT retired`, p.Org, p.User)
		if err != nil {
			return err
		}
		intents = tag.RowsAffected()
		if _, err := tx.Exec(ctx, "DELETE FROM session_creation_intents WHERE organization_id=$1 AND owner_user_id=$2 AND retired AND phase='PENDING' AND attempted_at IS NULL", p.Org, p.User); err != nil {
			return err
		}
		for sql, count := range map[string]*int64{
			"DELETE FROM delegated_cancellations WHERE organization_id=$1 AND owner_user_id=$2": &cancellations,
			"DELETE FROM vendor_credentials WHERE organization_id=$1 AND owner_user_id=$2":      &credentials,
			"DELETE FROM session_secrets WHERE organization_id=$1 AND owner_user_id=$2":         &secrets,
		} {
			tag, err := tx.Exec(ctx, sql, p.Org, p.User)
			if err != nil {
				return err
			}
			*count = tag.RowsAffected()
		}
		deleted = true
		return nil
	})
	if err != nil || !deleted {
		return false, err
	}
	if int64(sessions)+intents+cancellations+credentials+secrets > 0 {
		r.Log.InfoContext(ctx, "membership_reconciled", "organization_id", p.Org, "user_id", p.User,
			"sessions", sessions, "creation_intents", intents, "delegated_cancellations", cancellations,
			"vendor_credentials", credentials, "session_secrets", secrets)
	}
	return true, nil
}

// deleteOrganization deletes the data that belongs to the organization when
// none of its checked users is a member. A user whose data appeared after the
// selection stops it, because this run did not check that user.
func (r *Reconciler) deleteOrganization(ctx context.Context, org string, users []string) error {
	var settings, credentials int64
	err := r.DB.InTx(ctx, func(tx pgx.Tx) error {
		// A concurrent change of the settings or a credential either commits
		// first and shows its user here, or waits for this deletion.
		if _, err := tx.Exec(ctx, "LOCK TABLE organization_settings,vendor_credentials IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		var other bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM ("+pairs+") p WHERE organization_id=$1 AND user_id<>ALL($2))", org, users).Scan(&other); err != nil || other {
			return err
		}
		tag, err := tx.Exec(ctx, "DELETE FROM organization_settings WHERE organization_id=$1", org)
		if err != nil {
			return err
		}
		settings = tag.RowsAffected()
		if tag, err = tx.Exec(ctx, "DELETE FROM vendor_credentials WHERE organization_id=$1 AND owner_user_id IS NULL", org); err != nil {
			return err
		}
		credentials = tag.RowsAffected()
		return nil
	})
	if err == nil && settings+credentials > 0 {
		r.Log.InfoContext(ctx, "membership_reconciled", "organization_id", org, "user_ids", users, "organization_settings", settings, "organization_credentials", credentials)
	}
	return err
}
