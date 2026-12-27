// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
)

const authFile = ".sandcrew/codex-home/auth.json"

type stored struct {
	value, updater     string
	generation, source int
	set                time.Time
}

// credential reads and decrypts the only Codex credential.
func (e *env) credential() stored {
	e.t.Helper()
	var v stored
	var id, owner string
	var sealed secrets.Sealed
	if err := e.db.Pool.QueryRow(e.t.Context(), `SELECT vendor_credential_id::text,coalesce(owner_user_id,''),ciphertext,key_id,user_generation,update_source,value_set_at,updated_by_user_id
 FROM vendor_credentials WHERE vendor=2`).Scan(&id, &owner, &sealed.Ciphertext, &sealed.KeyID, &v.generation, &v.source, &v.set, &v.updater); err != nil {
		e.t.Fatal(err)
	}
	raw, err := e.config.Keys.Open(sealed, secrets.Binding{OrganizationID: e.org, OwnerUserID: owner, Kind: secrets.VendorCredential, EntityID: id})
	if err != nil {
		e.t.Fatal(err)
	}
	v.value = string(raw)
	return v
}

func (e *env) setCodex(user string, scope pb.CredentialScope, value string) {
	e.t.Helper()
	call(e.t, e.as(user).creds.SetVendorCredential, &pb.SetVendorCredentialRequest{OrganizationId: e.org, Scope: scope, Vendor: codex, Kind: 3, Value: []byte(value)})
}

func codexSession(r *pb.CreateSessionRequest) { r.Vendor = codex }

func token(name string) string { return fmt.Sprintf(`{"tokens":"canary-token-%s"}`, name) }

// refresh changes the file in the guest and reports it, like Codex does.
func (m manual) refresh(value string) {
	m.g.SetFile(authFile, []byte(value))
	m.g.EmitStdoutOnly(m.x, &pb.BridgeEvent{Event: &pb.BridgeEvent_CredentialUpdate{CredentialUpdate: &pb.CredentialUpdate{Kind: 3, Revision: 1}}})
}

func TestCredentialRefresh(t *testing.T) {
	e := newEnv(t).setup()
	c := e.manual()
	e.setCodex(bob, 1, token("user-1"))
	old := e.create(alice, "hi", codexSession)
	a := e.next(c)
	if string(a.g.File(authFile)) != token("user-1") || a.x.Env["SANDCREW_VENDOR_CREDENTIAL"] != "" {
		t.Fatal("injection")
	}
	boot(a.g, a.x)
	e.eventually("the start", func() bool { return e.sequence(old.SessionId) == 6 })
	position := e.position(old.SessionId)
	last := e.credential()
	for i := range 2 {
		want := token(fmt.Sprint("refresh-", i))
		a.refresh(want)
		e.eventually("the refresh", func() bool { return e.credential().value == want })
		v := e.credential()
		if v.generation != 1 || v.source != 2 || v.updater != bob || !v.set.After(last.set) {
			t.Fatal(v)
		}
		last = v
	}
	if got := call(t, e.as(alice).creds.ListVendorCredentials, &pb.ListVendorCredentialsRequest{OrganizationId: e.org}).Credentials; got[1].UpdatedBy != pb.CredentialUpdateSource_CREDENTIAL_UPDATE_SOURCE_AGENT_REFRESH {
		t.Fatal(got)
	}
	// Invalid files change nothing.
	for i, bad := range []string{"[]", "", "{", `{"a":"` + strings.Repeat("x", 64<<10) + `"}`} {
		a.refresh(bad)
		e.eventually("the failure", func() bool { return e.metric("credential_update_failures") == int64(i+1) })
	}
	if e.credential() != last {
		t.Fatal("an invalid file changed the credential")
	}
	// A user replaces the value, and a newer session refreshes it.
	e.setCodex(bob, 1, token("user-2"))
	e.create(alice, "hi", codexSession)
	b := e.next(c)
	boot(b.g, b.x)
	b.refresh(token("newer"))
	e.eventually("the refresh of the newer session", func() bool { return e.credential().value == token("newer") })
	a.refresh(token("stale"))
	e.eventually("the skipped refresh", func() bool { return len(e.logs.records("credential_update_skipped")) == 1 })
	if v := e.credential(); v.value != token("newer") || v.generation != 2 {
		t.Fatal(v)
	}
	if r := e.logs.records("credential_update_skipped")[0]; r["reason"] != "USER_REPLACED" || r["session_id"] != old.SessionId {
		t.Fatal(r)
	}
	// A deleted credential does not come back.
	id := scalar[string](e, "SELECT vendor_credential_id::text FROM vendor_credentials WHERE vendor=2")
	call(t, e.as(bob).creds.DeleteVendorCredential, &pb.DeleteVendorCredentialRequest{OrganizationId: e.org, VendorCredentialId: id})
	b.refresh(token("deleted"))
	e.eventually("the skipped refresh", func() bool { return len(e.logs.records("credential_update_skipped")) == 2 })
	if e.logs.records("credential_update_skipped")[1]["reason"] != "DELETED" || scalar[int](e, "SELECT count(*) FROM vendor_credentials WHERE vendor=2") != 0 {
		t.Fatal("deleted")
	}
	if e.metric("credential_update_failures") != 4 || e.position(old.SessionId) != position {
		t.Fatal("a refresh changed the transcript or counted a skip")
	}
	if strings.Contains(e.logs.String(), "canary-token") {
		t.Fatal("content in the logs")
	}
}

// The last refresh comes directly before the exit, whose end deletes the
// sandbox with the file.
func TestRefreshBeforeExit(t *testing.T) {
	e := newEnv(t).setup()
	c := e.manual()
	e.setCodex(alice, 2, token("user"))
	s := e.create(alice, "hi", codexSession)
	m := e.next(c)
	boot(m.g, m.x)
	m.refresh(token("last"))
	m.emit(&pb.BridgeEvent{Event: &pb.BridgeEvent_AgentExited{AgentExited: &pb.AgentExited{}}})
	m.g.Exit(m.x, 0)
	e.reach(s.SessionId, ended)
	if v := e.credential(); v.value != token("last") {
		t.Fatal(v)
	}
}

// A user replacement always wins against a refresh of an older session.
func TestConcurrentReplacement(t *testing.T) {
	e := newEnv(t).setup()
	c := e.manual()
	e.setCodex(alice, 2, token("user"))
	e.create(alice, "hi", codexSession)
	m := e.next(c)
	boot(m.g, m.x)
	for i := range 20 {
		var group sync.WaitGroup
		group.Go(func() { m.refresh(token(fmt.Sprint("agent-", i))) })
		want := token(fmt.Sprint("replacement-", i))
		e.setCodex(alice, 2, want)
		group.Wait()
		if v := e.credential(); v.value != want {
			t.Fatal(v.value)
		}
	}
	e.eventually("every refresh", func() bool {
		return len(e.logs.records("credential_update_skipped"))+len(e.logs.records("credential_updated")) == 20
	})
	if v := e.credential(); v.value != token("replacement-19") || v.source != 1 {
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
	e.fake.Before("GetOrganization", func(_ context.Context, c sandrunfake.Call) error {
		if c.User == carol {
			return connect.NewError(connect.CodeUnavailable, errors.New("down"))
		}
		return nil
	})
	reconciling(e)
	before := len(e.fake.Calls("GetOrganization"))
	e.start()
	e.eventually("a run", func() bool { return len(e.fake.Calls("GetOrganization")) >= before+6 })
	users := map[string]bool{}
	for _, c := range e.fake.Calls("GetOrganization")[before:] {
		users[c.User] = true
	}
	if !users[alice] || !users[bob] || !users[carol] || e.count("sessions") != 2 {
		t.Fatal(users)
	}
	e.fake.Before("GetOrganization", nil)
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

// The human who set an organization credential stays its subject after an
// agent refreshed it and the session is gone.
func TestReconcileUpdater(t *testing.T) {
	e := newEnv(t)
	e.settings(&pb.OrganizationSettings{AllowedRunnerProfileIds: []string{e.profile}}, "allowed_runner_profile_ids")
	c := e.manual()
	e.setCodex(bob, 1, token("user"))
	s := e.create(alice, "hi", codexSession)
	m := e.next(c)
	boot(m.g, m.x)
	m.refresh(token("agent"))
	e.eventually("the refresh", func() bool { return e.credential().source == 2 })
	call(t, e.as(alice).DeleteSession, &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: s.SessionId})
	e.stop()
	e.exec("DELETE FROM organization_settings")
	reconciling(e)
	before := len(e.fake.Calls("GetOrganization"))
	e.start()
	e.eventually("two runs", func() bool { return len(e.fake.Calls("GetOrganization")) >= before+2 })
	for _, c := range e.fake.Calls("GetOrganization")[before:] {
		if c.User != bob || c.Org != e.org {
			t.Fatal(c)
		}
	}
	if e.credential().value != token("agent") {
		t.Fatal("credential")
	}
	e.fake.SetMember(e.org, bob, 0)
	e.eventually("the deletion", func() bool { return e.count("vendor_credentials") == 0 })
	if strings.Contains(e.logs.String(), "canary-token") {
		t.Fatal("content in the logs")
	}
}
