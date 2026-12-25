// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"mime"
	"net/http"
	"net/url"
	"time"
)

// ModelsDevURL is the documented catalog. models.dev also has an index with
// one document per provider, but its documentation marks that interface as
// experimental. One conditional request per day for this document costs less
// than an adaptation to an unannounced change.
const ModelsDevURL = "https://models.dev/api.json"

const (
	dailyInterval = 24 * time.Hour
	firstRetry    = 15 * time.Minute
)

// Download is the shared schedule of the models.dev download. All replicas of
// an installation claim it in one transaction, so that they send one request.
type Download struct {
	LastAttempt, LastSuccess, NextAttempt time.Time
	Failures                              int
}

// backoff doubles the delay after each failure, up to one day.
func backoff(failures int) time.Duration {
	delay := firstRetry
	for range failures - 1 {
		if delay *= 2; delay >= dailyInterval {
			return dailyInterval
		}
	}
	return delay
}

// spread prevents installations that started together from sending their daily
// requests together.
func spread(delay time.Duration) time.Duration {
	return delay + rand.N(delay/24+1)
}

func (d Download) Due(now time.Time) bool { return !now.Before(d.NextAttempt) }

// Claim records the attempt before the request. A replica that stops during
// the download therefore counts as a failure, and another replica retries.
func (d *Download) Claim(now time.Time) bool {
	if !d.Due(now) {
		return false
	}
	d.Failures++
	d.LastAttempt, d.NextAttempt = now, now.Add(spread(backoff(d.Failures)))
	return true
}

// Finish records a successful check. It ignores a result that a later claim
// replaced.
func (d *Download) Finish(attempt, now time.Time) {
	if !d.LastAttempt.Equal(attempt) {
		return
	}
	d.LastSuccess, d.Failures, d.NextAttempt = now, 0, now.Add(spread(dailyInterval))
}

// Schedule is the automatic model.sync of one provider.
type Schedule struct {
	Download
	// Revision identifies the credential of the last attempt. A new credential
	// makes the synchronization due at once.
	Revision string
}

// ErrNotModified reports that the source has no newer data.
var ErrNotModified = errors.New("models.dev catalog not modified")

// ValidSource accepts an HTTPS URL without user information or a fragment.
func ValidSource(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

// DownloadReference reads the catalog. The request carries no installation, workspace
// or model information. It does not follow redirects.
func DownloadReference(ctx context.Context, client *http.Client, source, etag string) (raw []byte, next string, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, "", ErrUnavailable
	}
	req.Header.Set("User-Agent", "delino-gateway")
	req.Header.Set("Accept", "application/json")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	bounded := http.Client{}
	if client != nil {
		bounded = *client
	}
	bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := bounded.Do(req)
	if err != nil {
		return nil, "", ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified && etag != "" {
		return nil, etag, ErrNotModified
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", ErrUnavailable
	}
	if kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err != nil || kind != "application/json" {
		return nil, "", ErrReference
	}
	raw, err = io.ReadAll(io.LimitReader(resp.Body, MaxReferenceBytes+1))
	if err != nil {
		return nil, "", ErrUnavailable
	}
	if len(raw) > MaxReferenceBytes {
		return nil, "", ErrReference
	}
	next = resp.Header.Get("ETag")
	if len(next) > 256 {
		next = ""
	}
	return raw, next, nil
}
