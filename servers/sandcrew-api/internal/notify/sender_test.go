// SPDX-License-Identifier: FSL-1.1-ALv2

package notify

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandcrew-api/internal/config"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func decrypt(t *testing.T, receiver *ecdh.PrivateKey, auth, body []byte) []byte {
	t.Helper()
	if len(body) < 103 || binary.BigEndian.Uint32(body[16:20]) != 4096 || body[20] != 65 {
		t.Fatal("invalid aes128gcm header")
	}
	sender, err := ecdh.P256().NewPublicKey(body[21:86])
	if err != nil {
		t.Fatal(err)
	}
	shared, err := receiver.ECDH(sender)
	if err != nil {
		t.Fatal(err)
	}
	ikm, _ := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(receiver.PublicKey().Bytes())+string(sender.Bytes()), 32)
	key, _ := hkdf.Key(sha256.New, ikm, body[:16], "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, body[:16], "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, body[86:], nil)
	if err != nil || len(plain) == 0 || plain[len(plain)-1] != 2 {
		t.Fatal("invalid push body")
	}
	return plain[:len(plain)-1]
}

func TestPush(t *testing.T) {
	t.Parallel()
	receiver, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	rand.Read(auth)
	keys := Keys{encoding.EncodeToString(receiver.PublicKey().Bytes()), encoding.EncodeToString(auth)}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	pub, _ := key.PublicKey.Bytes()
	v := &config.VAPID{PrivateKey: key, PublicKey: encoding.EncodeToString(pub), Subject: "mailto:ops@example.test"}
	type received struct {
		body   []byte
		header http.Header
	}
	ch := make(chan received, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		ch <- received{data, r.Header}
		w.WriteHeader(201)
	}))
	defer server.Close()
	s := Sender{vapid: v, client: server.Client()}
	if status, kind := s.post(t.Context(), server.URL+"/push", keys, []byte("message")); status != 201 || kind != "" {
		t.Fatal(status, kind)
	}
	got := <-ch
	if got.header.Get("TTL") != "86400" || got.header.Get("Content-Encoding") != "aes128gcm" || string(decrypt(t, receiver, auth, got.body)) != "message" {
		t.Fatal("invalid delivery")
	}
	header := got.header.Get("Authorization")
	token, public, ok := strings.Cut(strings.TrimPrefix(header, "vapid t="), ", k=")
	if !strings.HasPrefix(header, "vapid t=") || !ok || public != v.PublicKey {
		t.Fatal("invalid authorization")
	}
	signed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{jose.ES256})
	if err != nil {
		t.Fatal(err)
	}
	var claims jwt.Claims
	if err := signed.Claims(&key.PublicKey, &claims); err != nil || claims.Subject != v.Subject || !claims.Audience.Contains(server.URL) || claims.Expiry == nil || time.Until(claims.Expiry.Time()) > 24*time.Hour || time.Until(claims.Expiry.Time()) <= 0 {
		t.Fatal("invalid VAPID claims", err)
	}
	if _, err := encrypt(keys, make([]byte, 3994)); err == nil {
		t.Fatal("accepted oversized payload")
	}
	if err := New(nil, config.Config{}, nil).Send(t.Context(), "session", TurnEnded); err != nil {
		t.Fatal(err)
	}
}

func TestDelivery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.New(t)
	org, id := dbtest.Session(t, d)
	owner := "owner"
	ring, _ := secrets.ParseKeys("key:" + encoding.EncodeToString(make([]byte, 32)))
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	receiver, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	keys, _ := json.Marshal(Keys{encoding.EncodeToString(receiver.PublicKey().Bytes()), encoding.EncodeToString(auth)})
	var calls, status atomic.Int32
	bodies := make(chan []byte, 16)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies <- b
		n := calls.Add(1)
		if n <= 3 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()
	s := New(d, config.Config{VAPID: &config.VAPID{PrivateKey: key}, Keys: ring}, nil)
	s.client = srv.Client()
	delays := []time.Duration{}
	s.sleep = func(_ context.Context, d time.Duration) error { delays = append(delays, d); return nil }
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	register := func() {
		sub := dbtest.ID(t)
		sealed := ring.Seal(keys, secrets.Binding{OwnerUserID: owner, Kind: secrets.PushSubscription, EntityID: sub})
		exec("insert into push_subscriptions(push_subscription_id,user_id,endpoint,key_id,ciphertext) values ($1,$2,$3,$4,$5)", sub, owner, srv.URL+"/push", sealed.KeyID, sealed.Ciphertext)
	}
	register()
	exec("insert into session_viewers(instance_id,stream_id,session_id,user_id) values ('one',$1,$2,$3)", dbtest.ID(t), id, owner)
	send := func() {
		t.Helper()
		if err := s.Send(ctx, id, TurnEnded); err != nil {
			t.Fatal(err)
		}
	}
	send()
	if calls.Load() != 0 {
		t.Fatal("active viewer notified")
	}
	exec("update session_viewers set heartbeat_at=now()-interval '91 seconds'")
	status.Store(201)
	send()
	if calls.Load() != 4 || len(delays) != 3 || delays[2] != 4*time.Second {
		t.Fatal(calls.Load(), delays)
	}
	plain := decrypt(t, receiver, auth, <-bodies)
	var payload map[string]string
	if json.Unmarshal(plain, &payload) != nil || len(payload) != 3 || payload["organization_id"] != org || payload["session_id"] != id || payload["reason"] != "TURN_ENDED" {
		t.Fatal("payload")
	}
	status.Store(500)
	if err := s.Send(ctx, id, TurnEnded); err == nil || calls.Load() != 8 {
		t.Fatal("expected drop after retries")
	}
	for _, code := range []int32{404, 410} {
		status.Store(code)
		send()
		var n int
		if err := d.Pool.QueryRow(ctx, "select count(*) from push_subscriptions").Scan(&n); err != nil || n != 0 {
			t.Fatal(code, n, err)
		}
		register()
	}
}

// captureLogs returns the records that the default logger writes until the test
// ends.
func captureLogs(t *testing.T) func() []map[string]any {
	t.Helper()
	var buffer bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buffer, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return func() []map[string]any {
		t.Helper()
		var records []map[string]any
		for decoder := json.NewDecoder(bytes.NewReader(buffer.Bytes())); decoder.More(); {
			var record map[string]any
			if err := decoder.Decode(&record); err != nil {
				t.Fatal(err)
			}
			records = append(records, record)
		}
		return records
	}
}

func TestDroppedNotificationRecords(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	for _, test := range []struct {
		name string
		step string
		// setup makes one read of Send fail.
		setup []string
	}{
		{name: "session lookup", step: "SESSION_LOOKUP", setup: []string{"ALTER TABLE sessions RENAME COLUMN label TO renamed"}},
		{name: "subscription query", step: "SUBSCRIPTION_QUERY", setup: []string{"ALTER TABLE push_subscriptions RENAME TO renamed"}},
		// The view fails only while it produces rows, as a cached statement of
		// a broken query does.
		{name: "subscription query while reading rows", step: "SUBSCRIPTION_QUERY", setup: []string{
			"INSERT INTO push_subscriptions(push_subscription_id,user_id,endpoint,key_id,ciphertext) VALUES (gen_random_uuid(),'owner','endpoint','key','ciphertext')",
			"ALTER TABLE push_subscriptions RENAME TO renamed",
			"CREATE VIEW push_subscriptions AS SELECT * FROM renamed WHERE 1/(length(user_id)-length(user_id))=1",
		}},
		{name: "row collection", step: "SUBSCRIPTION_ROWS", setup: []string{
			"ALTER TABLE push_subscriptions ALTER COLUMN endpoint DROP NOT NULL",
			"INSERT INTO push_subscriptions(push_subscription_id,user_id,endpoint,key_id,ciphertext) VALUES (gen_random_uuid(),'owner',NULL,'key','ciphertext')",
		}},
		// The test holds a lock on the table and ends the dispatcher context
		// while the lookup waits for it.
		{name: "session lookup context end", step: "SESSION_LOOKUP"},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := dbtest.New(t)
			_, id := dbtest.Session(t, d)
			for _, sql := range test.setup {
				if _, err := d.Pool.Exec(t.Context(), sql); err != nil {
					t.Fatal(err)
				}
			}
			var calls atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
			defer srv.Close()
			records := captureLogs(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dispatcher := NewDispatcher(ctx, New(d, config.Config{VAPID: &config.VAPID{}}, srv.Client()))
			if test.setup != nil {
				dispatcher.Notify("owner", id, TurnEnded)
			} else {
				lock, err := d.Pool.Begin(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Rollback(context.Background())
				if _, err := lock.Exec(t.Context(), "LOCK TABLE sessions IN ACCESS EXCLUSIVE MODE"); err != nil {
					t.Fatal(err)
				}
				dispatcher.Notify("owner", id, TurnEnded)
				for waiting, deadline := false, time.Now().Add(10*time.Second); !waiting; time.Sleep(10 * time.Millisecond) {
					if err := lock.QueryRow(t.Context(), "SELECT EXISTS(SELECT 1 FROM pg_locks WHERE relation='sessions'::regclass AND NOT granted)").Scan(&waiting); err != nil || time.Now().After(deadline) {
						t.Fatal("lookup did not wait for the lock", err)
					}
				}
				cancel()
			}
			dispatcher.Wait()
			got := records()
			if len(got) != 1 {
				t.Fatal("records", got)
			}
			// The exact field set shows that no subscription value is logged.
			delete(got[0], "time")
			want := map[string]any{"level": "WARN", "msg": "push_notification_failed", "session_id": id, "reason": "TURN_ENDED", "step": test.step}
			if !maps.Equal(got[0], want) {
				t.Fatal("record", got[0])
			}
			if calls.Load() != 0 {
				t.Fatal("push sent")
			}
		})
	}
}

func TestDeliveryRecords(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	d := dbtest.New(t)
	_, id := dbtest.Session(t, d)
	ring, _ := secrets.ParseKeys("key:" + encoding.EncodeToString(make([]byte, 32)))
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	receiver, _ := ecdh.P256().GenerateKey(rand.Reader)
	keys, _ := json.Marshal(Keys{encoding.EncodeToString(receiver.PublicKey().Bytes()), encoding.EncodeToString(make([]byte, 16))})
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		switch r.URL.Path {
		case "/push-success":
			w.WriteHeader(http.StatusCreated)
		default:
			if call < 4 {
				w.WriteHeader(http.StatusServiceUnavailable)
			} else {
				w.WriteHeader(http.StatusForbidden)
			}
		}
	}))
	defer srv.Close()
	refused := httptest.NewTLSServer(http.NotFoundHandler())
	refused.Close()
	s := New(d, config.Config{VAPID: &config.VAPID{PrivateKey: key}, Keys: ring}, srv.Client())
	s.sleep = func(context.Context, time.Duration) error { return nil }
	sub := dbtest.ID(t)
	for _, test := range []struct {
		name       string
		sessionID  string
		endpoint   string
		keyID      string
		plaintext  []byte
		setup      string
		errorKind  string
		attempts   int
		httpStatus int
		sqlstate   string
		calls      int32
	}{
		{name: "missing session", sessionID: dbtest.ID(t)},
		{name: "success", endpoint: srv.URL + "/push-success", calls: 1},
		{name: "last HTTP status", errorKind: "HTTP_STATUS", httpStatus: 403, attempts: 4, calls: 4},
		{name: "transport", endpoint: refused.URL + "/private-endpoint", errorKind: "TRANSPORT", attempts: 4},
		{name: "decrypt", keyID: "private-unknown-key", errorKind: "DECRYPT"},
		{name: "key document", plaintext: []byte("private-invalid-keys"), errorKind: "KEYS"},
		{name: "key values", plaintext: []byte(`{"p256dh":"private-invalid-key"}`), errorKind: "KEYS", attempts: 4},
		{name: "request", endpoint: "http://invalid.test/private-endpoint", errorKind: "REQUEST", attempts: 4},
		{name: "database", endpoint: srv.URL + "/push-success",
			setup:     "ALTER TABLE push_subscriptions RENAME COLUMN last_success_at TO renamed",
			errorKind: "DATABASE", sqlstate: "42703", attempts: 1, calls: 1},
		{name: "viewer suppression",
			setup: "INSERT INTO session_viewers(instance_id,stream_id,session_id,user_id) SELECT 'fixture',gen_random_uuid(),session_id,owner_user_id FROM sessions"},
	} {
		t.Run(test.name, func(t *testing.T) {
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := d.Pool.Exec(t.Context(), sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			calls.Store(0)
			plaintext := test.plaintext
			if plaintext == nil {
				plaintext = keys
			}
			sealed := ring.Seal(plaintext, secrets.Binding{OwnerUserID: "owner", Kind: secrets.PushSubscription, EntityID: sub})
			if test.keyID != "" {
				sealed.KeyID = test.keyID
			}
			endpoint := test.endpoint
			if endpoint == "" {
				endpoint = srv.URL + "/private-endpoint"
			}
			exec("DELETE FROM push_subscriptions")
			exec("INSERT INTO push_subscriptions(push_subscription_id,user_id,endpoint,key_id,ciphertext) VALUES ($1,'owner',$2,$3,$4)", sub, endpoint, sealed.KeyID, sealed.Ciphertext)
			if test.setup != "" {
				exec(test.setup)
			}

			records := captureLogs(t)
			sessionID := test.sessionID
			if sessionID == "" {
				sessionID = id
			}
			err := s.Send(t.Context(), sessionID, TurnEnded)
			if calls.Load() != test.calls {
				t.Fatal("push calls", calls.Load(), "want", test.calls)
			}
			got := records()
			if test.errorKind == "" {
				if err != nil || len(got) != 0 {
					t.Fatal("delivery", err, got)
				}
				return
			}
			if err == nil || len(got) != 1 {
				t.Fatal("failed delivery", err, got)
			}
			delete(got[0], "time")
			want := map[string]any{
				"level": "WARN", "msg": "push_delivery_failed", "session_id": id,
				"push_subscription_id": sub, "error_kind": test.errorKind, "attempts": float64(test.attempts),
			}
			if test.httpStatus != 0 {
				want["http_status"] = float64(test.httpStatus)
			}
			if test.sqlstate != "" {
				want["sqlstate"] = test.sqlstate
			}
			if !maps.Equal(got[0], want) {
				t.Fatal("record", got[0], "want", want)
			}
		})
	}
}

func TestInterruptedDeliveryRecords(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	d := dbtest.New(t)
	_, id := dbtest.Session(t, d)
	ring, _ := secrets.ParseKeys("key:" + encoding.EncodeToString(make([]byte, 32)))
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	receiver, _ := ecdh.P256().GenerateKey(rand.Reader)
	keys, _ := json.Marshal(Keys{encoding.EncodeToString(receiver.PublicKey().Bytes()), encoding.EncodeToString(make([]byte, 16))})
	for _, deadline := range []bool{true, false} {
		name := "shutdown"
		if deadline {
			name = "deadline"
		}
		t.Run(name, func(t *testing.T) {
			var ctx context.Context
			var cancel context.CancelFunc
			if deadline {
				ctx, cancel = context.WithTimeout(t.Context(), 3*time.Second)
			} else {
				ctx, cancel = context.WithCancel(t.Context())
			}
			defer cancel()
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if !deadline {
					cancel()
				}
				<-r.Context().Done()
			}))
			defer srv.Close()
			s := New(d, config.Config{VAPID: &config.VAPID{PrivateKey: key}, Keys: ring}, srv.Client())
			subs := map[string]string{}
			for _, path := range []string{"/first-private-endpoint", "/second-private-endpoint"} {
				sub := dbtest.ID(t)
				subs[sub] = path
				sealed := ring.Seal(keys, secrets.Binding{OwnerUserID: "owner", Kind: secrets.PushSubscription, EntityID: sub})
				if _, err := d.Pool.Exec(t.Context(), "INSERT INTO push_subscriptions(push_subscription_id,user_id,endpoint,key_id,ciphertext) VALUES ($1,'owner',$2,$3,$4)", sub, srv.URL+path, sealed.KeyID, sealed.Ciphertext); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() {
				if _, err := d.Pool.Exec(context.Background(), "DELETE FROM push_subscriptions"); err != nil {
					t.Error(err)
				}
			})

			records := captureLogs(t)
			err := s.Send(ctx, id, TurnEnded)
			got := records()
			if !deadline {
				if !errors.Is(err, context.Canceled) || len(got) != 0 {
					t.Fatal("shutdown", err, got)
				}
				return
			}
			if !errors.Is(err, context.DeadlineExceeded) || len(got) != len(subs) {
				t.Fatal("deadline", err, got)
			}
			attempts := map[float64]int{}
			for _, record := range got {
				delete(record, "time")
				sub, _ := record["push_subscription_id"].(string)
				count, _ := record["attempts"].(float64)
				if _, ok := subs[sub]; !ok {
					t.Fatal("unexpected subscription", record)
				}
				delete(subs, sub)
				want := map[string]any{
					"level": "WARN", "msg": "push_delivery_failed", "session_id": id,
					"push_subscription_id": sub, "error_kind": "DEADLINE", "attempts": count,
				}
				if !maps.Equal(record, want) {
					t.Fatal("record", record, "want", want)
				}
				attempts[count]++
			}
			if attempts[0] != 1 || attempts[1] != 1 {
				t.Fatal("attempts by subscription", attempts)
			}
		})
	}
}
