// SPDX-License-Identifier: FSL-1.1-ALv2

// Package logtomachine obtains and caches Logto machine access tokens for
// server-to-server requests. Each client serves one API resource and scope.
package logtomachine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// Client is safe for concurrent use. Construct it with New.
type Client struct {
	resource, scope      string
	endpoint, id, secret string
	client               *http.Client
	now                  func() time.Time
	flight               singleflight.Group
	mu                   sync.Mutex
	token                string
	refresh              time.Time
}

// New uses the full Logto token endpoint and the credentials of a machine application.
func New(endpoint, clientID, clientSecret, resource, scope string) *Client {
	return &Client{endpoint: endpoint, id: clientID, secret: clientSecret, resource: resource, scope: scope,
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, now: time.Now}
}

func (m *Client) cached() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.now().Before(m.refresh) {
		return m.token
	}
	return ""
}

// Token lets each waiter cancel independently of the shared Logto request.
func (m *Client) Token(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if token := m.cached(); token != "" {
		return token, nil
	}
	result := m.flight.DoChan(m.scope, func() (any, error) {
		if token := m.cached(); token != "" {
			return token, nil
		}
		fetch, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return m.fetch(fetch)
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return "", r.Err
		}
		return r.Val.(string), nil
	}
}

func (m *Client) fetch(ctx context.Context) (string, error) {
	failed := errors.New("Logto client credentials grant failed")
	form := url.Values{"grant_type": {"client_credentials"}, "resource": {m.resource}, "scope": {m.scope}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", failed
	}
	req.SetBasicAuth(m.id, m.secret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	start := m.now()
	res, err := m.client.Do(req)
	if err != nil {
		return "", failed
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", failed
	}
	var grant struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
		TokenType   string `json:"token_type"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&grant) != nil || grant.AccessToken == "" || !strings.EqualFold(grant.TokenType, "Bearer") || grant.ExpiresIn <= 0 || grant.ExpiresIn > int64((1<<63-1)/time.Second) {
		return "", failed
	}
	expires := start.Add(time.Duration(grant.ExpiresIn) * time.Second)
	if !expires.After(m.now()) {
		return "", failed
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.token = grant.AccessToken
	m.refresh = expires.Add(-time.Minute)
	return m.token, nil
}
