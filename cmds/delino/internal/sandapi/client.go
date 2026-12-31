// SPDX-License-Identifier: Apache-2.0

// Package sandapi shares service selection and authenticated Connect clients
// between the CLI and the Code Mode operations.
package sandapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/go/uuidv7"
)

type Config struct {
	Service     signin.Service
	Org, Origin string
	LookupEnv   func(string) (string, bool)
	Login       *signin.Client
	Logger      *slog.Logger
	HTTPClient  *http.Client
}

func (c Config) Variable(suffix string) string { return strings.ToUpper(c.Service.Name) + "_" + suffix }

// Resolve applies flags, service environment and service-local defaults in
// that order. Never inherit one service's saved organization for another.
func (c *Config) Resolve(needOrg bool) error {
	if c.Origin == "" {
		c.Origin, _ = c.LookupEnv(c.Variable("API_URL"))
	}
	if c.Origin == "" {
		c.Origin = c.Service.Resource
	}
	if !ValidOrigin(c.Origin) {
		return fmt.Errorf("%s: invalid base URL, expected an HTTP or HTTPS origin", c.Service.Name)
	}
	c.Origin = strings.TrimSuffix(c.Origin, "/")
	if !needOrg || c.Org != "" {
		return nil
	}
	c.Org, _ = c.LookupEnv(c.Variable("ORG"))
	if c.Org != "" {
		return nil
	}
	dir, err := signin.ConfigDir(c.LookupEnv)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(dir, c.Service.Name, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var saved struct {
		Org string `json:"organization_id"`
	}
	if json.Unmarshal(b, &saved) != nil {
		return fmt.Errorf("invalid %s organization settings", c.Service.Name)
	}
	c.Org = saved.Org
	return nil
}

func ValidOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || u.User != nil || strings.ContainsAny(raw, "?#") || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return false
	}
	if u.Port() != "" {
		_, err = strconv.ParseUint(u.Port(), 10, 16)
	}
	return err == nil
}

func (c Config) Credential(ctx context.Context) (string, func(context.Context) (string, error), error) {
	if key, _ := c.LookupEnv(c.Service.EnvAPIKey); key != "" {
		return key, nil, nil
	}
	source, err := c.Login.Source(ctx, c.Service)
	if errors.Is(err, signin.ErrNotSignedIn) {
		err = fmt.Errorf("%w or set %s", err, c.Service.EnvAPIKey)
	}
	if err != nil {
		return "", nil, connect.NewError(connect.CodeUnauthenticated, err)
	}
	return "", source.Token, nil
}

// Do implements connect.HTTPClient. Each RPC, including a new watch after
// stream rotation, observes the current sign-in. Never forward a bearer on a redirect.
func (c Config) Do(r *http.Request) (*http.Response, error) {
	key, token, err := c.Credential(r.Context())
	if err != nil {
		return nil, err
	}
	if token != nil {
		key, err = token(r.Context())
		if err != nil {
			return nil, err
		}
	}
	client := http.Client{}
	if c.HTTPClient != nil {
		client = *c.HTTPClient
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req := r.Clone(r.Context())
	req.Header.Set("Authorization", "Bearer "+key)
	if c.Org != "" {
		req.Header.Set("Delino-Organization-Id", c.Org)
	}
	c.Logger.Debug("calling service", "procedure", req.URL.Path)
	return client.Do(req)
}

func RequestID(id string) (string, error) {
	if id == "" {
		return uuidv7.NewString()
	}
	if !uuidv7.Valid(id) || id != strings.ToLower(id) {
		return "", errors.New("request ID must be a lowercase UUID v7")
	}
	return id, nil
}

func Unary[Req, Res any](ctx context.Context, call func(context.Context, *connect.Request[Req]) (*connect.Response[Res], error), msg *Req) (*Res, error) {
	r, err := call(ctx, connect.NewRequest(msg))
	if err != nil {
		return nil, err
	}
	return r.Msg, nil
}
