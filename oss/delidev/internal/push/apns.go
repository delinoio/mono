// SPDX-License-Identifier: Apache-2.0

package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// The servers of APNs.
const (
	APNsProduction = "https://api.push.apple.com"
	APNsSandbox    = "https://api.sandbox.push.apple.com"
)

const (
	// APNs accepts a provider token for 60 minutes and rejects a new one within
	// 20 minutes.
	apnsTokenAge    = 45 * time.Minute
	apnsTokenMinAge = 20 * time.Minute
	apnsRetry       = 5 * time.Second
	// Apple asks for long connections and a PING after an hour without traffic.
	apnsPing        = time.Hour
	apnsPingTimeout = 15 * time.Second
)

// APNsConfig configures an APNs sender with a token signing key.
type APNsConfig struct {
	// Key is the text of the .p8 file.
	Key    []byte
	KeyID  string
	TeamID string
	// Topic is the bundle ID of the app.
	Topic string
	// URL is APNsProduction or APNsSandbox, or a fixture in a test.
	URL string
	Now func() time.Time
	// Transport replaces the connection in a test.
	Transport http.RoundTripper
}

// APNs sends to iOS devices.
// https://developer.apple.com/documentation/usernotifications/sending-notification-requests-to-apns
type APNs struct {
	cfg    APNsConfig
	signer jose.Signer
	client *http.Client

	mu       sync.Mutex
	token    string
	issuedAt time.Time
}

// NewAPNs checks the configuration. Its errors contain no part of the key.
func NewAPNs(cfg APNsConfig) (*APNs, error) {
	if cfg.KeyID == "" || cfg.TeamID == "" || cfg.Topic == "" {
		return nil, errors.New("the APNs key ID, team ID and topic are required")
	}
	block, _ := pem.Decode(cfg.Key)
	if block == nil {
		return nil, errors.New("the APNs key is not in the PEM format")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("the APNs key is not a PKCS #8 key")
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("the APNs key is not an ECDSA P-256 key")
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: key, KeyID: cfg.KeyID}}, nil)
	if err != nil {
		return nil, errors.New("the APNs key cannot sign")
	}
	transport := cfg.Transport
	if transport == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.Protocols = new(http.Protocols)
		t.Protocols.SetHTTP2(true)
		t.IdleConnTimeout = 0
		t.HTTP2 = &http.HTTP2Config{SendPingTimeout: apnsPing, PingTimeout: apnsPingTimeout}
		transport = t
	}
	return &APNs{cfg: cfg, signer: signer, client: &http.Client{Transport: transport, Timeout: sendTimeout, CheckRedirect: noRedirect}}, nil
}

// noRedirect keeps the credentials away from another address.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// providerToken returns the current authentication token. It makes a new one when
// the current one is older than maxAge.
func (a *APNs) providerToken(maxAge time.Duration) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.cfg.Now()
	if a.token != "" && now.Sub(a.issuedAt) < maxAge {
		return a.token, nil
	}
	claims, err := json.Marshal(map[string]any{"iss": a.cfg.TeamID, "iat": now.Unix()})
	if err != nil {
		return "", err
	}
	signed, err := a.signer.Sign(claims)
	if err != nil {
		return "", err
	}
	token, err := signed.CompactSerialize()
	if err != nil {
		return "", err
	}
	a.token, a.issuedAt = token, now
	return token, nil
}

type apnsAlert struct {
	Title string `json:"title"`
}

type apnsAPS struct {
	Alert            *apnsAlert `json:"alert,omitempty"`
	Sound            string     `json:"sound,omitempty"`
	ThreadID         string     `json:"thread-id,omitempty"`
	ContentAvailable int        `json:"content-available,omitempty"`
}

type apnsPayload struct {
	APS  apnsAPS           `json:"aps"`
	Data map[string]string `json:"delidev"`
}

// Send makes one attempt.
func (a *APNs) Send(ctx context.Context, token string, m Message) error {
	payload := apnsPayload{Data: m.Data}
	pushType, priority := "background", "5"
	if m.Title != "" {
		pushType, priority = "alert", "10"
		payload.APS = apnsAPS{Alert: &apnsAlert{Title: m.Title}, Sound: "default", ThreadID: m.Thread}
	} else {
		payload.APS.ContentAvailable = 1
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return &Error{Class: ClassRejected, Reason: "encoding"}
	}
	auth, err := a.providerToken(apnsTokenAge)
	if err != nil {
		return &Error{Class: ClassRejected, Reason: "signing"}
	}
	// The relay accepts only hexadecimal tokens, so the token cannot change the
	// path.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.URL+"/3/device/"+token, bytes.NewReader(body))
	if err != nil {
		return &Error{Class: ClassRejected, Reason: "request"}
	}
	req.Header.Set("Authorization", "bearer "+auth)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Apns-Topic", a.cfg.Topic)
	req.Header.Set("Apns-Push-Type", pushType)
	req.Header.Set("Apns-Priority", priority)
	req.Header.Set("Apns-Expiration", strconv.FormatInt(m.Expires.Unix(), 10))
	if m.Collapse != "" {
		req.Header.Set("Apns-Collapse-Id", m.Collapse)
	}
	res, err := a.client.Do(req)
	if err != nil {
		return transportError(err, apnsRetry)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusOK {
		return nil
	}
	return a.failure(res)
}

// failure follows
// https://developer.apple.com/documentation/usernotifications/handling-notification-responses-from-apns
func (a *APNs) failure(res *http.Response) *Error {
	var body struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(readBody(res), &body)
	e := &Error{Class: ClassRejected, Status: res.StatusCode, Reason: code(body.Reason)}
	switch {
	case res.StatusCode == http.StatusGone:
		e.Class = ClassInvalidToken
	case res.StatusCode == http.StatusTooManyRequests:
		e.Class, e.After = ClassTemporary, apnsRetry
	case body.Reason == "ExpiredProviderToken":
		// The next attempt uses a new token, unless APNs would reject one as too
		// frequent.
		if _, err := a.providerToken(apnsTokenMinAge); err == nil {
			e.Class, e.After = ClassTemporary, apnsRetry
		}
	}
	// Apple allows another attempt after a 5XX response only after 15 minutes.
	// The relay drops an event earlier, so such a response is final.
	return e
}
