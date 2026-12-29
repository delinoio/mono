// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
)

const attemptEmail = "owner@example.test"

type attemptTestStore struct {
	installationStore
	mu                    sync.Mutex
	value                 state
	reads, writes         atomic.Int32
	viewed                chan struct{}
	failReads, failWrites bool
}

func (s *attemptTestStore) View(ctx context.Context, f func(*state) error) error {
	s.reads.Add(1)
	if s.viewed != nil {
		defer func() { s.viewed <- struct{}{} }()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failReads {
		return errors.New("test state read failure")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return f(&s.value)
}

func (s *attemptTestStore) Update(ctx context.Context, f func(*state) error) error {
	s.writes.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failWrites {
		return errors.New("test state write failure")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := json.Marshal(s.value)
	if err != nil {
		return err
	}
	var next state
	if err := json.Unmarshal(raw, &next); err != nil {
		return err
	}
	if err := f(&next); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.value = next
	return nil
}

func attemptInstallation(t *testing.T) (*gateway, *attemptTestStore, identity.Session, *time.Time) {
	t.Helper()
	now := time.Now()
	db := &attemptTestStore{}
	owner, err := db.value.Identity.Bootstrap(attemptEmail, fixturePassword, now)
	if err != nil {
		t.Fatal(err)
	}
	g := &gateway{db: db, key: make([]byte, 32)}
	g.passwordAttempts.now = func() time.Time { return now }
	return g, db, owner, &now
}

func attemptRequest(ctx context.Context, g *gateway, peer, action, token string, input map[string]string, forwarded []string, chunked bool) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(input)
	body, _ := json.Marshal(map[string]string{"action": action, "inputJson": string(raw)})
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, gatewayv1connect.ManagementServiceExecuteProcedure, strings.NewReader(string(body)))
	req.RemoteAddr = peer
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, value := range forwarded {
		req.Header.Add("X-Forwarded-For", value)
	}
	if chunked {
		req.ContentLength = -1
	}
	res := httptest.NewRecorder()
	_, handler := g.managementHandler()
	handler.ServeHTTP(res, req)
	return res
}

func checkAttemptStatus(t *testing.T, res *httptest.ResponseRecorder, want int) {
	t.Helper()
	if res.Code != want {
		t.Fatalf("HTTP status %d, want %d. Body %s", res.Code, want, res.Body)
	}
}

func checkAttemptRefusal(t *testing.T, res *httptest.ResponseRecorder, seconds string) {
	t.Helper()
	checkAttemptStatus(t, res, http.StatusTooManyRequests)
	var body struct {
		Code    string
		Details []struct {
			Debug struct {
				Code      string
				Retryable bool
			}
		}
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil ||
		body.Code != "resource_exhausted" || len(body.Details) != 1 || body.Details[0].Debug.Code != "rate_limited" || !body.Details[0].Debug.Retryable {
		t.Fatal("missing retryable failure", res.Body, err)
	}
	if got := res.Header().Get("Retry-After"); got != seconds {
		t.Fatalf("Retry-After = %q, want %q", got, seconds)
	}
}

func TestPasswordAttemptsLimitAccountAndExpire(t *testing.T) {
	t.Parallel()
	g, db, owner, now := attemptInstallation(t)
	var runs int
	g.passwordKDF.run = func(work func()) { runs++ }
	login := func(peer, email, password string, chunked bool) *httptest.ResponseRecorder {
		return attemptRequest(t.Context(), g, peer, "login", owner.Token, map[string]string{"Email": email, "Password": password}, nil, chunked)
	}
	for i := range 10 {
		checkAttemptStatus(t, login(fmt.Sprintf("192.0.2.%d:1", i+1), " OWNER@EXAMPLE.TEST ", "test wrong password", false), http.StatusUnauthorized)
	}
	// A refusal must precede even the size middleware's state lookup for an
	// authenticated request with a small body and no declared length.
	reads, writes := db.reads.Load(), db.writes.Load()
	checkAttemptRefusal(t, login("192.0.2.30:1", attemptEmail, fixturePassword, true), "900")
	*now = now.Add(time.Second)
	checkAttemptRefusal(t, login("192.0.2.31:1", attemptEmail, fixturePassword, false), "899")
	if db.reads.Load() != reads || db.writes.Load() != writes || runs != 10 || len(db.value.Audit) != 10 {
		t.Fatal("refused login reached state or key derivation")
	}
	checkAttemptStatus(t, login("192.0.2.30:1", "unrelated@example.test", "test wrong password", false), http.StatusUnauthorized)
	*now = now.Add(14*time.Minute + 59*time.Second)
	g.passwordKDF.run = nil
	for range 20 {
		checkAttemptStatus(t, login("192.0.2.30:1", attemptEmail, fixturePassword, false), http.StatusOK)
	}
}

func TestPasswordAttemptsLimitAddressAndRespectProxySetting(t *testing.T) {
	t.Parallel()
	for _, trusted := range []bool{false, true} {
		t.Run(fmt.Sprint(trusted), func(t *testing.T) {
			g, _, _, _ := attemptInstallation(t)
			g.trustedProxy = trusted
			g.passwordKDF.run = func(func()) {}
			peer := "192.0.2.1:1234"
			for i := range 10 {
				forwarded := []string{fmt.Sprintf("192.0.2.%d", i+2), "invalid, 198.51.100.10"}
				in := map[string]string{"Email": fmt.Sprintf("unknown%d@example.test", i), "Password": "test wrong password"}
				checkAttemptStatus(t, attemptRequest(t.Context(), g, peer, "login", "", in, forwarded, false), http.StatusUnauthorized)
			}
			g.passwordKDF.run = nil
			in := map[string]string{"Email": attemptEmail, "Password": fixturePassword}
			checkAttemptRefusal(t, attemptRequest(t.Context(), g, peer, "login", "", in, []string{"198.51.100.10"}, false), "900")
			otherPeer := peer
			if !trusted {
				otherPeer = "192.0.2.2:1"
			}
			checkAttemptStatus(t, attemptRequest(t.Context(), g, otherPeer, "login", "", in, []string{"198.51.100.11"}, false), http.StatusOK)
		})
	}
}

func TestPasswordAttemptsLimitConcurrentDerivationsAndPreserveBackupCapacity(t *testing.T) {
	t.Parallel()
	g, db, owner, _ := attemptInstallation(t)
	started, release := make(chan struct{}, 50), make(chan struct{})
	g.passwordKDF.once.Do(func() { g.passwordKDF.slots = make(chan struct{}, 1) })
	var closeOnce sync.Once
	unblock := func() { closeOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	g.passwordKDF.run = func(func()) {
		started <- struct{}{}
		<-release
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	results := make(chan *httptest.ResponseRecorder, 50)
	for range 50 {
		go func() {
			in := map[string]string{"Email": attemptEmail, "Password": "test wrong password"}
			results <- attemptRequest(ctx, g, "127.0.0.1:1", "login", "", in, nil, false)
		}()
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("no login started")
	}
	for range 40 {
		select {
		case res := <-results:
			checkAttemptRefusal(t, res, "1")
		case <-ctx.Done():
			t.Fatal("excess attempts waited for derivation")
		}
	}
	if reads := db.reads.Load(); reads > 10 {
		t.Fatal("too many state reads", reads)
	}

	backupCtx, stopBackup := context.WithTimeout(ctx, 5*time.Second)
	defer stopBackup()
	if _, err := executeAction(backupCtx, g, owner.Token, owner.Workspace, "backup.create", map[string]string{"Password": "an archive password"}); err != nil {
		t.Fatal("authorized backup waited for password capacity", err)
	}

	unblock()
	for range 10 {
		select {
		case res := <-results:
			checkAttemptStatus(t, res, http.StatusUnauthorized)
		case <-ctx.Done():
			t.Fatal("admitted attempt did not finish")
		}
	}
	if len(started) != 9 {
		t.Fatal("expected ten total derivations", 1+len(started))
	}
}

func TestPasswordAttemptsCountTicketFailuresAcrossActions(t *testing.T) {
	t.Parallel()
	g, db, _, _ := attemptInstallation(t)
	g.passwordKDF.run = func(func()) { t.Error("invalid ticket triggered key derivation") }
	in := map[string]string{"Token": "invalid ticket", "Password": fixturePassword}
	for i := range 10 {
		action := "accept"
		if i%2 == 0 {
			action = "reset"
		}
		checkAttemptStatus(t, attemptRequest(t.Context(), g, fmt.Sprintf("192.0.2.%d:1", i+1), action, "", in, nil, false), http.StatusUnauthorized)
	}
	reads := db.reads.Load()
	checkAttemptRefusal(t, attemptRequest(t.Context(), g, "192.0.2.25:1", "reset", "", in, nil, false), "900")
	if db.reads.Load() != reads {
		t.Fatal("refused ticket reached state")
	}
}

func TestPasswordAttemptsReleaseFailuresBeforeDerivationAndOnLiveStoreErrors(t *testing.T) {
	t.Parallel()
	g, db, _, _ := attemptInstallation(t)
	in := map[string]string{"Email": attemptEmail, "Password": fixturePassword}
	login := func(ctx context.Context) *httptest.ResponseRecorder {
		return attemptRequest(ctx, g, "192.0.2.1:1", "login", "", in, nil, false)
	}
	db.failReads = true
	for range 10 {
		checkAttemptStatus(t, login(t.Context()), http.StatusServiceUnavailable)
	}
	db.failReads = false
	db.failWrites = true
	g.passwordKDF.run = func(func()) {}
	for range 10 {
		checkAttemptStatus(t, login(t.Context()), http.StatusServiceUnavailable)
	}
	db.failWrites = false

	if err := g.passwordKDF.do(t.Context(), func() {}); err != nil {
		t.Fatal(err)
	}
	for range cap(g.passwordKDF.slots) {
		g.passwordKDF.slots <- struct{}{}
	}
	db.viewed = make(chan struct{})
	for range 10 {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- login(ctx) }()
		<-db.viewed
		cancel()
		if res := <-done; !strings.Contains(res.Body.String(), `"code":"canceled"`) {
			t.Fatal("queued attempt did not end with cancellation", res.Code, res.Body)
		}
	}
	db.viewed = nil
	<-g.passwordKDF.slots

	g.passwordKDF.run = nil
	checkAttemptStatus(t, login(t.Context()), http.StatusOK)
}

func TestPasswordAttemptsCountCancellationAfterDerivationStarts(t *testing.T) {
	t.Parallel()
	g, _, _, _ := attemptInstallation(t)
	in := map[string]string{"Email": attemptEmail, "Password": fixturePassword}
	for range 10 {
		ctx, cancel := context.WithCancel(t.Context())
		g.passwordKDF.run = func(func()) { cancel() }
		checkAttemptStatus(t, attemptRequest(ctx, g, "192.0.2.1:1", "login", "", in, nil, false), http.StatusServiceUnavailable)
		cancel()
	}
	checkAttemptRefusal(t, attemptRequest(t.Context(), g, "192.0.2.1:1", "login", "", in, nil, false), "900")
}

func TestPasswordAttemptBucketsExpireBeforeEvictingTheLeastRecent(t *testing.T) {
	t.Parallel()
	now := time.Now()
	a := passwordAttempts{now: func() time.Time { return now }}
	key := func(number int) []attemptKey {
		digest := sha256.Sum256(fmt.Appendf(nil, "email %d", number))
		return []attemptKey{{&a.emails, digest}}
	}
	finish := func(number int, failed bool) {
		t.Helper()
		done, retry, _ := a.reserve(key(number))
		if done == nil {
			t.Fatal("unexpected refusal", number, retry)
		}
		done(failed)
	}

	finish(0, true)
	now = now.Add(time.Minute)
	for i := 1; i < passwordAttemptKeys; i++ {
		finish(i, true)
	}
	// This use makes the already old entry the most recently used.
	finish(0, false)
	now = now.Add(14 * time.Minute)
	finish(passwordAttemptKeys, true)
	buckets := a.emails.entries
	if len(buckets) != passwordAttemptKeys || buckets[key(0)[0].digest] != nil || buckets[key(1)[0].digest] == nil {
		t.Fatal("failed to remove the expired entry before evicting an idle entry")
	}

	live, _, _ := a.reserve(key(1))
	if live == nil {
		t.Fatal("could not reserve the least recently used key")
	}
	finish(passwordAttemptKeys+1, true)
	if len(buckets) != passwordAttemptKeys || buckets[key(1)[0].digest] == nil || buckets[key(2)[0].digest] != nil {
		t.Fatal("did not skip the in-flight entry when evicting the least recently used idle entry")
	}
	live(false)
}

func TestPasswordClientAddress(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		peer      string
		forwarded []string
		trusted   bool
		want      string
	}{
		{peer: "127.0.0.1:80"},
		{peer: "[::ffff:127.0.0.1]:80"},
		{peer: "[::1]:80"},
		{peer: "[::ffff:192.0.2.1]:80", forwarded: []string{"198.51.100.10"}, want: "192.0.2.1"},
		{peer: "192.0.2.2:80", trusted: true},
		{peer: "192.0.2.3:80", forwarded: []string{"198.51.100.10", "198.51.100.11, unknown"}, trusted: true},
		{peer: "127.0.0.1:80", forwarded: []string{"198.51.100.10", "unknown, 2001:db8::1 "}, trusted: true, want: "2001:db8::1"},
	} {
		h := http.Header{}
		for _, value := range test.forwarded {
			h.Add("X-Forwarded-For", value)
		}
		got := passwordClientAddress(test.peer, h, test.trusted)
		if got.IsValid() != (test.want != "") || got.IsValid() && got.String() != test.want {
			t.Errorf("peer %s, forwarded %q, trusted %t: got %v, want %q", test.peer, test.forwarded, test.trusted, got, test.want)
		}
	}
}

func TestConfigureTrustedProxy(t *testing.T) {
	for _, value := range []string{"true", "false", "", "1", "TRUE"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("TRUSTED_PROXY", value)
			var g gateway
			err := g.configureServer(t.Context())
			if value != "true" && value != "false" {
				if err == nil || err.Error() != "TRUSTED_PROXY must be true or false" {
					t.Fatal("invalid setting accepted", err)
				}
			} else if err != nil || g.trustedProxy != (value == "true") {
				t.Fatal("valid setting rejected", err)
			}
		})
	}
}
