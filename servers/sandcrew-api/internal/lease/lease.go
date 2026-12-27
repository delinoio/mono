// SPDX-License-Identifier: FSL-1.1-ALv2

// Package lease elects one instance to run SandCrew background work.
package lease

import (
	"context"
	"errors"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/jackc/pgx/v5"
	"log/slog"
	"time"
)

const (
	Name          = "control-plane"
	TTL           = 30 * time.Second
	RenewInterval = 10 * time.Second
)

type Lease struct {
	DB         *db.DB
	InstanceID string
	Logger     *slog.Logger
}

func (l *Lease) TryAcquire(ctx context.Context) (bool, error) {
	var holder string
	err := l.DB.Pool.QueryRow(ctx, `INSERT INTO lease(lease_name,holder,expire_time) VALUES($1,$2,now()+make_interval(secs=>$3))
 ON CONFLICT(lease_name) DO UPDATE SET holder=excluded.holder,expire_time=excluded.expire_time
 WHERE lease.holder=excluded.holder OR lease.expire_time<=now() RETURNING holder`, Name, l.InstanceID, TTL.Seconds()).Scan(&holder)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return holder == l.InstanceID, err
}
func (l *Lease) Renew(ctx context.Context) (bool, error) {
	tag, err := l.DB.Pool.Exec(ctx, `UPDATE lease SET expire_time=now()+make_interval(secs=>$3)
 WHERE lease_name=$1 AND holder=$2 AND expire_time>now()`, Name, l.InstanceID, TTL.Seconds())
	return tag.RowsAffected() == 1, err
}
func (l *Lease) Release(ctx context.Context) error {
	_, err := l.DB.Pool.Exec(ctx, "DELETE FROM lease WHERE lease_name=$1 AND holder=$2", Name, l.InstanceID)
	return err
}

// Run waits for work to stop before releasing or starting another period.
// The local deadline starts before the query, so a stalled renewal cannot
// extend ownership past the last confirmed database expiry.
func (l *Lease) Run(ctx context.Context, work func(context.Context)) {
	ticker := time.NewTicker(RenewInterval)
	defer ticker.Stop()
	// An attempt that returned an error has an unknown outcome: PostgreSQL can
	// have applied it although the reply was lost. Without a shutdown the next
	// attempt re-holds that row. A shutdown releases it instead, which deletes
	// only a row of this instance.
	unconfirmed := false
	defer func() {
		if unconfirmed {
			l.Logger.Info("lease_unconfirmed", "instance_id", l.InstanceID)
			l.releaseBounded()
		}
	}()
	for ctx.Err() == nil {
		start := time.Now()
		// PostgreSQL can apply the statement although its caller was canceled.
		// The row would then name a stopped instance until it expired. So the
		// attempt does not follow ctx, and an unused lease is released.
		attempt, cancel := context.WithTimeout(context.WithoutCancel(ctx), RenewInterval)
		ok, err := l.TryAcquire(attempt)
		cancel()
		unconfirmed = err != nil
		switch {
		case err != nil:
			l.Logger.Warn("lease_acquire_failed")
		case !ok:
		case ctx.Err() == nil && time.Since(start) < TTL:
			l.hold(ctx, start, work)
		default:
			l.Logger.Info("lease_unused", "instance_id", l.InstanceID)
			l.releaseBounded()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (l *Lease) hold(ctx context.Context, start time.Time, work func(context.Context)) {
	period, stop := context.WithCancel(ctx)
	expiry := time.AfterFunc(time.Until(start.Add(TTL)), stop)
	done := make(chan struct{})
	go func() { defer close(done); work(period) }()
	l.Logger.Info("lease_acquired", "instance_id", l.InstanceID)
	ticker := time.NewTicker(RenewInterval)
	defer ticker.Stop()
loop:
	for {
		select {
		case <-period.Done():
			break loop
		case <-done:
			break loop
		case <-ticker.C:
			start = time.Now()
			ok, err := l.Renew(period)
			if err != nil {
				l.Logger.Warn("lease_renew_failed")
				continue
			}
			if !ok || !expiry.Stop() {
				break loop
			}
			expiry.Reset(time.Until(start.Add(TTL)))
		}
	}
	expiry.Stop()
	stop()
	<-done
	l.releaseBounded()
	l.Logger.Info("lease_lost", "instance_id", l.InstanceID)
}

// releaseBounded releases the lease also after its caller was canceled.
func (l *Lease) releaseBounded() {
	release, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := l.Release(release); err != nil {
		l.Logger.Warn("lease_release_failed")
	}
}
