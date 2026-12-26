// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// OpenRouterService is the only catalog service with a sign-in flow. See
// https://openrouter.ai/docs/guides/overview/auth/oauth.
const OpenRouterService = "openrouter"

const (
	openRouterAuth = "https://openrouter.ai/auth"
	openRouterKeys = "https://openrouter.ai/api/v1/auth/keys"
	// openRouterSettings lists the keys of the person.
	openRouterSettings = "https://openrouter.ai/settings/keys"
)

// errKeyLost means that OpenRouter can have created a key that this process did
// not receive. The code is single-use, so nothing can read that key later.
var errKeyLost = errors.New("OpenRouter did not confirm a key, but it can have created one. Look for it at " + openRouterSettings + " and delete it, then start again")

// Expiration is a lifetime that OpenRouter offers for a new key.
type Expiration string

const (
	Expires1Hour    Expiration = "1-hour"
	Expires1Day     Expiration = "1-day"
	Expires7Days    Expiration = "7-days"
	Expires30Days   Expiration = "30-days"
	Expires90Days   Expiration = "90-days"
	Expires180Days  Expiration = "180-days"
	Expires1Year    Expiration = "1-year"
	NeverExpires    Expiration = "never"
	expirationUsage            = "use 1-hour, 1-day, 7-days, 30-days, 90-days, 180-days, 1-year or never as the expiration"
)

// EnumValues lists the accepted values.
func (Expiration) EnumValues() []string {
	return []string{string(Expires1Hour), string(Expires1Day), string(Expires7Days), string(Expires30Days), string(Expires90Days), string(Expires180Days), string(Expires1Year), string(NeverExpires)}
}

// KeyOptions prefill the OpenRouter page. The person can change them there.
type KeyOptions struct {
	Label      string
	LimitUSD   string
	Expiration Expiration
}

var limitPattern = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,2})?$`)

// Validate refuses a value that OpenRouter would silently ignore.
func (o KeyOptions) Validate() error {
	if o.LimitUSD != "" {
		if amount, err := strconv.ParseFloat(o.LimitUSD, 64); err != nil || !limitPattern.MatchString(o.LimitUSD) || amount <= 0 {
			return errors.New("use a positive credit limit in USD below 1000000 with at most two decimals")
		}
	}
	if o.Expiration != "" && !slices.Contains(o.Expiration.EnumValues(), string(o.Expiration)) {
		return errors.New(expirationUsage)
	}
	return nil
}

// Authorization is one OpenRouter PKCE request. The verifier stays in this
// process, so a code that somebody else sees is useless to them.
type Authorization struct {
	verifier string
	options  KeyOptions
	// auth, keys and client differ only in tests.
	auth, keys string
	client     *http.Client
}

func randomText(bytes int) string {
	raw := make([]byte, bytes)
	_, _ = rand.Read(raw) // It never returns an error.
	return base64.RawURLEncoding.EncodeToString(raw)
}

// NewAuthorization starts a PKCE request with a new verifier.
func NewAuthorization(options KeyOptions) (*Authorization, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	return &Authorization{verifier: randomText(32), options: options, auth: openRouterAuth, keys: openRouterKeys}, nil
}

// URL returns the page where the person approves the key. Without a callback,
// the page shows a code that the person enters in the command.
func (a *Authorization) URL(callback, state string) string {
	challenge := sha256.Sum256([]byte(a.verifier))
	query := url.Values{
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}
	for name, value := range map[string]string{"callback_url": callback, "state": state, "key_label": a.options.Label, "limit": a.options.LimitUSD, "expiration": string(a.options.Expiration)} {
		if value != "" {
			query.Set(name, value)
		}
	}
	return a.auth + "?" + query.Encode()
}

var codePattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,512}$`)

// Exchange trades the code for the key. Its errors contain no part of the code
// or of the answer.
func (a *Authorization) Exchange(ctx context.Context, code string) (Secret, error) {
	if !codePattern.MatchString(code) {
		return Secret{}, errors.New("this is not an OpenRouter authorization code")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]string{"code": code, "code_verifier": a.verifier, "code_challenge_method": "S256"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.keys, bytes.NewReader(body))
	if err != nil {
		return Secret{}, errors.New("could not reach OpenRouter")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "delino-gateway")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if a.client != nil {
		client.Transport = a.client.Transport
	}
	res, err := client.Do(req)
	if err != nil {
		var dial *net.OpError
		if errors.As(err, &dial) && dial.Op == "dial" {
			return Secret{}, errors.New("could not reach OpenRouter, so it created no key. Start again")
		}
		return Secret{}, errKeyLost
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxKey+1))
	switch {
	case res.StatusCode == http.StatusForbidden:
		return Secret{}, errors.New("OpenRouter refused the code. It is valid once and for 10 minutes, so start again")
	case res.StatusCode >= 400 && res.StatusCode < 500:
		return Secret{}, errors.New("OpenRouter did not create a key (HTTP " + strconv.Itoa(res.StatusCode) + "). Start again")
	case err != nil || res.StatusCode != http.StatusOK:
		return Secret{}, errKeyLost
	}
	var answer struct{ Key string }
	if json.Unmarshal(raw, &answer) != nil {
		return Secret{}, errKeyLost
	}
	key, err := NewSecret(answer.Key)
	if err != nil {
		return Secret{}, errKeyLost
	}
	return key, nil
}
