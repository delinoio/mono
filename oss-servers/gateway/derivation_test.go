// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"connectrpc.com/connect"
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
func pauseDerivation(g *gateway) (entered <-chan struct{}, release func()) {
	in, out := make(chan struct{}, 1), make(chan struct{})
	g.kdf.run = func(work func()) {
		in <- struct{}{}
		<-out
		work()
	}
	return in, func() { close(out) }
}

// duringDerivation starts call, waits until it derives a key, runs change while
// the derivation is paused and returns the error of call.
func duringDerivation(t *testing.T, g *gateway, call func() error, change func()) error {
	t.Helper()
	entered, release := pauseDerivation(g)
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
	return <-done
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
			err := duringDerivation(t, g, func() error {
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
			err = duringDerivation(t, g, func() error {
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
