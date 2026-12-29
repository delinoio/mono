// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway/config"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/store"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/jackc/pgx/v5"
)

const fixturePassword = "a test password"

// newInstallation opens an isolated installation with a bootstrapped owner.
func newInstallation(t *testing.T) (*gateway, identity.Session) {
	t.Helper()
	url := os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	name := newID()
	db, err := store.Open[state](t.Context(), url, name, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		ctx := context.Background()
		conn, err := pgx.Connect(ctx, url)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close(ctx)
		if _, err = conn.Exec(ctx, "DELETE FROM delino_gateway_state WHERE installation=$1", name); err != nil {
			t.Error(err)
		}
	})
	var owner identity.Session
	if err := db.Update(t.Context(), func(s *state) error {
		var err error
		owner, err = s.Identity.Bootstrap("owner@example.test", fixturePassword, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return &gateway{db: db, key: make([]byte, 32)}, owner
}

// executeAction calls Execute with a bearer token. It returns the result of the action.
func executeAction(ctx context.Context, g *gateway, token, ws, action string, input any) (string, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	req := connect.NewRequest(&v1.ExecuteRequest{Action: action, Workspace: ws, InputJson: string(raw)})
	if token != "" {
		req.Header().Set("Authorization", "Bearer "+token)
	}
	res, err := g.Execute(ctx, req)
	if err != nil {
		return "", err
	}
	return res.Msg.ResultJson, nil
}

// pauseDerivation holds the next key derivation of g until the returned
// function is called. It must be set before any call that derives.
func pauseDerivation(k *keyDerivation) (entered <-chan struct{}, release func()) {
	in, out := make(chan struct{}, 1), make(chan struct{})
	k.run = func(work func()) {
		in <- struct{}{}
		<-out
		work()
	}
	return in, func() { close(out) }
}

// duringDerivation starts call, waits until it derives a key, runs change while
// the derivation is paused and returns the error of call.
func duringDerivation(t *testing.T, k *keyDerivation, call func() error, change func()) error {
	t.Helper()
	entered, release := pauseDerivation(k)
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal("call finished without a derivation", err)
	case <-time.After(30 * time.Second):
		t.Fatal("call did not reach the derivation")
	}
	// A change that waits for the state lock of the paused call would hang.
	changed := make(chan struct{})
	go func() {
		defer close(changed)
		change()
	}()
	select {
	case <-changed:
	case <-time.After(30 * time.Second):
		release()
		t.Fatal("the derivation holds the state lock")
	}
	release()
	err := <-done
	k.run = nil
	return err
}

func TestPasswordChecksRunOutsideTheStateLock(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*state, identity.Session) error{
		"unchanged": nil,
		"renamed": func(s *state, owner identity.Session) error {
			a := s.Identity.Accounts[owner.Actor]
			a.Email = "other@example.test"
			s.Identity.Accounts[owner.Actor] = a
			return nil
		},
		"revoked": func(s *state, owner identity.Session) error {
			delete(s.Identity.Accounts, owner.Actor)
			return nil
		},
		"rotated": func(s *state, owner identity.Session) error {
			ticket, err := s.Identity.Execute(owner.Actor, "recover", json.RawMessage(`{"User":"`+owner.Actor+`"}`), time.Now())
			if err != nil {
				return err
			}
			_, err = s.Identity.Execute("", "reset", json.RawMessage(`{"Token":"`+ticket.(identity.Ticket).Token+`","Password":"another test password"}`), time.Now())
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, owner := newInstallation(t)
			sessions := func() (n int) {
				if err := g.db.View(t.Context(), func(s *state) error {
					n = len(s.Identity.Sessions)
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				return n
			}
			var after int
			err := duringDerivation(t, &g.passwordKDF, func() error {
				_, err := executeAction(t.Context(), g, "", "", "login", map[string]string{"Email": "owner@example.test", "Password": fixturePassword})
				return err
			}, func() {
				if _, err := executeAction(t.Context(), g, owner.Token, "", "organization.create", map[string]string{"Name": "Unrelated"}); err != nil {
					t.Error("unrelated update failed", err)
				}
				if change != nil {
					if err := g.db.Update(t.Context(), func(s *state) error { return change(s, owner) }); err != nil {
						t.Error(err)
					}
				}
				after = sessions()
			})
			if change == nil {
				if err != nil || sessions() != after+1 {
					t.Fatal("sign-in failed", err)
				}
			} else if connect.CodeOf(err) != connect.CodeUnauthenticated || sessions() != after {
				t.Fatal("opened a session with a stale credential", err)
			}
		})
	}
}

func TestTicketsAreCheckedAfterTheDerivation(t *testing.T) {
	t.Parallel()
	for action, spent := range map[string]func(*state){
		"accept": func(s *state) { clear(s.Identity.Invitations) },
		"reset":  func(s *state) { clear(s.Identity.Recoveries) },
	} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			g, owner := newInstallation(t)
			issue, input := "recover", map[string]string{"User": owner.Actor}
			if action == "accept" {
				var team string
				if err := g.db.View(t.Context(), func(s *state) error {
					team = s.Identity.Workspaces[owner.Workspace].Team
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				issue, input = "invite", map[string]string{"Email": "person@example.test", "Scope": team, "Role": "member"}
			}
			out, err := executeAction(t.Context(), g, owner.Token, "", issue, input)
			var ticket identity.Ticket
			if err != nil || json.Unmarshal([]byte(out), &ticket) != nil {
				t.Fatal("no ticket", err)
			}
			err = duringDerivation(t, &g.passwordKDF, func() error {
				_, err := executeAction(t.Context(), g, "", "", action, map[string]string{"Token": ticket.Token, "Password": "another test password"})
				return err
			}, func() {
				if err := g.db.Update(t.Context(), func(s *state) error {
					spent(s)
					return nil
				}); err != nil {
					t.Error(err)
				}
			})
			if connect.CodeOf(err) != connect.CodeUnauthenticated {
				t.Fatal("redeemed a withdrawn ticket", err)
			}
		})
	}
}

func TestKeyDerivationIsBounded(t *testing.T) {
	t.Parallel()
	var k keyDerivation
	if err := k.do(t.Context(), func() {}); err != nil {
		t.Fatal(err)
	}
	if got, want := cap(k.slots), max(1, runtime.GOMAXPROCS(0)/4); got != want {
		t.Fatalf("derivation capacity %d, want %d", got, want)
	}
	for range cap(k.slots) {
		k.slots <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	ran := false
	if err := k.do(ctx, func() { ran = true }); !errors.Is(err, context.DeadlineExceeded) || ran {
		t.Fatal("ran without a free slot", err)
	}
	<-k.slots
	if err := k.do(t.Context(), func() { ran = true }); err != nil || !ran {
		t.Fatal("did not run in a free slot", err)
	}
}

func TestArchiveKeysAreDerivedOutsideTheStateLock(t *testing.T) {
	t.Parallel()
	g, owner := newInstallation(t)
	ws := owner.Workspace
	var team string
	if err := g.db.View(t.Context(), func(s *state) error {
		team = s.Identity.Workspaces[ws].Team
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	must := func(token, ws, action string, in, out any) {
		t.Helper()
		result, err := executeAction(t.Context(), g, token, ws, action, in)
		if err != nil {
			t.Fatal(action, err)
		}
		if out != nil && json.Unmarshal([]byte(result), out) != nil {
			t.Fatal("invalid result of", action)
		}
	}
	join := func(email, role string) (session identity.Session) {
		t.Helper()
		var ticket identity.Ticket
		must(owner.Token, "", "invite", map[string]string{"Email": email, "Scope": team, "Role": role}, &ticket)
		must("", "", "accept", map[string]string{"Token": ticket.Token, "Password": fixturePassword}, &session)
		return session
	}
	admin, viewer := join("admin@example.test", "admin"), join("viewer@example.test", "viewer")

	input := map[string]any{"Password": "an archive password"}
	call := func(token, action string) func() error {
		return func() error {
			_, err := executeAction(t.Context(), g, token, ws, action, input)
			return err
		}
	}
	unrelated := func() {
		must(owner.Token, "", "organization.create", map[string]string{"Name": "Unrelated"}, nil)
	}
	// A caller who cannot run the action does not reach the derivation.
	g.archiveKDF.run = func(func()) { t.Error("derived for a refused caller") }
	for token, want := range map[string]connect.Code{"": connect.CodeUnauthenticated, viewer.Token: connect.CodePermissionDenied} {
		for _, action := range []string{"backup.create", "backup.restore"} {
			if err := call(token, action)(); connect.CodeOf(err) != want {
				t.Fatal(action, "got", err, "want", want)
			}
		}
	}
	g.archiveKDF.run = nil

	var archive struct{ Archive []byte }
	if err := duringDerivation(t, &g.archiveKDF, func() error {
		out, err := executeAction(t.Context(), g, admin.Token, ws, "backup.create", input)
		if err == nil {
			err = json.Unmarshal([]byte(out), &archive)
		}
		return err
	}, unrelated); err != nil || len(archive.Archive) <= saltSize {
		t.Fatal("backup failed", err)
	}
	input["Archive"] = archive.Archive
	preview := func() {
		t.Helper()
		delete(input, "Confirmation")
		var p config.Preview
		must(admin.Token, ws, "backup.restore", input, &p)
		input["Confirmation"] = p.Confirmation
	}

	// The transaction checks the confirmation and the grant of the state after
	// the derivation, not of the state before it.
	preview()
	if err := duringDerivation(t, &g.archiveKDF, call(admin.Token, "backup.restore"), func() {
		must(owner.Token, ws, "policy.set", map[string]any{"Customer": "changed"}, nil)
	}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatal("restored over a change that the preview did not show", err)
	}
	preview()
	if err := duringDerivation(t, &g.archiveKDF, call(admin.Token, "backup.restore"), func() {
		must(owner.Token, ws, "role.remove", map[string]string{"User": admin.Actor, "Scope": team}, nil)
	}); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("restored for a caller without a grant", err)
	}
	must(owner.Token, ws, "role.bind", map[string]string{"User": admin.Actor, "Scope": team, "Role": "admin"}, nil)
	preview()
	if err := duringDerivation(t, &g.archiveKDF, call(admin.Token, "backup.restore"), unrelated); err != nil {
		t.Fatal("restore failed", err)
	}
}

func TestBackupCreateRechecksViewAfterKeyDerivation(t *testing.T) {
	t.Parallel()
	g, owner := newInstallation(t)
	ctx, ws := t.Context(), owner.Workspace
	out, err := executeAction(ctx, g, owner.Token, ws, "service.create", identity.Input{
		Name: "backup", Scope: ws, Role: identity.Admin,
		Permissions: []identity.Permission{identity.View, identity.ManageKeys},
	})
	if err != nil {
		t.Fatal(err)
	}
	var service identity.IssuedService
	if err := json.Unmarshal([]byte(out), &service); err != nil {
		t.Fatal(err)
	}
	err = duringDerivation(t, &g.archiveKDF, func() error {
		req := connect.NewRequest(&v1.ExecuteRequest{
			Action: "backup.create", Workspace: ws, InputJson: `{"Password":"an archive password"}`,
		})
		req.Header().Set("Authorization", "Bearer "+service.Token)
		res, err := g.Execute(ctx, req)
		if res != nil {
			t.Error("backup returned a response after view was removed")
		}
		return err
	}, func() {
		// The management API cannot edit individual service account permissions.
		if err := g.db.Update(ctx, func(s *state) error {
			current := s.Identity.Services[service.ID]
			current.Permissions = []identity.Permission{identity.ManageKeys}
			s.Identity.Services[service.ID] = current
			return nil
		}); err != nil {
			t.Error(err)
		}
	})
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("backup after view was removed:", err)
	}
}
