// SPDX-License-Identifier: FSL-1.1-ALv2

package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

type downloadStatusError int

func (e downloadStatusError) Error() string {
	return fmt.Sprintf("update: download returned HTTP %d", e)
}

// downloadError retains the original error for cancellation and retry checks.
// Its text uses only safe details because HTTP errors can embed credentials
// from the request URL or from a redirect, including in nested error text.
type downloadError struct {
	message string
	cause   error
}

func (e *downloadError) Error() string { return e.message }
func (e *downloadError) Unwrap() error { return e.cause }

func safeDownloadError(err error, operation string) error {
	message := operation
	var urlErr *url.Error
	var dnsErr *net.DNSError
	var socketErr syscall.Errno
	var networkErr net.Error
	switch {
	case errors.Is(err, context.Canceled):
		message += ": " + context.Canceled.Error()
	case errors.As(err, &dnsErr):
		message += ": DNS lookup failed"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &networkErr) && networkErr.Timeout():
		message += ": timed out"
	case errors.As(err, &socketErr):
		message += ": " + socketErr.Error()
	case errors.Is(err, io.ErrUnexpectedEOF):
		message += ": " + io.ErrUnexpectedEOF.Error()
	case errors.Is(err, io.EOF):
		message += ": " + io.EOF.Error()
	case errors.As(err, &urlErr):
		// net/http flattens the malformed Location and its parse error
		// into text. Keep only the fixed diagnosis until it has a type.
		if strings.HasPrefix(urlErr.Err.Error(), "failed to parse Location header ") {
			message = "invalid download redirect location"
		} else {
			message = fmt.Sprintf("%s (%T)", operation, urlErr.Err)
		}
	default:
		message = fmt.Sprintf("%s (%T)", operation, err)
	}
	return &downloadError{message: message, cause: err}
}

// fetch downloads url within timeout. The deadline derives from ctx, so
// cancelling ctx still interrupts the request at once. A deadline error is a
// net.Error with Timeout() true (the HTTP client wraps it in *url.Error), which
// transientArtifactError treats as retryable; ctx.Err() stays nil in that case.
func (u *Updater) fetch(ctx context.Context, url string, limit int64, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, &downloadError{message: "invalid download URL", cause: err}
	}
	resp, err := u.opts.HTTP.Do(req)
	if err != nil {
		return nil, safeDownloadError(err, "download request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, downloadStatusError(resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, safeDownloadError(err, "download response read failed")
	}
	if int64(len(data)) > limit {
		return nil, errors.New("update: download is larger than its limit")
	}
	return data, nil
}

func transientArtifactError(err error) bool {
	var status downloadStatusError
	if errors.As(err, &status) {
		switch int(status) {
		case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusInternalServerError,
			http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		default:
			return false
		}
	}
	var networkError net.Error
	return (errors.As(err, &networkError) && networkError.Timeout()) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) || transientSocketError(err)
}

func (u *Updater) fetchArtifact(ctx context.Context, url, target string, order uint64) ([]byte, error) {
	data, err := u.fetch(ctx, url, MaxArtifactBytes, artifactTimeout)
	if err == nil || !transientArtifactError(err) {
		return data, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	u.opts.Logger.Info("agent update artifact download will retry", "target_version", target, "delay", artifactRetryDelay)
	timer := time.NewTimer(artifactRetryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
	}

	u.mu.Lock()
	invalidated := u.commandInvalidationLocked(order)
	u.mu.Unlock()
	if invalidated != nil {
		return nil, invalidated
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return u.fetch(ctx, url, MaxArtifactBytes, artifactTimeout)
}

type verifiedDownload struct {
	data     []byte
	manifest store.ManifestCheckpoint
}

func (u *Updater) download(ctx context.Context, target string, order uint64) (verifiedDownload, error) {
	manifest, err := u.fetch(ctx, u.opts.ManifestURL, maxManifestBytes, manifestTimeout)
	if err != nil {
		return verifiedDownload{}, fmt.Errorf("update: download manifest: %w", err)
	}
	sigText, err := u.fetch(ctx, u.opts.ManifestURL+".sig", MaxSignatureBytes, manifestTimeout)
	if err != nil {
		return verifiedDownload{}, fmt.Errorf("update: download manifest signature: %w", err)
	}
	sig, err := DecodeSignature(sigText)
	if err != nil {
		return verifiedDownload{}, err
	}
	keys := append(append([]ed25519.PublicKey{}, BuiltinKeys...), u.opts.Keys...)
	m, err := Verify(manifest, sig, keys)
	if err != nil {
		return verifiedDownload{}, err
	}
	digest := sha256.Sum256(manifest)
	checkpoint := store.ManifestCheckpoint{Sequence: m.Sequence, SHA256: hex.EncodeToString(digest[:])}
	if err := u.acceptManifest(checkpoint, order, target, m.Revoked); err != nil {
		return verifiedDownload{}, err
	}
	if m.Revoked(target) {
		return verifiedDownload{}, ErrRevoked
	}
	art, err := m.Artifact(target, u.opts.Platform)
	if err != nil {
		return verifiedDownload{}, err
	}
	data, err := u.fetchArtifact(ctx, art.URL, target, order)
	if err != nil {
		return verifiedDownload{}, fmt.Errorf("update: download artifact: %w", err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != art.SHA256 {
		return verifiedDownload{}, ErrHashMismatch
	}
	return verifiedDownload{data: data, manifest: checkpoint}, nil
}
