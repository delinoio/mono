// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
)

const authFile = ".sandcrew/codex-home/auth.json"

const (
	organizationScope = pb.CredentialScope_CREDENTIAL_SCOPE_ORGANIZATION
	userScope         = pb.CredentialScope_CREDENTIAL_SCOPE_USER
	codexAuthJSON     = pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON
)

type stored struct {
	value, updater     string
	generation, source int
	set                time.Time
}

// credential reads and decrypts the Codex credential of an owner (empty for the organization).
func (e *env) credential(user string) stored {
	e.t.Helper()
	var v stored
	var id string
	var sealed secrets.Sealed
	if err := e.db.Pool.QueryRow(e.t.Context(), `SELECT vendor_credential_id::text,ciphertext,key_id,user_generation,update_source,value_set_at,updated_by_user_id
 FROM vendor_credentials WHERE vendor=$1 AND coalesce(owner_user_id,'')=$2`, codex, user).Scan(&id, &sealed.Ciphertext, &sealed.KeyID, &v.generation, &v.source, &v.set, &v.updater); err != nil {
		e.t.Fatal(err)
	}
	raw, err := e.config.Keys.Open(sealed, secrets.Binding{OrganizationID: e.org, OwnerUserID: user, Kind: secrets.VendorCredential, EntityID: id})
	if err != nil {
		e.t.Fatal(err)
	}
	v.value = string(raw)
	return v
}

func (e *env) setCodex(user, value string) {
	e.t.Helper()
	call(e.t, e.as(user).creds.SetVendorCredential, &pb.SetVendorCredentialRequest{OrganizationId: e.org, Scope: userScope, Vendor: codex, Kind: codexAuthJSON, Value: []byte(value)})
}

// seedLegacyCodex represents a row saved before Codex sign-in became user-only.
func (e *env) seedLegacyCodex() string {
	e.t.Helper()
	id := dbtest.ID(e.t)
	sealed := e.config.Keys.Seal([]byte(token("legacy")), secrets.Binding{OrganizationID: e.org, Kind: secrets.VendorCredential, EntityID: id})
	e.exec(`INSERT INTO vendor_credentials (vendor_credential_id,organization_id,scope,vendor,kind,ciphertext,key_id,updated_by_user_id)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, id, e.org, organizationScope, codex, codexAuthJSON, sealed.Ciphertext, sealed.KeyID, bob)
	return id
}

func (e *env) ciphertext(id string) string {
	e.t.Helper()
	return scalar[string](e, "SELECT encode(ciphertext,'hex') FROM vendor_credentials WHERE vendor_credential_id=$1", id)
}

func codexSession(r *pb.CreateSessionRequest) { r.Vendor = codex }

func token(name string) string { return fmt.Sprintf(`{"tokens":"canary-token-%s"}`, name) }

// refresh changes the file in the guest and reports it, like Codex does.
func (m manual) refresh(value string) {
	m.g.SetFile(authFile, []byte(value))
	m.reportRefresh()
}

func (m manual) reportRefresh() {
	m.g.EmitStdoutOnly(m.x, &pb.BridgeEvent{Event: &pb.BridgeEvent_CredentialUpdate{CredentialUpdate: &pb.CredentialUpdate{Kind: codexAuthJSON, Revision: 1}}})
}

func TestLegacyOrganizationCredential(t *testing.T) {
	e := newEnv(t).setup()
	set := func(kind pb.VendorCredentialKind, value string) *pb.SetVendorCredentialRequest {
		return &pb.SetVendorCredentialRequest{OrganizationId: e.org, Scope: organizationScope, Vendor: codex, Kind: kind, Value: []byte(value)}
	}
	const apiKeyKind = pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_API_KEY
	fails(t, connect.CodeInvalidArgument, e.as(bob).creds.SetVendorCredential, set(codexAuthJSON, token("rejected")))
	fails(t, connect.CodePermissionDenied, e.as(carol).creds.SetVendorCredential, set(codexAuthJSON, token("rejected")))
	if scalar[int](e, "SELECT count(*) FROM vendor_credentials WHERE vendor=$1", codex) != 0 {
		t.Fatal("a rejected write created a Codex credential")
	}

	legacy := e.seedLegacyCodex()
	// Guidance also applies when the obsolete value is no longer decryptable.
	e.exec("UPDATE vendor_credentials SET key_id='unavailable' WHERE vendor_credential_id=$1", legacy)
	e.restart()
	req := e.creation("hi", codexSession)
	before := len(e.fake.Calls())
	msg := fails(t, connect.CodeFailedPrecondition, e.as(carol).CreateSession, req)
	if !strings.Contains(msg, "organization Codex auth.json credential is no longer used") || !strings.Contains(msg, "Add your own Codex credential") {
		t.Fatal(msg)
	}
	calls := e.fake.Calls()[before:]
	if len(calls) != 1 || calls[0].RPC != "CheckProductAccess" || calls[0].User != carol || e.count("session_creation_intents") != 0 || e.count("sessions") != 0 {
		t.Fatal("a rejected session went beyond the membership check", calls)
	}

	list := call(t, e.as(bob).creds.ListVendorCredentials, &pb.ListVendorCredentialsRequest{OrganizationId: e.org}).Credentials
	if !slices.ContainsFunc(list, func(c *pb.VendorCredential) bool {
		return c.VendorCredentialId == legacy && c.Kind == codexAuthJSON
	}) {
		t.Fatal("legacy credential missing from the list", list)
	}
	replaced := call(t, e.as(bob).creds.SetVendorCredential, set(apiKeyKind, apiKey)).Credential
	if replaced.VendorCredentialId != legacy || replaced.Kind != apiKeyKind {
		t.Fatal("API key did not replace the legacy row", replaced)
	}
	c := e.manual()
	call(t, e.as(carol).CreateSession, req)
	if m := e.next(c); m.x.Env["SANDCREW_VENDOR_CREDENTIAL"] != apiKey || m.g.File(authFile) != nil {
		t.Fatal("organization API key was not used")
	}
	remove := &pb.DeleteVendorCredentialRequest{OrganizationId: e.org, VendorCredentialId: legacy}
	call(t, e.as(bob).creds.DeleteVendorCredential, remove)
	remove.VendorCredentialId = e.seedLegacyCodex()
	fails(t, connect.CodePermissionDenied, e.as(carol).creds.DeleteVendorCredential, remove)
	call(t, e.as(bob).creds.DeleteVendorCredential, remove)
	if scalar[int](e, "SELECT count(*) FROM vendor_credentials WHERE vendor=$1", codex) != 0 {
		t.Fatal("the legacy credential was not deleted")
	}
}

func TestLegacyOrganizationCredentialBridge(t *testing.T) {
	e := newEnv(t).setup()
	c := e.manual()
	legacy := e.seedLegacyCodex()
	ciphertext := e.ciphertext(legacy)
	e.setCodex(carol, token("personal"))
	active := e.create(carol, "hi", codexSession)
	m := e.next(c)
	boot(m.g, m.x)
	m.emit(accepted(m.g.TakeInput(t.Context()).InputId), activity(working), turnEnded(), activity(idle))
	e.reach(active.SessionId, waiting)
	e.fake.Auto(false, true, true)
	pending := e.create(carol, "hi", codexSession)
	g := e.guest(pending.SessionId)

	// Restore the bindings that these two sessions would have had before the policy change.
	e.stop()
	e.exec("UPDATE sessions SET vendor_credential_id=$1 WHERE session_id IN ($2,$3)", legacy, active.SessionId, pending.SessionId)
	e.start()
	g.SetState(devRunning)
	if reason := e.reason(pending.SessionId); reason != pb.SessionEndReason_SESSION_END_REASON_START_FAILED {
		t.Fatal(reason)
	}
	for _, call := range e.fake.Calls("WriteDevSessionFile", "ExecDevSession") {
		if call.Dev == g.ID() {
			t.Fatal("the queued legacy session provisioned the guest", call.RPC)
		}
	}
	// Confirm the restarted collector is attached and past any recovery reads.
	last := m.emit(says("collector attached"))
	e.eventually("legacy session event", func() bool { return e.sequence(active.SessionId) == int(last.Sequence) })
	reads := len(e.fake.Calls("ReadDevSessionFile"))
	m.reportRefresh()
	e.eventually("the skipped legacy refresh", func() bool { return len(e.logs.records("credential_update_skipped")) == 1 })
	if r := e.logs.records("credential_update_skipped")[0]; r["reason"] != "ORGANIZATION_CREDENTIAL" || r["session_id"] != active.SessionId {
		t.Fatal(r)
	}
	if len(e.fake.Calls("ReadDevSessionFile")) != reads || e.ciphertext(legacy) != ciphertext || e.metric("credential_update_failures") != 0 {
		t.Fatal("the skipped refresh touched the file or row, or counted a failure")
	}
	e.pause(active.SessionId)
	m.g.Forget(m.x)
	call(t, e.as(carol).SendMessage, e.message(active, "continue"))
	next := e.next(c)
	if next.g != m.g || next.x.ID == m.x.ID || string(next.g.File(authFile)) != token("personal") {
		t.Fatal("resume did not keep the existing guest credential")
	}
	boot(next.g, next.x)
	if in := next.g.TakeInput(t.Context()); in.GetPrompt().GetText() != "continue" {
		t.Fatal("the resumed bridge did not receive the message")
	}
}

func TestCredentialRefresh(t *testing.T) {
	e := newEnv(t).setup()
	c := e.manual()
	legacy := e.seedLegacyCodex()
	ciphertext := e.ciphertext(legacy)
	e.setCodex(alice, token("user-1"))
	old := e.create(alice, "hi", codexSession)
	a := e.next(c)
	if string(a.g.File(authFile)) != token("user-1") || a.x.Env["SANDCREW_VENDOR_CREDENTIAL"] != "" {
		t.Fatal("injection")
	}
	boot(a.g, a.x)
	e.eventually("the start", func() bool { return e.sequence(old.SessionId) == 6 })
	position := e.position(old.SessionId)
	last := e.credential(alice)
	for i := range 2 {
		want := token(fmt.Sprint("refresh-", i))
		a.refresh(want)
		e.eventually("the refresh", func() bool { return e.credential(alice).value == want })
		v := e.credential(alice)
		if v.generation != 1 || v.source != 2 || v.updater != alice || !v.set.After(last.set) {
			t.Fatal(v)
		}
		last = v
	}
	got := call(t, e.as(alice).creds.ListVendorCredentials, &pb.ListVendorCredentialsRequest{OrganizationId: e.org}).Credentials
	if !slices.ContainsFunc(got, func(c *pb.VendorCredential) bool {
		return c.Kind == codexAuthJSON && c.OwnerUserId == alice && c.UpdatedBy == pb.CredentialUpdateSource_CREDENTIAL_UPDATE_SOURCE_AGENT_REFRESH
	}) {
		t.Fatal(got)
	}
	// Invalid files change nothing.
	for i, bad := range []string{"[]", "", "{", `{"a":"` + strings.Repeat("x", 64<<10) + `"}`} {
		a.refresh(bad)
		e.eventually("the failure", func() bool { return e.metric("credential_update_failures") == int64(i+1) })
	}
	if e.credential(alice) != last {
		t.Fatal("an invalid file changed the credential")
	}
	// A user replaces the value, and a newer session refreshes it.
	e.setCodex(alice, token("user-2"))
	e.create(alice, "hi", codexSession)
	b := e.next(c)
	boot(b.g, b.x)
	b.refresh(token("newer"))
	e.eventually("the refresh of the newer session", func() bool { return e.credential(alice).value == token("newer") })
	a.refresh(token("stale"))
	e.eventually("the skipped refresh", func() bool { return len(e.logs.records("credential_update_skipped")) == 1 })
	if v := e.credential(alice); v.value != token("newer") || v.generation != 2 {
		t.Fatal(v)
	}
	if r := e.logs.records("credential_update_skipped")[0]; r["reason"] != "USER_REPLACED" || r["session_id"] != old.SessionId {
		t.Fatal(r)
	}
	// A deleted credential does not come back.
	id := scalar[string](e, "SELECT vendor_credential_id::text FROM vendor_credentials WHERE vendor=$1 AND owner_user_id=$2", codex, alice)
	call(t, e.as(alice).creds.DeleteVendorCredential, &pb.DeleteVendorCredentialRequest{OrganizationId: e.org, VendorCredentialId: id})
	b.refresh(token("deleted"))
	e.eventually("the skipped refresh", func() bool { return len(e.logs.records("credential_update_skipped")) == 2 })
	if e.logs.records("credential_update_skipped")[1]["reason"] != "DELETED" || scalar[int](e, "SELECT count(*) FROM vendor_credentials WHERE vendor=$1 AND owner_user_id=$2", codex, alice) != 0 {
		t.Fatal("deleted")
	}
	if e.ciphertext(legacy) != ciphertext {
		t.Fatal("a personal refresh changed the legacy organization credential")
	}
	if e.metric("credential_update_failures") != 4 || e.position(old.SessionId) != position {
		t.Fatal("a refresh changed the transcript or counted a skip")
	}
	if strings.Contains(e.logs.String(), "canary-token") {
		t.Fatal("content in the logs")
	}
}

func TestRepeatedCredentialRefreshDiagnosticsAreThrottled(t *testing.T) {
	e := newEnv(t).setup()
	e.options.Timing.BackoffMin, e.options.Timing.BackoffMax = 40*time.Millisecond, 160*time.Millisecond
	c := e.manual()
	e.setCodex(alice, token("initial"))
	s := e.create(alice, "hi", codexSession)
	m := e.next(c)
	boot(m.g, m.x)
	e.eventually("the bridge start", func() bool { return e.sequence(s.SessionId) == 6 })

	e.stop()
	e.start()
	last := m.emit(says("collector attached"))
	e.eventually("the collector attach", func() bool { return e.sequence(s.SessionId) == int(last.Sequence) })

	var mu sync.Mutex
	var readTimes []time.Time
	e.fake.Before("ReadDevSessionFile", func(context.Context, sandrunfake.Call) error {
		mu.Lock()
		defer mu.Unlock()
		readTimes = append(readTimes, time.Now())
		return nil
	})
	for i := range 50 {
		value := token(fmt.Sprintf("refresh-%02d", i))
		m.g.SetFile(authFile, []byte(value))
		m.reportRefresh()
	}
	final := token("refresh-49")
	e.eventually("all credential refresh diagnostics", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(readTimes) == 50
	})
	if got := e.credential(alice).value; got != final {
		t.Fatalf("final credential is %q, want %q", got, final)
	}

	mu.Lock()
	got := slices.Clone(readTimes)
	mu.Unlock()
	if len(got) != 50 {
		t.Fatalf("credential file read %d times, want 50", len(got))
	}
	for i := 1; i < len(got); i++ {
		if gap := got[i].Sub(got[i-1]); gap < 36*time.Millisecond {
			t.Fatalf("credential reads %d and %d were only %s apart", i, i+1, gap)
		}
	}
}

// The last refresh comes directly before the exit, whose end deletes the
// sandbox with the file.
func TestRefreshBeforeExit(t *testing.T) {
	e := newEnv(t).setup()
	c := e.manual()
	e.setCodex(alice, token("user"))
	s := e.create(alice, "hi", codexSession)
	m := e.next(c)
	boot(m.g, m.x)
	m.refresh(token("last"))
	m.emit(&pb.BridgeEvent{Event: &pb.BridgeEvent_AgentExited{AgentExited: &pb.AgentExited{}}})
	m.g.Exit(m.x, 0)
	e.reach(s.SessionId, ended)
	if v := e.credential(alice); v.value != token("last") {
		t.Fatal(v)
	}
}

// A user replacement always wins against a refresh of an older session.
func TestConcurrentReplacement(t *testing.T) {
	e := newEnv(t).setup()
	c := e.manual()
	e.setCodex(alice, token("user"))
	e.create(alice, "hi", codexSession)
	m := e.next(c)
	boot(m.g, m.x)
	for i := range 20 {
		var group sync.WaitGroup
		group.Go(func() { m.refresh(token(fmt.Sprint("agent-", i))) })
		want := token(fmt.Sprint("replacement-", i))
		e.setCodex(alice, want)
		group.Wait()
		if v := e.credential(alice); v.value != want {
			t.Fatal(v.value)
		}
	}
	e.eventually("every refresh", func() bool {
		return len(e.logs.records("credential_update_skipped"))+len(e.logs.records("credential_updated")) == 20
	})
	if v := e.credential(alice); v.value != token("replacement-19") || v.source != 1 {
		t.Fatal(v)
	}
}

func reconciling(e *env) { recovering(e); e.options.Intervals.Recover = time.Hour }

func TestReconcile(t *testing.T) {
	e := newEnv(t).setup()
	c := e.manual()
	// Carol leaves with data of every kind, and only the settings name bob.
	keep, _ := e.idleSession(c)
	secret := func(user string) {
		call(t, e.as(user).creds.SetSessionSecret, &pb.SetSessionSecretRequest{OrganizationId: e.org, Name: "A", Value: "v"})
	}
	secret(carol)
	secret(alice)
	call(t, e.as(carol).creds.SetVendorCredential, &pb.SetVendorCredentialRequest{OrganizationId: e.org, Scope: 2, Vendor: claude, Kind: 1, Value: []byte("k")})
	gone := e.create(carol, "hi")
	e.next(c)
	e.fake.After("CreateDevSession", lost)
	fails(t, connect.CodeUnavailable, e.as(carol).CreateSession, e.creation("hi"))
	e.fake.After("CreateDevSession", nil)
	call(t, e.as(bob).orgs.UpdateOrganizationSettings, &pb.UpdateOrganizationSettingsRequest{OrganizationId: e.org, UpdateMask: mask("pause_delay")})
	e.stop()
	e.fake.SetMember(e.org, carol, 0)
	// An unavailable answer keeps the data.
	e.fake.Before("GetMembershipState", func(_ context.Context, c sandrunfake.Call) error {
		if c.User == carol {
			return connect.NewError(connect.CodeUnavailable, errors.New("down"))
		}
		return nil
	})
	reconciling(e)
	before := len(e.fake.Calls("GetMembershipState"))
	e.start()
	e.eventually("a run", func() bool { return len(e.fake.Calls("GetMembershipState")) >= before+6 })
	users := map[string]bool{}
	for _, c := range e.fake.Calls("GetMembershipState")[before:] {
		users[c.User] = true
	}
	if !users[alice] || !users[bob] || !users[carol] || e.count("sessions") != 2 {
		t.Fatal(users)
	}
	e.fake.Before("GetMembershipState", nil)
	e.eventually("the deletion", func() bool {
		return scalar[int](e, `SELECT (SELECT count(*) FROM sessions WHERE owner_user_id='carol')+(SELECT count(*) FROM session_secrets WHERE owner_user_id='carol')
 +(SELECT count(*) FROM vendor_credentials WHERE owner_user_id='carol')`) == 0
	})
	// The attempted creation stays as retired cleanup work: the departure does
	// not show that SandRun deleted its dev session. The recovery settles it.
	if scalar[int](e, `SELECT count(*) FROM session_creation_intents WHERE retired AND owner_user_id='carol'`) != 1 {
		t.Fatal("the attempted creation was not retired")
	}
	e.quiet("more deletions", func() bool {
		return e.count("sessions") != 1 || e.count("session_secrets") != 1 || e.count("vendor_credentials") != 1 || e.count("organization_settings") != 1
	})
	records := e.logs.records("membership_reconciled")
	if len(records) != 1 || records[0]["user_id"] != carol || records[0]["sessions"].(float64) != 1 || records[0]["creation_intents"].(float64) != 1 || records[0]["session_secrets"].(float64) != 1 || records[0]["vendor_credentials"].(float64) != 1 {
		t.Fatal(records)
	}
	if e.state(keep.SessionId) != waiting || len(e.store.keys(gone.SessionId)) != 0 {
		t.Fatal("other data")
	}
	// The organization is deleted.
	for _, u := range []string{alice, bob} {
		e.fake.SetMember(e.org, u, 0)
	}
	e.eventually("the organization data", func() bool {
		return e.count("sessions")+e.count("session_secrets")+e.count("vendor_credentials")+e.count("organization_settings") == 0
	})
	e.eventually("the objects", func() bool { return len(e.store.keys(keep.SessionId)) == 0 })
	if len(e.fake.Calls("ExecDevSession")) == 0 || strings.Contains(e.logs.String(), apiKey) {
		t.Fatal("logs")
	}
}

// A dev session that SandRun already ended needs no call.
func TestReconcileEndedSession(t *testing.T) {
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	m.g.End(devFailed, 7)
	e.reach(s.SessionId, ended)
	e.stop()
	e.fake.SetMember(e.org, alice, 0)
	reconciling(e)
	e.start()
	e.eventually("the deletion", func() bool { return e.count("sessions") == 0 })
	if n := len(e.fake.Calls("DeleteDevSession")); n != 0 {
		t.Fatal(n)
	}
}

// The human who set a legacy organization credential stays its reconciliation subject.
func TestReconcileUpdater(t *testing.T) {
	e := newEnv(t)
	e.seedLegacyCodex()
	e.stop()
	reconciling(e)
	before := len(e.fake.Calls("GetMembershipState"))
	e.start()
	e.eventually("two runs", func() bool { return len(e.fake.Calls("GetMembershipState")) >= before+2 })
	for _, c := range e.fake.Calls("GetMembershipState")[before:] {
		if c.User != bob || c.Org != e.org {
			t.Fatal(c)
		}
	}
	if v := e.credential(""); v.value != token("legacy") || v.updater != bob {
		t.Fatal("credential")
	}
	e.fake.SetMember(e.org, bob, 0)
	e.quiet("deletion while the organization exists", func() bool { return e.count("vendor_credentials") != 1 })
	e.fake.SetMember(e.org, alice, 0)
	e.fake.SetMember(e.org, carol, 0)
	e.eventually("the deletion", func() bool { return e.count("vendor_credentials") == 0 })
	if strings.Contains(e.logs.String(), "canary-token") {
		t.Fatal("content in the logs")
	}
}
