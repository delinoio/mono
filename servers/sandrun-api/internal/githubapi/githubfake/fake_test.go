// SPDX-License-Identifier: FSL-1.1-ALv2

package githubfake_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi/githubfake"
)

func TestListFailedDeliveriesIncludesFinalRedirect(t *testing.T) {
	t.Parallel()
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-GitHub-Event") {
		case "redirect_fixture":
			w.WriteHeader(http.StatusFound)
		case "success_fixture":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(receiver.Close)

	fake := githubfake.New(nil)
	t.Cleanup(fake.Server.Close)
	fake.Target, fake.TargetClient = receiver.URL, receiver.Client()
	redirectGUID, status := fake.Send("redirect_fixture", nil)
	if status != http.StatusFound {
		t.Fatalf("redirect receiver status = %d, want 302", status)
	}
	successGUID, status := fake.Send("success_fixture", nil)
	if status != http.StatusNoContent {
		t.Fatalf("success receiver status = %d, want 204", status)
	}

	client := githubapi.New(fake.Config(), fake.Server.Client(), slog.New(slog.DiscardHandler), nil)
	token, err := client.AppJWT()
	if err != nil {
		t.Fatal(err)
	}

	list := func(query string) []githubapi.Delivery {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fake.Server.URL+"/app/hook/deliveries"+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := fake.Server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list %q returned HTTP %d", query, resp.StatusCode)
		}
		var deliveries []githubapi.Delivery
		if err := json.NewDecoder(resp.Body).Decode(&deliveries); err != nil {
			t.Fatal(err)
		}
		return deliveries
	}

	if got := list(""); len(got) != 2 ||
		got[0].GUID != successGUID || !got[0].Succeeded() ||
		got[1].GUID != redirectGUID || got[1].Succeeded() {
		t.Fatalf("unfiltered deliveries = %+v, want 204 success followed by 302 failure", got)
	}

	if got := list("?status=failure"); len(got) != 1 ||
		got[0].GUID != redirectGUID || got[0].StatusCode != http.StatusFound {
		t.Fatalf("failed deliveries = %+v, want only the final 302", got)
	}
}

func TestSendDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()
	var destinationRequests atomic.Int64
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		destinationRequests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(destination.Close)

	var redirectingRequests atomic.Int64
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-GitHub-Event") {
		case "redirect_fixture":
			redirectingRequests.Add(1)
			w.Header().Set("Location", destination.URL)
			w.WriteHeader(http.StatusFound)
		case "direct_fixture":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(receiver.Close)

	fake := githubfake.New(nil)
	t.Cleanup(fake.Server.Close)
	redirectFollowingClient := receiver.Client()
	redirectFollowingClient.CheckRedirect = nil
	fake.Target, fake.TargetClient = receiver.URL, redirectFollowingClient

	client := githubapi.New(fake.Config(), fake.Server.Client(), slog.New(slog.DiscardHandler), nil)
	token, err := client.AppJWT()
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path string) (int, []githubapi.Delivery) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, fake.Server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := fake.Server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var deliveries []githubapi.Delivery
		if method == http.MethodGet {
			if err := json.NewDecoder(resp.Body).Decode(&deliveries); err != nil {
				t.Fatal(err)
			}
		}
		return resp.StatusCode, deliveries
	}

	redirectGUID, status := fake.Send("redirect_fixture", nil)
	if status != http.StatusFound {
		t.Fatalf("redirecting receiver status = %d, want the first response 302", status)
	}
	if got := destinationRequests.Load(); got != 0 {
		t.Fatalf("redirect destination received %d requests, want 0", got)
	}
	_, failures := do(http.MethodGet, "/app/hook/deliveries?status=failure")
	if len(failures) != 1 || failures[0].GUID != redirectGUID || failures[0].StatusCode != http.StatusFound {
		t.Fatalf("failed deliveries = %+v, want only the first-response 302", failures)
	}

	// Redelivery uses the same sender, so it records 302 again.
	if code, _ := do(http.MethodPost, "/app/hook/deliveries/"+strconv.FormatInt(failures[0].ID, 10)+"/attempts"); code != http.StatusAccepted {
		t.Fatalf("redeliver returned HTTP %d, want 202", code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, failures = do(http.MethodGet, "/app/hook/deliveries?status=failure")
		if len(failures) == 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(failures) != 2 {
		t.Fatalf("failed deliveries after redelivery = %+v, want two 302 attempts", failures)
	}
	for _, d := range failures {
		if d.StatusCode != http.StatusFound || d.GUID != redirectGUID {
			t.Fatalf("failed delivery = %+v, want 302 for %s", d, redirectGUID)
		}
	}
	if got := destinationRequests.Load(); got != 0 {
		t.Fatalf("redirect destination received %d requests after redelivery, want 0", got)
	}
	if got := redirectingRequests.Load(); got != 2 {
		t.Fatalf("redirecting receiver received %d requests, want 2", got)
	}

	// A direct 204 stays successful.
	if _, status := fake.Send("direct_fixture", nil); status != http.StatusNoContent {
		t.Fatalf("direct receiver status = %d, want 204", status)
	}

	// The caller's client keeps its own redirect policy.
	if redirectFollowingClient.CheckRedirect != nil {
		t.Fatal("SendRaw changed the redirect policy of the supplied client")
	}
}

func TestSendTransportFailureRecords502(t *testing.T) {
	t.Parallel()
	receiver := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	target, targetClient := receiver.URL, receiver.Client()
	receiver.Close()

	fake := githubfake.New(nil)
	t.Cleanup(fake.Server.Close)
	fake.Target, fake.TargetClient = target, targetClient
	guid, status := fake.Send("unreachable_fixture", nil)
	if status != 0 {
		t.Fatalf("unreachable receiver status = %d, want 0", status)
	}

	client := githubapi.New(fake.Config(), fake.Server.Client(), slog.New(slog.DiscardHandler), nil)
	token, err := client.AppJWT()
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fake.Server.URL+"/app/hook/deliveries?status=failure", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := fake.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var deliveries []githubapi.Delivery
	if err := json.NewDecoder(resp.Body).Decode(&deliveries); err != nil {
		t.Fatal(err)
	}
	if len(deliveries) != 1 || deliveries[0].GUID != guid || deliveries[0].StatusCode != http.StatusBadGateway {
		t.Fatalf("failed deliveries = %+v, want one 502", deliveries)
	}
}

// holdingReceiver starts a receiver that answers only after the request
// context ends. started reports each arriving request and ended each request
// whose context ended.
func holdingReceiver(t *testing.T) (target string, client *http.Client, started, ended chan struct{}) {
	t.Helper()
	started, ended = make(chan struct{}, 1), make(chan struct{}, 1)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The server detects a closed connection only after the handler has
		// read the whole body, as the production webhook handler does.
		_, _ = io.Copy(io.Discard, r.Body)
		started <- struct{}{}
		<-r.Context().Done()
		ended <- struct{}{}
	}))
	t.Cleanup(receiver.Close)
	return receiver.URL, receiver.Client(), started, ended
}

func TestSendContextCancelStopsPendingDelivery(t *testing.T) {
	t.Parallel()
	target, targetClient, started, ended := holdingReceiver(t)
	fake := githubfake.New(nil)
	t.Cleanup(fake.Server.Close)
	fake.Target, fake.TargetClient = target, targetClient

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		guid   string
		status int
	}
	done := make(chan result, 1)
	go func() {
		guid, status := fake.SendContext(ctx, "held_fixture", nil)
		done <- result{guid, status}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("receiver never received the delivery")
	}
	cancel()
	select {
	case got := <-done:
		if got.status != 0 {
			t.Fatalf("canceled delivery status = %d, want 0", got.status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SendContext did not return after cancellation")
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("receiver did not observe the request cancellation")
	}
}

func TestSendContextCanceledBeforeResultRead(t *testing.T) {
	t.Parallel()
	target, targetClient, started, ended := holdingReceiver(t)
	fake := githubfake.New(nil)
	t.Cleanup(fake.Server.Close)
	fake.Target, fake.TargetClient = target, targetClient

	// The buffered result channel lets the sender exit even though nobody
	// reads it, as in a test that already returned.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	delivered := make(chan int, 1)
	senderDone := make(chan struct{})
	go func() {
		defer close(senderDone)
		_, status := fake.SendContext(ctx, "unread_fixture", nil)
		delivered <- status
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("receiver never received the delivery")
	}
	cancel()
	for name, ch := range map[string]chan struct{}{"receiver": ended, "sender": senderDone} {
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s did not exit after cancellation", name)
		}
	}
}

func TestSendContextUncanceledMatchesSend(t *testing.T) {
	t.Parallel()
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(receiver.Close)
	fake := githubfake.New(nil)
	t.Cleanup(fake.Server.Close)
	fake.Target, fake.TargetClient = receiver.URL, receiver.Client()
	if _, status := fake.SendContext(t.Context(), "ok_fixture", nil); status != http.StatusNoContent {
		t.Fatalf("SendContext status = %d, want 204", status)
	}
}

// TestJITResponseGateRunsOnlyForRegisteredRunners checks that the response gate
// is a checkpoint after registration: a rejected generate-jitconfig call
// returns its own status without entering the gate, and a successful call
// enters the gate with the runner present before the client gets the response.
func TestJITResponseGateRunsOnlyForRegisteredRunners(t *testing.T) {
	t.Parallel()
	fake := githubfake.New(nil)
	t.Cleanup(fake.Server.Close)
	const installationID = 501
	fake.AddInstallation(installationID, "acme", "Organization")
	client := githubapi.New(fake.Config(), fake.Server.Client(), slog.New(slog.DiscardHandler), nil)
	token, err := client.InstallationToken(t.Context(), installationID)
	if err != nil {
		t.Fatal(err)
	}

	var gateRuns atomic.Int32
	fake.JITResponseGate = func() { gateRuns.Add(1) }
	generate := func(body string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, fake.Server.URL+"/orgs/acme/actions/runners/generate-jitconfig", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := fake.Server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	const valid = `{"name":"runner-a","runner_group_id":1,"labels":["sandrun"]}`

	// FailJIT answers once, so the next valid call registers a runner.
	fake.Update(func() { fake.FailJIT = http.StatusServiceUnavailable })
	rejections := []struct {
		name string
		body string
		want int
	}{
		{"configured failure", valid, http.StatusServiceUnavailable},
		{"invalid body", `{"name":""}`, http.StatusUnprocessableEntity},
		{"unknown runner group", `{"name":"runner-a","runner_group_id":999,"labels":["sandrun"]}`, http.StatusUnprocessableEntity},
	}
	for _, rejection := range rejections {
		if got := generate(rejection.body); got != rejection.want {
			t.Fatalf("%s: status = %d, want %d", rejection.name, got, rejection.want)
		}
		if got := gateRuns.Load(); got != 0 {
			t.Fatalf("%s: the response gate ran %d times for a rejected call, want 0", rejection.name, got)
		}
	}
	if _, ok := fake.RunnerByName("runner-a"); ok {
		t.Fatal("a rejected call registered a runner")
	}

	// A held gate shows that the registration exists before the response.
	entered := make(chan struct{})
	release := make(chan struct{})
	fake.JITResponseGate = func() {
		gateRuns.Add(1)
		if _, ok := fake.RunnerByName("runner-a"); !ok {
			t.Error("the response gate ran before the runner was registered")
		}
		close(entered)
		<-release
	}
	status := make(chan int, 1)
	go func() { status <- generate(valid) }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the response gate did not run for a registered runner")
	}
	select {
	case got := <-status:
		t.Fatalf("the client got status %d while the response gate was held", got)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case got := <-status:
		if got != http.StatusCreated {
			t.Fatalf("status = %d, want 201", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the client did not get the response after the gate was released")
	}
	if got := gateRuns.Load(); got != 1 {
		t.Fatalf("the response gate ran %d times in total, want once for the registration", got)
	}

	// A name conflict is rejected after the runner exists, without the gate.
	fake.JITResponseGate = func() { t.Error("the response gate ran for a name conflict") }
	if got := generate(valid); got != http.StatusConflict {
		t.Fatalf("duplicate name: status = %d, want 409", got)
	}

	// A denied installation is rejected before any registration.
	fake.SetSuspended(installationID, true)
	if got := generate(valid); got != http.StatusForbidden {
		t.Fatalf("suspended installation: status = %d, want 403", got)
	}
}
