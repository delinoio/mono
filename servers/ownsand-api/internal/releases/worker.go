// SPDX-License-Identifier: FSL-1.1-ALv2

package releases

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/delinoio/mono/cmds/ownsand-agent/releasemanifest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

type worker struct {
	database *db.DB
	logger   *slog.Logger
	client   *http.Client
	url      string
	keys     []ed25519.PublicKey
}

// Run starts a refresh at startup and every 15 minutes until shutdown.
func Run(ctx context.Context, database *db.DB, logger *slog.Logger) {
	keys, err := releasemanifest.PublicKeys()
	if err != nil || len(keys) == 0 {
		logger.ErrorContext(ctx, "agent_release_keys_unavailable")
		return
	}
	w := worker{database: database, logger: logger, client: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, url: releasemanifest.DefaultURL, keys: keys}
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	w.run(ctx, ticker.C)
}

func (w *worker) run(ctx context.Context, ticks <-chan time.Time) {
	for ctx.Err() == nil {
		if err := w.refresh(ctx); err != nil && ctx.Err() == nil {
			w.logger.WarnContext(ctx, "agent_release_refresh_failed", "reason", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}

func (w *worker) download(ctx context.Context, suffix string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.url+suffix, nil)
	if err != nil {
		return nil, errors.New("invalid release endpoint")
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, errors.New("release request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("release host returned HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, errors.New("unreadable or oversized response")
	}
	return b, nil
}

func (w *worker) refresh(ctx context.Context) error {
	data, err := w.download(ctx, "", releasemanifest.MaxManifestBytes)
	if err != nil {
		return fmt.Errorf("manifest: %w", err)
	}
	text, err := w.download(ctx, ".sig", releasemanifest.MaxSignatureBytes)
	if err != nil {
		return fmt.Errorf("signature: %w", err)
	}
	sig, err := releasemanifest.DecodeSignature(text)
	if err != nil {
		return err
	}
	m, err := releasemanifest.Verify(data, sig, w.keys)
	if err != nil {
		if errors.Is(err, releasemanifest.ErrBadSignature) {
			return err
		}
		return errors.New("invalid signed manifest")
	}
	rows, err := catalog(m)
	if err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	changed, err := publish(writeCtx, w.database, m.Sequence, sha256.Sum256(data), rows)
	if err != nil {
		// Database errors and download errors can include connection details.
		if errors.Is(err, errRollback) {
			return err
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			return fmt.Errorf("catalog transaction failed (SQLSTATE %s)", pgErr.Code)
		}
		return errors.New("catalog transaction failed")
	}
	if changed {
		w.logger.InfoContext(ctx, "agent_releases_updated", "sequence", m.Sequence, "releases", len(m.Releases), "revocations", len(m.RevokedVersions))
	}
	return nil
}
