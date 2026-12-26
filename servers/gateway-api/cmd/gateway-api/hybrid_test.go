// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"google.golang.org/protobuf/proto"
)

func authorized[T any](token string, msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+token)
	return req
}

func TestHybridLifecycle(t *testing.T) {
	ctx := t.Context()
	database := fixture.NewEmptyURL(t)
	validator, token := testAuth(t)
	owner, other := token("alice", "gateway:manage"), token("bob", "gateway:manage")
	replica := func() *httptest.Server {
		key := make([]byte, 32)
		control, err := openControl(ctx, database, key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(control.pool.Close)
		engine, err := gateway.OpenManaged(ctx, database, key, func(string) bool { return false })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(engine.Close)
		api := server{control: control, engine: engine, validator: validator}
		srv := httptest.NewServer(api.handler())
		t.Cleanup(srv.Close)
		return srv
	}
	first, second := replica(), replica()
	cloud := gatewayv1connect.NewCloudServiceClient(first.Client(), first.URL, connect.WithProtoJSON())
	registered, err := cloud.RegisterInstallation(ctx, authorized(owner, &v1.RegisterInstallationRequest{Name: "edge"}))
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
	hour := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	if err := state.Record(hour, hybrid.Usage{Input: 3, Output: 5, MicroUSD: 7}); err != nil {
		t.Fatal(err)
	}
	if err := client.Flush(ctx, func(f func(*hybrid.State) error) error { return f(&state) }); err != nil || len(state.Outbox) != 0 {
		t.Fatal("flush failed", err)
	}

	// Race the same late delta on both replicas as after a lost receipt.
	event := &v1.HybridEvent{InstallationId: id, EventId: "late", Data: &v1.HybridEvent_Usage{Usage: &v1.HybridUsage{HourUnix: hour.Unix(), Requests: 1, InputTokens: 4, MicroUsd: 11}}}
	deliver := func(srv *httptest.Server, key []byte) error {
		raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(event)
		if err != nil {
			return err
		}
		mac := hmac.New(sha256.New, key)
		mac.Write(raw)
		req := authorized(credentials.Token, event)
		req.Header().Set("X-Delino-Gateway-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		_, err = gatewayv1connect.NewHybridServiceClient(srv.Client(), srv.URL).Deliver(ctx, req)
		return err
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
