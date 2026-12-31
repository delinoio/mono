// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
)

func lost(sandrunfake.Call) error {
	return connect.NewError(connect.CodeUnavailable, errors.New("connection lost"))
}

// recovering turns on the recovery job.
func recovering(e *env) { e.options.Intervals.Startup = 30 * time.Millisecond }

// settle moves the attempt of the intents out of the settle delay.
func (e *env) settle() {
	e.exec("UPDATE session_creation_intents SET attempted_at=attempted_at-interval '61 seconds'")
}

func TestCreateRepeats(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	req := e.creation("hello")
	c := e.as(alice)
	first := call(t, c.CreateSession, req).Session
	if guests := e.fake.Guests(); len(guests) != 1 || guests[0].ClientRequestID() != first.SessionId {
		t.Fatalf("expected one SandRun creation keyed by the SandCrew session ID %q", first.SessionId)
	}
	if again := call(t, c.CreateSession, req).Session; again.SessionId != first.SessionId {
		t.Fatal(again)
	}
	other := proto.CloneOf(req)
	other.FirstMessage = "other"
	fails(t, connect.CodeInvalidArgument, c.CreateSession, other)
	// The same ID of another user is another request.
	if s := call(t, e.as(carol).CreateSession, req).Session; s.SessionId == first.SessionId {
		t.Fatal(s)
	}
	// The first result stays also when the checks would fail now.
	call(t, c.creds.DeleteVendorCredential, &pb.DeleteVendorCredentialRequest{OrganizationId: e.org, VendorCredentialId: scalar[string](e, "SELECT vendor_credential_id::text FROM vendor_credentials")})
	if again := call(t, c.CreateSession, req).Session; again.SessionId != first.SessionId {
		t.Fatal(again)
	}
	if n := len(e.fake.Calls("CreateDevSession")); n != 2 || e.count("session_creation_intents") != 0 {
		t.Fatal(n)
	}
	fails(t, connect.CodeFailedPrecondition, c.CreateSession, e.creation("no credential"))
}

func TestConcurrentCreate(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	e.fake.Before("CreateDevSession", func(context.Context, sandrunfake.Call) error { time.Sleep(100 * time.Millisecond); return nil })
	req := e.creation("hello")
	ids := make(chan string, 8)
	for range cap(ids) {
		go func() {
			for {
				res, err := e.as(alice).CreateSession(context.Background(), connect.NewRequest(req))
				if err == nil {
					ids <- res.Msg.Session.SessionId
					return
				}
				if code := connect.CodeOf(err); code != connect.CodeUnavailable && code != connect.CodeResourceExhausted {
					ids <- err.Error()
					return
				}
				// A call that waits for the first one costs rate limit tokens.
				time.Sleep(200 * time.Millisecond)
				if e.count("sessions") == 1 {
					ids <- scalar[string](e, "SELECT session_id::text FROM sessions")
					return
				}
			}
		}()
	}
	first := <-ids
	for range cap(ids) - 1 {
		if id := <-ids; id != first {
			t.Fatal(id, first)
		}
	}
	if len(e.fake.Guests()) != 1 {
		t.Fatal("more than one dev session")
	}
}

func TestCreateValidation(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	foreign := call(t, e.as(bob).creds.SetSessionSecret, &pb.SetSessionSecretRequest{OrganizationId: e.org, Name: "B", Value: "v"}).Secret.SessionSecretId
	for name, change := range map[string]func(*pb.CreateSessionRequest){
		"request ID": func(r *pb.CreateSessionRequest) { r.ClientRequestId = "x" },
		"vendor":     func(r *pb.CreateSessionRequest) { r.Vendor = 0 },
		"profile":    func(r *pb.CreateSessionRequest) { r.RunnerProfileId = dbtest.ID(t) },
		"message":    func(r *pb.CreateSessionRequest) { r.FirstMessage = "" },
		"label":      func(r *pb.CreateSessionRequest) { r.Label = strings.Repeat("é", 101) },
		"secret":     func(r *pb.CreateSessionRequest) { r.SessionSecretIds = []string{foreign} },
		"option":     func(r *pb.CreateSessionRequest) { r.ConfigOptions = []*pb.ConfigOptionSelection{{}} },
	} {
		t.Run(name, func(t *testing.T) {
			fails(t, connect.CodeInvalidArgument, e.as(alice).CreateSession, e.creation("hi", change))
		})
	}
	// The profile stays in the list, but SandRun does not return it any more.
	e.fake.SetProfiles(e.org)
	fails(t, connect.CodeInvalidArgument, e.as(bob).CreateSession, e.creation("hi"))
	if e.count("sessions")+e.count("session_creation_intents") != 0 || len(e.fake.Calls("CreateDevSession")) != 0 {
		t.Fatal("a rejected request left something")
	}
}

func TestCreateRejected(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	for msg, want := range map[string]string{
		"the per-user dev session limit of the organization is reached": "You have reached the session limit of this organization. Delete a session or ask an administrator.",
		"rate limit exceeded; retry in 2 s":                             "SandRun is busy.",
	} {
		req := e.creation("hello")
		e.fake.Before("CreateDevSession", func(context.Context, sandrunfake.Call) error {
			return connect.NewError(connect.CodeResourceExhausted, errors.New(msg))
		})
		if got := fails(t, connect.CodeResourceExhausted, e.as(alice).CreateSession, req); !strings.Contains(got, want) {
			t.Fatal(got)
		}
		if e.count("session_creation_intents") != 0 || e.count("sessions") != 0 {
			t.Fatal("left")
		}
		e.fake.Before("CreateDevSession", nil)
		s := call(t, e.as(alice).CreateSession, req).Session
		call(t, e.as(alice).DeleteSession, &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: s.SessionId})
	}
	if n := len(e.fake.Guests()); n != 2 {
		t.Fatal(n)
	}
}

func TestLostReplyIsAdopted(t *testing.T) {
	t.Parallel()
	for _, by := range []string{"job", "retry"} {
		t.Run(by, func(t *testing.T) {
			e := newEnv(t).setup()
			// Other dev sessions fill more than one page of the lookup.
			for range 3 {
				e.create(alice, "other")
			}
			e.fake.After("CreateDevSession", lost)
			req := e.creation("hello")
			fails(t, connect.CodeUnavailable, e.as(alice).CreateSession, req)
			if msg := fails(t, connect.CodeUnavailable, e.as(alice).CreateSession, req); !strings.Contains(msg, "The session is still being created. Try again in a moment.") {
				t.Fatal(msg)
			}
			if len(e.fake.Calls("ListDevSessions")) != 0 {
				t.Fatal("a read before the settle delay")
			}
			e.stop()
			if by == "job" {
				recovering(e)
			}
			e.settle()
			e.start()
			if by == "job" {
				// The recovery counts its result after it commits the session.
				e.eventually("the adoption", func() bool {
					return e.count("sessions") == 4 && e.metric("session_creation_recoveries", "ADOPTED") == 1
				})
			}
			s := call(t, e.as(alice).CreateSession, req).Session
			if again := call(t, e.as(alice).CreateSession, req).Session; again.SessionId != s.SessionId || e.guest(s.SessionId).Label() != "sandcrew "+s.SessionId {
				t.Fatal(again)
			}
			if len(e.fake.Calls("CreateDevSession")) != 4 || len(e.fake.Calls("DeleteDevSession")) != 0 || e.count("sessions") != 4 || e.count("session_creation_intents") != 0 {
				t.Fatal("adoption")
			}
			if e.metric("session_creation_recoveries", "ADOPTED") != 1 || len(e.logs.records("session_creation_resolved")) != 1 {
				t.Fatal("record")
			}
			if n := scalar[int](e, "SELECT count(*) FROM pending_inputs WHERE session_id=$1", s.SessionId); n != 1 {
				t.Fatal(n)
			}
		})
	}
}

// An adopted dev session that already ended ends the session.
func TestAdoptEnded(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	e.fake.After("CreateDevSession", lost)
	req := e.creation("hello")
	fails(t, connect.CodeUnavailable, e.as(alice).CreateSession, req)
	e.fake.Guests()[0].End(sandrunv1.RequestState_REQUEST_STATE_EXPIRED, sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT)
	e.settle()
	if s := call(t, e.as(alice).CreateSession, req).Session; s.State != ended || s.EndReason != pb.SessionEndReason_SESSION_END_REASON_QUEUE_EXPIRED {
		t.Fatal(s)
	}
}

func TestLostRequestIsRepeated(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	e.fake.Before("CreateDevSession", func(context.Context, sandrunfake.Call) error { return lost(sandrunfake.Call{}) })
	req := e.creation("hello")
	fails(t, connect.CodeUnavailable, e.as(alice).CreateSession, req)
	e.fake.Before("CreateDevSession", nil)
	fails(t, connect.CodeUnavailable, e.as(alice).CreateSession, req)
	e.settle()
	// An unavailable lookup keeps the intent.
	e.fake.Before("ListDevSessions", func(context.Context, sandrunfake.Call) error { return lost(sandrunfake.Call{}) })
	fails(t, connect.CodeUnavailable, e.as(alice).CreateSession, req)
	if e.count("session_creation_intents") != 1 {
		t.Fatal("intent")
	}
	e.fake.Before("ListDevSessions", nil)
	call(t, e.as(alice).CreateSession, req)
	if len(e.fake.Guests()) != 1 || e.count("session_creation_intents") != 0 || e.metric("session_creation_recoveries", "NOT_CREATED") != 1 {
		t.Fatal("not repeated once")
	}
}

func TestMemberLeftDuringCreation(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	e.fake.After("CreateDevSession", lost)
	fails(t, connect.CodeUnavailable, e.as(carol).CreateSession, e.creation("hello"))
	e.stop()
	e.settle()
	recovering(e)
	// The membership itself stays, because the reconciliation would delete the
	// intent before the recovery reads SandRun.
	e.fake.Before("ListDevSessions", func(context.Context, sandrunfake.Call) error {
		return connect.NewError(connect.CodeNotFound, errors.New("organization not found"))
	})
	e.start()
	e.eventually("the cleanup", func() bool { return e.metric("session_creation_recoveries", "MEMBER_LEFT") == 1 })
	if e.count("session_creation_intents") != 0 || e.count("sessions") != 0 {
		t.Fatal("left")
	}
}

// A dev session ID that another session holds makes the commit fail for good.
func TestCommitRejected(t *testing.T) {
	t.Parallel()
	e := newEnv(t, recovering).setup()
	var deletes atomic.Int32
	e.fake.Before("DeleteDevSession", func(context.Context, sandrunfake.Call) error {
		if deletes.Add(1) <= 2 {
			return lost(sandrunfake.Call{})
		}
		return nil
	})
	e.exec(`CREATE FUNCTION reject() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RAISE check_violation; END'`)
	e.exec("CREATE TRIGGER reject BEFORE INSERT ON sessions FOR EACH ROW EXECUTE FUNCTION reject()")
	req := e.creation("hello")
	fails(t, connect.CodeInternal, e.as(alice).CreateSession, req)
	// The cleanup counts its result after it deletes the intent, so wait for both.
	e.eventually("the cleanup", func() bool {
		return e.count("session_creation_intents") == 0 && e.metric("session_creation_recoveries", "CLEANED_UP") == 1
	})
	g := e.fake.Guests()
	if len(g) != 1 || g[0].State() != sandrunv1.RequestState_REQUEST_STATE_ENDED || deletes.Load() != 3 {
		t.Fatal(len(g), deletes.Load())
	}
	e.exec("DROP TRIGGER reject ON sessions")
	call(t, e.as(alice).CreateSession, req)
}

// A commit that fails for the moment leaves the intent, and the recovery
// adopts the dev session.
func TestCommitInterrupted(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	e.exec(`CREATE FUNCTION fail() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RAISE lock_not_available; END'`)
	e.exec("CREATE TRIGGER fail BEFORE INSERT ON sessions FOR EACH ROW EXECUTE FUNCTION fail()")
	req := e.creation("hello")
	fails(t, connect.CodeUnavailable, e.as(alice).CreateSession, req)
	e.exec("DROP TRIGGER fail ON sessions")
	e.settle()
	call(t, e.as(alice).CreateSession, req)
	if len(e.fake.Guests()) != 1 || len(e.fake.Calls("DeleteDevSession")) != 0 {
		t.Fatal("not adopted")
	}
}

// A server that stopped between the intent and the attempt called nothing.
func TestIntentWithoutAttempt(t *testing.T) {
	t.Parallel()
	for _, by := range []string{"retry", "job"} {
		t.Run(by, func(t *testing.T) {
			e := newEnv(t).setup()
			e.fake.Before("CreateDevSession", func(context.Context, sandrunfake.Call) error { return lost(sandrunfake.Call{}) })
			req := e.creation("hello")
			fails(t, connect.CodeUnavailable, e.as(alice).CreateSession, req)
			e.fake.Before("CreateDevSession", nil)
			e.stop()
			e.exec("UPDATE session_creation_intents SET attempted_at=NULL")
			before := len(e.fake.Calls("CreateDevSession"))
			if by == "job" {
				recovering(e)
			}
			e.start()
			if by == "job" {
				// The recovery counts its result after it deletes the intent.
				e.eventually("the deletion", func() bool {
					return e.count("session_creation_intents") == 0 && e.metric("session_creation_recoveries", "NOT_CREATED") == 1
				})
				if len(e.fake.Calls("CreateDevSession")) != before || e.count("sessions") != 0 {
					t.Fatal("the job created something")
				}
			}
			call(t, e.as(alice).CreateSession, req)
			if len(e.fake.Calls("CreateDevSession")) != before+1 || len(e.fake.Calls("ListDevSessions")) != 0 || len(e.fake.Guests()) != 1 ||
				e.count("session_creation_intents") != 0 || e.metric("session_creation_recoveries", "NOT_CREATED") != 1 {
				t.Fatal("resolution")
			}
		})
	}
}

// inputBytes returns the message whose complete inbox file has the size.
func inputBytes(t *testing.T, unit string, size int, restart bool) string {
	t.Helper()
	measure := func(text string) int {
		in := &pb.BridgeInput{InputId: dbtest.ID(t), CreateTime: seconds(), Input: &pb.BridgeInput_Prompt{Prompt: &pb.PromptInput{Text: text}}}
		if restart {
			in.GetPrompt().Text = "The transcript of the previous session is in the file `.sandcrew/previous-session.md` in the workspace. Read it to continue the work. The workspace is otherwise empty.\n\n" + text
			in.GetPrompt().AttachmentPath = proto.String(".sandcrew/previous-session.md")
		}
		raw, err := protojson.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		return len(compactJSON(t, raw))
	}
	base := measure("a") - 1
	per := measure(unit+"a") - base - 1
	n := (size - base) / per
	return strings.Repeat(unit, n) + strings.Repeat("a", size-base-n*per)
}

func TestPromptSize(t *testing.T) {
	t.Parallel()
	const limit = 1 << 20
	e := newEnv(t).setup()
	c := e.manual()
	s, m := e.idleSession(c)
	call(t, e.as(alice).CancelTurn, &pb.CancelTurnRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: dbtest.ID(t)})
	m.emit(accepted(m.g.TakeInput(t.Context()).InputId))
	e.reach(s.SessionId, waiting)
	old := e.create(alice, "previous")
	e.guest(old.SessionId).End(sandrunv1.RequestState_REQUEST_STATE_FAILED, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST)
	e.reach(old.SessionId, ended)

	user := 0
	for name, unit := range map[string]string{"ascii": "a", "escapes": "\n", "control": "\x01", "multi-byte": "한"} {
		for _, size := range []int{limit - 1, limit, limit + 1} {
			t.Run(fmt.Sprint(name, size), func(t *testing.T) {
				// Each case has a fresh rate limit.
				user++
				who := fmt.Sprint("user-", user)
				e.fake.SetMember(e.org, who, sandrunv1.Role_ROLE_MEMBER)
				sessions, intents, inputs, records := e.count("sessions"), e.count("session_creation_intents"), e.count("pending_inputs"), e.count("input_idempotency")
				req := e.creation(inputBytes(t, unit, size, false))
				messageID := dbtest.ID(t)
				message := &pb.SendMessageRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: messageID, Text: req.FirstMessage}
				restart := &pb.RestartSessionFromTranscriptRequest{OrganizationId: e.org, SessionId: old.SessionId, ClientRequestId: dbtest.ID(t), FirstMessage: inputBytes(t, unit, size, true)}
				if size > limit {
					before := len(e.fake.Calls("CreateDevSession", "ListDevSessionProfiles"))
					for _, msg := range []string{
						fails(t, connect.CodeInvalidArgument, e.as(who).CreateSession, req),
						fails(t, connect.CodeInvalidArgument, e.as(alice).SendMessage, message),
						fails(t, connect.CodeInvalidArgument, e.as(alice).RestartSessionFromTranscript, restart),
					} {
						if len(msg) > 200 {
							t.Fatal("the error quotes the prompt")
						}
					}
					if len(e.fake.Calls("CreateDevSession", "ListDevSessionProfiles")) != before || e.count("sessions") != sessions || e.count("session_creation_intents") != intents ||
						e.count("pending_inputs") != inputs || e.count("input_idempotency") != records {
						t.Fatal("a rejected prompt left something")
					}
					// The IDs are still unused.
					req.FirstMessage, message.Text = "short", "short"
				}
				created := call(t, e.as(who).CreateSession, req).Session
				first := e.next(c)
				hold := e.guestInput(created.SessionId, first)
				if size <= limit && len(hold) != size {
					t.Fatal(len(hold), size)
				}
				sentText := message.Text
				one := call(t, e.as(alice).SendMessage, message)
				message.Text = strings.Repeat("x", 2*limit)
				if again := call(t, e.as(alice).SendMessage, message); !proto.Equal(one, again) {
					t.Fatal("first result")
				}
				in := m.g.TakeInput(t.Context())
				if in.GetInputId() != one.GetInputId() || in.GetPrompt().GetText() != sentText {
					t.Fatal("the bridge received a different input than the receipt")
				}
				if size <= limit {
					raw := scalar[[]byte](e, "SELECT encoded_input FROM pending_inputs WHERE input_id=$1", in.InputId)
					if len(raw) != size {
						t.Fatalf("stored input has %d bytes, want %d", len(raw), size)
					}
				}
				m.emit(accepted(in.InputId), turnEnded(), activity(idle))
				e.reach(s.SessionId, waiting)
			})
		}
	}
}

func TestPromptReceiptDeliveryAcrossVersions(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	c := e.manual()
	s := e.create(alice, "synthetic initial prompt")
	m := e.next(c)
	initialID := scalar[string](e, "SELECT input_id::text FROM pending_inputs WHERE session_id=$1", s.SessionId)
	client := e.as(alice)
	send := func(text string) (*pb.SendMessageRequest, string) {
		req := &pb.SendMessageRequest{
			OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: dbtest.ID(t), Text: text,
		}
		receipt := call(t, client.SendMessage, req)
		if receipt.GetInputId() == "" || receipt.GetInputId() == req.ClientMessageId {
			t.Fatal("SendMessage did not return the inbox input ID")
		}
		return req, receipt.GetInputId()
	}
	legacy, legacyID := send("synthetic legacy prompt")
	// An earlier API writes the same inbox file and omits the receipt column.
	e.exec("UPDATE input_idempotency SET input_id=NULL WHERE session_id=$1 AND client_message_id=$2", s.SessionId, legacy.ClientMessageId)
	if reply := call(t, client.SendMessage, legacy); reply.GetInputId() != "" {
		t.Fatal("a legacy retry returned an unknown input ID")
	}
	full, fullID := send(inputBytes(t, "a", 1<<20, false))

	stored := make(map[string][]byte)
	for _, inputID := range []string{initialID, legacyID, fullID} {
		raw := scalar[[]byte](e, "SELECT encoded_input FROM pending_inputs WHERE input_id=$1", inputID)
		// The inbox schema is unchanged and strict decoding still works.
		var input pb.BridgeInput
		if err := protojson.Unmarshal(raw, &input); err != nil || input.GetInputId() != inputID {
			t.Fatalf("invalid persisted input envelope: %v", err)
		}
		stored[inputID] = raw
	}

	event := hello(1)
	event.GetHello().ProtocolVersion.Minor = pb.BridgePromptCorrelationMinor
	m.emit(event)
	e.eventually("all three prompt inbox files", func() bool {
		return len(m.g.Files(".sandcrew/inbox")) == len(stored)
	})
	for inputID, raw := range stored {
		wire := m.g.File(".sandcrew/inbox/" + inputID + ".json")
		if !slices.Equal(wire, raw) {
			t.Fatal("delivery changed an inbox file")
		}
	}
	if len(stored[fullID]) != 1<<20 {
		t.Fatal("expected a maximum-size inbox file")
	}
	queued := &pb.BridgeEvent{Event: &pb.BridgeEvent_PromptQueued{
		PromptQueued: &pb.PromptQueued{InputId: fullID},
	}}
	stop := &pb.BridgeEvent{Event: &pb.BridgeEvent_InputAccepted{
		InputAccepted: &pb.InputAccepted{InputId: dbtest.ID(t), DroppedQueuedPrompts: true},
	}}
	start := heard("synthetic legacy prompt")
	start.GetUserMessageChunk().PromptInputId = legacyID
	m.emit(start, accepted(fullID), queued, stop)
	e.eventually("accepted prompt removed from pending inputs", func() bool {
		return scalar[int](e, "SELECT count(*) FROM pending_inputs WHERE input_id=$1", fullID) == 0
	})
	if reply := call(t, client.SendMessage, full); reply.GetInputId() != fullID {
		t.Fatal("retry did not return the original ID after the input was accepted")
	}
	transcript := call(t, client.ListSessionEvents, &pb.ListSessionEventsRequest{
		OrganizationId: e.org, SessionId: s.SessionId,
	}).GetEvents()
	if !slices.ContainsFunc(transcript, func(event *pb.TranscriptEvent) bool {
		return event.GetPromptQueued().GetInputId() == fullID
	}) || !slices.ContainsFunc(transcript, func(event *pb.TranscriptEvent) bool {
		return proto.Equal(event.GetInputAccepted(), stop.GetInputAccepted())
	}) || !slices.ContainsFunc(transcript, func(event *pb.TranscriptEvent) bool {
		return event.GetUserMessageChunk().GetPromptInputId() == legacyID
	}) {
		t.Fatal("the transcript did not preserve the input correlation events")
	}
}

// guestInput starts the bridge of a session and returns the raw inbox file.
func (e *env) guestInput(session string, m manual) []byte {
	e.t.Helper()
	m.emit(hello(1))
	var names []string
	e.eventually("the inbox file", func() bool { names = m.g.Files(".sandcrew/inbox"); return len(names) == 1 })
	data := m.g.File(".sandcrew/inbox/" + names[0])
	stored := scalar[[]byte](e, "SELECT encoded_input FROM pending_inputs WHERE session_id=$1", session)
	if !slices.Equal(data, stored) || len(data) > 1<<20 {
		e.t.Fatal("the delivered bytes differ from the checked bytes")
	}
	return data
}

// execBytes sets secrets of the user so that the complete exec request of a
// session has the size. The last secret absorbs the difference.
func (e *env) execBytes(user string, credential int, size int) []string {
	e.t.Helper()
	c := e.as(user).creds
	if credential > 0 {
		call(e.t, c.SetVendorCredential, &pb.SetVendorCredentialRequest{OrganizationId: e.org, Scope: 2, Vendor: claude, Kind: 1, Value: []byte(strings.Repeat("c", credential))})
	} else {
		credential = len(apiKey)
	}
	workspace := e.fake.Workspace(e.org)
	env := map[string]string{"SANDCREW_SESSION_ID": dbtest.ID(e.t), "SANDCREW_VENDOR_CREDENTIAL": strings.Repeat("c", credential)}
	env[pb.BridgeControlKeyEnv] = strings.Repeat("k", 43)
	env[pb.BridgeStartDigestEnv] = pb.BridgeStartDigest(nil)
	measure := func() int {
		return proto.Size(&sandrunv1.ExecDevSessionRequest{Env: env, WorkingDirectory: workspace,
			Command: []string{workspace + "/.sandcrew/bin/sandcrew-bridge", "run", "--state-dir", workspace + "/.sandcrew"}})
	}
	var ids []string
	for i := 0; ; i++ {
		name := fmt.Sprintf("CANARY_NAME_%d", i)
		env[name] = strings.Repeat("s", 32<<10)
		over := measure() - size
		if over > 0 {
			env[name] = env[name][:len(env[name])-over]
			// A shorter value can have a shorter length prefix.
			env[name] += strings.Repeat("s", size-measure())
		}
		ids = append(ids, call(e.t, c.SetSessionSecret, &pb.SetSessionSecretRequest{OrganizationId: e.org, Name: name, Value: env[name]}).Secret.SessionSecretId)
		if over >= 0 {
			if measure() != size {
				e.t.Fatal(measure(), size)
			}
			return ids
		}
	}
}

func TestExecSizeAtCreate(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	const limit = 256 << 10
	e := newEnv(t, captureDefaultLogs).setup()
	c := e.manual()
	for i, credential := range []int{100_000, 150_000} {
		for _, size := range []int{limit, limit + 1} {
			for _, workspace := range []string{"/work", "/home/dev/" + strings.Repeat("w", 100+i)} {
				t.Run(fmt.Sprint(credential, size, len(workspace)), func(t *testing.T) {
					who := fmt.Sprint(t.Name())
					e.fake.SetMember(e.org, who, sandrunv1.Role_ROLE_MEMBER)
					p := sandrunfake.Profile(e.profile)
					p.WorkspacePath = workspace
					e.fake.SetProfiles(e.org, p)
					ids := e.execBytes(who, credential, size)
					req := e.creation("hi", func(r *pb.CreateSessionRequest) { r.SessionSecretIds = ids })
					if size > limit {
						before, count := len(e.fake.Calls("CreateDevSession")), e.metric("bridge_exec_too_large", "CREATE")
						msg := fails(t, connect.CodeInvalidArgument, e.as(who).CreateSession, req)
						if !strings.HasSuffix(msg, "The selected secrets and the credential are too large to start a session. Remove a secret or shorten a value.") {
							t.Fatal(msg)
						}
						if len(e.fake.Calls("CreateDevSession")) != before || e.metric("bridge_exec_too_large", "CREATE") != count+1 || e.count("session_creation_intents") != 0 {
							t.Fatal("rejection")
						}
						// The request ID is still unused, and a shorter request passes.
						req.SessionSecretIds = ids[1:]
					}
					s := call(t, e.as(who).CreateSession, req).Session
					m := e.next(c)
					got := proto.Size(&sandrunv1.ExecDevSessionRequest{Command: m.x.Command, Env: m.x.Env, WorkingDirectory: m.x.Dir})
					if size == limit && got != limit {
						t.Fatal(got)
					}
					// The restart checks the current values of the same secrets.
					m.g.End(sandrunv1.RequestState_REQUEST_STATE_FAILED, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST)
					e.reach(s.SessionId, ended)
					restart := &pb.RestartSessionFromTranscriptRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientRequestId: dbtest.ID(t), FirstMessage: "again"}
					if size > limit {
						e.exec("INSERT INTO session_secret_selections VALUES($1,$2)", s.SessionId, ids[0])
						fails(t, connect.CodeInvalidArgument, e.as(who).RestartSessionFromTranscript, restart)
						call(t, e.as(who).creds.DeleteSessionSecret, &pb.DeleteSessionSecretRequest{OrganizationId: e.org, SessionSecretId: ids[0]})
					}
					call(t, e.as(who).RestartSessionFromTranscript, restart)
					e.next(c)
				})
			}
		}
	}
	for _, r := range e.logs.records("bridge_exec_too_large") {
		if r["phase"] != "CREATE" || r["size"].(float64) != limit+1 || r["vendor_credential_id"] == nil || len(r["session_secret_ids"].([]any)) == 0 {
			t.Fatal(r)
		}
	}
	if strings.Contains(e.logs.String(), "CANARY_NAME") {
		t.Fatal("a secret name in the logs")
	}
	// The subtotal of the secrets has its own limit.
	who := "subtotal"
	e.fake.SetMember(e.org, who, sandrunv1.Role_ROLE_MEMBER)
	ids := e.execBytes(who, 10, 200<<10)
	fails(t, connect.CodeInvalidArgument, e.as(who).CreateSession, e.creation("hi", func(r *pb.CreateSessionRequest) { r.SessionSecretIds = ids }))
}

// A value that grew after the creation stops the start of the bridge.
func TestExecSizeAtStart(t *testing.T) {
	t.Parallel()
	const limit = 256 << 10
	for _, phase := range []string{"START", "RESUME"} {
		for _, removed := range []bool{false, true} {
			t.Run(fmt.Sprint(phase, removed), func(t *testing.T) {
				e := newEnv(t).setup()
				c := e.manual()
				ids := e.execBytes(alice, 100_000, limit)
				resume := phase == "RESUME"
				if !resume {
					e.fake.Auto(false, true, true)
				}
				s := e.create(alice, "hi", func(r *pb.CreateSessionRequest) { r.SessionSecretIds = ids })
				g := e.guest(s.SessionId)
				var m manual
				if resume {
					m = e.next(c)
					boot(g, m.x)
					m.emit(accepted(g.TakeInput(t.Context()).InputId), says("before"), turnEnded(), activity(idle))
					e.reach(s.SessionId, waiting)
					e.pause(s.SessionId)
					g.Forget(m.x)
				}
				call(t, e.as(alice).creds.SetVendorCredential, &pb.SetVendorCredentialRequest{OrganizationId: e.org, Scope: 2, Vendor: claude, Kind: 1, Value: []byte(strings.Repeat("c", 100_001))})
				if removed {
					call(t, e.as(alice).creds.DeleteSessionSecret, &pb.DeleteSessionSecretRequest{OrganizationId: e.org, SessionSecretId: ids[0]})
				}
				execs := len(e.fake.Calls("ExecDevSession"))
				if resume {
					call(t, e.as(alice).ResumeSession, &pb.ResumeSessionRequest{OrganizationId: e.org, SessionId: s.SessionId})
				} else {
					g.SetState(sandrunv1.RequestState_REQUEST_STATE_RUNNING)
				}
				if removed {
					m := e.next(c)
					if m.x.Env["CANARY_NAME_0"] != "" || m.x.Env["CANARY_NAME_1"] == "" {
						t.Fatal("environment")
					}
					return
				}
				want := pb.SessionEndReason_SESSION_END_REASON_START_FAILED
				if resume {
					want = pb.SessionEndReason_SESSION_END_REASON_AGENT_EXITED
				}
				if got := e.reason(s.SessionId); got != want {
					t.Fatal(got)
				}
				e.eventually("the deletion", func() bool { return g.State() == sandrunv1.RequestState_REQUEST_STATE_ENDED })
				records := e.logs.records("bridge_exec_too_large")
				if len(e.fake.Calls("ExecDevSession")) != execs || len(records) != 1 || records[0]["phase"] != phase || records[0]["size"].(float64) != limit+1 || e.metric("bridge_exec_too_large", phase) != 1 {
					t.Fatal(records)
				}
				if events := e.events(alice, s.SessionId); resume && len(events) != 10 {
					t.Fatal(len(events))
				}
			})
		}
	}
}
