// SPDX-License-Identifier: Apache-2.0

package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/delidev/internal/pushfixture"
	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

var (
	now     = time.Unix(1_800_000_000, 0)
	visible = Message{Collapse: "event-1", Title: "It broke", Thread: "connection-1", Data: map[string]string{"kind": "event"}, Expires: now.Add(time.Hour)}
	silent  = Message{Collapse: "check", Data: map[string]string{"kind": "check"}, Expires: now.Add(time.Hour)}
)

func clock() time.Time { return now }

func wantJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	var a, b any
	if json.Unmarshal(got, &a) != nil || json.Unmarshal([]byte(want), &b) != nil {
		t.Fatalf("invalid JSON: %s", got)
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	if string(x) != string(y) {
		t.Errorf("got  %s\nwant %s", x, y)
	}
}

func wantError(t *testing.T, err error, class Class, reason string) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Class != class || e.Reason != reason {
		t.Fatalf("got %v, want %s with %s", err, class, reason)
	}
	return e
}

func newAPNs(t *testing.T, s *pushfixture.Server, now func() time.Time) *APNs {
	t.Helper()
	a, err := NewAPNs(APNsConfig{Key: s.Key, KeyID: pushfixture.KeyID, TeamID: pushfixture.TeamID, Topic: pushfixture.Topic, URL: s.URL, Now: now, Transport: s.Transport})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func newFCM(t *testing.T, s *pushfixture.Server) *FCM {
	t.Helper()
	f, err := NewFCM(FCMConfig{ServiceAccount: s.Key, URL: s.URL, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestAPNsMessages(t *testing.T) {
	t.Parallel()
	s := pushfixture.NewAPNs(t)
	a := newAPNs(t, s, clock)
	header := func(r pushfixture.Request, want map[string]string) {
		t.Helper()
		for name, value := range want {
			if got := r.Header.Get(name); got != value {
				t.Errorf("%s = %q, want %q", name, got, value)
			}
		}
	}
	if err := a.Send(t.Context(), "aabb", visible); err != nil {
		t.Fatal(err)
	}
	r := <-s.Requests
	if r.Token != "aabb" {
		t.Errorf("got token %q", r.Token)
	}
	header(r, map[string]string{"apns-topic": pushfixture.Topic, "apns-push-type": "alert", "apns-priority": "10", "apns-expiration": "1800003600", "apns-collapse-id": "event-1"})
	wantJSON(t, r.Body, `{"aps":{"alert":{"title":"It broke"},"sound":"default","thread-id":"connection-1"},"delidev":{"kind":"event"}}`)

	if err := a.Send(t.Context(), "aabb", silent); err != nil {
		t.Fatal(err)
	}
	r = <-s.Requests
	header(r, map[string]string{"apns-push-type": "background", "apns-priority": "5", "apns-collapse-id": "check"})
	wantJSON(t, r.Body, `{"aps":{"content-available":1},"delidev":{"kind":"check"}}`)
}

func TestAPNsFailures(t *testing.T) {
	t.Parallel()
	s := pushfixture.NewAPNs(t)
	a := newAPNs(t, s, clock)
	for _, test := range []struct {
		status int
		body   string
		class  Class
		reason string
	}{
		{410, `{"reason":"Unregistered","timestamp":1}`, ClassInvalidToken, "Unregistered"},
		{410, `{"reason":"ExpiredToken"}`, ClassInvalidToken, "ExpiredToken"},
		{400, `{"reason":"BadDeviceToken"}`, ClassRejected, "BadDeviceToken"},
		{403, `{"reason":"InvalidProviderToken"}`, ClassRejected, "InvalidProviderToken"},
		{429, `{"reason":"TooManyRequests"}`, ClassTemporary, "TooManyRequests"},
		{500, `{"reason":"InternalServerError"}`, ClassRejected, "InternalServerError"},
		{503, `{"reason":"ServiceUnavailable"}`, ClassRejected, "ServiceUnavailable"},
		{400, `{"reason":"the token aabb"}`, ClassRejected, "unknown"},
		{502, `<html>`, ClassRejected, "unknown"},
	} {
		s.Respond(pushfixture.Response{Status: test.status, Body: test.body})
		e := wantError(t, a.Send(t.Context(), "aabb", visible), test.class, test.reason)
		if e.Status != test.status {
			t.Errorf("got status %d, want %d", e.Status, test.status)
		}
	}
}

func TestAPNsProviderToken(t *testing.T) {
	t.Parallel()
	s := pushfixture.NewAPNs(t)
	at := now
	a := newAPNs(t, s, func() time.Time { return at })
	issued := func() int64 {
		t.Helper()
		if err := a.Send(t.Context(), "aabb", silent); err != nil {
			t.Fatal(err)
		}
		return (<-s.Requests).IssuedAt
	}
	if got := issued(); got != now.Unix() {
		t.Errorf("got %d", got)
	}
	at = now.Add(44 * time.Minute)
	if got := issued(); got != now.Unix() {
		t.Error("the sender must use a token for more than 20 minutes")
	}
	at = now.Add(46 * time.Minute)
	if got := issued(); got != at.Unix() {
		t.Error("the sender must make a new token before 60 minutes")
	}
	// The clocks can differ, so APNs can reject a token earlier.
	at = at.Add(21 * time.Minute)
	s.Respond(pushfixture.Response{Status: 403, Body: `{"reason":"ExpiredProviderToken"}`})
	wantError(t, a.Send(t.Context(), "aabb", silent), ClassTemporary, "ExpiredProviderToken")
	<-s.Requests
	if got := issued(); got != at.Unix() {
		t.Error("the next attempt must use a new token")
	}
}

func TestAPNsErrorsHideTheToken(t *testing.T) {
	t.Parallel()
	s := pushfixture.NewAPNs(t)
	a := newAPNs(t, s, clock)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := a.Send(ctx, "aabbccdd", visible)
	wantError(t, err, ClassTemporary, "transport")
	if strings.Contains(err.Error(), "aabbccdd") {
		t.Errorf("the error contains the token: %v", err)
	}
}

func TestAPNsConfig(t *testing.T) {
	t.Parallel()
	encode := func(curve elliptic.Curve) []byte {
		key, err := ecdsa.GenerateKey(curve, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	}
	valid := APNsConfig{Key: encode(elliptic.P256()), KeyID: "k", TeamID: "t", Topic: "x", URL: APNsProduction, Now: clock}
	if _, err := NewAPNs(valid); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*APNsConfig){
		"no key ID": func(c *APNsConfig) { c.KeyID = "" }, "no team": func(c *APNsConfig) { c.TeamID = "" }, "no topic": func(c *APNsConfig) { c.Topic = "" },
		"no PEM": func(c *APNsConfig) { c.Key = []byte("hunter2") }, "other curve": func(c *APNsConfig) { c.Key = encode(elliptic.P384()) },
	} {
		c := valid
		change(&c)
		if _, err := NewAPNs(c); err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestFCMMessages(t *testing.T) {
	t.Parallel()
	s := pushfixture.NewFCM(t)
	f := newFCM(t, s)
	if err := f.Send(t.Context(), "token-1", visible); err != nil {
		t.Fatal(err)
	}
	r := <-s.Requests
	wantJSON(t, r.Body, `{"message":{"token":"token-1","data":{"kind":"event"},"android":{"priority":"HIGH","ttl":"3600s"}}}`)
	if err := f.Send(t.Context(), "token-1", silent); err != nil {
		t.Fatal(err)
	}
	r = <-s.Requests
	wantJSON(t, r.Body, `{"message":{"token":"token-1","data":{"kind":"check"},"android":{"collapse_key":"check","priority":"NORMAL","ttl":"3600s"}}}`)
	if s.Logins() != 1 {
		t.Errorf("got %d logins, want 1 for both messages", s.Logins())
	}
}

func fcmError(status int, name, code string) pushfixture.Response {
	return pushfixture.Response{Status: status, Body: `{"error":{"code":1,"message":"about token-1","status":"` + name + `","details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"` + code + `"}]}}`}
}

func TestFCMFailures(t *testing.T) {
	t.Parallel()
	s := pushfixture.NewFCM(t)
	f := newFCM(t, s)
	retry := func(r pushfixture.Response, after string) pushfixture.Response {
		r.Header = map[string]string{"Retry-After": after}
		return r
	}
	for _, test := range []struct {
		response pushfixture.Response
		class    Class
		reason   string
		after    time.Duration
	}{
		{fcmError(404, "NOT_FOUND", "UNREGISTERED"), ClassInvalidToken, "UNREGISTERED", 0},
		{pushfixture.Response{Status: 404, Body: `{"error":{"status":"NOT_FOUND"}}`}, ClassRejected, "NOT_FOUND", 0},
		{fcmError(400, "INVALID_ARGUMENT", "INVALID_ARGUMENT"), ClassRejected, "INVALID_ARGUMENT", 0},
		{fcmError(403, "PERMISSION_DENIED", "SENDER_ID_MISMATCH"), ClassRejected, "SENDER_ID_MISMATCH", 0},
		{fcmError(429, "RESOURCE_EXHAUSTED", "QUOTA_EXCEEDED"), ClassTemporary, "QUOTA_EXCEEDED", time.Minute},
		{retry(fcmError(429, "RESOURCE_EXHAUSTED", "QUOTA_EXCEEDED"), "30"), ClassTemporary, "QUOTA_EXCEEDED", 30 * time.Second},
		{retry(fcmError(429, "RESOURCE_EXHAUSTED", "QUOTA_EXCEEDED"), "0"), ClassTemporary, "QUOTA_EXCEEDED", 10 * time.Second},
		{fcmError(503, "UNAVAILABLE", "UNAVAILABLE"), ClassTemporary, "UNAVAILABLE", 10 * time.Second},
		{retry(fcmError(503, "UNAVAILABLE", "UNAVAILABLE"), "1"), ClassTemporary, "UNAVAILABLE", 10 * time.Second},
		{retry(fcmError(503, "UNAVAILABLE", "UNAVAILABLE"), now.Add(time.Minute).UTC().Format(http.TimeFormat)), ClassTemporary, "UNAVAILABLE", time.Minute},
		{fcmError(500, "INTERNAL", "INTERNAL"), ClassTemporary, "INTERNAL", 10 * time.Second},
	} {
		s.Respond(test.response)
		err := f.Send(t.Context(), "token-1", visible)
		e := wantError(t, err, test.class, test.reason)
		if e.After != test.after {
			t.Errorf("%s: got delay %v, want %v", test.reason, e.After, test.after)
		}
		if strings.Contains(err.Error(), "token-1") {
			t.Errorf("the error contains the token: %v", err)
		}
	}
}

func TestFCMAttemptsShareTheAccessTokenRequest(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	answer := make(chan struct{})
	transport := roundTrip(func(r *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(r.URL.Path, "/token") {
			t.Error("a message was sent without an access token")
		}
		requests.Add(1)
		<-answer
		return nil, errors.New("closed")
	})
	s := pushfixture.NewFCM(t)
	f, err := NewFCM(FCMConfig{ServiceAccount: s.Key, URL: s.URL, Now: clock, Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	results := make(chan error, workers)
	for range workers {
		go func() { results <- f.Send(ctx, "token-1", visible) }()
	}
	for range workers {
		select {
		case err := <-results:
			wantError(t, err, ClassTemporary, "timeout")
		case <-time.After(10 * time.Second):
			t.Fatal("an attempt waits longer than its context")
		}
	}
	close(answer)
	if n := requests.Load(); n != 1 {
		t.Errorf("got %d token requests, want 1", n)
	}
}

func TestFCMConfig(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", "hunter2", "{}", `{"type":"authorized_user","project_id":"p","private_key":"hunter2","client_email":"e"}`} {
		if _, err := NewFCM(FCMConfig{ServiceAccount: []byte(text), Now: clock}); err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q: got %v", text, err)
		}
	}
	// A key that Google does not know is a permanent failure.
	s, other := pushfixture.NewFCM(t), pushfixture.NewFCM(t)
	var account map[string]string
	if err := json.Unmarshal(other.Key, &account); err != nil {
		t.Fatal(err)
	}
	account["token_uri"] = s.URL + "/token"
	key, _ := json.Marshal(account)
	f, err := NewFCM(FCMConfig{ServiceAccount: key, URL: s.URL, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, f.Send(t.Context(), "token-1", visible), ClassRejected, "access_token")
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// scripted is a sender that returns the errors of a list.
type scripted struct{ errs chan error }

func (s scripted) Send(context.Context, string, Message) error { return <-s.errs }

func TestQueueRetriesForFiveMinutes(t *testing.T) {
	t.Parallel()
	at := now
	attempts := make(chan Attempt, 100)
	sender := scripted{errs: make(chan error, 100)}
	q := NewQueue(map[delidevv1.Platform]Sender{delidevv1.Platform_PLATFORM_IOS: sender}, func() time.Time { return at },
		func(_ context.Context, a Attempt) { attempts <- a })
	var waited time.Duration
	// The queue schedules a retry before it reports the current attempt. The
	// test starts the retry only after it receives that report: an immediate
	// start lets another worker report the next attempt first.
	retries := make(chan func(), 1)
	q.wait = func(d time.Duration, f func()) {
		// The next attempt starts at the later time.
		waited += d
		at = at.Add(d)
		retries <- f
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); q.Run(ctx) }()
	push := Push{Platform: delidevv1.Platform_PLATFORM_IOS, Token: "aa"}

	for range 20 {
		sender.errs <- &Error{Class: ClassTemporary, After: 10 * time.Second}
	}
	if !q.Add(push) {
		t.Fatal("the queue rejected a push")
	}
	n := 0
	for a := range attempts {
		if n++; a.Number != n {
			t.Fatalf("got attempt %d, want %d", a.Number, n)
		}
		if !a.Retry {
			break
		}
		(<-retries)()
	}
	// 10, 20, 40, 80 seconds with up to 20 percent more. The next delay of 160
	// seconds would end after five minutes.
	if n != 5 || waited < 150*time.Second || waited > RetryTime {
		t.Errorf("got %d attempts in %v", n, waited)
	}
	for len(sender.errs) > 0 {
		<-sender.errs
	}
	for _, err := range []error{nil, &Error{Class: ClassRejected}, &Error{Class: ClassInvalidToken}, &Error{Class: ClassTemporary, After: 6 * time.Minute}} {
		sender.errs <- err
		q.Add(push)
		if a := <-attempts; a.Retry {
			t.Errorf("%v: another attempt follows", err)
		}
	}
	cancel()
	<-done
	if q.pending != 0 {
		t.Errorf("got %d pending pushes, want none", q.pending)
	}
}

func TestQueueDropsALateRetry(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		age  time.Duration
		sent int
	}{{RetryTime, 1}, {RetryTime + time.Second, 0}} {
		sender := scripted{errs: make(chan error, 1)}
		sender.errs <- nil
		var got Attempt
		q := NewQueue(map[delidevv1.Platform]Sender{delidevv1.Platform_PLATFORM_IOS: sender}, clock, func(_ context.Context, a Attempt) { got = a })
		q.pending = 1
		q.attempt(t.Context(), job{push: Push{Platform: delidevv1.Platform_PLATFORM_IOS, Token: "aa"}, started: now.Add(-test.age), attempt: 2})
		if sent := 1 - len(sender.errs); sent != test.sent || (got.Err == nil) != (test.sent == 1) || got.Retry || q.pending != 0 {
			t.Errorf("age %v: sent %d, got %+v with %d pending", test.age, sent, got, q.pending)
		}
	}
}

func TestQueueIsBounded(t *testing.T) {
	t.Parallel()
	q := NewQueue(map[delidevv1.Platform]Sender{delidevv1.Platform_PLATFORM_IOS: scripted{}}, clock, nil)
	push := Push{Platform: delidevv1.Platform_PLATFORM_IOS, Token: "aa"}
	for range maxPushes {
		if !q.Add(push) {
			t.Fatal("the queue is full too early")
		}
	}
	if q.Add(push) || q.Add(Push{Platform: delidevv1.Platform_PLATFORM_ANDROID, Token: "a"}) {
		t.Error("the queue accepted a push that it cannot send")
	}
}
