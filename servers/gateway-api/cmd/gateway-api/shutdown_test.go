// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"github.com/delinoio/mono/servers/internal/usage"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
)

// waitFor polls until done returns true.
func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

type testUsage struct{}

func (testUsage) Allow(context.Context, string) error                              { return nil }
func (testUsage) Record(context.Context, usage.Writer, string, int64, int64) error { return nil }
func (testUsage) Run(ctx context.Context, _ *pgxpool.Pool) error                   { <-ctx.Done(); return nil }

// The signal reaches the process as the end of the context of run. Requests in
// flight, both inference and others, must still finish normally.
func TestShutdownFinishesRequestsInFlight(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	database := fixture.NewEmptyURL(t)
	key := make([]byte, 32)

	setup, err := gateway.OpenManaged(ctx, database, key, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(setup.Close)
	manage := func(workspace, action, input string) string {
		t.Helper()
		res, err := setup.ExecuteMember(ctx, identity.DirectoryMember{Subject: "alice", Organization: testOrg, Membership: aliceMember, Role: identity.Admin}, "", connect.NewRequest(&v1.ExecuteRequest{Action: action, Workspace: workspace, InputJson: input}))
		if err != nil {
			t.Fatal(action, err)
		}
		return res.Msg.ResultJson
	}
	manage("", "team.create", `{"Name":"Studio","Organization":"`+testOrg+`"}`)
	var directory struct{ Workspaces []struct{ ID string } }
	if err := json.Unmarshal([]byte(manage("", "identity.list", "{}")), &directory); err != nil {
		t.Fatal(err)
	}
	ws := directory.Workspaces[0].ID
	// The provider answers after 3 seconds, which is well inside the window.
	manage(ws, "provider.set", `{"Name":"slow","Mock":true,"Steps":[{"Delay":3000000000}]}`)
	manage(ws, "alias.set", `{"Name":"coding","Routes":[{"Provider":"slow","Model":"slow-v1","Context":8192,"Free":true}]}`)
	var issued struct{ Token string }
	if err := json.Unmarshal([]byte(manage(ws, "key.issue", "{}")), &issued); err != nil {
		t.Fatal(err)
	}

	// run does not return its listener, so reserve a port for it.
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := reserved.Addr().String()
	reserved.Close()
	signalled, signal := context.WithCancel(ctx)
	defer signal()
	done, stopped := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(stopped)
		done <- run(signalled, config{directory: grants(), billing: testUsage{}, addr: addr, database: database, key: key, issuer: "https://auth.example.org/oidc", providers: map[string]bool{}, limits: limits{installations: defaultMaxInstallations, receipts: defaultMaxReceipts}})
	}()
	t.Cleanup(func() {
		signal()
		<-stopped
	})
	url := "http://" + addr
	waitFor(t, "server", func() bool {
		res, err := http.Get(url + "/healthz")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusNoContent
	})

	// A Hybrid delivery that waits for the lock of its installation stands for
	// the requests that do not run inference.
	pool, err := pgxpool.New(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	control, err := openControl(ctx, database, key, limits{installations: defaultMaxInstallations, receipts: defaultMaxReceipts})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(control.pool.Close)
	const installation = "019b5c7e-2a41-7c02-8e14-3b9d7f60a5c1"
	credentials, digest, sealed := control.credentials(installation)
	if _, err := pool.Exec(ctx, `INSERT INTO hybrid_installations (id,owner_subject,name,token_digest,signing_key) VALUES ($1,'alice','edge',$2,$3)`, installation, digest, sealed); err != nil {
		t.Fatal(err)
	}
	lock, err := pgx.Connect(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close(context.Background()) })
	tx, err := lock.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM hybrid_installations WHERE id=$1 FOR UPDATE`, installation); err != nil {
		t.Fatal(err)
	}

	type response struct {
		status int
		body   string
		err    error
	}
	inference := make(chan response, 1)
	go func() {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/v1/chat/completions", strings.NewReader(`{"model":"coding","messages":[{"role":"user","content":"hi"}]}`))
		if err != nil {
			inference <- response{err: err}
			return
		}
		req.Header.Set("Authorization", "Bearer "+issued.Token)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			inference <- response{err: err}
			return
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		inference <- response{res.StatusCode, string(body), err}
	}()
	delivery := make(chan error, 1)
	go func() {
		event := &v1.HybridEvent{InstallationId: installation, EventId: "in-flight", Data: &v1.HybridEvent_Status{Status: &v1.HybridStatus{Serving: true}}}
		raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(event)
		if err != nil {
			delivery <- err
			return
		}
		mac := hmac.New(sha256.New, credentials.SigningKey)
		mac.Write(raw)
		req := authorized(credentials.Token, event)
		req.Header().Set("X-Delino-Gateway-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		_, err = gatewayv1connect.NewHybridServiceClient(http.DefaultClient, url).Deliver(ctx, req)
		delivery <- err
	}()
	waitFor(t, "requests in flight", func() bool {
		var waiting int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE pg_backend_pid() = ANY(pg_blocking_pids(pid))").Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		return waiting > 0 && strings.Contains(manage(ws, "request.list", "{}"), `"running"`)
	})

	signal()
	waitFor(t, "the listener to close", func() bool {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			return true
		}
		conn.Close()
		return false
	})
	select {
	case err := <-done:
		t.Fatal("server stopped with requests in flight:", err)
	case err := <-delivery:
		t.Fatal("delivery ended at the signal:", err)
	case res := <-inference:
		t.Fatalf("inference ended at the signal: %+v", res)
	case <-time.After(200 * time.Millisecond):
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-delivery; err != nil {
		t.Fatal("delivery failed:", err)
	}
	if res := <-inference; res.err != nil || res.status != http.StatusOK || !strings.Contains(res.body, "Mock") {
		t.Fatalf("inference: %+v", res)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("server did not stop")
	}
	if got := manage(ws, "request.list", "{}"); !strings.Contains(got, `"completed"`) || strings.Contains(got, `"uncertain"`) {
		t.Fatalf("request was not settled: %s", got)
	}
}
