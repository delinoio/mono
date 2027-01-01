// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
)

func TestSubscriptions(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.as(alice).push
	if got := call(t, c.GetWebPushConfig, &pb.GetWebPushConfigRequest{}).VapidPublicKey; got != e.config.VAPID.PublicKey {
		t.Fatal(got)
	}
	e.subscribe(alice)
	e.subscribe(alice)
	list := func(user string) []*pb.PushSubscription {
		return call(t, e.as(user).push.ListPushSubscriptions, &pb.ListPushSubscriptionsRequest{}).Subscriptions
	}
	if got := list(alice); len(got) != 1 || got[0].EndpointOrigin != e.pushURL || got[0].Label != "Firefox" {
		t.Fatal(got)
	}
	good := &pb.RegisterPushSubscriptionRequest{Endpoint: "https://push.test/x", P256DhKey: e.config.VAPID.PublicKey, AuthKey: "AAAAAAAAAAAAAAAAAAAAAA=="}
	for _, change := range []func(*pb.RegisterPushSubscriptionRequest){
		func(r *pb.RegisterPushSubscriptionRequest) { r.Endpoint = "http://push.test/x" },
		func(r *pb.RegisterPushSubscriptionRequest) { r.P256DhKey = "AAAA" },
		func(r *pb.RegisterPushSubscriptionRequest) { r.AuthKey = "AAAA" },
		func(r *pb.RegisterPushSubscriptionRequest) { r.Label = strings.Repeat("x", 101) },
	} {
		bad := &pb.RegisterPushSubscriptionRequest{Endpoint: good.Endpoint, P256DhKey: good.P256DhKey, AuthKey: good.AuthKey}
		change(bad)
		fails(t, connect.CodeInvalidArgument, c.RegisterPushSubscription, bad)
	}
	// Another user of the same browser takes the endpoint over.
	first := call(t, c.RegisterPushSubscription, good).Subscription
	next := call(t, e.as(bob).push.RegisterPushSubscription, good).Subscription
	if next.PushSubscriptionId == first.PushSubscriptionId || len(list(alice)) != 1 || len(list(bob)) != 1 {
		t.Fatal(first, next)
	}
	fails(t, connect.CodeNotFound, c.DeletePushSubscription, &pb.DeletePushSubscriptionRequest{PushSubscriptionId: next.PushSubscriptionId})
	call(t, e.as(bob).push.DeletePushSubscription, &pb.DeletePushSubscriptionRequest{PushSubscriptionId: next.PushSubscriptionId})
	e.stop()
	e.config.VAPID = nil
	e.start()
	fails(t, connect.CodeFailedPrecondition, e.as(alice).push.GetWebPushConfig, &pb.GetWebPushConfigRequest{})
}

func TestNotifications(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	c := e.manual()
	e.subscribe(alice)
	e.subscribe(carol)
	expect := func(what string, n int32) {
		t.Helper()
		e.eventually("the notification of "+what, func() bool { return e.posted.Load() >= n })
		e.quiet("another notification of "+what, func() bool { return e.posted.Load() != n })
	}
	s, m := e.idleSession(c)
	expect("the end of the turn", 1)
	// A request that the bridge approves itself sends nothing.
	m.emit(activity(working), request(dbtest.ID(t)))
	e.quiet("a notification in AUTO_APPROVE", func() bool { return e.posted.Load() != 1 })
	call(t, e.as(alice).SetSessionMode, &pb.SetSessionModeRequest{
		OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: dbtest.ID(t),
		Mode: &pb.SetSessionModeRequest_PermissionMode{PermissionMode: pb.PermissionMode_PERMISSION_MODE_ASK},
	})
	in := m.g.TakeInput(t.Context())
	changed := mode(pb.PermissionMode_PERMISSION_MODE_ASK)
	changed.GetModeChanged().PermissionInputId = in.GetInputId()
	m.emit(accepted(in.GetInputId()), changed, request(dbtest.ID(t)), activity(pb.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION))
	expect("the permission request", 2)

	// An open stream of the owner suppresses it, also with other instances.
	e.watch(alice, s.SessionId, 0)
	e.eventually("the viewer", func() bool { return e.count("session_viewers") == 1 })
	first := scalar[time.Time](e, "SELECT heartbeat_at FROM session_viewers WHERE session_id=$1", s.SessionId)
	e.eventually("the idle viewer heartbeat", func() bool {
		return scalar[time.Time](e, "SELECT heartbeat_at FROM session_viewers WHERE session_id=$1", s.SessionId).After(first)
	})
	m.emit(activity(working), turnEnded(), activity(idle))
	e.quiet("a notification while the owner watches", func() bool { return e.posted.Load() != 2 })
	e.exec("INSERT INTO session_viewers(instance_id,stream_id,session_id,user_id,heartbeat_at) VALUES('old',gen_random_uuid(),$1,'alice',now()-interval '91 seconds')", s.SessionId)
	e.restart()
	m.emit(activity(working), turnEnded(), activity(idle))
	expect("the turn after the stream closed", 3)

	e.posted.Store(0)
	for i, end := range []sandrunv1.RequestEndReason{sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST, sandrunv1.RequestEndReason_REQUEST_END_REASON_RESTORE_FAILED, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED} {
		x, m := e.idleSession(c)
		expect("the end of the turn", int32(2*i+1))
		m.g.End(devFailed, end)
		e.reach(x.SessionId, ended)
		if i < 2 {
			expect(end.String(), int32(2*i+2))
		}
	}
	e.quiet("a notification of START_FAILED", func() bool { return e.posted.Load() != 5 })
	m.g.Stdout(m.x, []byte("garbage\n"))
	expect("BRIDGE_UNSUPPORTED", 6)
	x, _ := e.idleSession(c)
	expect("the end of the turn", 7)
	e.pause(x.SessionId)
	e.exec("UPDATE sessions SET scheduled_deletion_at=now() WHERE session_id=$1", x.SessionId)
	expect("PAUSED_RETENTION_EXPIRED", 8)

	// The push service forgot the browser.
	e.postCode.Store(410)
	e.idleSession(c)
	e.eventually("the removed subscription", func() bool { return e.count("push_subscriptions") == 1 })
}

// No content reaches the logs, the metrics or the analytics events.
func TestNoContentLeaks(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	e := newEnv(t, captureDefaultLogs).setup()
	c := e.manual()
	secret := call(t, e.as(alice).creds.SetSessionSecret, &pb.SetSessionSecretRequest{OrganizationId: e.org, Name: "CANARY_NAME", Value: "canary-secret"}).Secret
	e.subscribe(alice)
	s := e.create(alice, "canary-prompt", func(r *pb.CreateSessionRequest) { r.SessionSecretIds = []string{secret.SessionSecretId} })
	m := e.next(c)
	boot(m.g, m.x)
	permission := dbtest.ID(t)
	m.emit(accepted(m.g.TakeInput(t.Context()).InputId), heard("canary-prompt"), says("canary-agent-output"),
		&pb.BridgeEvent{Event: &pb.BridgeEvent_ToolCall{ToolCall: &pb.ToolCall{ToolCallId: "t", Title: "canary-tool", RawOutput: `"canary-raw"`}}},
		bridgeError(pb.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR), mode(pb.PermissionMode_PERMISSION_MODE_ASK), request(permission), activity(pb.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION))
	e.eventually("the request", func() bool { return e.sequence(s.SessionId) == 14 })
	a := e.as(alice)
	org, id := e.org, s.SessionId
	call(t, a.AnswerPermission, &pb.AnswerPermissionRequest{OrganizationId: org, SessionId: id, PermissionRequestId: permission, OptionId: "yes", ClientMessageId: dbtest.ID(t)})
	call(t, a.CancelTurn, &pb.CancelTurnRequest{OrganizationId: org, SessionId: id, ClientMessageId: dbtest.ID(t)})
	call(t, a.SetSessionMode, &pb.SetSessionModeRequest{OrganizationId: org, SessionId: id, ClientMessageId: dbtest.ID(t), Mode: &pb.SetSessionModeRequest_PermissionMode{PermissionMode: 1}})
	call(t, a.SetSessionMode, &pb.SetSessionModeRequest{OrganizationId: org, SessionId: id, ClientMessageId: dbtest.ID(t), Mode: &pb.SetSessionModeRequest_ModeId{ModeId: "canary-mode"}})
	for range 4 {
		m.emit(accepted(m.g.TakeInput(t.Context()).InputId))
	}
	m.emit(turnEnded(), activity(idle))
	e.reach(id, waiting)
	message := e.message(s, "canary-second")
	e.pause(id)
	call(t, a.SendMessage, message)
	call(t, a.SendMessage, message)
	m.emit(accepted(m.g.TakeInput(t.Context()).InputId), turnEnded(), activity(idle))
	e.reach(id, waiting)
	e.pause(id)
	call(t, a.ResumeSession, e.resume(s))
	e.reach(id, waiting)
	m.g.Exit(m.x, 0)
	e.reach(id, ended)
	next := call(t, a.RestartSessionFromTranscript, &pb.RestartSessionFromTranscriptRequest{OrganizationId: org, SessionId: id, ClientRequestId: dbtest.ID(t), FirstMessage: "canary-third"}).Session
	e.next(c)
	call(t, a.DeleteSession, &pb.DeleteSessionRequest{OrganizationId: org, SessionId: next.SessionId})
	fails(t, connect.CodeInvalidArgument, a.CreateSession, e.creation(strings.Repeat("canary-long", 1<<17)))

	want := []string{"credential_registered", "message_sent", "mode_changed", "session_created", "session_deleted", "session_restarted_from_transcript", "session_resumed", "session_resumed", "turn_cancelled"}
	type event struct {
		Event      string         `json:"event"`
		User       string         `json:"distinct_id"`
		Properties map[string]any `json:"properties"`
	}
	var got []string
	e.eventually("the analytics events", func() bool {
		got = nil
		for line := range strings.Lines(e.posthog.String()) {
			var v event
			if json.Unmarshal([]byte(line), &v) != nil {
				return false
			}
			got = append(got, v.Event)
			allowed := map[string][]string{"session_created": {"guest_os", "vendor"}, "mode_changed": {"permission_mode"}, "credential_registered": {"kind", "scope"}}[v.Event]
			for name := range v.Properties {
				if name != "$groups" && !slices.Contains(allowed, name) {
					t.Fatal(v)
				}
			}
			if v.User != alice || v.Properties["$groups"].(map[string]any)["organization"] != org {
				t.Fatal(v)
			}
		}
		slices.Sort(got)
		return slices.Equal(got, want)
	})
	var data metricdata.ResourceMetrics
	if err := e.metrics.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"logs": e.logs.String(), "metrics": fmt.Sprint(data), "analytics": e.posthog.String()} {
		if i := strings.Index(strings.ToLower(text), "canary"); i >= 0 {
			t.Fatal(name, text[max(0, i-200):min(len(text), i+100)])
		}
		for _, value := range []string{apiKey, "fake-machine-token", "/push/alice"} {
			if strings.Contains(text, value) {
				t.Fatal(name, value)
			}
		}
	}
	if len(e.logs.records("sandrun_call")) == 0 || len(e.logs.records("rpc")) == 0 {
		t.Fatal("no records")
	}
}
