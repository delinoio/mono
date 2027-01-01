// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
)

func authorized[T any](token string, msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+token)
	req.Header().Set("Delino-Organization-Id", testOrg)
	return req
}

func hybridGrants() testDirectory {
	directory := grants()
	bob := directory["bob"]
	bob.OrganizationID = testOrg
	directory["bob"] = bob
	return directory
}
func TestHybridLifecycle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	database := fixture.NewEmptyURL(t)
	validator, token := testAuth(t)
	owner, other := token("alice", "gateway:manage"), token("bob", "gateway:manage")
	replica := func() *httptest.Server {
		key := make([]byte, 32)
		control, err := openControl(ctx, database, key, limits{installations: defaultMaxInstallations, receipts: defaultMaxReceipts})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(control.pool.Close)
		engine, err := gateway.OpenManaged(ctx, database, key, func(string) bool { return false })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(engine.Close)
		api := server{control: control, engine: engine, validator: validator, directory: hybridGrants()}
		srv := httptest.NewServer(api.handler())
		t.Cleanup(srv.Close)
		return srv
	}
	first, second := replica(), replica()
	cloud := gatewayv1connect.NewCloudServiceClient(first.Client(), first.URL, connect.WithProtoJSON())
	registration := authorized(owner, &v1.RegisterInstallationRequest{Name: "edge"})
	registration.Header().Set("Delino-Organization-Id", strings.ToUpper(testOrg))
	registered, err := cloud.RegisterInstallation(ctx, registration)
	if err != nil {
		t.Fatal(err)
	}
	credentials := registered.Msg.Credentials
	id := credentials.InstallationId
	peer := func(creds *v1.InstallationCredentials) *hybrid.Client {
		c, err := hybrid.New(hybrid.Config{InstallationID: id, Endpoint: second.URL, Token: creds.Token, SigningKey: creds.SigningKey, Validity: time.Minute, MaxAttempts: 3})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	client := peer(credentials)
	if _, err := client.Fetch(ctx); !errors.Is(err, hybrid.ErrSync) {
		t.Fatal("lease issued before publication")
	}
	if _, err := cloud.GetInstallation(ctx, authorized(other, &v1.GetInstallationRequest{InstallationId: id})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal("another owner read the installation")
	}
	if _, err := cloud.RotateInstallation(ctx, authorized(other, &v1.RotateInstallationRequest{InstallationId: id})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal("another owner rotated credentials")
	}
	if _, err := cloud.ListInstallations(ctx, authorized(credentials.Token, &v1.ListInstallationsRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatal("installation token reached management")
	}
	const policy = `{"ws":{"Providers":{"demo":{"Name":"demo","Mock":true}}}}`
	publish := func(doc string) error {
		_, err := cloud.PublishPolicy(ctx, authorized(owner, &v1.PublishPolicyRequest{InstallationId: id, ConfigurationJson: doc}))
		return err
	}
	if connect.CodeOf(publish(`{"ws":{"Secret":"x"}}`)) != connect.CodeInvalidArgument {
		t.Fatal("accepted a secret field")
	}
	if err := publish(policy); err != nil {
		t.Fatal(err)
	}
	if connect.CodeOf(publish(policy)) != connect.CodeFailedPrecondition {
		t.Fatal("stale edit replaced policy")
	}
	rev, err := client.Fetch(ctx)
	if err != nil || rev.Version != 1 || string(rev.Configuration) != policy || time.Until(rev.Expires) > time.Minute {
		t.Fatal("invalid lease", err)
	}
	var state hybrid.State
	if err := state.Apply(rev, time.Now(), gateway.ValidateHybridConfiguration); err != nil {
		t.Fatal(err)
	}
	// Use an hour that has passed the five-minute seal delay even at an hour rollover.
	hour := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
	if err := state.Record(hour, hybrid.Usage{Input: 3, Output: 5, MicroUSD: 7}); err != nil {
		t.Fatal(err)
	}
	if err := client.Flush(ctx, func(f func(*hybrid.State) error) error { return f(&state) }); err != nil || len(state.Outbox) != 0 {
		t.Fatal("flush failed", err)
	}

	// Race the same late delta on both replicas as after a lost receipt.
	event := &v1.HybridEvent{InstallationId: id, EventId: "late", Data: &v1.HybridEvent_Usage{Usage: &v1.HybridUsage{HourUnix: hour.Unix(), Requests: 1, InputTokens: 4, MicroUsd: 11}}}
	deliver := func(srv *httptest.Server, key []byte) error {
		return deliverEvent(ctx, srv, credentials.Token, key, event)
	}
	if connect.CodeOf(deliver(first, make([]byte, 32))) != connect.CodeUnauthenticated {
		t.Fatal("invalid signature accepted")
	}
	results := make(chan error, 2)
	for _, srv := range []*httptest.Server{first, second} {
		go func() { results <- deliver(srv, credentials.SigningKey) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	event.GetUsage().Requests++
	if connect.CodeOf(deliver(second, credentials.SigningKey)) != connect.CodeAlreadyExists {
		t.Fatal("conflicting retry accepted")
	}
	get, err := cloud.GetInstallation(ctx, authorized(owner, &v1.GetInstallationRequest{InstallationId: id}))
	if err != nil {
		t.Fatal(err)
	}
	if get.Msg.ConfigurationJson != policy || !get.Msg.Installation.GetStatus().GetServing() || len(get.Msg.Usage) != 1 {
		t.Fatal("incomplete owner view")
	}
	u := get.Msg.Usage[0]
	if u.Requests != 2 || u.MicroUsd != 18 || u.InputTokens != 7 || u.OutputTokens != 5 {
		t.Fatal("incorrect aggregate")
	}
	rotated, err := cloud.RotateInstallation(ctx, authorized(owner, &v1.RotateInstallationRequest{InstallationId: id}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Fetch(ctx); err == nil {
		t.Fatal("old credential still valid")
	}
	replacement := peer(rotated.Msg.Credentials)
	if _, err := replacement.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := cloud.RevokeInstallation(ctx, authorized(owner, &v1.RevokeInstallationRequest{InstallationId: id})); err != nil {
		t.Fatal(err)
	}
	if _, err := replacement.Fetch(ctx); err == nil {
		t.Fatal("renewed after revocation")
	}
	list, err := cloud.ListInstallations(ctx, authorized(owner, &v1.ListInstallationsRequest{}))
	if err != nil || len(list.Msg.Installations) != 1 || !list.Msg.Installations[0].Revoked {
		t.Fatal("revocation missing")
	}
}

// deliverEvent signs and delivers one event as an installation does.
func deliverEvent(ctx context.Context, srv *httptest.Server, token string, key []byte, event *v1.HybridEvent) error {
	raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(event)
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(raw)
	req := authorized(token, event)
	req.Header().Set("X-Delino-Gateway-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	_, err = gatewayv1connect.NewHybridServiceClient(srv.Client(), srv.URL).Deliver(ctx, req)
	return err
}

// cloudReplicas serves one new database from two servers with the given limits.
func cloudReplicas(t *testing.T, validator *logtojwt.Validator, bounds limits) (string, []*httptest.Server) {
	t.Helper()
	database := fixture.NewEmptyURL(t)
	var replicas []*httptest.Server
	for range 2 {
		control, err := openControl(t.Context(), database, make([]byte, 32), bounds)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(control.pool.Close)
		api := server{control: control, engine: replicaEngine(t, database), validator: validator, directory: hybridGrants()}
		srv := httptest.NewServer(api.handler())
		t.Cleanup(srv.Close)
		replicas = append(replicas, srv)
	}
	return database, replicas
}

func TestInstallationLimit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	validator, token := testAuth(t)
	owner, other := token("alice", "gateway:manage"), token("bob", "gateway:manage")
	_, replicas := cloudReplicas(t, validator, limits{installations: 2})
	cloud := func(i int) gatewayv1connect.CloudServiceClient {
		srv := replicas[i%len(replicas)]
		return gatewayv1connect.NewCloudServiceClient(srv.Client(), srv.URL)
	}
	register := func(i int, auth, name string) (string, error) {
		res, err := cloud(i).RegisterInstallation(ctx, authorized(auth, &v1.RegisterInstallationRequest{Name: name}))
		if err != nil {
			return "", err
		}
		return res.Msg.Credentials.InstallationId, nil
	}
	// race sends the registrations at once and counts the result codes.
	race := func(names ...string) (map[connect.Code]int, string) {
		t.Helper()
		type result struct {
			id  string
			err error
		}
		results := make(chan result, len(names))
		for i, name := range names {
			go func() {
				id, err := register(i, owner, name)
				results <- result{id, err}
			}()
		}
		codes, created := map[connect.Code]int{}, ""
		for range names {
			if r := <-results; r.err != nil {
				codes[connect.CodeOf(r.err)]++
			} else {
				codes[0]++
				created = r.id
			}
		}
		return codes, created
	}

	// One name, sent many times, makes one installation.
	codes, id := race("edge", "edge", " edge ", "edge", "edge", "edge", "edge", "edge")
	if codes[0] != 1 || codes[connect.CodeAlreadyExists] != 7 {
		t.Fatalf("repeated registration: %v", codes)
	}
	// Different names cannot pass the limit together.
	codes, _ = race("a", "b", "c", "d", "e", "f", "g", "h")
	if codes[0] != 1 || codes[connect.CodeResourceExhausted] != 7 {
		t.Fatalf("concurrent registration at the limit: %v", codes)
	}
	// An existing name reports itself, also at the limit.
	if _, err := register(0, owner, "edge"); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatal("repeated registration at the limit", err)
	}
	// Each owner has a separate allowance and separate names.
	if _, err := register(1, other, "edge"); err != nil {
		t.Fatal(err)
	}
	if _, err := cloud(0).RotateInstallation(ctx, authorized(owner, &v1.RotateInstallationRequest{InstallationId: id})); err != nil {
		t.Fatal("limit blocked rotation", err)
	}
	// A revoked installation keeps its place.
	if _, err := cloud(1).RevokeInstallation(ctx, authorized(owner, &v1.RevokeInstallationRequest{InstallationId: id})); err != nil {
		t.Fatal(err)
	}
	if _, err := register(0, owner, "edge"); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatal("revocation freed capacity", err)
	}
	list, err := cloud(0).ListInstallations(ctx, authorized(owner, &v1.ListInstallationsRequest{}))
	if err != nil || len(list.Msg.Installations) != 2 {
		t.Fatal("unexpected installations", err)
	}
}

func TestReceiptCapacity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	validator, token := testAuth(t)
	owner := token("alice", "gateway:manage")
	database, replicas := cloudReplicas(t, validator, limits{installations: 2, receipts: 3})
	cloud := gatewayv1connect.NewCloudServiceClient(replicas[0].Client(), replicas[0].URL)
	register := func(name string) *v1.InstallationCredentials {
		t.Helper()
		res, err := cloud.RegisterInstallation(ctx, authorized(owner, &v1.RegisterInstallationRequest{Name: name}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.Credentials
	}
	first, second := register("first"), register("second")
	hour := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour).Unix()
	usage := func(credentials *v1.InstallationCredentials, id string, requests int64) *v1.HybridEvent {
		return &v1.HybridEvent{InstallationId: credentials.InstallationId, EventId: id, Data: &v1.HybridEvent_Usage{Usage: &v1.HybridUsage{HourUnix: hour, Requests: requests}}}
	}
	deliver := func(i int, credentials *v1.InstallationCredentials, event *v1.HybridEvent) connect.Code {
		t.Helper()
		err := deliverEvent(ctx, replicas[i%len(replicas)], credentials.Token, credentials.SigningKey, event)
		if err != nil {
			return connect.CodeOf(err)
		}
		return 0
	}
	// race delivers distinct events at once and returns the accepted IDs.
	race := func(credentials *v1.InstallationCredentials, ids ...string) (accepted, rejected []string) {
		t.Helper()
		type result struct {
			id  string
			err error
		}
		results := make(chan result, len(ids))
		for i, id := range ids {
			go func() {
				results <- result{id, deliverEvent(ctx, replicas[i%len(replicas)], credentials.Token, credentials.SigningKey, usage(credentials, id, 1))}
			}()
		}
		for range ids {
			switch r := <-results; {
			case r.err == nil:
				accepted = append(accepted, r.id)
			case connect.CodeOf(r.err) == connect.CodeResourceExhausted:
				rejected = append(rejected, r.id)
			default:
				t.Fatal(r.err)
			}
		}
		return accepted, rejected
	}
	accepted, rejected := race(first, "a", "b", "c", "d", "e", "f", "g", "h")
	if len(accepted) != 3 || len(rejected) != 5 {
		t.Fatalf("accepted %v, rejected %v", accepted, rejected)
	}

	// Stored IDs keep their idempotency at capacity.
	for i, id := range accepted {
		if code := deliver(i, first, usage(first, id, 1)); code != 0 {
			t.Fatal("retry of a stored event", code)
		}
		if code := deliver(i, first, usage(first, id, 2)); code != connect.CodeAlreadyExists {
			t.Fatal("conflicting retry", code)
		}
	}
	status := &v1.HybridEvent{InstallationId: first.InstallationId, EventId: "status", Data: &v1.HybridEvent_Status{Status: &v1.HybridStatus{Version: 1, Serving: true}}}
	if code := deliver(0, first, status); code != connect.CodeResourceExhausted {
		t.Fatal("status report at capacity", code)
	}
	// A rejected event leaves no receipt, usage or status.
	state := func(credentials *v1.InstallationCredentials, database string) (receipts, counted, requests int64, reported bool) {
		t.Helper()
		pool, err := pgxpool.New(ctx, database)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM hybrid_receipts WHERE installation_id=i.id), i.receipt_count,
   (SELECT coalesce(sum(requests),0) FROM hybrid_usage WHERE installation_id=i.id), i.status IS NOT NULL
   FROM hybrid_installations i WHERE i.id=$1`, credentials.InstallationId).Scan(&receipts, &counted, &requests, &reported)
		if err != nil {
			t.Fatal(err)
		}
		return receipts, counted, requests, reported
	}
	if receipts, counted, requests, reported := state(first, database); receipts != 3 || counted != 3 || requests != 3 || reported {
		t.Fatal("unexpected state at capacity", receipts, counted, requests, reported)
	}
	// Each installation has its own capacity.
	if code := deliver(1, second, usage(second, rejected[0], 1)); code != 0 {
		t.Fatal("another installation", code)
	}

	// A raised capacity accepts a rejected event.
	control, err := openControl(ctx, database, make([]byte, 32), limits{installations: 2, receipts: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer control.pool.Close()
	raised := httptest.NewServer((&server{control: control, engine: replicaEngine(t, database), validator: validator, directory: hybridGrants()}).handler())
	defer raised.Close()
	if err := deliverEvent(ctx, raised, first.Token, first.SigningKey, usage(first, rejected[0], 1)); err != nil {
		t.Fatal(err)
	}
	if receipts, counted, requests, _ := state(first, database); receipts != 4 || counted != 4 || requests != 4 {
		t.Fatal("unexpected state after the raise", receipts, counted, requests)
	}
}

func replicaEngine(t *testing.T, database string) *gateway.Managed {
	t.Helper()
	engine, err := gateway.OpenManaged(t.Context(), database, make([]byte, 32), func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	return engine
}
