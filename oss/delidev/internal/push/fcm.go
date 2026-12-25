// SPDX-License-Identifier: Apache-2.0

package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/jwt"
	"golang.org/x/sync/singleflight"
)

const (
	fcmURL      = "https://fcm.googleapis.com"
	fcmTokenURL = "https://oauth2.googleapis.com/token"
	fcmScope    = "https://www.googleapis.com/auth/firebase.messaging"

	// Firebase asks for at least 10 seconds before another attempt, and for at
	// least one minute after a 429 response without a Retry-After header:
	// https://firebase.google.com/docs/cloud-messaging/scale-fcm
	fcmRetry      = 10 * time.Second
	fcmQuotaRetry = time.Minute
)

// FCMConfig configures a Firebase Cloud Messaging sender.
type FCMConfig struct {
	// ServiceAccount is the text of the JSON key file of a service account.
	ServiceAccount []byte
	// URL replaces the FCM server in a test.
	URL string
	Now func() time.Time
	// Transport replaces the connection in a test.
	Transport http.RoundTripper
}

// FCM sends to Android devices with the HTTP v1 API.
// https://firebase.google.com/docs/reference/fcm/rest/v1/projects.messages/send
type FCM struct {
	url    string
	now    func() time.Time
	tokens oauth2.TokenSource
	// refresh joins the callers that need an access token at the same time.
	refresh singleflight.Group
	client  *http.Client
}

// NewFCM checks the configuration. Its errors contain no part of the key.
func NewFCM(cfg FCMConfig) (*FCM, error) {
	var account struct {
		Type         string `json:"type"`
		ProjectID    string `json:"project_id"`
		PrivateKeyID string `json:"private_key_id"`
		PrivateKey   string `json:"private_key"`
		ClientEmail  string `json:"client_email"`
		TokenURI     string `json:"token_uri"`
	}
	if err := json.Unmarshal(cfg.ServiceAccount, &account); err != nil {
		return nil, errors.New("the FCM service account is not a JSON key file")
	}
	if account.Type != "service_account" || account.ProjectID == "" || account.PrivateKey == "" || account.ClientEmail == "" {
		return nil, errors.New("the FCM service account has no project ID, private key or client email")
	}
	if account.TokenURI == "" {
		account.TokenURI = fcmTokenURL
	}
	base := cfg.URL
	if base == "" {
		base = fcmURL
	}
	client := &http.Client{Transport: cfg.Transport, Timeout: sendTimeout, CheckRedirect: noRedirect}
	auth := &jwt.Config{
		Email: account.ClientEmail, PrivateKey: []byte(account.PrivateKey), PrivateKeyID: account.PrivateKeyID,
		Scopes: []string{fcmScope}, TokenURL: account.TokenURI,
	}
	return &FCM{
		url: base + "/v1/projects/" + url.PathEscape(account.ProjectID) + "/messages:send", now: cfg.Now, client: client,
		// The token source keeps the access token until it is about to expire.
		tokens: auth.TokenSource(context.WithValue(context.Background(), oauth2.HTTPClient, client)),
	}, nil
}

type fcmRequest struct {
	Message fcmMessage `json:"message"`
}

type fcmMessage struct {
	Token   string            `json:"token"`
	Data    map[string]string `json:"data"`
	Android fcmAndroid        `json:"android"`
}

type fcmAndroid struct {
	CollapseKey string `json:"collapse_key,omitempty"`
	Priority    string `json:"priority"`
	TTL         string `json:"ttl"`
}

// Send makes one attempt.
func (f *FCM) Send(ctx context.Context, token string, m Message) error {
	ttl := max(0, m.Expires.Sub(f.now()))
	android := fcmAndroid{Priority: "NORMAL", TTL: strconv.FormatInt(int64(ttl/time.Second), 10) + "s"}
	if m.Title != "" {
		// The data contains the title, and the app shows the notification. FCM can
		// replace a waiting message that has a notification with a newer one, so an
		// offline device would lose events:
		// https://firebase.google.com/docs/cloud-messaging/customize-messages/collapsible-message-types
		android.Priority = "HIGH"
	} else {
		android.CollapseKey = m.Collapse
	}
	body, err := json.Marshal(fcmRequest{Message: fcmMessage{Token: token, Data: m.Data, Android: android}})
	if err != nil {
		return &Error{Class: ClassRejected, Reason: "encoding"}
	}
	access, err := f.accessToken(ctx)
	if ctx.Err() != nil {
		return transportError(ctx.Err(), fcmRetry)
	}
	if err != nil {
		return tokenError(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url, bytes.NewReader(body))
	if err != nil {
		return &Error{Class: ClassRejected, Reason: "request"}
	}
	access.SetAuthHeader(req)
	req.Header.Set("Content-Type", "application/json")
	res, err := f.client.Do(req)
	if err != nil {
		return transportError(err, fcmRetry)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusOK {
		return nil
	}
	return f.failure(res)
}

// accessToken returns the shared access token. All attempts wait for the same
// request, and none waits after its own time is over.
func (f *FCM) accessToken(ctx context.Context) (*oauth2.Token, error) {
	select {
	case r := <-f.refresh.DoChan("", func() (any, error) { return f.tokens.Token() }):
		token, _ := r.Val.(*oauth2.Token)
		return token, r.Err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// tokenError describes a failed request for an access token.
func tokenError(err error) *Error {
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) && retrieve.Response != nil && retrieve.Response.StatusCode < http.StatusInternalServerError {
		return &Error{Class: ClassRejected, Status: retrieve.Response.StatusCode, Reason: "access_token"}
	}
	return &Error{Class: ClassTemporary, Reason: "access_token", After: fcmRetry}
}

// failure follows https://firebase.google.com/docs/reference/fcm/rest/v1/ErrorCode
func (f *FCM) failure(res *http.Response) *Error {
	var body struct {
		Error struct {
			Status  string `json:"status"`
			Details []struct {
				ErrorCode string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(readBody(res), &body)
	reason := body.Error.Status
	for _, detail := range body.Error.Details {
		if detail.ErrorCode != "" {
			reason = detail.ErrorCode
		}
	}
	e := &Error{Class: ClassRejected, Status: res.StatusCode, Reason: code(reason)}
	switch {
	case reason == "UNREGISTERED":
		// A 404 response without this code can mean a wrong project.
		e.Class = ClassInvalidToken
	case res.StatusCode == http.StatusTooManyRequests:
		e.Class, e.After = ClassTemporary, max(fcmRetry, retryAfter(res.Header, f.now(), fcmQuotaRetry))
	case res.StatusCode >= http.StatusInternalServerError:
		e.Class, e.After = ClassTemporary, max(fcmRetry, retryAfter(res.Header, f.now(), fcmRetry))
	}
	return e
}

// retryAfter reads both forms of the Retry-After header.
func retryAfter(header http.Header, now time.Time, fallback time.Duration) time.Duration {
	text := header.Get("Retry-After")
	if seconds, err := strconv.ParseUint(text, 10, 31); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(text); err == nil {
		return max(0, at.Sub(now))
	}
	return fallback
}
