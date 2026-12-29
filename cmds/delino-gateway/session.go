// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/login"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
)

var errSaveUsage = errors.New("use --save with login EMAIL or cloud login, and --token --save to save a service token from stdin")

// cloudPollInterval keeps the default of the sign-in service. Tests shorten it.
var cloudPollInterval time.Duration

// account is the public answer of login --save, whoami and logout. It has no
// field for a token.
type account struct {
	Server    string
	Account   string        `json:",omitempty"`
	AccountID string        `json:",omitempty"`
	Workspace string        `json:",omitempty"`
	ExpiresAt time.Time     `json:",omitzero"`
	Renews    bool          `json:",omitempty"`
	Source    login.Source  `json:",omitempty"`
	Storage   login.Storage `json:",omitempty"`
}

func (o options) displayValue(out io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return errors.New("could not encode result")
	}
	return o.display(out, raw)
}

func refused(err error, code string) bool {
	var rpc *rpcFailure
	return errors.As(err, &rpc) && rpc.code == code
}

// identify asks the server who owns the token. A service without the view
// permission gets a denial that still proves the token, and an empty answer.
func (o options) identify(ctx context.Context, token string) (account, error) {
	a := account{Server: o.url, Workspace: o.workspace}
	_, raw, err := o.call(ctx, "identity.list", []byte("{}"), token)
	if refused(err, "permission_denied") {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	var directory struct {
		Actor      string
		Users      []struct{ ID, Email string }
		Workspaces []struct{ ID string }
		Services   []struct {
			ID, Name string
			// Older servers do not report an expiry.
			ExpiresAt time.Time
		}
	}
	if json.Unmarshal(raw, &directory) != nil || directory.Actor == "" {
		return a, errors.New("the server did not identify the account")
	}
	a.AccountID, a.Account = directory.Actor, directory.Actor
	for _, user := range directory.Users {
		if user.ID == a.AccountID && user.Email != "" {
			a.Account = user.Email
		}
	}
	for _, service := range directory.Services {
		if service.ID == a.AccountID {
			a.Account, a.ExpiresAt = service.Name, service.ExpiresAt
		}
	}
	visible := a.Workspace == ""
	for i, workspace := range directory.Workspaces {
		if a.Workspace == "" && i == 0 {
			a.Workspace = workspace.ID
		}
		visible = visible || workspace.ID == a.Workspace
	}
	if !visible {
		return a, errors.New("this account cannot see the selected workspace. Check --workspace and DELINO_GATEWAY_WORKSPACE")
	}
	return a, nil
}

// signIn gets the secret of a new login. It reads the password or the service
// token from the environment or stdin, never from an argument.
func (o options) signIn(ctx context.Context, in io.Reader, prompt io.Writer) (login.Login, login.Secret, error) {
	l := login.Login{Kind: o.flags.Kind, URL: o.url}
	args := o.args[1:]
	if l.Kind == login.Cloud {
		l.Resource = login.CloudResource
		args = args[1:]
	}
	switch {
	case o.token && len(args) == 0:
		token, err := readServiceToken(in)
		return l, login.Secret{Token: token}, err
	case l.Kind == login.Cloud && !o.token && len(args) == 0:
		cfg := cloudConfig()
		l.LogtoEndpoint, l.LogtoAppID = cfg.Endpoint, cfg.AppID
		secret, err := cloudLogin(ctx, prompt, cfg, cloudPollInterval)
		return l, secret, err
	case l.Kind == login.Installation && !o.token && len(args) == 1:
		password, err := readPassword(in)
		if err != nil {
			return l, login.Secret{}, err
		}
		input, _ := json.Marshal(map[string]string{"Email": args[0], "Password": password})
		_, raw, err := o.call(ctx, "login", input, "")
		if err != nil {
			return l, login.Secret{}, err
		}
		var session struct {
			ID, Token string
			Expires   time.Time
		}
		if json.Unmarshal(raw, &session) != nil || session.Token == "" {
			return l, login.Secret{}, errors.New("the server returned no session")
		}
		l.SessionID = session.ID
		return l, login.Secret{Token: session.Token, ExpiresAt: session.Expires}, nil
	}
	return l, login.Secret{}, errSaveUsage
}

// readServiceToken checks the prefix, so that an inference key or a password
// never becomes a saved login.
func readServiceToken(in io.Reader) (string, error) {
	if f, ok := in.(*os.File); ok && terminal(f) {
		return "", errors.New("pipe the service token to stdin to avoid terminal echo")
	}
	raw, err := io.ReadAll(io.LimitReader(in, 1025))
	token := strings.TrimSpace(string(raw))
	if err != nil || len(raw) > 1024 || !strings.HasPrefix(token, identity.ServiceTokenPrefix) || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", errors.New("supply exactly one service token that starts with " + identity.ServiceTokenPrefix)
	}
	return token, nil
}

// saveLogin signs in, checks the token with the server and stores it. A login
// that it cannot store is revoked, so no unknown session stays open.
func (o options) saveLogin(ctx context.Context, in io.Reader, out, notice io.Writer) error {
	if !o.save {
		return errSaveUsage
	}
	// Check the store and the address before the user signs in.
	store, err := login.Open()
	if err != nil {
		return err
	}
	if o.url, err = login.BaseURL(o.url); err != nil {
		return err
	}
	l, secret, err := o.signIn(ctx, in, notice)
	if err != nil {
		return err
	}
	a, err := o.identify(ctx, secret.Token)
	if err == nil {
		if secret.ExpiresAt.IsZero() {
			secret.ExpiresAt = a.ExpiresAt
		}
		l.Account, l.AccountID, l.Workspace = a.Account, a.AccountID, a.Workspace
		a.ExpiresAt, a.Renews = secret.ExpiresAt, secret.RefreshToken != ""
		a.Storage, err = store.Save(ctx, l, secret)
	}
	if err != nil {
		if !o.token {
			_ = o.revoke(ctx, l, secret)
		}
		return fmt.Errorf("nothing was saved: %w", err)
	}
	where := "Saved the login in the OS keychain."
	if a.Storage == login.File {
		where = "The OS keychain is not in use. Saved the login without encryption in " + escaped(store.Path()) + ". Only your user can read this file."
	}
	if _, err := fmt.Fprintln(notice, where); err != nil {
		return err
	}
	if token := map[login.Kind]string{login.Installation: "DELINO_GATEWAY_TOKEN", login.Cloud: "DELINO_GATEWAY_CLOUD_TOKEN"}[l.Kind]; os.Getenv(token) != "" {
		if _, err := fmt.Fprintln(notice, token+" is set and takes precedence over the saved login."); err != nil {
			return err
		}
	}
	return o.displayValue(out, a)
}

// revoke ends a login on its server. A service token has no such call, because
// only a person can revoke a service account.
func (o options) revoke(ctx context.Context, l login.Login, secret login.Secret) error {
	switch {
	case l.Kind == login.Cloud && secret.RefreshToken != "":
		return login.RevokeCloud(ctx, l, secret)
	case l.Kind == login.Installation && l.SessionID != "":
		o.url, o.workspace = l.URL, ""
		input, _ := json.Marshal(map[string]string{"ID": l.SessionID})
		_, _, err := o.call(ctx, "session.revoke", input, secret.Token)
		if refused(err, "unauthenticated") {
			return nil // The session already ended.
		}
		return err
	}
	return errors.New("a person must revoke the service account")
}

func (o options) logout(ctx context.Context, out, notice io.Writer) error {
	url := o.flags.URL
	if url == "" && o.flags.Kind == login.Installation {
		url = os.Getenv("DELINO_GATEWAY_URL")
	}
	if url != "" {
		var err error
		if url, err = login.BaseURL(url); err != nil {
			return err
		}
	}
	store, err := login.Open()
	if err != nil {
		return err
	}
	removed, err := store.Remove(ctx, o.flags.Kind, url, o.revoke)
	if err != nil {
		return err
	}
	if removed.KeychainCleanupFailed {
		if _, err := fmt.Fprintln(notice, "Logout could not confirm that every previous write was deleted from the OS keychain."); err != nil {
			return err
		}
	}
	if !removed.CleanupOnly && !removed.Revoked {
		text := "The server did not confirm the revocation. The login may stay valid until it expires."
		switch {
		case removed.RefreshBlocked:
			text = "The saved Cloud sign-in destination could not be verified. The local login was removed without sending a revocation."
		case removed.LogtoEndpoint == "" && removed.SessionID == "":
			text = "The service token stays valid. Revoke it with service.revoke if you no longer need it."
		}
		if _, err := fmt.Fprintln(notice, text); err != nil {
			return err
		}
	}
	return o.displayValue(out, struct {
		Server  string
		Account string `json:",omitempty"`
		Revoked bool
	}{removed.URL, removed.Account, removed.Revoked})
}

func (o options) whoami(ctx context.Context, out io.Writer) error {
	c, err := login.Resolve(ctx, o.flags)
	if err != nil {
		return err
	}
	if c.Token == "" {
		if o.flags.Kind == login.Cloud {
			return errors.New("not signed in. Run cloud login --save or set DELINO_GATEWAY_CLOUD_TOKEN")
		}
		return errors.New("not signed in to " + c.URL + ". Run login EMAIL --save or set DELINO_GATEWAY_TOKEN")
	}
	o.url, o.workspace = c.URL, c.Workspace
	a, err := o.identify(ctx, c.Token)
	if err != nil {
		return err
	}
	if a.Account == "" {
		a.Account, a.AccountID = c.Account, c.AccountID
	}
	if a.ExpiresAt.IsZero() {
		a.ExpiresAt = c.ExpiresAt
	}
	a.Renews, a.Source = c.Renews, c.Source
	return o.displayValue(out, a)
}
